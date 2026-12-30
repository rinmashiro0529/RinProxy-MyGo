package cpaadmin

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
)

func TestChangePlanDualEvidenceProjection_T12(t *testing.T) {
	cases := []struct {
		name              string
		rEv               EvidenceState
		pEv               EvidenceState
		wantStatus        string
		wantRuntimeVerif  bool
		wantPersistVerif  bool
		wantSummary       string
	}{
		{
			name:             "both_matched_runtime_verified",
			rEv:              EvidenceMatched,
			pEv:              EvidenceMatched,
			wantStatus:       "runtime_verified",
			wantRuntimeVerif: true,
			wantPersistVerif: true,
			wantSummary:      "readback_matched",
		},
		{
			name:             "persisted_matched_runtime_unverified",
			rEv:              EvidenceUnverified,
			pEv:              EvidenceMatched,
			wantStatus:       "persisted_verified",
			wantRuntimeVerif: false,
			wantPersistVerif: true,
			wantSummary:      "readback_matched",
		},
		{
			name:             "runtime_matched_persisted_mismatched_drift",
			rEv:              EvidenceMatched,
			pEv:              EvidenceMismatched,
			wantStatus:       "persisted_drift",
			wantRuntimeVerif: true,
			wantPersistVerif: false,
			wantSummary:      "persisted_drift",
		},
		{
			name:             "fake_200_drop_write_mismatched",
			rEv:              EvidenceMismatched,
			pEv:              EvidenceMismatched,
			wantStatus:       "persisted_unverified",
			wantRuntimeVerif: false,
			wantPersistVerif: false,
			wantSummary:      "readback_mismatched",
		},
		{
			name:             "read_failed_both_never_drift",
			rEv:              EvidenceReadFailed,
			pEv:              EvidenceReadFailed,
			wantStatus:       "persisted_unverified",
			wantRuntimeVerif: false,
			wantPersistVerif: false,
			wantSummary:      "readback_failed",
		},
		{
			name:             "runtime_matched_persisted_read_failed_never_drift",
			rEv:              EvidenceMatched,
			pEv:              EvidenceReadFailed,
			wantStatus:       "persisted_unverified",
			wantRuntimeVerif: false,
			wantPersistVerif: false,
			wantSummary:      "readback_failed",
		},
		{
			name:             "runtime_read_failed_persisted_mismatched_never_drift",
			rEv:              EvidenceReadFailed,
			pEv:              EvidenceMismatched,
			wantStatus:       "persisted_unverified",
			wantRuntimeVerif: false,
			wantPersistVerif: false,
			wantSummary:      "readback_failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := ProjectDualEvidence(tc.rEv, tc.pEv, "config")
			if out.Status != tc.wantStatus ||
				out.RuntimeVerified != tc.wantRuntimeVerif ||
				out.PersistedVerified != tc.wantPersistVerif ||
				out.ReadBackSummary != tc.wantSummary ||
				out.RuntimeEvidence != tc.rEv ||
				out.PersistedEvidence != tc.pEv {
				t.Fatalf("ProjectDualEvidence(%s, %s) = %+v", tc.rEv, tc.pEv, out)
			}
		})
	}
}

