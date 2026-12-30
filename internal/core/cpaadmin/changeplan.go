package cpaadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/transport"
)

// EvidenceState represents independent verification truth on a single observation axis
// (Runtime in-memory state vs Persisted on-disk configuration).
type EvidenceState string

const (
	EvidenceMatched    EvidenceState = "matched"
	EvidenceMismatched EvidenceState = "mismatched"
	EvidenceUnverified EvidenceState = "unverified"
	EvidenceReadFailed EvidenceState = "read_failed"
)

func ValidEvidenceState(s EvidenceState) bool {
	switch s {
	case EvidenceMatched, EvidenceMismatched, EvidenceUnverified, EvidenceReadFailed:
		return true
	default:
		return false
	}
}

func normalizeEvidence(s EvidenceState) EvidenceState {
	if ValidEvidenceState(s) {
		return s
	}
	return EvidenceUnverified
}

// ChangePlanOutcome extends WriteOutcome with independent RuntimeEvidence and
// PersistedEvidence axes while maintaining backward-compatible 3-tier status projection.
type ChangePlanOutcome struct {
	WriteOutcome
	ChangeID          string        `json:"changeId,omitempty"`
	PlanHash          string        `json:"planHash,omitempty"`
	RuntimeEvidence   EvidenceState `json:"runtimeEvidence,omitempty"`
	PersistedEvidence EvidenceState `json:"persistedEvidence,omitempty"`
}

type ChangePlanRefreshAuthResult struct {
	ChangePlanOutcome
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}

type ChangePlanClearLogsResult struct {
	ChangePlanOutcome
	Removed int `json:"removed"`
}

type DistributeCredentialOutcome struct {
	ChangePlanOutcome
	CredentialName    string `json:"credentialName"`
	ResolvedAuthIndex string `json:"resolvedAuthIndex,omitempty"`
	CooldownReset     bool   `json:"cooldownReset"`
}

// ProjectDualEvidence deterministically projects independent runtime and persisted
// read-back observations onto ChangePlanOutcome:
//   - HTTP 2xx write responses NEVER automatically claim PersistedEvidence = "matched".
//     Fake 200 drop-writes (runtime mismatched/unverified) project to "persisted_unverified".
//   - Read failures (5xx, timeout, network error) set "read_failed" and NEVER misclassify
//     as drift ("persisted_drift").
//   - Runtime "matched" + Persisted "mismatched" projects to "persisted_drift".
//   - Both "matched" projects to "runtime_verified"; Persisted "matched" + Runtime "unverified"
//     projects to "persisted_verified".
func ProjectDualEvidence(runtimeEv, persistedEv EvidenceState, areas ...string) ChangePlanOutcome {
	rEv := normalizeEvidence(runtimeEv)
	pEv := normalizeEvidence(persistedEv)

	out := ChangePlanOutcome{
		WriteOutcome: WriteOutcome{
			Status:          "persisted_unverified",
			ReadBackSummary: "readback_unverified",
			AffectedAreas:   areas,
		},
		RuntimeEvidence:   rEv,
		PersistedEvidence: pEv,
	}

	switch {
	case rEv == EvidenceMatched && pEv == EvidenceMatched:
		out.Status = "runtime_verified"
		out.RuntimeVerified = true
		out.PersistedVerified = true
		out.ReadBackSummary = "readback_matched"

	case rEv == EvidenceUnverified && pEv == EvidenceMatched:
		out.Status = "persisted_verified"
		out.RuntimeVerified = false
		out.PersistedVerified = true
		out.ReadBackSummary = "readback_matched"

	case rEv == EvidenceMatched && pEv == EvidenceMismatched:
		out.Status = "persisted_drift"
		out.RuntimeVerified = true
		out.PersistedVerified = false
		out.ReadBackSummary = "persisted_drift"

	case rEv == EvidenceReadFailed || pEv == EvidenceReadFailed:
		out.Status = "persisted_unverified"
		out.RuntimeVerified = false
		out.PersistedVerified = false
		out.ReadBackSummary = "readback_failed"

	case rEv == EvidenceMismatched || pEv == EvidenceMismatched:
		out.Status = "persisted_unverified"
		out.RuntimeVerified = false
		out.PersistedVerified = false
		out.ReadBackSummary = "readback_mismatched"

	case rEv == EvidenceMatched && pEv == EvidenceUnverified:
		out.Status = "persisted_unverified"
		out.RuntimeVerified = false
		out.PersistedVerified = false
		out.ReadBackSummary = "runtime_matched_persisted_unverified"
	}

	return out
}

