package quota

import (
	"fmt"
	"math"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

func live(o object, now time.Time) *domain.QuotaSnapshot {
	return &domain.QuotaSnapshot{Source: domain.Live, FetchedAt: &now, ObservedAt: timestamp(o.get("observed_at", "observedAt"))}
}
func credits(has, unlimited, balance raw) *domain.QuotaCredits {
	c := domain.QuotaCredits{HasCredits: boolean(has), Unlimited: boolean(unlimited), Balance: number(balance)}
	if c.HasCredits == nil && c.Unlimited == nil && c.Balance == nil {
		return nil
	}
	return &c
}
func ParseCodex(body raw, now time.Time) (*domain.QuotaSnapshot, error) {
	o := obj(body)
	s := live(o, now)
	s.Plan = o.str("plan_type", "planType")
	c := obj(o["credits"])
	s.Credits = credits(c["has_credits"], c["unlimited"], c["balance"])
	main, review, extra := obj(o["rate_limit"]), obj(o["code_review_rate_limit"]), array(o["additional_rate_limits"])
	if main == nil && review == nil && len(extra) == 0 && s.Credits == nil {
		return nil, invalid()
	}
	add := func(limit object, prefix string) {
		for _, slot := range []string{"primary", "secondary"} {
			w := obj(limit[slot+"_window"])
			if w == nil {
				continue
			}
			s.Windows = append(s.Windows, domain.QuotaWindow{ID: prefix + slot, Title: prefix + slot, UsedFraction: percent(w["used_percent"]), DurationSeconds: duration(w["limit_window_seconds"], 1), ResetAt: reset(w["reset_at"], w["reset_after_seconds"], now), Allowed: boolean(limit["allowed"]), LimitReached: boolean(limit["limit_reached"])})
		}
	}
	add(main, "")
	add(review, "code-review-")
	for i, v := range extra {
		e := obj(v)
		add(obj(e["rate_limit"]), fmt.Sprintf("additional-%s-%d-", slug(e.str("limit_name", "metered_feature")), i+1))
	}
	return s, nil
}
func ParsePlugin(body raw, now time.Time) (*domain.QuotaSnapshot, error) {
	o := obj(body)
	s := live(o, now)
	sub := obj(o["subscription"])
	s.Plan = sub.str("plan", "tierName", "tier_name", "tierId", "tier_id")
	summary, e := collection(o, "summary")
	if e != nil {
		return nil, e
	}
	groups, e := collection(o, "groups")
	if e != nil {
		return nil, e
	}
	if sub == nil && summary == nil && groups == nil {
		return nil, invalid()
	}
	used := map[string]bool{}
	next := map[string]int{}
	for i, v := range summary {
		m := obj(v)
		if m == nil {
			continue
		}
		base := first(m.str("key", "id"), fmt.Sprintf("summary-%d", i+1))
		id := base
		for used[id] {
			next[base]++
			id = fmt.Sprintf("%s-%d", base, next[base]+1)
		}
		used[id] = true
		s.Metrics = append(s.Metrics, domain.QuotaMetric{ID: id, Label: first(m.str("label", "name"), base), Unit: m.str("unit"), Format: m.str("format"), Currency: m.str("currency"), Value: number(m.get("value", "val"))})
	}
	for i, v := range groups {
		g := obj(v)
		buckets, e := collection(g, "buckets")
		if e != nil {
			return nil, e
		}
		group := g.str("displayName", "display_name", "name")
		for j, v := range buckets {
			b := obj(v)
			if b == nil {
				continue
			}
			name := b.str("window", "name")
			w := domain.QuotaWindow{ID: fmt.Sprintf("plugin-%s-%d-%s-%d", slug(group), i+1, slug(name), j+1), Title: first(b.str("description"), name, group), ResetAt: timestamp(b.get("resetTime", "reset_time", "resetAt", "reset_at"))}
			if r := number(b.get("remainingFraction", "remaining_fraction")); r != nil && *r >= 0 && *r <= 1 {
				w.UsedFraction = ptr(1 - *r)
			}
			s.Windows = append(s.Windows, w)
		}
	}
	return s, nil
}
func ParseXAI(body raw, now time.Time) (*domain.QuotaSnapshot, error) {
	o := obj(body)
	c := obj(o["config"])
	s := live(o, now)
	limit, used := number(c["monthlyLimit"]), number(c["used"])
	for _, f := range []struct{ key, id, label string }{{"monthlyLimit", "monthly-limit", "Monthly limit"}, {"used", "used", "Used"}, {"onDemandCap", "on-demand-cap", "On-demand cap"}} {
		if n := number(c[f.key]); n != nil {
			s.Metrics = append(s.Metrics, domain.QuotaMetric{ID: f.id, Label: f.label, Value: ptr(*n / 100), Format: "currency", Currency: "USD"})
		}
	}
	if len(s.Metrics) == 0 {
		return nil, invalid()
	}
	if limit != nil && *limit > 0 && used != nil {
		r := *used / *limit
		var ratio *float64
		if r >= 0 && !math.IsInf(r, 0) {
			ratio = &r
		}
		end := timestamp(c["billingPeriodEnd"])
		if end == nil {
			end = timestamp(o["billingPeriodEnd"])
		}
		s.Windows = []domain.QuotaWindow{{ID: "monthly", Title: "Monthly", UsedFraction: ratio, ResetAt: end}}
	}
	return s, nil
}
