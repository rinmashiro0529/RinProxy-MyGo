package quota

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/transport"
)

type quotaFixtureFile struct {
	SchemaVersion int               `json:"schemaVersion"`
	Fixture       string            `json:"fixture"`
	Cases         []json.RawMessage `json:"cases"`
}

func readQuotaFixture(t *testing.T, path, fixtureName string, caseCount int) quotaFixtureFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture quotaFixtureFile
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || fixture.Fixture != fixtureName {
		t.Fatalf("unexpected fixture header: version=%d name=%q", fixture.SchemaVersion, fixture.Fixture)
	}
	if len(fixture.Cases) != caseCount {
		t.Fatalf("expected %d cases in %s, got %d", caseCount, fixtureName, len(fixture.Cases))
	}
	return fixture
}

func decodeQuotaFixtureCase[T any](t *testing.T, data json.RawMessage) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		t.Fatal("empty fixture case")
	}
	return out
}

func requireQuotaFixtureErrorKind(t *testing.T, err error, kind domain.ErrorKind) {
	t.Helper()
	var cpaErr *domain.CPAError
	if !errors.As(err, &cpaErr) || cpaErr.Kind != kind {
		t.Fatalf("expected error kind %q, got %v", kind, err)
	}
}

func requireOptionalString(t *testing.T, field, got string, want *string) {
	t.Helper()
	if want == nil {
		if got != "" {
			t.Fatalf("%s: got %q, want null", field, got)
		}
		return
	}
	if got != *want {
		t.Fatalf("%s: got %q, want %q", field, got, *want)
	}
}

type inventoryIdentityFixtureCase struct {
	ID     string          `json:"id"`
	Input  json.RawMessage `json:"input"`
	Expect struct {
		Outcome  string `json:"outcome"`
		Error    string `json:"error"`
		Reason   string `json:"reason"`
		Accounts []struct {
			ID             string  `json:"id"`
			DisplayName    string  `json:"displayName"`
			Provider       string  `json:"provider"`
			Email          *string `json:"email"`
			AuthIndex      *string `json:"authIndex"`
			Disabled       bool    `json:"disabled"`
			Unavailable    bool    `json:"unavailable"`
			CodexAccountID *string `json:"codexAccountID"`
			Plan           *string `json:"plan"`
		} `json:"accounts"`
	} `json:"expect"`
}

func TestFixtureInventoryIdentity(t *testing.T) {
	fixture := readQuotaFixture(t, "../../../testdata/quota/inventory-identity-v1.json", "quota.inventory-identity.v1", 16)
	for _, data := range fixture.Cases {
		tc := decodeQuotaFixtureCase[inventoryIdentityFixtureCase](t, data)
		t.Run(tc.ID, func(t *testing.T) {
			inv, err := decodeInventory(tc.Input, "fixture-server", epoch)
			switch tc.Expect.Outcome {
			case "accept":
				if err != nil {
					t.Fatalf("decodeInventory rejected payload: %v", err)
				}
				if len(inv.Accounts) != len(tc.Expect.Accounts) {
					t.Fatalf("account count mismatch: got %d, want %d", len(inv.Accounts), len(tc.Expect.Accounts))
				}
				for i, want := range tc.Expect.Accounts {
					got := inv.Accounts[i]
					prefix := fmt.Sprintf("accounts[%d]", i)
					if got.Identity.ID != want.ID {
						t.Fatalf("%s id: got %q, want %q", prefix, got.Identity.ID, want.ID)
					}
					if got.DisplayName != want.DisplayName {
						t.Fatalf("%s displayName: got %q, want %q", prefix, got.DisplayName, want.DisplayName)
					}
					if got.Identity.Provider != want.Provider {
						t.Fatalf("%s provider: got %q, want %q", prefix, got.Identity.Provider, want.Provider)
					}
					requireOptionalString(t, prefix+" email", got.Email, want.Email)
					requireOptionalString(t, prefix+" authIndex", got.Identity.AuthIndex, want.AuthIndex)
					if got.Disabled != want.Disabled {
						t.Fatalf("%s disabled: got %v, want %v", prefix, got.Disabled, want.Disabled)
					}
					if got.Unavailable != want.Unavailable {
						t.Fatalf("%s unavailable: got %v, want %v", prefix, got.Unavailable, want.Unavailable)
					}
					requireOptionalString(t, prefix+" codexAccountID", got.Identity.CodexAccountID, want.CodexAccountID)
					requireOptionalString(t, prefix+" plan", got.Plan, want.Plan)
				}
			case "rejectEntireInventory":
				if tc.Expect.Error != string(domain.InvalidResponse) || tc.Expect.Reason == "" {
					t.Fatalf("malformed reject expectation: error=%q reason=%q", tc.Expect.Error, tc.Expect.Reason)
				}
				if err == nil {
					t.Fatalf("decodeInventory accepted payload with %d accounts", len(inv.Accounts))
				}
				requireQuotaFixtureErrorKind(t, err, domain.InvalidResponse)
				if len(inv.Accounts) != 0 {
					t.Fatalf("batch rejection retained %d partial accounts", len(inv.Accounts))
				}
			default:
				t.Fatalf("unknown fixture outcome %q", tc.Expect.Outcome)
			}
		})
	}
}