// ReconcileDualEvidence re-evaluates an existing desired change against fresh
// runtime and persisted read-backs. If the change was previously verified and
// persisted config now disagrees (e.g. external config.yaml edit), it reports
// "persisted_drift", whereas read failures still strictly remain "read_failed"
// ("persisted_unverified") and never masquerade as drift.
func ReconcileDualEvidence(previouslyVerified bool, runtimeEv, persistedEv EvidenceState, areas ...string) ChangePlanOutcome {
	out := ProjectDualEvidence(runtimeEv, persistedEv, areas...)
	if previouslyVerified &&
		out.PersistedEvidence == EvidenceMismatched &&
		out.RuntimeEvidence != EvidenceReadFailed {
		out.Status = "persisted_drift"
		out.PersistedVerified = false
		out.RuntimeVerified = out.RuntimeEvidence == EvidenceMatched
		out.ReadBackSummary = "persisted_drift"
	}
	return out
}

func isAuthRowRuntimeOnly(row map[string]any) bool {
	if row == nil {
		return false
	}
	if ro, ok := row["runtime_only"].(bool); ok && ro {
		return true
	}
	if persisted, ok := row["persisted"].(bool); ok && !persisted {
		return true
	}
	return false
}

func (c *Client) inspectAuthEvidence(ctx context.Context, name, index string, want map[string]any, ephemeralRuntimeOp bool) (EvidenceState, EvidenceState) {
	rows, err := c.readList(ctx, "credentials", "files")
	if err != nil {
		return EvidenceReadFailed, EvidenceReadFailed
	}
	var matchedRow map[string]any
	for _, v := range rows {
		row := obj(v)
		if row == nil {
			continue
		}
		if (name == "" || str(row["name"]) == name) && (index == "" || str(row["auth_index"]) == index) {
			if matchedRow != nil || !matches(row, want) {
				return EvidenceMismatched, EvidenceMismatched
			}
			matchedRow = row
		}
	}
	if matchedRow == nil {
		return EvidenceMismatched, EvidenceMismatched
	}
	if ephemeralRuntimeOp {
		return EvidenceMatched, EvidenceMatched
	}
	if isAuthRowRuntimeOnly(matchedRow) {
		return EvidenceMatched, EvidenceMismatched
	}
	return EvidenceMatched, EvidenceMatched
}

