// Package cpaadmin projects a fixed set of management reads into renderer-safe values.
package cpaadmin

type WriteOutcome struct {
	Status            string   `json:"status"`
	PersistedVerified bool     `json:"persistedVerified"`
	RuntimeVerified   bool     `json:"runtimeVerified"`
	ReadBackSummary   string   `json:"readBackSummary"`
	AffectedAreas     []string `json:"affectedAreas"`
}
type RefreshAuthResult struct {
	WriteOutcome
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
}
type ClearLogsResult struct {
	WriteOutcome
	Removed int `json:"removed"`
}

type AuthFileFieldsPatch struct {
	Priority          *int    `json:"priority,omitempty"`
	Note              *string `json:"note,omitempty"`
	Weight            *int    `json:"weight,omitempty"`
	Websockets        *bool   `json:"websockets,omitempty"`
	RequestRetry      *int    `json:"request_retry,omitempty"`
	ClearWeight       bool    `json:"clearWeight,omitempty"`
	ClearRequestRetry bool    `json:"clearRequestRetry,omitempty"`
}

// Only typed non-secret changes are accepted from callers. Credential inputs
// are passed separately as owned buffers. Array/map changes replace the field.
type ProviderPatch struct {
	Name                    *string              `json:"name,omitempty"`
	Priority                *int                 `json:"priority,omitempty"`
	Prefix                  *string              `json:"prefix,omitempty"`
	BaseURL                 *string              `json:"base-url,omitempty"`
	Weight                  *int                 `json:"weight,omitempty"`
	Disabled                *bool                `json:"disabled,omitempty"`
	DisableCooling          *bool                `json:"disable-cooling,omitempty"`
	RequestRetry            *int                 `json:"request-retry,omitempty"`
	Websockets              *bool                `json:"websockets,omitempty"`
	AlphaSearch             *bool                `json:"alpha-search,omitempty"`
	SupportPromptCacheKey   *bool                `json:"support-prompt-cache-key,omitempty"`
	FingerprintProfile      *string              `json:"fingerprint-profile,omitempty"`
	RebuildMidSystemMessage *bool                `json:"rebuild-mid-system-message,omitempty"`
	Models                  *[]ProviderModel     `json:"models,omitempty"`
	ExcludedModels          *[]string            `json:"excluded-models,omitempty"`
	RequestScopedErrors     *[]ProviderErrorRule `json:"request-scoped-errors,omitempty"`
	Headers                 *map[string]string   `json:"headers,omitempty"`
	Cloak                   *ProviderCloakPatch  `json:"cloak,omitempty"`
	ClearWeight             bool                 `json:"clearWeight,omitempty"`
	ClearDisableCooling     bool                 `json:"clearDisableCooling,omitempty"`
}
type ProviderCloakPatch struct {
	Mode        *string `json:"mode,omitempty"`
	StrictMode  *bool   `json:"strict-mode,omitempty"`
	CacheUserID *bool   `json:"cache-user-id,omitempty"`
}
type ProviderErrorRule struct {
	Status      int      `json:"status"`
	Match       []string `json:"match,omitempty"`
	MatchRegexr []string `json:"match-regexr,omitempty"`
	Action      string   `json:"action"`
}

