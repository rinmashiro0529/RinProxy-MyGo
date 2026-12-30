package cpaadmin

import (
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
)

type Level uint8

const (
	L0 Level = iota
	L1
	L2
	L3
	L4
)

type Capability string

const (
	Supported   Capability = "supported"
	Unsupported Capability = "unsupported"
	Unknown     Capability = "unknown"
	Blocked     Capability = "blocked"
)

type Operation struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	Level  Level  `json:"level"`
}

type settingSpec struct {
	kind  string
	route string
}

var settingSpecs = map[string]settingSpec{
	"debug":                               {"bool", "config/observability/logs/debug"},
	"logging-to-file":                     {"bool", "config/observability/logs/logging-to-file"},
	"usage-statistics-enabled":            {"bool", "config/observability/usage/usage-statistics-enabled"},
	"request-log":                         {"bool", "config/observability/logs/request-log"},
	"ws-auth":                             {"bool", "config/oauth/providers/aistudio/ws-auth"},
	"force-model-prefix":                  {"bool", "config/routing/force-model-prefix"},
	"quota-exceeded/switch-project":       {"bool", "config/quota-exceeded/switch-project"},
	"quota-exceeded/switch-preview-model": {"bool", "config/quota-exceeded/switch-preview-model"},
	"logs-max-total-size-mb":              {"int", "config/observability/logs/logs-max-total-size-mb"},
	"error-logs-max-files":                {"int", "config/observability/logs/error-logs-max-files"},
	"request-retry":                       {"int", "config/routing/retry/request-retry"},
	"max-retry-credentials":               {"int", "config/routing/retry/max-retry-credentials"},
	"max-retry-interval":                  {"int", "config/routing/retry/max-retry-interval"},
	"routing/strategy":                    {"enum", "config/routing/strategy"},
	"proxy-url":                           {"proxy", "config/requests/proxy-url"},
}

func allowedWrite(method, path string) bool {
	for _, op := range catalog {
		if op.Method == method && op.Path == path && (op.Level == L2 || op.Level == L3) {
			return true
		}
	}
	return false
}

// catalog enumerates authentic /v8/management/* routes from CLIProxyAPI/v8@v8.1.40
// (internal/api/server_management_v8.go) and permanently blocks L4 routes.
var catalog = func() []Operation {
	var out []Operation
	for _, p := range strings.Fields("config server/server-id server/latest-version") {
		out = append(out, Operation{"GET", p, L0})
	}
	for _, p := range strings.Fields("credentials credentials/models credentials/siwc/status config/access/api-keys observability/usage/api-keys observability/requests/in-flight config/oauth/excluded-models config/oauth/model-alias config/oauth/request-scoped-errors plugins config/plugins/configs/:id plugins/store plugins/:id/quota observability/logs observability/logs/errors observability/logs/errors/:name observability/logs/requests/:id routing/model-definitions/:channel oauth/auth-url oauth/status oauth/siwc/status") {
		out = append(out, Operation{"GET", p, L1})
	}
	for _, p := range pools {
		out = append(out, Operation{"GET", p.route, L1}, Operation{"PUT", p.route, L3}, Operation{"PATCH", p.route, L3}, Operation{"DELETE", p.route, L3})
	}
	for _, s := range settingSpecs {
		out = append(out, Operation{"GET", s.route, L1}, Operation{"PUT", s.route, L3})
	}
	out = append(out,
		Operation{"PUT", "config", L3},
		Operation{"PATCH", "config", L3},
		Operation{"DELETE", "config/requests/proxy-url", L3},
		Operation{"PUT", "config/access/api-keys", L3},
		Operation{"DELETE", "config/access/api-keys", L3},
		Operation{"POST", "routing/cooldown/reset", L2},
		Operation{"DELETE", "routing/session-affinity", L2},
		Operation{"POST", "models/refresh", L2},
		Operation{"POST", "routing/model-definitions/refresh", L2},
		Operation{"DELETE", "plugins/:id/quota", L2},
		Operation{"PATCH", "credentials/status", L2},
		Operation{"PATCH", "credentials/fields", L2},
		Operation{"POST", "credentials/verify", L2},
		Operation{"POST", "credentials/refresh", L3},
		Operation{"DELETE", "observability/logs", L3},
		Operation{"POST", "oauth/auth-url", L3},
		Operation{"POST", "oauth/import", L3},
		Operation{"POST", "oauth/siwc/bind", L3},
		Operation{"DELETE", "oauth/session", L3},
		Operation{"GET", "observability/usage/queue", L4},
		Operation{"POST", "requests/api-call", L4},
		Operation{"POST", "plugins/store/:id/install", L4},
		Operation{"*", "plugin-routes/*", L4},
	)
	sort.Slice(out, func(i, j int) bool { return opKey(out[i]) < opKey(out[j]) })
	return out
}()

func opKey(op Operation) string { return op.Method + " /" + op.Path }
func Operations() []Operation   { return slices.Clone(catalog) }

// A template is selected by the core; never interpret a caller's URL as a template.
func allowedRead(path string) bool {
	for _, op := range catalog {
		if op.Method == "GET" && op.Level <= L1 && op.Path == path {
			return true
		}
	}
	return false
}

func matrix(v8Verified bool, observed map[string]Capability) map[string]Capability {
	out := map[string]Capability{}
	for _, op := range catalog {
		state := Unknown
		switch {
		case op.Level == L4:
			state = Blocked
		case observed[op.Path] != "":
			state = observed[op.Path]
		case v8Verified:
			state = Supported
		}
		out[opKey(op)] = state
	}
	return out
}

var commitHash = regexp.MustCompile(`^[a-fA-F0-9]{7,40}$`)
var dateOnly = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

func headerMeta(h http.Header) ServerMeta {
	var m ServerMeta
	if h == nil {
		return m
	}
	if s := sanitizeVersion(h.Get("X-Cpa-Version")); s != "" {
		m.Version = s
	}
	if s := strings.TrimSpace(h.Get("X-Cpa-Commit")); commitHash.MatchString(s) {
		m.Commit = s
	}
	if s := strings.TrimSpace(h.Get("X-Cpa-Build-Date")); timestamp.MatchString(s) || dateOnly.MatchString(s) {
		m.BuildDate = s
	}
	return m
}