type fixtureWindowExpectation struct {
	Owner             string   `json:"owner"`
	Slot              *string  `json:"slot"`
	Bucket            *string  `json:"bucket"`
	AdditionalIndex   *int     `json:"additionalIndex"`
	AdditionalSlug    *string  `json:"additionalSlug"`
	UsedFraction      *float64 `json:"usedFraction"`
	RemainingFraction *float64 `json:"remainingFraction"`
	DurationSeconds   *int64   `json:"durationSeconds"`
	ResetAt           *int64   `json:"resetAt"`
	Allowed           *bool    `json:"allowed"`
	LimitReached      *bool    `json:"limitReached"`
}

type fixtureMetricExpectation struct {
	Key      string   `json:"key"`
	Label    *string  `json:"label"`
	Value    *float64 `json:"value"`
	Unit     *string  `json:"unit"`
	Format   *string  `json:"format"`
	Currency *string  `json:"currency"`
}

type fixtureCreditsExpectation struct {
	HasCredits *bool    `json:"hasCredits"`
	Unlimited  *bool    `json:"unlimited"`
	Balance    *float64 `json:"balance"`
}

type fixtureSnapshotExpectation struct {
	ObservedAt *int64                     `json:"observedAt"`
	Plan       *string                    `json:"plan"`
	Windows    []fixtureWindowExpectation `json:"windows"`
	Metrics    []fixtureMetricExpectation `json:"metrics"`
	Credits    *fixtureCreditsExpectation `json:"credits"`
}

type parserFixtureCase struct {
	ID      string `json:"id"`
	Parser  string `json:"parser"`
	Context struct {
		NowUnix *int64 `json:"nowUnix"`
	} `json:"context"`
	Input  json.RawMessage `json:"input"`
	Expect struct {
		Outcome  string                     `json:"outcome"`
		Error    string                     `json:"error"`
		Reason   string                     `json:"reason"`
		Plan     *string                    `json:"plan"`
		Windows  []fixtureWindowExpectation `json:"windows"`
		Metrics  []fixtureMetricExpectation `json:"metrics"`
		Credits  *fixtureCreditsExpectation `json:"credits"`
		Snapshot json.RawMessage            `json:"snapshot"`
	} `json:"expect"`
}

func requireFloatPointer(t *testing.T, field string, got, want *float64) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Fatalf("%s: got %v, want %v", field, got, want)
		}
		return
	}
	if math.Abs(*got-*want) > 1e-12 {
		t.Fatalf("%s: got %.17g, want %.17g", field, *got, *want)
	}
}

func requireInt64Pointer(t *testing.T, field string, got, want *int64) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Fatalf("%s: got %v, want %v", field, got, want)
		}
		return
	}
	if *got != *want {
		t.Fatalf("%s: got %d, want %d", field, *got, *want)
	}
}

func requireBoolPointer(t *testing.T, field string, got, want *bool) {
	t.Helper()
	if got == nil || want == nil {
		if got != want {
			t.Fatalf("%s: got %v, want %v", field, got, want)
		}
		return
	}
	if *got != *want {
		t.Fatalf("%s: got %v, want %v", field, *got, *want)
	}
}

