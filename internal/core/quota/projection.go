package quota

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"cpa-quota-mygo/internal/core/domain"
)

func clone[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return ptr(*p)
}
func copyError(e *domain.CPAError) *domain.CPAError {
	v := clone(e)
	if v != nil {
		v.RetryAt = clone(v.RetryAt)
	}
	return v
}
func copyFailure(e error) error {
	if e == nil {
		return nil
	}
	if ver, ok := domain.IsLegacyV0UpgradeRequired(e); ok {
		code := 0
		if ce := failure(e); ce != nil {
			code = ce.StatusCode
		}
		return domain.NewLegacyV0UpgradeRequiredError(ver, code)
	}
	return copyError(failure(e))
}
func copySnapshot(s *domain.QuotaSnapshot) *domain.QuotaSnapshot {
	r := clone(s)
	if r == nil {
		return nil
	}
	r.ObservedAt = clone(s.ObservedAt)
	r.FetchedAt = clone(s.FetchedAt)
	r.Windows = slices.Clone(s.Windows)
	for i := range r.Windows {
		w := &r.Windows[i]
		w.DurationSeconds = clone(w.DurationSeconds)
		w.UsedFraction = clone(w.UsedFraction)
		w.ResetAt = clone(w.ResetAt)
		w.Allowed = clone(w.Allowed)
		w.LimitReached = clone(w.LimitReached)
	}
	r.Metrics = slices.Clone(s.Metrics)
	for i := range r.Metrics {
		m := &r.Metrics[i]
		m.Value = clone(m.Value)
	}
	if c := clone(s.Credits); c != nil {
		r.Credits = c
		c.HasCredits = clone(c.HasCredits)
		c.Unlimited = clone(c.Unlimited)
		c.Balance = clone(c.Balance)
	}
	return r
}
func copyState(s State) State {
	s.Accounts = slices.Clone(s.Accounts)
	for i := range s.Accounts {
		a := &s.Accounts[i]
		a.Snapshot = copySnapshot(a.Snapshot)
		a.LastError = copyError(a.LastError)
	}
	s.ObservedAt = clone(s.ObservedAt)
	s.LastError = copyError(s.LastError)
	s.CapabilityWarning = copyError(s.CapabilityWarning)
	o := &s.Operation
	o.Planned = maps.Clone(o.Planned)
	o.Processed = maps.Clone(o.Processed)
	o.Succeeded = maps.Clone(o.Succeeded)
	o.Failed = maps.Clone(o.Failed)
	o.Skipped = maps.Clone(o.Skipped)
	return s
}

// HomeWindows selects regular Codex windows, not merely similarly sized buckets.
func HomeWindows(provider string, s *domain.QuotaSnapshot) (fiveHour, sevenDay *domain.QuotaWindow) {
	if !strings.EqualFold(provider, "codex") || s == nil {
		return
	}
	for i := range s.Windows {
		w := &s.Windows[i]
		if w.DurationSeconds == nil || w.ID != "primary" && w.ID != "secondary" {
			continue
		}
		var slot **domain.QuotaWindow
		switch *w.DurationSeconds {
		case 18000:
			slot = &fiveHour
		case 604800:
			slot = &sevenDay
		default:
			continue
		}
		score := func(v *domain.QuotaWindow) int {
			n := 0
			if v.UsedFraction != nil {
				n += 2
			}
			if v.ID == "primary" {
				n++
			}
			return n
		}
		if *slot == nil || score(w) > score(*slot) {
			*slot = w
		}
	}
	return
}

type Diagnostic struct{ DisplayName, Email, Provider, AuthIndex, Status, Reader, StatusKind string }

const (
	StatusEnabled     = "enabled"
	StatusDisabled    = "disabled"
	StatusUnavailable = "unavailable"
)

var emailToken = regexp.MustCompile(`[^\s,;<>]*[@＠][^\s,;<>]*`)

// MaskIdentifiers masks entire tokens containing @ (including malformed or full-width forms).
func MaskIdentifiers(s string) string { return emailToken.ReplaceAllString(s, "•••") }
func Diagnose(a domain.QuotaAccountRecord) Diagnostic {
	d := Diagnostic{DisplayName: MaskIdentifiers(a.DisplayName), Email: "未提供邮箱标识", Provider: MaskIdentifiers(a.Identity.Provider), Reader: "无内置读取器", Status: "已启用", StatusKind: StatusEnabled}
	if a.DisplayName == a.Identity.ID || a.DisplayName == a.Identity.AuthIndex || a.DisplayName == a.Identity.CodexAccountID {
		d.DisplayName = "•••"
	}
	if a.Email != "" {
		d.Email = MaskIdentifiers(a.Email)
		if d.Email == a.Email {
			d.Email = "•••"
		}
	}
	if a.Identity.AuthIndex != "" {
		d.AuthIndex = "•••"
	}
	switch {
	case a.Disabled:
		d.Status, d.StatusKind = "已停用", StatusDisabled
	case a.Unavailable:
		d.Status, d.StatusKind = "当前不可用", StatusUnavailable
	case a.LastError != nil:
		d.Status = string(a.LastError.Kind)
	}
	switch {
	case a.LastError != nil && a.LastError.Kind == domain.UnsupportedProvider:
		d.Reader = "不支持"
	case a.Reader != "":
		d.Reader = a.Reader
	case a.SupportsPluginQuota:
		d.Reader = "账号声明支持插件"
	}
	return d
}