type ServerMeta struct {
	Version       string                `json:"version"`
	Commit        string                `json:"commit"`
	BuildDate     string                `json:"buildDate"`
	LatestVersion string                `json:"latestVersion"`
	Capabilities  map[string]Capability `json:"capabilities"`
}
type RuntimeConfigSummary struct {
	Settings        map[string]any `json:"settings"`
	Routing         map[string]any `json:"routing"`
	QuotaExceeded   map[string]any `json:"quotaExceeded"`
	ProxyHostMasked string         `json:"proxyHostMasked"`
	PoolCounts      map[string]int `json:"poolCounts"`
	ClientKeyCount  int            `json:"clientKeyCount"`
}
type RecentRequest struct {
	Time    string `json:"time"`
	Success int64  `json:"success"`
	Failed  int64  `json:"failed"`
}
type IDTokenSummary struct {
	PlanType          string `json:"planType"`
	ChatGPTAccountID  string `json:"chatgptAccountId"`
	SubscriptionStart string `json:"subscriptionStart"`
	SubscriptionUntil string `json:"subscriptionUntil"`
}
type AuthFileEntry struct {
	ID                 string          `json:"id"`
	AuthIndex          string          `json:"authIndex"`
	Name               string          `json:"name"`
	Type               string          `json:"type"`
	Provider           string          `json:"provider"`
	Label              string          `json:"label"`
	Status             string          `json:"status"`
	StatusMessage      string          `json:"statusMessage"`
	Disabled           bool            `json:"disabled"`
	Unavailable        bool            `json:"unavailable"`
	RuntimeOnly        bool            `json:"runtimeOnly"`
	Source             string          `json:"source"`
	Size               int64           `json:"size"`
	Success            int64           `json:"success"`
	Failed             int64           `json:"failed"`
	RecentRequests     []RecentRequest `json:"recentRequests"`
	Quota              map[string]any  `json:"quota"`
	ModelQuotas        map[string]any  `json:"modelQuotas"`
	SupportsQuota      bool            `json:"supportsQuota"`
	QuotaProvider      string          `json:"quotaProvider"`
	Email              string          `json:"email"`
	ProjectID          string          `json:"projectId"`
	AccountType        string          `json:"accountType"`
	AccountMasked      string          `json:"accountMasked"`
	CreatedAt          string          `json:"createdAt"`
	ModTime            string          `json:"modTime"`
	UpdatedAt          string          `json:"updatedAt"`
	LastRefresh        string          `json:"lastRefresh"`
	NextRetryAfter     string          `json:"nextRetryAfter"`
	Priority           *int            `json:"priority"`
	Note               string          `json:"note"`
	Weight             *int64          `json:"weight"`
	Websockets         *bool           `json:"websockets"`
	RequestRetry       *int            `json:"requestRetry"`
	Cooldowns          any             `json:"cooldowns"`
	IDTokenSummary     *IDTokenSummary `json:"idTokenSummary"`
	MaskedRawJSON      string          `json:"maskedRawJson"`
	RedactedFieldCount int             `json:"redactedFieldCount"`
}
type AuthModel struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Type        string `json:"type"`
	OwnedBy     string `json:"ownedBy"`
}
type AuthFileModels struct {
	Name   string      `json:"name"`
	Models []AuthModel `json:"models"`
}
type ResourceRef struct {
	Pool         string `json:"pool"`
	Index        int    `json:"index"`
	MatchName    string `json:"matchName"`
	HasAuthIndex bool   `json:"hasAuthIndex"`
}
type ProviderModel struct {
	Name  string `json:"name"`
	Alias string `json:"alias"`
}
type ProviderEntry struct {
	Ref                     ResourceRef     `json:"ref"`
	Name                    string          `json:"name"`
	Prefix                  string          `json:"prefix"`
	BaseURL                 string          `json:"baseUrl"`
	ProxyHostMasked         string          `json:"proxyHostMasked"`
	Priority                int             `json:"priority"`
	Weight                  *int64          `json:"weight"`
	Disabled                bool            `json:"disabled"`
	Models                  []ProviderModel `json:"models"`
	ExcludedModels          []string        `json:"excludedModels"`
	DisableCooling          *bool           `json:"disableCooling"`
	RequestRetry            *int            `json:"requestRetry"`
	Websockets              bool            `json:"websockets"`
	AlphaSearch             bool            `json:"alphaSearch"`
	SupportPromptCacheKey   bool            `json:"supportPromptCacheKey"`
	FingerprintProfile      string          `json:"fingerprintProfile"`
	RebuildMidSystemMessage *bool           `json:"rebuildMidSystemMessage"`
	CloakSummary            map[string]any  `json:"cloakSummary"`
	HeaderKeys              []string        `json:"headerKeys"`
	KeyCount                int             `json:"keyCount"`
	KeyConfigured           bool            `json:"keyConfigured"`
	KeyHint                 string          `json:"keyHint"`
	PatchCapabilities       []string        `json:"patchCapabilities"`
	MaskedRawJSON           string          `json:"maskedRawJson"`
}
type ModelRouteHit struct {
	Ref      ResourceRef `json:"ref"`
	Model    string      `json:"model"`
	Alias    string      `json:"alias"`
	Priority int         `json:"priority"`
	Weight   *int64      `json:"weight"`
	Excluded bool        `json:"excluded"`
	Disabled bool        `json:"disabled"`
}
type KeyRef struct {
	Index      int    `json:"index"`
	Configured bool   `json:"configured"`
	Hint       string `json:"hint"`
}
type ClientAPIKeySummary struct {
	Count int      `json:"count"`
	Keys  []KeyRef `json:"keys"`
}
type APIKeyUsageEntry struct {
	Provider       string          `json:"provider"`
	BaseURL        string          `json:"baseUrl"`
	KeyHint        string          `json:"keyHint"`
	Success        int64           `json:"success"`
	Failed         int64           `json:"failed"`
	RecentRequests []RecentRequest `json:"recentRequests"`
}
type OAuthRulesSummary struct {
	ExcludedModels      map[string][]string         `json:"excludedModels"`
	ModelAlias          map[string][]OAuthAlias     `json:"modelAlias"`
	RequestScopedErrors map[string][]OAuthErrorRule `json:"requestScopedErrors"`
}
type OAuthAlias struct {
	Name  string `json:"name"`
	Alias string `json:"alias"`
	Fork  bool   `json:"fork"`
}
type OAuthErrorRule struct {
	Status      int      `json:"status"`
	Match       []string `json:"match"`
	MatchRegexr []string `json:"matchRegexr"`
	Action      string   `json:"action"`
}
type PluginEntry struct {
	ID               string           `json:"id"`
	Path             string           `json:"path"`
	Configured       bool             `json:"configured"`
	Registered       bool             `json:"registered"`
	Enabled          bool             `json:"enabled"`
	EffectiveEnabled bool             `json:"effectiveEnabled"`
	SupportsOAuth    bool             `json:"supportsOauth"`
	OAuthProvider    string           `json:"oauthProvider"`
	SupportsQuota    bool             `json:"supportsQuota"`
	QuotaProvider    string           `json:"quotaProvider"`
	Metadata         map[string]any   `json:"metadata"`
	ConfigFields     []map[string]any `json:"configFields"`
	Menus            []map[string]any `json:"menus"`
}
type PluginStoreEntry struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Description      string `json:"description"`
	Author           string `json:"author"`
	Version          string `json:"version"`
	Repository       string `json:"repository"`
	Installed        bool   `json:"installed"`
	InstalledVersion string `json:"installedVersion"`
	Enabled          bool   `json:"enabled"`
	UpdateAvailable  bool   `json:"updateAvailable"`
	MaskedRawJSON    string `json:"maskedRawJson"`
}
type LogsPage struct {
	NextCursor      string   `json:"nextCursor"`
	Lines           []string `json:"lines"`
	LineCount       int      `json:"lineCount"`
	LatestTimestamp int64    `json:"latestTimestamp"`
	CursorReset     bool     `json:"cursorReset"`
}
type ErrorLogFile struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}
type ErrorLogDiagnosis struct {
	RequestInfo  map[string]string `json:"requestInfo"`
	Headers      map[string]string `json:"headers"`
	Status       int               `json:"status"`
	ErrorSummary string            `json:"errorSummary"`
	Truncated    bool              `json:"truncated"`
}