func requireUnixTimePointer(t *testing.T, field string, got *time.Time, want *int64) {
	t.Helper()
	if got == nil || want == nil {
		if (got == nil) != (want == nil) {
			t.Fatalf("%s: got %v, want unix %v", field, got, want)
		}
		return
	}
	if got.Unix() != *want {
		t.Fatalf("%s: got %d, want %d", field, got.Unix(), *want)
	}
}

func requireFixtureWindowNamespace(t *testing.T, gotID string, want fixtureWindowExpectation) {
	t.Helper()
	slot := ""
	if want.Slot != nil {
		slot = *want.Slot
	}
	switch want.Owner {
	case "rate_limit":
		if slot == "" || gotID != slot {
			t.Fatalf("rate_limit window ID: got %q, want slot %q", gotID, slot)
		}
	case "code_review_rate_limit":
		if slot == "" || gotID != "code-review-"+slot {
			t.Fatalf("code review window ID: got %q, want code-review-%q", gotID, slot)
		}
	case "additional_rate_limits":
		if slot == "" || want.AdditionalIndex == nil || want.AdditionalSlug == nil {
			t.Fatalf("malformed additional window expectation: %+v", want)
		}
		wantID := fmt.Sprintf("additional-%s-%d-%s", *want.AdditionalSlug, *want.AdditionalIndex, slot)
		if gotID != wantID {
			t.Fatalf("additional window ID: got %q, want %q", gotID, wantID)
		}
	case "plugin":
		if want.Slot != nil || want.Bucket == nil {
			t.Fatalf("malformed plugin window expectation: %+v", want)
		}
		bucket := strings.ToLower(*want.Bucket)
		if !strings.HasPrefix(gotID, "plugin-") || !strings.Contains(gotID, "-"+bucket+"-") {
			t.Fatalf("plugin window ID %q does not preserve bucket %q", gotID, *want.Bucket)
		}
	case "xai":
		if slot != "monthly" || gotID != "monthly" {
			t.Fatalf("xai window ID: got %q, want monthly", gotID)
		}
	default:
		t.Fatalf("unknown window owner %q", want.Owner)
	}
}

func requireFixtureWindows(t *testing.T, got []domain.QuotaWindow, want []fixtureWindowExpectation) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("window count mismatch: got %d, want %d", len(got), len(want))
	}
	for i, expected := range want {
		actual := got[i]
		prefix := fmt.Sprintf("windows[%d]", i)
		requireFixtureWindowNamespace(t, actual.ID, expected)
		requireFloatPointer(t, prefix+" usedFraction", actual.UsedFraction, expected.UsedFraction)
		requireFloatPointer(t, prefix+" remainingFraction", actual.RemainingFraction(), expected.RemainingFraction)
		requireInt64Pointer(t, prefix+" durationSeconds", actual.DurationSeconds, expected.DurationSeconds)
		requireUnixTimePointer(t, prefix+" resetAt", actual.ResetAt, expected.ResetAt)
		requireBoolPointer(t, prefix+" allowed", actual.Allowed, expected.Allowed)
		requireBoolPointer(t, prefix+" limitReached", actual.LimitReached, expected.LimitReached)
	}
}

func requireFixtureMetrics(t *testing.T, got []domain.QuotaMetric, want []fixtureMetricExpectation) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("metric count mismatch: got %d, want %d", len(got), len(want))
	}
	for i, expected := range want {
		actual := got[i]
		prefix := fmt.Sprintf("metrics[%d]", i)
		if actual.ID != expected.Key {
			t.Fatalf("%s key: got %q, want %q", prefix, actual.ID, expected.Key)
		}
		requireOptionalString(t, prefix+" label", actual.Label, expected.Label)
		requireFloatPointer(t, prefix+" value", actual.Value, expected.Value)
		requireOptionalString(t, prefix+" unit", actual.Unit, expected.Unit)
		requireOptionalString(t, prefix+" format", actual.Format, expected.Format)
		requireOptionalString(t, prefix+" currency", actual.Currency, expected.Currency)
	}
}

