package quota

import (
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

var epoch = time.Unix(1900000000, 0).UTC()

func ratio(t *testing.T, got, want *float64) {
	t.Helper()
	if got == nil && want == nil {
		return
	}
	if got == nil || want == nil || math.Abs(*got-*want) > 1e-12 {
		t.Fatalf("ratio/value mismatch: %v != %v", got, want)
	}
}
func TestSharedQuotaParity(t *testing.T) {
	b, e := os.ReadFile("../../../testdata/contracts/v1/quota-parity-v1.json")
	if e != nil {
		t.Fatal(e)
	}
	var cases []object
	if json.Unmarshal(b, &cases) != nil || len(cases) != 4 {
		t.Fatal("expected four shared cases")
	}
	for _, c := range cases {
		t.Run(c.str("name"), func(t *testing.T) {
			body := c["body"]
			switch c.str("provider") {
			case "codex":
				s, e := ParseCodex(body, epoch)
				if e != nil || len(s.Windows) != 2 || s.Credits != nil {
					t.Fatal("unexpected windows/credits", e)
				}
				five, seven := HomeWindows("codex", s)
				if five == nil || seven == nil || five.ID != "primary" || seven.ID != "secondary" {
					t.Fatal("missing regular slots")
				}
				ratio(t, five.UsedFraction, ptr(1.25))
				ratio(t, five.RemainingFraction(), number(c["expected_primary_remaining"]))
				ratio(t, seven.RemainingFraction(), number(c["expected_secondary_remaining"]))
			case "xai":
				s, e := ParseXAI(body, epoch)
				if e != nil || len(s.Windows) != 1 || len(s.Metrics) != 3 {
					t.Fatal("invalid xAI fixture result", e)
				}
				ratio(t, s.Windows[0].RemainingFraction(), number(c["expected_remaining_fraction"]))
				ratio(t, s.Metrics[0].Value, number(c["expected_monthly_limit_usd"]))
				ratio(t, s.Metrics[1].Value, number(c["expected_used_usd"]))
			case "plugin":
				s, e := ParsePlugin(body, epoch)
				if e != nil || s.Credits != nil {
					t.Fatal("unexpected plugin credits/error", e)
				}
				if _, ok := c["expected_unit"]; ok {
					if len(s.Windows) != 0 || len(s.Metrics) != 1 || s.Metrics[0].Unit != c.str("expected_unit") {
						t.Fatal("summary-only fixture invented a window or lost unit")
					}
					ratio(t, s.Metrics[0].Value, number(c["expected_value"]))
				} else {
					if len(s.Windows) != 1 || len(s.Metrics) != 0 {
						t.Fatal("missing ratio fixture shape")
					}
					ratio(t, s.Windows[0].UsedFraction, nil)
					ratio(t, s.Windows[0].RemainingFraction(), number(c["expected_remaining_fraction"]))
				}
			default:
				t.Fatal("unhandled vector")
			}
		})
	}
}
func TestInventoryIdentity(t *testing.T) {
	for _, bad := range []string{`[{"id":9007199254740992,"name":"fallback"}]`, `[{"id":42.0,"name":"fallback"}]`, `[{"id":2e0,"name":"fallback"}]`, `[{"id":false,"name":"fallback"}]`, `[{"id":"ok","auth_index":true}]`, `[{"id":"a"},{"name":"a"}]`, `{"files":null}`, `[{}]`} {
		v, e := decodeInventory(raw(bad), "server", epoch)
		if e == nil || v.Accounts != nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	v, e := decodeInventory(raw(`{"files":[]}`), "server", epoch)
	if e != nil || v.Accounts == nil || len(v.Accounts) != 0 {
		t.Fatal("empty inventory", e)
	}
	v, e = decodeInventory(raw(`[{"id":"9007199254740999","name":"name","authIndex":9007199254740991,"label":"label","email":"email","type":"CoDeX","attributes":{"id_token":{"chatgpt_account_id":-12,"plan_type":"pro"}},"status":"disabled","unavailable":true},{"name":" raw ","AuthIndex":42},{"auth_index":0}]`), "server", epoch)
	if e != nil {
		t.Fatal(e)
	}
	a := v.Accounts[0]
	if a.Identity.ID != "9007199254740999" || a.Identity.AuthIndex != "9007199254740991" || a.Identity.CodexAccountID != "-12" || a.DisplayName != "label" || a.Plan != "pro" || !a.Disabled || !a.Unavailable || v.Accounts[1].Identity.ID != " raw " || v.Accounts[2].Identity.ID != "0" {
		t.Fatal("wrong identity projection")
	}
}
func TestPassiveObservation(t *testing.T) {
	wire := `{"observed_at":999,"files":[{"id":1,"provider":"codex","quota":{"signals":{"x-codex-primary-used-percent":20}}},{"id":2,"provider":"codex","model_quotas":{"c":{"observed_at":300,"signals":{}},"a":{"observed_at":100,"signals":{"x-codex-primary-used-percent":10}},"b":{"observed_at":200,"signals":{" x-Codex-primary-used-percent ":"35","x-codex-primary-window-minutes":"300","x-codex-primary-reset-after-seconds":"60","x-codex-credits-has-credits":"false"}}}},{"id":3,"provider":"xai","quota":{"observed_at":100,"signals":{"x-codex-primary-used-percent":2}}}]}`
	v, e := decodeInventory(raw(wire), "s", epoch)
	if e != nil {
		t.Fatal(e)
	}
	s := v.Accounts[1].Snapshot
	if v.Accounts[0].Snapshot != nil || v.Accounts[2].Snapshot != nil || s == nil || s.ObservedAt.Unix() != 200 || s.Source != domain.Passive || s.Windows[0].ResetAt.Unix() != 260 || *s.Windows[0].DurationSeconds != 18000 || s.Credits.Balance != nil || *s.Credits.HasCredits {
		t.Fatal("passive observation")
	}
	ratio(t, s.Windows[0].UsedFraction, ptr(.35))
}
func TestParserEdges(t *testing.T) {
	s, e := ParseCodex(raw(`{"rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":-1,"reset_at":100,"reset_after_seconds":10},"secondary_window":{"used_percent":"NaN","limit_window_seconds":0.5}},"credits":{"unlimited":true},"code_review_rate_limit":{"primary_window":{}},"additional_rate_limits":[{"limit_name":"X","rate_limit":{"primary_window":{}}},{"limit_name":"X","rate_limit":{"primary_window":{}}}]}`), epoch)
	if e != nil || len(s.Windows) != 5 || s.Windows[0].UsedFraction != nil || s.Windows[0].ResetAt.Unix() != 100 || *s.Windows[0].Allowed || !*s.Windows[0].LimitReached || s.Windows[1].UsedFraction != nil || s.Windows[1].DurationSeconds != nil || s.Windows[3].ID == s.Windows[4].ID || s.Credits.HasCredits != nil || s.Credits.Balance != nil || !*s.Credits.Unlimited {
		t.Fatal("codex edges", e)
	}
	if _, e := ParseCodex(raw(`{"plan_type":"paid"}`), epoch); e == nil {
		t.Fatal("unrecognized Codex")
	}
	s, e = ParsePlugin(raw(`{"serverTimeOffsetMs":-500,"subscription":{"tier_name":"team"},"summary":[{"key":"x","value":0},{"key":"x"},{"key":"x-2"}],"groups":[{"buckets":[{"remaining_fraction":0.25,"reset_at":100}]}]}`), epoch)
	if e != nil || s.Plan != "team" || s.Metrics[0].Value == nil || s.Metrics[1].Value != nil || s.Metrics[1].ID == s.Metrics[2].ID || s.Windows[0].ResetAt.Unix() != 100 {
		t.Fatal("plugin edges", e)
	}
	ratio(t, s.Windows[0].UsedFraction, ptr(.75))
	for _, bad := range []string{`{}`, `{"groups":[{"buckets":{}}]}`, `{"subscription":{},"summary":true}`} {
		if _, e := ParsePlugin(raw(bad), epoch); e == nil {
			t.Fatal("accepted plugin shape")
		}
	}
	s, e = ParseXAI(raw(`{"config":{"monthlyLimit":0,"used":500}}`), epoch)
	if e != nil || len(s.Windows) != 0 || *s.Metrics[1].Value != 5 || s.Metrics[1].Currency != "USD" {
		t.Fatal("xAI cents with zero limit", e)
	}
	if _, e = ParseXAI(raw(`{"used":500}`), epoch); e == nil {
		t.Fatal("accepted missing config")
	}
}
func TestHomeWindowPriorities(t *testing.T) {
	w := func(id string, n int64, r *float64) domain.QuotaWindow {
		return domain.QuotaWindow{ID: id, DurationSeconds: &n, UsedFraction: r}
	}
	s := &domain.QuotaSnapshot{Windows: []domain.QuotaWindow{w("code-review-primary", 18000, ptr(.3)), w("additional-x-1-primary", 604800, ptr(.1)), w("primary", 18000, nil), w("secondary", 18000, ptr(.5)), w("secondary", 18000, ptr(.6)), w("primary", 604801, ptr(.2))}}
	a, b := HomeWindows("codex", s)
	if a != &s.Windows[3] || b != nil {
		t.Fatal("ratio/ordering/exact duration priority")
	}
	s.Windows[2].UsedFraction = ptr(.4)
	a, _ = HomeWindows("codex", s)
	if a != &s.Windows[2] {
		t.Fatal("primary tie-break")
	}
	a, b = HomeWindows("xai", s)
	if a != nil || b != nil {
		t.Fatal("non-Codex slots")
	}
}
func TestFreshnessAndCache(t *testing.T) {
	for _, age := range []int{-61, -60, -1, 0, 59, 60, 299, 300} {
		stamp := epoch.Add(-time.Duration(age) * time.Second)
		s := &domain.QuotaSnapshot{Source: domain.Live, FetchedAt: &stamp}
		if s.IsStale(epoch) != (age < -60 || age >= 300) || liveCache(s, epoch, false, false) != (age >= 0 && age < 60) || liveCache(s, epoch, true, false) || liveCache(s, epoch, false, true) {
			t.Fatalf("age %d", age)
		}
		s.Source = domain.Passive
		if !s.IsStale(epoch) || liveCache(s, epoch, false, false) {
			t.Fatal("passive must use observation")
		}
		s.ObservedAt = &stamp
		if s.IsStale(epoch) != (age < -60 || age >= 300) {
			t.Fatal("passive skew")
		}
	}
	s := &domain.QuotaSnapshot{Source: domain.Live, FetchedAt: &epoch, ObservedAt: ptr(epoch.Add(-time.Hour))}
	if !s.IsStale(epoch) {
		t.Fatal("observedAt priority")
	}
}
func TestDiagnosticMask(t *testing.T) {
	a := domain.QuotaAccountRecord{Identity: domain.AccountIdentity{ID: "stable", AuthIndex: "sensitive-index"}, DisplayName: "two first＠＠local and second@site", Email: "invalid-value", SupportsPluginQuota: true, Disabled: true, LastError: local(domain.UnsupportedProvider)}
	d := Diagnose(a)
	if strings.Contains(d.DisplayName, "first") || strings.Contains(d.DisplayName, "second") || d.AuthIndex == a.Identity.AuthIndex || d.Email == a.Email || d.Status != "已停用" || d.StatusKind != StatusDisabled || d.Reader != "不支持" || a.Identity.ID != "stable" {
		t.Fatal("diagnostic mask/status")
	}
	for _, c := range []struct {
		a    domain.QuotaAccountRecord
		kind string
	}{
		{domain.QuotaAccountRecord{}, StatusEnabled},
		{domain.QuotaAccountRecord{LastError: local(domain.UnsupportedProvider)}, StatusEnabled},
		{domain.QuotaAccountRecord{Unavailable: true}, StatusUnavailable},
		{domain.QuotaAccountRecord{Disabled: true, Unavailable: true}, StatusDisabled},
	} {
		if d := Diagnose(c.a); d.StatusKind != c.kind || d.Status == "" {
			t.Fatal("status kind", c.kind, d.StatusKind, d.Status)
		}
	}
}
