package subauth

import "strings"

var providerCatalogOrder = []ProviderID{
	ProviderCodex,
	ProviderClaude,
	ProviderGemini,
	ProviderGrok,
	ProviderKimi,
	ProviderDevin,
	ProviderCopilot,
	ProviderMeta,
	ProviderOpenCodeGo,
	ProviderCommandCode,
}

var providerCatalog = map[ProviderID]ProviderSpec{
	ProviderCodex: {
		ID:             ProviderCodex,
		DisplayName:    "Codex",
		DefaultFlow:    FlowLoopbackPKCE,
		SupportedFlows: []AuthFlowKind{FlowLoopbackPKCE, FlowDeviceCode, FlowAPIKey},
		AuthURL:        "https://auth.openai.com/oauth/authorize",
		TokenURL:       "https://auth.openai.com/oauth/token",
		DeviceAuthURL:  "https://auth.openai.com/oauth/device/code",
		UserInfoURL:    "https://auth.openai.com/userinfo",
		ModelsURL:      "https://api.openai.com/v1/models",
		ClientID:       "codex-local-cli",
		Scopes:         []string{"openid", "profile", "email", "offline_access"},
		CallbackPath:   "/auth/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderClaude: {
		ID:             ProviderClaude,
		DisplayName:    "Claude",
		DefaultFlow:    FlowLoopbackPKCE,
		SupportedFlows: []AuthFlowKind{FlowLoopbackPKCE, FlowAPIKey},
		AuthURL:        "https://claude.ai/oauth/authorize",
		TokenURL:       "https://console.anthropic.com/v1/oauth/token",
		UserInfoURL:    "https://api.anthropic.com/api/oauth/profile",
		ModelsURL:      "https://api.anthropic.com/v1/models",
		ClientID:       "claude-local-cli",
		Scopes:         []string{"user:profile", "user:inference"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "x-api-key",
		APIKeyPrefix:   "",
		ExtraAPIKeyAttrs: map[string]string{
			"anthropic-version": "2023-06-01",
		},
	},
	ProviderGemini: {
		ID:             ProviderGemini,
		DisplayName:    "Gemini",
		DefaultFlow:    FlowLoopbackPKCE,
		SupportedFlows: []AuthFlowKind{FlowLoopbackPKCE, FlowAPIKey},
		AuthURL:        "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:       "https://oauth2.googleapis.com/token",
		UserInfoURL:    "https://openidconnect.googleapis.com/v1/userinfo",
		ModelsURL:      "https://generativelanguage.googleapis.com/v1beta/models",
		ClientID:       "gemini-local-cli",
		Scopes:         []string{"openid", "email", "profile"},
		CallbackPath:   "/oauth2callback",
		APIKeyHeader:   "x-goog-api-key",
		APIKeyPrefix:   "",
	},
	ProviderGrok: {
		ID:             ProviderGrok,
		DisplayName:    "Grok",
		DefaultFlow:    FlowAPIKey,
		SupportedFlows: []AuthFlowKind{FlowAPIKey, FlowLoopbackPKCE},
		AuthURL:        "https://accounts.x.ai/oauth/authorize",
		TokenURL:       "https://accounts.x.ai/oauth/token",
		UserInfoURL:    "https://api.x.ai/v1/api-key",
		ModelsURL:      "https://api.x.ai/v1/models",
		ClientID:       "grok-local-cli",
		Scopes:         []string{"openid", "profile", "email"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderKimi: {
		ID:             ProviderKimi,
		DisplayName:    "Kimi",
		DefaultFlow:    FlowAPIKey,
		SupportedFlows: []AuthFlowKind{FlowAPIKey, FlowDeviceCode, FlowLoopbackPKCE},
		AuthURL:        "https://auth.moonshot.ai/oauth/authorize",
		TokenURL:       "https://auth.moonshot.ai/oauth/token",
		DeviceAuthURL:  "https://auth.moonshot.ai/oauth/device/code",
		UserInfoURL:    "https://api.moonshot.ai/v1/users/me",
		ModelsURL:      "https://api.moonshot.ai/v1/models",
		ClientID:       "kimi-local-cli",
		Scopes:         []string{"openid", "profile"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderDevin: {
		ID:             ProviderDevin,
		DisplayName:    "Devin",
		DefaultFlow:    FlowAPIKey,
		SupportedFlows: []AuthFlowKind{FlowAPIKey, FlowLoopbackPKCE},
		AuthURL:        "https://app.devin.ai/oauth/authorize",
		TokenURL:       "https://api.devin.ai/oauth/token",
		UserInfoURL:    "https://api.devin.ai/v1/user",
		ModelsURL:      "https://api.devin.ai/v1/models",
		ClientID:       "devin-local-cli",
		Scopes:         []string{"read:user", "read:usage"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderCopilot: {
		ID:             ProviderCopilot,
		DisplayName:    "GitHub Copilot",
		DefaultFlow:    FlowDeviceCode,
		SupportedFlows: []AuthFlowKind{FlowDeviceCode, FlowLoopbackPKCE, FlowAPIKey},
		AuthURL:        "https://github.com/login/oauth/authorize",
		TokenURL:       "https://github.com/login/oauth/access_token",
		DeviceAuthURL:  "https://github.com/login/device/code",
		UserInfoURL:    "https://api.github.com/user",
		ModelsURL:      "https://api.githubcopilot.com/models",
		ClientID:       "Iv1.b507a08c87ecfe98",
		Scopes:         []string{"read:user"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderMeta: {
		ID:             ProviderMeta,
		DisplayName:    "Meta",
		DefaultFlow:    FlowLoopbackPKCE,
		SupportedFlows: []AuthFlowKind{FlowLoopbackPKCE, FlowAPIKey},
		AuthURL:        "https://auth.llama.com/oauth/authorize",
		TokenURL:       "https://auth.llama.com/oauth/token",
		UserInfoURL:    "https://api.llama.com/v1/userinfo",
		ModelsURL:      "https://api.llama.com/v1/models",
		ClientID:       "meta-local-cli",
		Scopes:         []string{"openid", "profile", "email"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderOpenCodeGo: {
		ID:             ProviderOpenCodeGo,
		DisplayName:    "OpenCode Go",
		DefaultFlow:    FlowDeviceCode,
		SupportedFlows: []AuthFlowKind{FlowDeviceCode, FlowLoopbackPKCE, FlowAPIKey},
		AuthURL:        "https://auth.opencode.ai/oauth/authorize",
		TokenURL:       "https://auth.opencode.ai/oauth/token",
		DeviceAuthURL:  "https://auth.opencode.ai/oauth/device/code",
		UserInfoURL:    "https://api.opencode.ai/v1/me",
		ModelsURL:      "https://api.opencode.ai/v1/models",
		ClientID:       "opencode-go-cli",
		Scopes:         []string{"openid", "profile", "quota:read"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
	ProviderCommandCode: {
		ID:             ProviderCommandCode,
		DisplayName:    "CommandCode",
		DefaultFlow:    FlowDeviceCode,
		SupportedFlows: []AuthFlowKind{FlowDeviceCode, FlowLoopbackPKCE, FlowAPIKey},
		AuthURL:        "https://auth.commandcode.ai/oauth/authorize",
		TokenURL:       "https://auth.commandcode.ai/oauth/token",
		DeviceAuthURL:  "https://auth.commandcode.ai/oauth/device/code",
		UserInfoURL:    "https://api.commandcode.ai/v1/me",
		ModelsURL:      "https://api.commandcode.ai/v1/models",
		ClientID:       "commandcode-local-cli",
		Scopes:         []string{"openid", "profile", "quota:read"},
		CallbackPath:   "/callback",
		APIKeyHeader:   "Authorization",
		APIKeyPrefix:   "Bearer ",
	},
}

// AllProviders returns all 10 supported subscription provider identifiers in canonical order.
func AllProviders() []ProviderID {
	out := make([]ProviderID, len(providerCatalogOrder))
	copy(out, providerCatalogOrder)
	return out
}

// NormalizeProviderID canonicalizes a raw provider string and reports whether it is supported.
func NormalizeProviderID(raw string) (ProviderID, bool) {
	id := ProviderID(strings.ToLower(strings.TrimSpace(raw)))
	_, ok := providerCatalog[id]
	if !ok {
		return "", false
	}
	return id, true
}

// LookupProvider returns a defensive copy of the ProviderSpec for id.
func LookupProvider(id ProviderID) (ProviderSpec, bool) {
	norm, ok := NormalizeProviderID(string(id))
	if !ok {
		return ProviderSpec{}, false
	}
	spec := providerCatalog[norm]
	spec.SupportedFlows = append([]AuthFlowKind(nil), spec.SupportedFlows...)
	spec.Scopes = append([]string(nil), spec.Scopes...)
	if len(spec.ExtraAPIKeyAttrs) > 0 {
		copied := make(map[string]string, len(spec.ExtraAPIKeyAttrs))
		for k, v := range spec.ExtraAPIKeyAttrs {
			copied[k] = v
		}
		spec.ExtraAPIKeyAttrs = copied
	}
	return spec, true
}

// Catalog returns defensive copies of all registered provider specs in canonical order.
func Catalog() []ProviderSpec {
	out := make([]ProviderSpec, 0, len(providerCatalogOrder))
	for _, id := range providerCatalogOrder {
		if spec, ok := LookupProvider(id); ok {
			out = append(out, spec)
		}
	}
	return out
}