func TestChangePlanFake200Read500AndExternalDrift_T12(t *testing.T) {
	ctx := t.Context()
	debugRoute := settingSpecs["debug"].route

	t.Run("fake_200_drop_write_projects_persisted_unverified", func(t *testing.T) {
		c := scripted(t,
			step("PUT", debugRoute, `true`, `{"status":"ok"}`),
			get(debugRoute, `false`),
			get("config", `{"config-version":8,"observability":{"logs":{"debug":false}}}`),
		)
		out, err := c.UpdateRuntimeSettingPlan(ctx, "debug", true, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.RuntimeEvidence != EvidenceMismatched || out.PersistedEvidence != EvidenceMismatched {
			t.Fatalf("expected mismatched/mismatched evidence on fake 200 drop-write, got %+v", out)
		}
		if out.Status != "persisted_unverified" || out.PersistedVerified || out.RuntimeVerified {
			t.Fatalf("fake 200 drop-write falsely claimed verified checkmark: %+v", out)
		}
	})

	t.Run("readback_500_sets_read_failed_never_drift", func(t *testing.T) {
		c := scripted(t,
			step("PUT", debugRoute, `true`, `{"status":"ok"}`),
			get(debugRoute, `true`),
			wireStep{method: "GET", route: "config", status: 500, response: `{"error":"disk_io_canary"}`},
		)
		out, err := c.UpdateRuntimeSettingPlan(ctx, "debug", true, nil)
		if err != nil {
			t.Fatalf("unexpected error on readback 500: %v", err)
		}
		if out.RuntimeEvidence != EvidenceMatched || out.PersistedEvidence != EvidenceReadFailed {
			t.Fatalf("expected matched/read_failed, got %+v", out)
		}
		if out.Status == "persisted_drift" || out.Status != "persisted_unverified" || out.PersistedVerified || out.RuntimeVerified {
			t.Fatalf("readback 500 misclassified as drift or verified: %+v", out)
		}
	})

	t.Run("readback_network_error_sets_read_failed_never_drift", func(t *testing.T) {
		calls := 0
		c := writer(t, func(r *http.Request, _ domain.Layer) (ports.HTTPResponse, error) {
			calls++
			if r.Method == http.MethodPut {
				return ports.HTTPResponse{StatusCode: 200, Body: []byte(`{"status":"ok"}`)}, nil
			}
			return ports.HTTPResponse{}, errors.New("connection reset by peer")
		})
		out, err := c.UpdateRuntimeSettingPlan(ctx, "debug", true, nil)
		if err != nil || calls != 3 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
		if out.RuntimeEvidence != EvidenceReadFailed || out.PersistedEvidence != EvidenceReadFailed || out.Status != "persisted_unverified" {
			t.Fatalf("network error misclassified: %+v", out)
		}
	})

	t.Run("external_config_yaml_drift_projects_persisted_drift", func(t *testing.T) {
		c := scripted(t,
			step("PUT", debugRoute, `true`, `{"status":"ok"}`),
			get(debugRoute, `true`),
			get("config", `{"config-version":8,"observability":{"logs":{"debug":false}}}`),
			// Later reconciliation when external config.yaml edit also reloaded runtime:
			get(debugRoute, `false`),
			get("config", `{"config-version":8,"observability":{"logs":{"debug":false}}}`),
		)
		out, err := c.UpdateRuntimeSettingPlan(ctx, "debug", true, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.RuntimeEvidence != EvidenceMatched || out.PersistedEvidence != EvidenceMismatched || out.Status != "persisted_drift" || !out.RuntimeVerified || out.PersistedVerified {
			t.Fatalf("expected persisted_drift, got %+v", out)
		}

		rEv, pEv := c.InspectRuntimeSettingEvidence(ctx, "debug", false, true)
		reconciled := ReconcileDualEvidence(true, rEv, pEv, "config")
		if reconciled.Status != "persisted_drift" || reconciled.PersistedEvidence != EvidenceMismatched {
			t.Fatalf("expected post-commit external config.yaml edit to reconcile as persisted_drift, got %+v", reconciled)
		}
	})
}

func TestDistributeCredentialChainsCooldownResetAndZeroesSecret_T12(t *testing.T) {
	ctx := t.Context()
	const canaryAccess = "eyJ_CANARY_DISTRIBUTE_ACCESS_TOKEN_9911"
	const canaryRefresh = "rt_CANARY_DISTRIBUTE_REFRESH_TOKEN_2288"
	rawCred := []byte(`{"type":"codex","access_token":"` + canaryAccess + `","refresh_token":"` + canaryRefresh + `"}`)

	c := scripted(t,
		step("POST", "credentials?name=codex-primary.json", string(rawCred), `{"status":"ok"}`),
		get("credentials", `{"files":[{"name":"codex-primary.json","auth_index":"ax-codex-1","unavailable":true,"cooldowns":[{"model_id":"gpt-5","http_status":429}]}]}`),
		step("POST", "routing/cooldown/reset", `{"auth_index":"ax-codex-1"}`, `{"status":"ok","auth_index":"ax-codex-1"}`),
		get("credentials", `{"files":[{"name":"codex-primary.json","auth_index":"ax-codex-1","unavailable":false,"cooldowns":[]}]}`),
	)

	out, err := c.DistributeCredential(ctx, "codex-primary.json", "", rawCred)
	if err != nil {
		t.Fatalf("DistributeCredential failed: %v", err)
	}
	if !bytes.Equal(rawCred, make([]byte, len(rawCred))) {
		t.Fatal("DistributeCredential retained secret bytes in caller buffer")
	}
	if !out.CooldownReset || out.ResolvedAuthIndex != "ax-codex-1" {
		t.Fatalf("expected automatic cooldown reset on ax-codex-1, got %+v", out)
	}
	if out.Status != "runtime_verified" || out.RuntimeEvidence != EvidenceMatched || out.PersistedEvidence != EvidenceMatched || !out.PersistedVerified || !out.RuntimeVerified {
		t.Fatalf("expected dual-evidence runtime_verified, got %+v", out)
	}
	if !slices.Equal(out.AffectedAreas, []string{"accounts", "quotas"}) {
		t.Fatalf("unexpected affectedAreas: %v", out.AffectedAreas)
	}
	serialized, _ := json.Marshal(out)
	if ContainsAnySecret(string(serialized), []string{canaryAccess, canaryRefresh}) {
		t.Fatal("DistributeCredentialOutcome leaked credential canary")
	}
}