func (c *Client) SetAuthFileStatusPlan(ctx context.Context, name, authIndex string, disabled bool) (ChangePlanOutcome, error) {
	if !validName(name) || (authIndex != "" && !validName(authIndex)) {
		return ChangePlanOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	body := map[string]any{"name": name, "disabled": disabled}
	if authIndex != "" {
		body["auth_index"] = authIndex
	}
	raw, err := c.mutate(ctx, "PATCH", "credentials/status", "", nil, body)
	clear(raw)
	if err != nil {
		return ChangePlanOutcome{}, err
	}
	rEv, pEv := c.inspectAuthEvidence(ctx, name, authIndex, map[string]any{"disabled": disabled}, false)
	return ProjectDualEvidence(rEv, pEv, "accounts", "quotas"), nil
}

func (c *Client) PatchAuthFileFieldsPlan(ctx context.Context, name string, patch AuthFileFieldsPatch) (ChangePlanOutcome, error) {
	fields, err := patchFields(patch)
	if err != nil || !validName(name) || !nullOption(fields, "clearWeight", "weight") || !nullOption(fields, "clearRequestRetry", "request_retry") || len(fields) == 0 {
		return ChangePlanOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()
	body := map[string]any{"name": name}
	for k, v := range fields {
		switch k {
		case "priority", "note", "weight", "websockets", "request_retry":
			body[k] = v
		default:
			return ChangePlanOutcome{}, errWriteArgument
		}
	}
	raw, err := c.mutate(ctx, "PATCH", "credentials/fields", "", nil, body)
	clear(raw)
	if err != nil {
		return ChangePlanOutcome{}, err
	}
	rEv, pEv := c.inspectAuthEvidence(ctx, name, "", fields, false)
	return ProjectDualEvidence(rEv, pEv, "accounts", "quotas"), nil
}

func (c *Client) RefreshAuthFilePlan(ctx context.Context, name, index string, all bool) (ChangePlanRefreshAuthResult, error) {
	var r ChangePlanRefreshAuthResult
	body := map[string]any{}
	if all {
		if name != "" || index != "" {
			return r, errWriteArgument
		}
		body["all"] = true
	} else {
		if !validName(name) || (index != "" && !validName(index)) {
			return r, errWriteArgument
		}
		body["name"] = name
		if index != "" {
			body["auth_index"] = index
		}
	}
	if !writeMu.TryLock() {
		return r, ErrWriteBusy
	}
	defer writeMu.Unlock()
	raw, err := c.mutate(ctx, "POST", "credentials/refresh", "", nil, body)
	if err != nil {
		return r, err
	}
	defer clear(raw)

	var ack struct {
		Auth *struct {
			LastRefreshedAt string `json:"last_refreshed_at"`
		} `json:"auth"`
		OK      bool `json:"ok"`
		Results []struct {
			Success *bool `json:"success"`
		} `json:"results"`
	}
	if json.Unmarshal(raw, &ack) != nil || !ack.OK {
		return r, errInvalid
	}

	if all {
		for _, v := range ack.Results {
			if v.Success == nil {
				return ChangePlanRefreshAuthResult{}, errInvalid
			}
			if *v.Success {
				r.Succeeded++
			} else {
				r.Failed++
			}
		}
		r.ChangePlanOutcome = ProjectDualEvidence(EvidenceUnverified, EvidenceUnverified, "accounts", "quotas")
		r.ReadBackSummary = "refresh_acknowledged"
		return r, nil
	}

	if ack.Auth == nil {
		return r, errInvalid
	}
	r.Succeeded = 1
	ts := ack.Auth.LastRefreshedAt
	if !timestamp.MatchString(ts) {
		r.ChangePlanOutcome = ProjectDualEvidence(EvidenceUnverified, EvidenceUnverified, "accounts", "quotas")
		r.ReadBackSummary = "refresh_acknowledged"
		return r, nil
	}
	rEv, pEv := c.inspectAuthEvidence(ctx, name, index, map[string]any{"last_refresh": ts}, false)
	r.ChangePlanOutcome = ProjectDualEvidence(rEv, pEv, "accounts", "quotas")
	if !r.RuntimeVerified && rEv != EvidenceReadFailed {
		r.ReadBackSummary = "refresh_acknowledged"
	}
	return r, nil
}

func (c *Client) ResetQuotaPlan(ctx context.Context, index, pluginID string) (ChangePlanOutcome, error) {
	if !validName(index) || (pluginID != "" && !validName(pluginID)) {
		return ChangePlanOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()

	var (
		raw []byte
		err error
	)
	if pluginID != "" {
		raw, err = c.mutate(ctx, "DELETE", "plugins/:id/quota", pluginID, url.Values{"auth_index": {index}}, nil)
	} else {
		raw, err = c.mutate(ctx, "POST", "routing/cooldown/reset", "", nil, map[string]any{"auth_index": index})
	}
	clear(raw)
	if err != nil {
		return ChangePlanOutcome{}, err
	}
	rEv, pEv := c.inspectAuthEvidence(ctx, "", index, map[string]any{"cooldowns": []any{}, "unavailable": false}, true)
	return ProjectDualEvidence(rEv, pEv, "accounts", "quotas"), nil
}

func extractSettingFromConfigDoc(cfgDoc map[string]any, key string, spec settingSpec) (any, bool) {
	if cfgDoc == nil {
		return nil, false
	}
	treeParts := strings.Split(strings.TrimPrefix(spec.route, "config/"), "/")
	if len(treeParts) > 0 && treeParts[0] != "" {
		if v, ok := nested(cfgDoc, treeParts...); ok {
			return v, true
		}
	}
	if v, ok := cfgDoc[key]; ok {
		return v, true
	}
	base := path.Base(spec.route)
	if base != key {
		if v, ok := cfgDoc[base]; ok {
			return v, true
		}
	}
	return nil, false
}

// InspectRuntimeSettingEvidence performs a read-only dual-axis probe of both the
// runtime setting subpath and the persisted /v8/management/config snapshot.
func (c *Client) InspectRuntimeSettingEvidence(ctx context.Context, key string, wantDeleted bool, wantValue any) (EvidenceState, EvidenceState) {
	spec, ok := settingSpecs[key]
	if !ok {
		return EvidenceUnverified, EvidenceUnverified
	}

	var runtimeEv EvidenceState
	v, err := c.readValue(ctx, spec.route, nil)
	if wantDeleted {
		var ce *domain.CPAError
		switch {
		case errors.As(err, &ce) && ce != nil && ce.Kind == domain.EndpointUnavailable:
			runtimeEv = EvidenceMatched
		case err != nil:
			runtimeEv = EvidenceReadFailed
		case v == nil || equalWire(v, ""):
			runtimeEv = EvidenceMatched
		default:
			if m := obj(v); m != nil {
				inner, exists := m[path.Base(spec.route)]
				if !exists || inner == nil || equalWire(inner, "") {
					runtimeEv = EvidenceMatched
				} else {
					runtimeEv = EvidenceMismatched
				}
			} else {
				runtimeEv = EvidenceMismatched
			}
		}
	} else {
		switch {
		case err != nil:
			runtimeEv = EvidenceReadFailed
		case equalWire(v, wantValue):
			runtimeEv = EvidenceMatched
		default:
			if m := obj(v); m != nil {
				if inner, exists := m[path.Base(spec.route)]; exists && equalWire(inner, wantValue) {
					runtimeEv = EvidenceMatched
				} else {
					runtimeEv = EvidenceMismatched
				}
			} else {
				runtimeEv = EvidenceMismatched
			}
		}
	}

	cfgDoc, cfgErr := c.readObject(ctx, "config", nil)
	var persistedEv EvidenceState
	switch {
	case cfgErr != nil:
		persistedEv = EvidenceReadFailed
	case wantDeleted:
		got, exists := extractSettingFromConfigDoc(cfgDoc, key, spec)
		if !exists || got == nil || equalWire(got, "") {
			persistedEv = EvidenceMatched
		} else {
			persistedEv = EvidenceMismatched
		}
	default:
		got, exists := extractSettingFromConfigDoc(cfgDoc, key, spec)
		if exists && equalWire(got, wantValue) {
			persistedEv = EvidenceMatched
		} else {
			persistedEv = EvidenceMismatched
		}
	}

	return runtimeEv, persistedEv
}

func validateRuntimeSettingInput(key string, value any, secretProxy []byte) (method string, normalized any, spec settingSpec, err error) {
	var ok bool
	spec, ok = settingSpecs[key]
	if !ok {
		return "", nil, settingSpec{}, errWriteArgument
	}
	if key != "proxy-url" && secretProxy != nil {
		return "", nil, settingSpec{}, errWriteArgument
	}
	method = "PUT"
	normalized = value
	switch spec.kind {
	case "bool":
		if _, ok := value.(bool); !ok {
			return "", nil, settingSpec{}, errWriteArgument
		}
	case "int":
		switch v := value.(type) {
		case int:
		case float64:
			if v != float64(int(v)) {
				return "", nil, settingSpec{}, errWriteArgument
			}
			normalized = int(v)
		case json.Number:
			i, e := strconv.Atoi(v.String())
			if e != nil {
				return "", nil, settingSpec{}, errWriteArgument
			}
			normalized = i
		default:
			return "", nil, settingSpec{}, errWriteArgument
		}
	case "enum":
		s, ok := value.(string)
		if !ok || !slices.Contains([]string{"round-robin", "weighted-round-robin", "fill-first"}, s) {
			return "", nil, settingSpec{}, errWriteArgument
		}
	case "proxy":
		if secretProxy != nil {
			if value != nil || !validSecret(secretProxy) {
				return "", nil, settingSpec{}, errWriteArgument
			}
			s := string(secretProxy)
			clear(secretProxy)
			if !validURL(s, true) {
				return "", nil, settingSpec{}, errWriteArgument
			}
			normalized = s
		} else if value == nil || value == "" {
			method = "DELETE"
			normalized = ""
		} else {
			s, ok := value.(string)
			if !ok || !validURL(s, false) {
				return "", nil, settingSpec{}, errWriteArgument
			}
		}
	default:
		return "", nil, settingSpec{}, errWriteArgument
	}
	return method, normalized, spec, nil
}

func (c *Client) UpdateRuntimeSettingPlan(ctx context.Context, key string, value any, secretProxy []byte) (ChangePlanOutcome, error) {
	defer clear(secretProxy)
	method, normalized, spec, err := validateRuntimeSettingInput(key, value, secretProxy)
	if err != nil {
		return ChangePlanOutcome{}, err
	}
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()

	var body any
	if method != "DELETE" {
		body = normalized
	}
	raw, err := c.mutate(ctx, method, spec.route, "", nil, body)
	clear(raw)
	if err != nil {
		return ChangePlanOutcome{}, err
	}
	rEv, pEv := c.InspectRuntimeSettingEvidence(ctx, key, method == "DELETE", normalized)
	return ProjectDualEvidence(rEv, pEv, "config"), nil
}

func extractProviderListFromConfigDoc(cfgDoc map[string]any, poolName string, p poolSpec) ([]any, bool) {
	if cfgDoc == nil {
		return nil, false
	}
	if v, ok := nested(cfgDoc, "api-keys", poolName); ok {
		if v == nil {
			return []any{}, true
		}
		if a := arr(v); a != nil {
			return a, true
		}
		return nil, false
	}
	if v, ok := cfgDoc[p.legacyKey]; ok {
		if v == nil {
			return []any{}, true
		}
		if a := arr(v); a != nil {
			return a, true
		}
		return nil, false
	}
	return nil, false
}

func providerPatchMatchesRow(got map[string]any, m map[string]any) bool {
	if got == nil {
		return false
	}
	for k, v := range m {
		switch k {
		case "cloak":
			if !matches(obj(extractProviderField(got, k)), obj(v)) {
				return false
			}
		case "keys", "api-key-entries":
			a := arr(got[k])
			if len(a) != 1 || !matches(obj(a[0]), obj(arr(v)[0])) {
				return false
			}
		default:
			if !equalWire(extractProviderField(got, k), v) {
				return false
			}
		}
	}
	return true
}

func (c *Client) PatchProviderPlan(ctx context.Context, ref ResourceRef, patch ProviderPatch, newAPIKey, newProxyURL []byte) (ChangePlanOutcome, error) {
	defer clear(newAPIKey)
	defer clear(newProxyURL)
	p, ok := pools[ref.Pool]
	m, e := patchFields(patch)
	if !ok || ref.Index < 0 || e != nil || !nullOption(m, "clearWeight", "weight") || !nullOption(m, "clearDisableCooling", "disable-cooling") {
		return ChangePlanOutcome{}, errWriteArgument
	}
	compatKey := ""
	if newAPIKey != nil {
		if !validSecret(newAPIKey) || !bytes.Equal(bytes.TrimSpace(newAPIKey), newAPIKey) {
			return ChangePlanOutcome{}, errWriteArgument
		}
		if ref.Pool == "openai-compatibility" {
			compatKey = string(newAPIKey)
		} else {
			m["api-key"] = string(newAPIKey)
		}
		clear(newAPIKey)
	}
	if newProxyURL != nil {
		s := string(newProxyURL)
		clear(newProxyURL)
		if s != "" && !validURL(s, true) {
			return ChangePlanOutcome{}, errWriteArgument
		}
		m["proxy-url"] = s
	}
	caps := strings.Fields(p.patch)
	for k := range m {
		if !slices.Contains(caps, k) {
			return ChangePlanOutcome{}, errWriteArgument
		}
	}
	if len(m) == 0 && compatKey == "" {
		return ChangePlanOutcome{}, errWriteArgument
	}
	if patch.Headers != nil {
		for k, v := range *patch.Headers {
			if !headerName.MatchString(k) || sensitive(norm(k)) || safeText(v) != v || strings.ContainsAny(v, "\r\n") {
				return ChangePlanOutcome{}, errWriteArgument
			}
		}
	}
	if patch.Name != nil && strings.TrimSpace(*patch.Name) == "" {
		return ChangePlanOutcome{}, errWriteArgument
	}
	if patch.BaseURL != nil {
		s := *patch.BaseURL
		if (s != "" && !validURL(s, false)) || (s == "" && slices.Contains([]string{"openai-compatibility", "codex", "xai"}, ref.Pool)) {
			return ChangePlanOutcome{}, errWriteArgument
		}
	}
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()

	rows, e := c.providerRows(ctx, ref)
	if e != nil {
		return ChangePlanOutcome{}, e
	}
	current := obj(rows[ref.Index])
	if ref.Pool == "gemini" || ref.Pool == "interactions" {
		key := str(extractProviderField(current, "api-key"))
		base := str(current["base-url"])
		if m["api-key"] != nil {
			key = str(m["api-key"])
		}
		if patch.BaseURL != nil {
			base = *patch.BaseURL
		}
		if strings.TrimSpace(key) == "" && strings.TrimSpace(base) == "" {
			return ChangePlanOutcome{}, errWriteArgument
		}
	}

	updatedEntry := cloneProviderEntry(current)
	keysField := "keys"
	if ref.Pool == "openai-compatibility" {
		if current["keys"] == nil && current["api-key-entries"] != nil {
			keysField = "api-key-entries"
		}
		if compatKey != "" {
			entries := arr(current[keysField])
			if len(entries) > 1 || (current[keysField] != nil && entries == nil) {
				return ChangePlanOutcome{}, errWriteArgument
			}
			entry := map[string]any{"api-key": compatKey}
			if len(entries) == 1 {
				row := obj(entries[0])
				if row == nil {
					return ChangePlanOutcome{}, errInvalid
				}
				for k, v := range row {
					switch k {
					case "weight", "proxy-url":
						entry[k] = v
					case "auth-index", "auth_index", "api-key":
					default:
						return ChangePlanOutcome{}, errWriteArgument
					}
				}
			}
			m[keysField] = []any{entry}
		}
	}

	hasV8Keys := ref.Pool != "openai-compatibility" && arr(updatedEntry["keys"]) != nil
	for k, v := range m {
		if hasV8Keys && v8KeyLevelFields[k] {
			ks := arr(updatedEntry["keys"])
			if len(ks) == 0 {
				ks = []any{map[string]any{}}
			}
			km := obj(ks[0])
			if km == nil {
				return ChangePlanOutcome{}, errInvalid
			}
			if v == nil {
				delete(km, k)
			} else {
				km[k] = v
			}
			updatedEntry["keys"] = ks
		} else {
			if v == nil {
				delete(updatedEntry, k)
			} else {
				updatedEntry[k] = v
			}
		}
	}

	nextRows := make([]any, len(rows))
	copy(nextRows, rows)
	nextRows[ref.Index] = updatedEntry

	raw, e := c.mutate(ctx, "PUT", p.route, "", nil, nextRows)
	clear(raw)
	if e != nil {
		return ChangePlanOutcome{}, e
	}

	var runtimeEv EvidenceState
	after, rErr := c.readList(ctx, p.route, ref.Pool, p.legacyKey)
	switch {
	case rErr != nil:
		runtimeEv = EvidenceReadFailed
	case len(after) == len(rows) && providerPatchMatchesRow(obj(after[ref.Index]), m):
		runtimeEv = EvidenceMatched
	default:
		runtimeEv = EvidenceMismatched
	}

	var persistedEv EvidenceState
	cfgDoc, cfgErr := c.readObject(ctx, "config", nil)
	if cfgErr != nil {
		persistedEv = EvidenceReadFailed
	} else if cfgList, found := extractProviderListFromConfigDoc(cfgDoc, ref.Pool, p); found {
		if len(cfgList) == len(rows) && providerPatchMatchesRow(obj(cfgList[ref.Index]), m) {
			persistedEv = EvidenceMatched
		} else {
			persistedEv = EvidenceMismatched
		}
	} else {
		persistedEv = EvidenceMismatched
	}

	return ProjectDualEvidence(runtimeEv, persistedEv, "providers", "accounts", "quotas"), nil
}

func (c *Client) DeleteProviderPlan(ctx context.Context, ref ResourceRef) (ChangePlanOutcome, error) {
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()

	rows, e := c.providerRows(ctx, ref)
	if e != nil {
		return ChangePlanOutcome{}, e
	}
	p := pools[ref.Pool]
	want := slices.Delete(slices.Clone(rows), ref.Index, ref.Index+1)
	if want == nil {
		want = []any{}
	}
	raw, e := c.mutate(ctx, "PUT", p.route, "", nil, want)
	clear(raw)
	if e != nil {
		return ChangePlanOutcome{}, e
	}

	var runtimeEv EvidenceState
	after, rErr := c.readList(ctx, p.route, ref.Pool, p.legacyKey)
	switch {
	case rErr != nil:
		runtimeEv = EvidenceReadFailed
	case slices.EqualFunc(want, after, reflect.DeepEqual):
		runtimeEv = EvidenceMatched
	default:
		runtimeEv = EvidenceMismatched
	}

	var persistedEv EvidenceState
	cfgDoc, cfgErr := c.readObject(ctx, "config", nil)
	if cfgErr != nil {
		persistedEv = EvidenceReadFailed
	} else if cfgList, found := extractProviderListFromConfigDoc(cfgDoc, ref.Pool, p); found {
		if slices.EqualFunc(want, cfgList, reflect.DeepEqual) {
			persistedEv = EvidenceMatched
		} else {
			persistedEv = EvidenceMismatched
		}
	} else if len(want) == 0 {
		persistedEv = EvidenceMatched
	} else {
		persistedEv = EvidenceMismatched
	}

	return ProjectDualEvidence(runtimeEv, persistedEv, "providers", "accounts", "quotas"), nil
}

func (c *Client) AddClientAPIKeyPlan(ctx context.Context, secret []byte) (ChangePlanOutcome, error) {
	return c.clientKeyPlan(ctx, "add", -1, secret)
}

func (c *Client) ReplaceClientAPIKeyPlan(ctx context.Context, index int, secret []byte) (ChangePlanOutcome, error) {
	return c.clientKeyPlan(ctx, "replace", index, secret)
}

func (c *Client) DeleteClientAPIKeyPlan(ctx context.Context, index int) (ChangePlanOutcome, error) {
	return c.clientKeyPlan(ctx, "delete", index, nil)
}

func extractClientKeysFromConfigDoc(cfgDoc map[string]any) ([]any, bool) {
	if cfgDoc == nil {
		return nil, false
	}
	if v, ok := nested(cfgDoc, "access", "api-keys"); ok {
		if v == nil {
			return []any{}, true
		}
		if a := arr(v); a != nil {
			return a, true
		}
		return nil, false
	}
	if v, ok := cfgDoc["api-keys"]; ok {
		if v == nil {
			return []any{}, true
		}
		if a := arr(v); a != nil {
			return a, true
		}
	}
	return nil, false
}

func (c *Client) clientKeyPlan(ctx context.Context, op string, index int, secret []byte) (ChangePlanOutcome, error) {
	defer clear(secret)
	var key string
	if op != "delete" {
		if !validSecret(secret) {
			return ChangePlanOutcome{}, errWriteArgument
		}
		key = string(secret)
		clear(secret)
	}
	if op != "add" && index < 0 {
		return ChangePlanOutcome{}, errWriteArgument
	}
	if !writeMu.TryLock() {
		return ChangePlanOutcome{}, ErrWriteBusy
	}
	defer writeMu.Unlock()

	rows, e := c.readList(ctx, "config/access/api-keys", "api-keys")
	if e != nil {
		return ChangePlanOutcome{}, e
	}
	for _, v := range rows {
		s, ok := v.(string)
		if !ok || s == "" {
			return ChangePlanOutcome{}, errInvalid
		}
		if op != "delete" && s == key {
			return ChangePlanOutcome{}, errWriteArgument
		}
	}
	if op != "add" && index >= len(rows) {
		return ChangePlanOutcome{}, errWriteArgument
	}
	updated := slices.Clone(rows)
	switch op {
	case "add":
		updated = append(updated, key)
	case "replace":
		updated[index] = key
	case "delete":
		updated = slices.Delete(updated, index, index+1)
	}
	if updated == nil {
		updated = []any{}
	}

	raw, e := c.mutate(ctx, "PUT", "config/access/api-keys", "", nil, updated)
	clear(raw)
	if e != nil {
		return ChangePlanOutcome{}, e
	}

	var runtimeEv EvidenceState
	after, rErr := c.readList(ctx, "config/access/api-keys", "api-keys")
	switch {
	case rErr != nil:
		runtimeEv = EvidenceReadFailed
	case slices.EqualFunc(updated, after, reflect.DeepEqual):
		runtimeEv = EvidenceMatched
	default:
		runtimeEv = EvidenceMismatched
	}

	var persistedEv EvidenceState
	cfgDoc, cfgErr := c.readObject(ctx, "config", nil)
	if cfgErr != nil {
		persistedEv = EvidenceReadFailed
	} else if cfgKeys, found := extractClientKeysFromConfigDoc(cfgDoc); found {
		if slices.EqualFunc(updated, cfgKeys, reflect.DeepEqual) {
			persistedEv = EvidenceMatched
		} else {
			persistedEv = EvidenceMismatched
		}
	} else if len(updated) == 0 {
		persistedEv = EvidenceMatched
	} else {
		persistedEv = EvidenceMismatched
	}

	return ProjectDualEvidence(runtimeEv, persistedEv, "providers", "inference"), nil
}

func (c *Client) ClearLogsPlan(ctx context.Context) (ChangePlanClearLogsResult, error) {
	var r ChangePlanClearLogsResult
	if !writeMu.TryLock() {
		return r, ErrWriteBusy
	}
	defer writeMu.Unlock()

	raw, e := c.mutate(ctx, "DELETE", "observability/logs", "", nil, nil)
	if e != nil {
		return r, e
	}
	defer clear(raw)

	var ack struct {
		Success bool
		Removed *int
	}
	if json.Unmarshal(raw, &ack) != nil || !ack.Success || ack.Removed == nil || *ack.Removed < 0 {
		return r, errInvalid
	}
	r.Removed = *ack.Removed

	m, rErr := c.readObject(ctx, "observability/logs", url.Values{"limit": {"1"}})
	switch {
	case rErr != nil:
		r.ChangePlanOutcome = ProjectDualEvidence(EvidenceReadFailed, EvidenceReadFailed, "logs")
	default:
		lines, ok := m["lines"].([]any)
		if ok && len(lines) == 0 {
			r.ChangePlanOutcome = ProjectDualEvidence(EvidenceMatched, EvidenceMatched, "logs")
		} else {
			r.ChangePlanOutcome = ProjectDualEvidence(EvidenceMismatched, EvidenceMismatched, "logs")
		}
	}
	return r, nil
}

func validCredentialFileName(name string) bool {
	if !validName(name) || len(name) <= len(".json") {
		return false
	}
	return strings.HasSuffix(strings.ToLower(name), ".json")
}

func (c *Client) postCredentialUpload(ctx context.Context, credentialName string, rawJSON []byte) ([]byte, error) {
	if c.life == nil || c.http == nil || c.coord == nil || !validCredentialFileName(credentialName) {
		return nil, errWriteArgument
	}
	if len(rawJSON) == 0 || len(rawJSON) > 256<<10 || !json.Valid(rawJSON) {
		return nil, errWriteArgument
	}
	decoded, err := decode(rawJSON)
	if err != nil || obj(decoded) == nil {
		return nil, errWriteArgument
	}

	baseURL := c.server.V8ManagementEndpoint("credentials")
	if baseURL == "" {
		return nil, errWriteArgument
	}
	targetURL := baseURL + "?" + url.Values{"name": {credentialName}}.Encode()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.life, cancel)
	defer stop()
	if c.life.Err() != nil {
		return nil, context.Canceled
	}

	owned := make([]byte, len(rawJSON))
	copy(owned, rawJSON)
	clear(rawJSON)
	defer clear(owned)

	var result []byte
	err = c.coord.WithLanePermit(ctx, transport.LaneInteractive, transport.Scope{}, "credentials", func() error {
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, nil)
		if e != nil {
			return errWriteArgument
		}
		req.Body = io.NopCloser(bytes.NewReader(owned))
		req.ContentLength = int64(len(owned))
		req.Header.Set("Content-Type", "application/json")
		if e = c.key.SetBearer(req.Header); e != nil {
			return e
		}
		resp, e := c.http.Do(req, domain.Management)
		if e != nil {
			return e
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			clear(resp.Body)
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				return &domain.CPAError{Kind: domain.ManagementUnauthorized, Layer: domain.Management, StatusCode: http.StatusUnauthorized}
			case http.StatusForbidden:
				return &domain.CPAError{Kind: domain.ManagementForbidden, Layer: domain.Management, StatusCode: http.StatusForbidden}
			}
			return errInvalid
		}
		if len(resp.Body) > transport.MaxResponseBytes {
			clear(resp.Body)
			return errInvalid
		}
		result = resp.Body
		return nil
	})
	if err != nil {
		clear(result)
		return nil, err
	}
	return result, nil
}

