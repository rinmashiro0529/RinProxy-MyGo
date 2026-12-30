package quota

import (
	"maps"
	"slices"
	"strings"
	"time"

	"cpa-quota-mygo/internal/core/domain"
)

type Inventory struct {
	Accounts      []domain.QuotaAccountRecord
	ObservedAt    *time.Time
	ServerVersion string
}

func identity(o object, keys ...string) (string, error) {
	var out string
	for _, k := range keys {
		if v := o[k]; !missing(v) {
			s, e := domain.ParseIdentityToken(v)
			if e != nil {
				return "", e
			}
			out = first(out, s)
		}
	}
	return out, nil
}
func decodeInventory(body raw, server string, now time.Time) (Inventory, error) {
	inv, _, _, err := decodeInventoryWithPlugins(body, server, now)
	return inv, err
}

func decodeInventoryWithPlugins(body raw, server string, now time.Time) (Inventory, map[string]string, map[string]string, error) {
	var out Inventory
	list := array(body)
	if list == nil {
		o := obj(body)
		list = array(o["files"])
		out.ObservedAt = timestamp(o["observed_at"])
	}
	if list == nil {
		return Inventory{}, nil, nil, invalid()
	}
	out.Accounts = make([]domain.QuotaAccountRecord, 0, len(list))
	accountPlugins := map[string]string{}
	providerPlugins := map[string]string{}
	seen := domain.AccountSet{}
	for _, v := range list {
		row := obj(v)
		a, e := decodeAccount(row, server, now)
		if e != nil {
			return Inventory{}, nil, nil, e
		}
		if _, ok := seen[a.Identity.ID]; ok {
			return Inventory{}, nil, nil, invalid()
		}
		seen[a.Identity.ID] = struct{}{}
		if pid := strings.TrimSpace(row.str("quota_plugin_id")); pid != "" {
			accountPlugins[a.Identity.ID] = pid
			if prov := strings.ToLower(strings.TrimSpace(a.Identity.Provider)); prov != "" {
				providerPlugins[prov] = pid
			}
		}
		out.Accounts = append(out.Accounts, a)
	}
	return out, accountPlugins, providerPlugins, nil
}
func decodeAccount(o object, server string, now time.Time) (domain.QuotaAccountRecord, error) {
	var a domain.QuotaAccountRecord
	id, e := identity(o, "id")
	if e != nil {
		return a, e
	}
	name, e := identity(o, "name")
	if e != nil {
		return a, e
	}
	idx, e := identity(o, "auth_index", "authIndex", "AuthIndex")
	if e != nil {
		return a, e
	}
	id = first(id, name, idx)
	if id == "" {
		return a, invalid()
	}
	a.Identity = domain.AccountIdentity{ID: id, AuthIndex: idx, Provider: first(o.str("provider", "type"), "unknown"), ServerIdentifier: server}
	a.Email = o.str("email")
	a.DisplayName = first(o.str("label"), a.Email, name, id)
	a.Status = o.str("status")
	a.Disabled = strings.EqualFold(a.Status, "disabled")
	if b := boolean(o.get("disabled", "is_disabled", "isDisabled")); b != nil {
		a.Disabled = *b
	}
	if b := boolean(o.get("unavailable", "is_unavailable", "isUnavailable")); b != nil {
		a.Unavailable = *b
	}
	a.SupportsPluginQuota = o.str("quota_provider") != "" || o.str("quota_plugin_id") != ""
	if b := boolean(o["supports_quota"]); b != nil {
		a.SupportsPluginQuota = *b
	}
	meta, attrs := obj(o["metadata"]), obj(o["attributes"])
	for _, m := range []object{obj(o["id_token"]), obj(meta["id_token"]), meta, obj(attrs["id_token"]), attrs} {
		v, e := identity(m, "chatgpt_account_id")
		if e != nil {
			return a, e
		}
		a.Identity.CodexAccountID = first(a.Identity.CodexAccountID, v)
		a.Plan = first(a.Plan, m.str("plan_type"))
	}
	a.Plan = first(a.Plan, o.str("plan_type", "plan"))
	if strings.EqualFold(a.Identity.Provider, "codex") {
		a.Snapshot = passiveQuota(o, a.Plan, now)
	}
	return a, nil
}
func passiveQuota(entry object, plan string, now time.Time) *domain.QuotaSnapshot {
	if s := signals(obj(entry["quota"]), plan, now); s != nil {
		return s
	}
	var best *domain.QuotaSnapshot
	models := obj(entry["model_quotas"])
	for _, k := range slices.Sorted(maps.Keys(models)) {
		s := signals(obj(models[k]), plan, now)
		if s != nil && (best == nil || s.ObservedAt.After(*best.ObservedAt)) {
			best = s
		}
	}
	return best
}
func signals(o object, plan string, now time.Time) *domain.QuotaSnapshot {
	observed := timestamp(o.get("observed_at", "observedAt"))
	if observed == nil {
		return nil
	}
	h := object{}
	for k, v := range obj(o["signals"]) {
		h[strings.ToLower(strings.TrimSpace(k))] = v
	}
	signalPlan := h.str("x-codex-plan-type")
	s := &domain.QuotaSnapshot{Source: domain.Passive, Plan: first(signalPlan, plan), ObservedAt: observed, FetchedAt: &now}
	for _, id := range []string{"primary", "secondary"} {
		k := "x-codex-" + id + "-"
		w := domain.QuotaWindow{ID: id, Title: id, UsedFraction: percent(h[k+"used-percent"]), DurationSeconds: duration(h[k+"window-minutes"], 60), ResetAt: reset(h[k+"reset-at"], h[k+"reset-after-seconds"], *observed)}
		if w.UsedFraction != nil || w.DurationSeconds != nil || w.ResetAt != nil {
			s.Windows = append(s.Windows, w)
		}
	}
	s.Credits = credits(h["x-codex-credits-has-credits"], h["x-codex-credits-unlimited"], nil)
	if len(s.Windows) == 0 && s.Credits == nil && signalPlan == "" {
		return nil
	}
	return s
}