func requireFixtureCredits(t *testing.T, got *domain.QuotaCredits, want *fixtureCreditsExpectation) {
	t.Helper()
	if got == nil || want == nil {
		if (got == nil) != (want == nil) {
			t.Fatalf("credits presence mismatch: got %v, want %v", got, want)
		}
		return
	}
	requireBoolPointer(t, "credits hasCredits", got.HasCredits, want.HasCredits)
	requireBoolPointer(t, "credits unlimited", got.Unlimited, want.Unlimited)
	requireFloatPointer(t, "credits balance", got.Balance, want.Balance)
}

func requireFixtureSnapshot(t *testing.T, got *domain.QuotaSnapshot, want fixtureSnapshotExpectation) {
	t.Helper()
	if got == nil {
		t.Fatal("expected a quota snapshot, got nil")
	}
	if want.ObservedAt != nil {
		requireUnixTimePointer(t, "observedAt", got.ObservedAt, want.ObservedAt)
	}
	requireOptionalString(t, "plan", got.Plan, want.Plan)
	requireFixtureWindows(t, got.Windows, want.Windows)
	requireFixtureMetrics(t, got.Metrics, want.Metrics)
	requireFixtureCredits(t, got.Credits, want.Credits)
}

func rawFixtureJSONIsNull(data json.RawMessage) bool {
	trimmed := bytes.TrimSpace(data)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func fixturePassiveSnapshot(t *testing.T, input json.RawMessage) *domain.QuotaSnapshot {
	t.Helper()
	var sections struct {
		Inventory json.RawMessage `json:"inventory"`
		Account   json.RawMessage `json:"account"`
		Entry     json.RawMessage `json:"entry"`
	}
	if err := json.Unmarshal(input, &sections); err != nil {
		t.Fatal(err)
	}
	if len(sections.Account) == 0 || len(sections.Entry) == 0 {
		t.Fatal("passive fixture must carry account and entry sections")
	}
	var entryObject map[string]json.RawMessage
	if err := json.Unmarshal(sections.Entry, &entryObject); err != nil || entryObject == nil {
		t.Fatalf("passive entry must be a JSON object: %v", err)
	}
	var accountObject map[string]json.RawMessage
	if err := json.Unmarshal(sections.Account, &accountObject); err != nil || accountObject == nil {
		t.Fatalf("passive account must be a JSON object: %v", err)
	}
	entry := sections.Entry
	if plan := accountObject["plan"]; !rawFixtureJSONIsNull(plan) && rawFixtureJSONIsNull(entryObject["plan"]) && rawFixtureJSONIsNull(entryObject["plan_type"]) {
		entryObject["plan"] = plan
		merged, err := json.Marshal(entryObject)
		if err != nil {
			t.Fatal(err)
		}
		entry = merged
	}

	var payload bytes.Buffer
	payload.WriteByte('{')
	observed := json.RawMessage(nil)
	if !rawFixtureJSONIsNull(sections.Inventory) {
		var inventory map[string]json.RawMessage
		if err := json.Unmarshal(sections.Inventory, &inventory); err != nil {
			t.Fatal(err)
		}
		observed = inventory["observed_at"]
	}
	if len(observed) != 0 {
		payload.WriteString(`"observed_at":`)
		payload.Write(observed)
		payload.WriteByte(',')
	}
	payload.WriteString(`"files":[`)
	payload.Write(entry)
	payload.WriteString(`]}`)
	if !json.Valid(payload.Bytes()) {
		t.Fatalf("constructed passive inventory payload is invalid JSON: %s", payload.String())
	}
	inv, err := decodeInventory(payload.Bytes(), "fixture-server", epoch)
	if err != nil {
		t.Fatalf("decodeInventory rejected passive fixture payload: %v", err)
	}
	if len(inv.Accounts) != 1 {
		t.Fatalf("passive fixture account count: got %d, want 1", len(inv.Accounts))
	}
	return inv.Accounts[0].Snapshot
}

func directParserExpectation(tc parserFixtureCase) fixtureSnapshotExpectation {
	return fixtureSnapshotExpectation{
		Plan:    tc.Expect.Plan,
		Windows: tc.Expect.Windows,
		Metrics: tc.Expect.Metrics,
		Credits: tc.Expect.Credits,
	}
}

func TestFixtureParsersAndWindows(t *testing.T) {
	fixture := readQuotaFixture(t, "../../../testdata/quota/parsers-and-windows-v1.json", "quota.parsers-and-windows.v1", 21)
	for _, data := range fixture.Cases {
		tc := decodeQuotaFixtureCase[parserFixtureCase](t, data)
		t.Run(tc.ID, func(t *testing.T) {
			now := epoch
			if tc.Context.NowUnix != nil {
				now = time.Unix(*tc.Context.NowUnix, 0).UTC()
			}
			var got *domain.QuotaSnapshot
			var parseErr error
			switch tc.Parser {
			case "codex-active":
				got, parseErr = ParseCodex(tc.Input, now)
			case "codex-passive":
				got = fixturePassiveSnapshot(t, tc.Input)
			case "plugin":
				got, parseErr = ParsePlugin(tc.Input, now)
			case "xai":
				got, parseErr = ParseXAI(tc.Input, now)
			default:
				t.Fatalf("unknown parser %q", tc.Parser)
			}

			switch tc.Expect.Outcome {
			case "accept":
				if parseErr != nil {
					t.Fatalf("parser rejected input: %v", parseErr)
				}
				want := directParserExpectation(tc)
				if tc.Parser == "codex-passive" {
					if rawFixtureJSONIsNull(tc.Expect.Snapshot) {
						t.Fatal("accepted passive fixture must contain a snapshot expectation")
					}
					if err := json.Unmarshal(tc.Expect.Snapshot, &want); err != nil {
						t.Fatal(err)
					}
				}
				requireFixtureSnapshot(t, got, want)
			case "reject":
				if tc.Expect.Error != string(domain.InvalidResponse) || tc.Expect.Reason == "" {
					t.Fatalf("malformed reject expectation: error=%q reason=%q", tc.Expect.Error, tc.Expect.Reason)
				}
				if parseErr == nil {
					t.Fatal("parser accepted input")
				}
				requireQuotaFixtureErrorKind(t, parseErr, domain.InvalidResponse)
				if got != nil {
					t.Fatal("rejected parser input still produced a snapshot")
				}
			case "noSnapshot":
				if tc.Parser != "codex-passive" {
					t.Fatalf("noSnapshot outcome is invalid for parser %q", tc.Parser)
				}
				if parseErr != nil {
					t.Fatalf("passive parsing errored instead of omitting a snapshot: %v", parseErr)
				}
				if got != nil {
					t.Fatalf("passive parsing produced unexpected snapshot: %+v", got)
				}
			default:
				t.Fatalf("unknown fixture outcome %q", tc.Expect.Outcome)
			}
		})
	}
}

type fixtureSnapshotInput struct {
	Source     string `json:"source"`
	ObservedAt *int64 `json:"observedAt"`
	FetchedAt  *int64 `json:"fetchedAt"`
}

type fixtureErrorInput struct {
	Kind               string `json:"kind"`
	Layer              string `json:"layer"`
	ManagementBlocking bool   `json:"managementBlocking"`
	RetryAt            *int64 `json:"retryAt"`
}

type stalenessFixtureCase struct {
	ID    string `json:"id"`
	Suite string `json:"suite"`
	Input struct {
		NowUnix               int64                `json:"nowUnix"`
		MaximumAgeSeconds     int64                `json:"maximumAgeSeconds"`
		CacheLifetimeSeconds  int64                `json:"cacheLifetimeSeconds"`
		ManagementCircuitOpen bool                 `json:"managementCircuitOpen"`
		Force                 bool                 `json:"force"`
		Snapshot              fixtureSnapshotInput `json:"snapshot"`
		ExistingError         *fixtureErrorInput   `json:"existingError"`
		AccountCoolingUntil   *int64               `json:"accountCoolingUntil"`
	} `json:"input"`
	Expect struct {
		Stale                   *bool              `json:"stale"`
		EffectiveTimestampField *string            `json:"effectiveTimestampField"`
		EffectiveTimestamp      *int64             `json:"effectiveTimestamp"`
		AgeSeconds              *int64             `json:"ageSeconds"`
		CacheHit                *bool              `json:"cacheHit"`
		RequestAttempted        *bool              `json:"requestAttempted"`
		BlockedBy               string             `json:"blockedBy"`
		Error                   *fixtureErrorInput `json:"error"`
		Reason                  string             `json:"reason"`
	} `json:"expect"`
}

func fixtureUnixTime(value *int64) *time.Time {
	if value == nil {
		return nil
	}
	t := time.Unix(*value, 0).UTC()
	return &t
}

func fixtureDomainSnapshot(input fixtureSnapshotInput) *domain.QuotaSnapshot {
	return &domain.QuotaSnapshot{
		Source:     domain.SnapshotSource(input.Source),
		ObservedAt: fixtureUnixTime(input.ObservedAt),
		FetchedAt:  fixtureUnixTime(input.FetchedAt),
	}
}

func fixtureCPAError(input *fixtureErrorInput) *domain.CPAError {
	if input == nil {
		return nil
	}
	return &domain.CPAError{
		Kind:    domain.ErrorKind(input.Kind),
		Layer:   domain.Layer(input.Layer),
		RetryAt: fixtureUnixTime(input.RetryAt),
	}
}

func runIsStaleFixture(t *testing.T, tc stalenessFixtureCase) {
	t.Helper()
	if tc.Input.MaximumAgeSeconds != 300 {
		t.Fatalf("fixture maximumAgeSeconds=%d cannot be represented by the fixed five-minute domain contract", tc.Input.MaximumAgeSeconds)
	}
	if tc.Expect.Stale == nil || tc.Expect.Reason == "" {
		t.Fatalf("malformed isStale expectation: %+v", tc.Expect)
	}
	snapshot := fixtureDomainSnapshot(tc.Input.Snapshot)
	now := time.Unix(tc.Input.NowUnix, 0).UTC()
	if got := snapshot.IsStale(now); got != *tc.Expect.Stale {
		t.Fatalf("IsStale mismatch: got %v, want %v (%s)", got, *tc.Expect.Stale, tc.Expect.Reason)
	}

	effective := snapshot.ObservationTime()
	requireUnixTimePointer(t, "effectiveTimestamp", effective, tc.Expect.EffectiveTimestamp)
	if tc.Expect.EffectiveTimestampField == nil {
		if effective != nil {
			t.Fatalf("effective timestamp field: got non-nil %v, want null", effective)
		}
	} else {
		switch *tc.Expect.EffectiveTimestampField {
		case "observedAt":
			if effective == nil || effective != snapshot.ObservedAt {
				t.Fatalf("effective timestamp did not use observedAt")
			}
		case "fetchedAt":
			if effective == nil || effective != snapshot.FetchedAt {
				t.Fatalf("effective timestamp did not use fetchedAt")
			}
		default:
			t.Fatalf("unknown effective timestamp field %q", *tc.Expect.EffectiveTimestampField)
		}
	}
	if tc.Expect.AgeSeconds != nil {
		if effective == nil {
			t.Fatal("fixture expects an age but no effective timestamp exists")
		}
		if got := tc.Input.NowUnix - effective.Unix(); got != *tc.Expect.AgeSeconds {
			t.Fatalf("effective age mismatch: got %d, want %d", got, *tc.Expect.AgeSeconds)
		}
	}
}

func runLiveCacheFixture(t *testing.T, tc stalenessFixtureCase) {
	t.Helper()
	if tc.Input.CacheLifetimeSeconds != 60 {
		t.Fatalf("fixture cacheLifetimeSeconds=%d cannot be represented by the fixed 60-second live cache", tc.Input.CacheLifetimeSeconds)
	}
	if tc.Input.ManagementCircuitOpen {
		t.Fatal("fixture precondition violation: management circuit must be closed")
	}
	if tc.Expect.CacheHit == nil || tc.Expect.RequestAttempted == nil || tc.Expect.Reason == "" {
		t.Fatalf("malformed liveCache expectation: %+v", tc.Expect)
	}

	retryAfter := int64(0)
	if tc.Input.AccountCoolingUntil != nil {
		retryAfter = *tc.Input.AccountCoolingUntil - tc.Input.NowUnix
		if retryAfter <= 0 {
			t.Fatalf("accountCoolingUntil must be in the future: now=%d until=%d", tc.Input.NowUnix, *tc.Input.AccountCoolingUntil)
		}
	}
	var calls atomic.Int32
	c, clock := client(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return reply(200, `{"summary":[]}`)
	})
	c.MarkV8Verified("v8.1.40")
	clock.offset.Store(tc.Input.NowUnix - epoch.Unix())

	a := account("fixture-live-cache-account", "codex")
	a.SupportsPluginQuota = true
	a.LastError = fixtureCPAError(tc.Input.ExistingError)
	if tc.Input.ExistingError != nil && tc.Input.ExistingError.ManagementBlocking != managementBlock(a.LastError) {
		t.Fatalf("managementBlocking classification mismatch for %+v", tc.Input.ExistingError)
	}

	ctx := context.Background()
	if tc.Input.AccountCoolingUntil != nil {
		until := time.Unix(*tc.Input.AccountCoolingUntil, 0).UTC()
		seedErr := c.coord.WithPermit(ctx, transport.AccountScope(a.Identity.ID), func() error {
			return &domain.CPAError{Kind: domain.RateLimited, Layer: domain.Upstream, StatusCode: 429, RetryAt: &until}
		})
		requireQuotaFixtureErrorKind(t, seedErr, domain.RateLimited)
	}

	snapshot := fixtureDomainSnapshot(tc.Input.Snapshot)
	c.mu.Lock()
	c.cache[a.Identity.ID] = cacheEntry{identity: a.Identity, reader: "plugin", snapshot: snapshot}
	c.mu.Unlock()
	calls.Store(0)

	got, err := c.FetchAccountQuota(ctx, a, nil, tc.Input.Force)
	requestAttempted := calls.Load() != 0
	cacheHit := err == nil && got != nil && !requestAttempted
	if requestAttempted != *tc.Expect.RequestAttempted {
		t.Fatalf("requestAttempted mismatch: got %v, want %v (%s)", requestAttempted, *tc.Expect.RequestAttempted, tc.Expect.Reason)
	}
	if cacheHit != *tc.Expect.CacheHit {
		t.Fatalf("cacheHit mismatch: got %v, want %v (%s)", cacheHit, *tc.Expect.CacheHit, tc.Expect.Reason)
	}
	if cacheHit {
		if got.Source != snapshot.Source {
			t.Fatalf("cache returned source %q, want %q", got.Source, snapshot.Source)
		}
		requireUnixTimePointer(t, "cached fetchedAt", got.FetchedAt, tc.Input.Snapshot.FetchedAt)
	}

	if tc.Expect.BlockedBy != "" && tc.Expect.BlockedBy != "account-rate-limit-cooldown" {
		t.Fatalf("unknown blockedBy expectation %q", tc.Expect.BlockedBy)
	}
	if tc.Expect.Error != nil {
		requireQuotaFixtureErrorKind(t, err, domain.ErrorKind(tc.Expect.Error.Kind))
		var cpaErr *domain.CPAError
		if !errors.As(err, &cpaErr) {
			t.Fatalf("expected CPAError, got %v", err)
		}
		if cpaErr.Layer != domain.Layer(tc.Expect.Error.Layer) {
			t.Fatalf("error layer: got %q, want %q", cpaErr.Layer, tc.Expect.Error.Layer)
		}
		requireUnixTimePointer(t, "error retryAt", cpaErr.RetryAt, tc.Expect.Error.RetryAt)
	} else if err != nil {
		t.Fatalf("unexpected FetchAccountQuota error: %v", err)
	}
}

func TestFixtureStalenessAndCache(t *testing.T) {
	fixture := readQuotaFixture(t, "../../../testdata/quota/staleness-and-cache-v1.json", "quota.staleness-and-cache.v1", 19)
	for _, data := range fixture.Cases {
		tc := decodeQuotaFixtureCase[stalenessFixtureCase](t, data)
		t.Run(tc.ID, func(t *testing.T) {
			switch tc.Suite {
			case "isStale":
				runIsStaleFixture(t, tc)
			case "liveCache":
				runLiveCacheFixture(t, tc)
			default:
				t.Fatalf("unknown staleness fixture suite %q", tc.Suite)
			}
		})
	}
}