func findDistributedAuthRow(rows []any, credentialName, authIndex string) (map[string]any, bool) {
	var matched map[string]any
	for _, item := range rows {
		row := obj(item)
		if row == nil {
			continue
		}
		rowName := str(row["name"])
		rowIdx := str(row["auth_index"])
		nameHit := credentialName != "" && rowName == credentialName
		idxHit := authIndex != "" && rowIdx == authIndex && (rowName == "" || rowName == credentialName)
		if nameHit || idxHit {
			if matched != nil {
				return nil, false
			}
			matched = row
		}
	}
	return matched, matched != nil
}

func isCooldownCleared(row map[string]any) bool {
	if row == nil {
		return false
	}
	if unavail, ok := row["unavailable"].(bool); ok && unavail {
		return false
	}
	if cd, exists := row["cooldowns"]; exists && cd != nil {
		switch v := cd.(type) {
		case []any:
			if len(v) > 0 {
				return false
			}
		case map[string]any:
			if len(v) > 0 {
				return false
			}
		}
	}
	return true
}

// DistributeCredential uploads or patches a JSON credential document onto
// POST /v8/management/credentials?name=<credentialName>, zeroes credentialJSON
// immediately, automatically chains POST /v8/management/routing/cooldown/reset,
// and reconciles dual-axis runtime & persisted evidence.
func (c *Client) DistributeCredential(ctx context.Context, credentialName, knownAuthIndex string, credentialJSON []byte) (DistributeCredentialOutcome, error) {
	defer clear(credentialJSON)
	out := DistributeCredentialOutcome{
		CredentialName: credentialName,
	}
	if !validCredentialFileName(credentialName) || (knownAuthIndex != "" && !validName(knownAuthIndex)) {
		return out, errWriteArgument
	}
	if !writeMu.TryLock() {
		return out, ErrWriteBusy
	}
	defer writeMu.Unlock()

	ackRaw, err := c.postCredentialUpload(ctx, credentialName, credentialJSON)
	if err != nil {
		return out, err
	}
	resolvedIndex := knownAuthIndex
	if len(ackRaw) > 0 {
		var ack struct {
			AuthIndex string `json:"auth_index"`
			Auth      *struct {
				AuthIndex string `json:"auth_index"`
			} `json:"auth"`
		}
		if json.Unmarshal(ackRaw, &ack) == nil {
			if resolvedIndex == "" && validName(ack.AuthIndex) {
				resolvedIndex = ack.AuthIndex
			} else if resolvedIndex == "" && ack.Auth != nil && validName(ack.Auth.AuthIndex) {
				resolvedIndex = ack.Auth.AuthIndex
			}
		}
	}
	clear(ackRaw)

	// If auth_index is not yet known, discover it from GET /v8/management/credentials before resetting cooldown.
	if resolvedIndex == "" {
		rows, readErr := c.readList(ctx, "credentials", "files")
		if readErr != nil {
			out.ChangePlanOutcome = ProjectDualEvidence(EvidenceReadFailed, EvidenceReadFailed, "accounts", "quotas")
			return out, nil
		}
		row, found := findDistributedAuthRow(rows, credentialName, "")
		if !found {
			// Server returned fake 200 OK while dropping the credential write.
			out.ChangePlanOutcome = ProjectDualEvidence(EvidenceMismatched, EvidenceMismatched, "accounts", "quotas")
			return out, nil
		}
		if idx := str(row["auth_index"]); validName(idx) {
			resolvedIndex = idx
		}
	}

	if resolvedIndex == "" {
		stem := strings.TrimSuffix(credentialName, filepathExt(credentialName))
		if validName(stem) {
			resolvedIndex = stem
		}
	}

	if resolvedIndex != "" {
		resetRaw, resetErr := c.mutate(ctx, "POST", "routing/cooldown/reset", "", nil, map[string]any{"auth_index": resolvedIndex})
		clear(resetRaw)
		if resetErr != nil {
			return out, resetErr
		}
		out.CooldownReset = true
		out.ResolvedAuthIndex = resolvedIndex
	}

	rows, readErr := c.readList(ctx, "credentials", "files")
	if readErr != nil {
		out.ChangePlanOutcome = ProjectDualEvidence(EvidenceReadFailed, EvidenceReadFailed, "accounts", "quotas")
		return out, nil
	}
	row, found := findDistributedAuthRow(rows, credentialName, resolvedIndex)
	if !found || !isCooldownCleared(row) {
		out.ChangePlanOutcome = ProjectDualEvidence(EvidenceMismatched, EvidenceMismatched, "accounts", "quotas")
		return out, nil
	}
	if out.ResolvedAuthIndex == "" {
		if idx := str(row["auth_index"]); validName(idx) {
			out.ResolvedAuthIndex = idx
		}
	}
	pEv := EvidenceMatched
	if isAuthRowRuntimeOnly(row) {
		pEv = EvidenceMismatched
	}
	out.ChangePlanOutcome = ProjectDualEvidence(EvidenceMatched, pEv, "accounts", "quotas")
	return out, nil
}

func filepathExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}
