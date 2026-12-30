package cpaadmin_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/transport"
)

const fixtureManagementKey = "CANARY_MANAGEMENT_REQUEST_KEY_TESTONLY_0001"
const fixtureAuthFileName = "codex-user@example.invalid.json"
const fixtureErrorLogName = "error-20261130-075959-req_synthetic0001.log"
const fixtureRequestLogID = "req_synthetic0001"

type cpaadminFixtureManifest struct {
	ManifestVersion int                         `json:"manifest_version"`
	SourceVersion   string                      `json:"source_version"`
	SourceCommitSHA string                      `json:"source_commit_sha"`
	Fixtures        []cpaadminFixtureFile       `json:"fixtures"`
	Canaries        []cpaadminFixtureCanaryInfo `json:"canaries"`
}

type cpaadminFixtureFile struct {
	Name      string   `json:"name"`
	SizeBytes int64    `json:"size_bytes"`
	SHA256    string   `json:"sha256"`
	Canaries  []string `json:"canaries"`
}

type cpaadminFixtureCanaryInfo struct {
	Value string   `json:"value"`
	Files []string `json:"files"`
}

type fixtureHTTPDoer struct {
	bodies map[string][]byte
	calls  map[string]int
}

func fixtureRoot() string {
	return filepath.Join("..", "..", "..", "testdata", "cpaadmin", "v1")
}

func loadFixtureManifest(t *testing.T) (cpaadminFixtureManifest, map[string][]byte, []string) {
	t.Helper()
	root := fixtureRoot()
	manifestPath := filepath.Join(root, "MANIFEST.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read MANIFEST.json: %v", err)
	}
	var manifest cpaadminFixtureManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse MANIFEST.json: %v", err)
	}
	if manifest.ManifestVersion != 1 {
		t.Errorf("manifest_version = %d, want 1", manifest.ManifestVersion)
	}
	if len(manifest.Fixtures) != 15 {
		t.Errorf("fixture count = %d, want 15", len(manifest.Fixtures))
	}
	if len(manifest.Canaries) != 27 {
		t.Errorf("canary count = %d, want 27", len(manifest.Canaries))
	}

	files := map[string][]byte{}
	for _, fixture := range manifest.Fixtures {
		if fixture.Name == "" || fixture.Name != filepath.Base(fixture.Name) {
			t.Errorf("unsafe fixture name %q", fixture.Name)
			continue
		}
		body, err := os.ReadFile(filepath.Join(root, fixture.Name))
		if err != nil {
			t.Errorf("read fixture %s: %v", fixture.Name, err)
			continue
		}
		if int64(len(body)) != fixture.SizeBytes {
			t.Errorf("fixture %s size = %d, want %d", fixture.Name, len(body), fixture.SizeBytes)
		}
		sum := sha256.Sum256(body)
		if got := hex.EncodeToString(sum[:]); got != fixture.SHA256 {
			t.Errorf("fixture %s sha256 = %s, want %s", fixture.Name, got, fixture.SHA256)
		}
		files[fixture.Name] = body
	}

	canaries := make([]string, 0, len(manifest.Canaries)+1)
	seen := map[string]bool{}
	for _, canary := range manifest.Canaries {
		if canary.Value == "" {
			t.Errorf("empty canary entry")
			continue
		}
		if seen[canary.Value] {
			t.Errorf("duplicate canary %q", canary.Value)
			continue
		}
		seen[canary.Value] = true
		canaries = append(canaries, canary.Value)
	}
	return manifest, files, canaries
}

func newFixtureHTTPDoer(files map[string][]byte) (*fixtureHTTPDoer, error) {
	required := []string{
		"config.json",
		"auth-files.json",
		"auth-files-models.json",
		"providers-claude.json",
		"providers-openai-compat.json",
		"providers-other.json",
		"api-keys.json",
		"api-key-usage.json",
		"oauth-rules.json",
		"plugins.json",
		"plugin-config-sample.json",
		"plugin-store.json",
		"logs.json",
		"error-logs-list.json",
		"error-log-sample.txt",
	}
	for _, name := range required {
		if len(files[name]) == 0 {
			return nil, fmt.Errorf("missing fixture bytes for %s", name)
		}
	}
	providersOther := files["providers-other.json"]
	oauthRules := files["oauth-rules.json"]
	bodies := map[string][]byte{
		"config":                                      files["config.json"],
		"credentials":                                 files["auth-files.json"],
		"credentials/models":                          files["auth-files-models.json"],
		"config/api-keys/claude":                      files["providers-claude.json"],
		"config/api-keys/openai-compatibility":        files["providers-openai-compat.json"],
		"config/api-keys/gemini":                      providersOther,
		"config/api-keys/interactions":                providersOther,
		"config/api-keys/codex":                       providersOther,
		"config/api-keys/xai":                         providersOther,
		"config/api-keys/meta":                        providersOther,
		"config/api-keys/vertex":                      providersOther,
		"config/access/api-keys":                      files["api-keys.json"],
		"observability/usage/api-keys":                files["api-key-usage.json"],
		"config/oauth/excluded-models":                oauthRules,
		"config/oauth/model-alias":                    oauthRules,
		"config/oauth/request-scoped-errors":          oauthRules,
		"plugins":                                     files["plugins.json"],
		"config/plugins/configs/freetier2api":         files["plugin-config-sample.json"],
		"plugins/store":                               files["plugin-store.json"],
		"observability/logs":                          files["logs.json"],
		"observability/logs/errors":                   files["error-logs-list.json"],
		"observability/logs/errors/" + fixtureErrorLogName:   files["error-log-sample.txt"],
		"observability/logs/requests/" + fixtureRequestLogID: files["error-log-sample.txt"],
	}
	return &fixtureHTTPDoer{bodies: bodies, calls: map[string]int{}}, nil
}

func (d *fixtureHTTPDoer) Do(req *http.Request, layer domain.Layer) (ports.HTTPResponse, error) {
	if layer != domain.Management {
		return ports.HTTPResponse{}, fmt.Errorf("unexpected layer %q", layer)
	}
	if req.Method != http.MethodGet {
		return ports.HTTPResponse{}, fmt.Errorf("unexpected method %q", req.Method)
	}
	if req.URL.Scheme != "https" || req.URL.Host != "cpa.fixture.invalid" {
		return ports.HTTPResponse{}, fmt.Errorf("unexpected request URL host")
	}
	if req.Header.Get("Authorization") != "Bearer "+fixtureManagementKey {
		return ports.HTTPResponse{}, fmt.Errorf("management authorization header mismatch")
	}
	const prefix = "/v8/management/"
	if !strings.HasPrefix(req.URL.Path, prefix) {
		return ports.HTTPResponse{}, fmt.Errorf("unexpected management path %q", req.URL.Path)
	}
	route := strings.TrimPrefix(req.URL.Path, prefix)
	if route == "credentials/models" && req.URL.Query().Get("name") != fixtureAuthFileName {
		return ports.HTTPResponse{}, fmt.Errorf("credentials/models name query mismatch")
	}
	body, ok := d.bodies[route]
	if !ok {
		return ports.HTTPResponse{}, fmt.Errorf("no fixture for route %q", route)
	}
	d.calls[route]++
	header := http.Header{}
	header.Set("X-Cpa-Version", "v8.1.40")
	header.Set("X-Cpa-Commit", "8f22abcb")
	header.Set("X-Cpa-Build-Date", "2026-10-13T17:55:58Z")
	return ports.HTTPResponse{StatusCode: http.StatusOK, Header: header, Body: append([]byte(nil), body...)}, nil
}

func recordDTO[T any](t *testing.T, label string, value T, err error, canaries []string) {
	t.Helper()
	if err != nil {
		t.Errorf("%s returned error: %v", label, err)
	}
	serialized, marshalErr := json.Marshal(value)
	if marshalErr != nil {
		t.Errorf("%s JSON serialization failed: %v", label, marshalErr)
		return
	}
	for _, canary := range canaries {
		if cpaadmin.ContainsAnySecret(string(serialized), []string{canary}) {
			t.Errorf("%s leaked canary %q", label, canary)
		}
	}
}

func TestFixturesManifestIntegrity(t *testing.T) {
	loadFixtureManifest(t)
}

func TestFixturesContractAndCanaryRedaction(t *testing.T) {
	_, files, manifestCanaries := loadFixtureManifest(t)
	canaries := append([]string{}, manifestCanaries...)
	canaries = append(canaries, fixtureManagementKey)

	doer, err := newFixtureHTTPDoer(files)
	if err != nil {
		t.Fatalf("build fixture doer: %v", err)
	}
	server, err := domain.NewCPAServer("https://cpa.fixture.invalid")
	if err != nil {
		t.Fatalf("NewCPAServer: %v", err)
	}
	key, err := domain.NewManagementKey(fixtureManagementKey)
	if err != nil {
		t.Fatalf("NewManagementKey: %v", err)
	}
	ctx := t.Context()
	client := cpaadmin.NewClient(server, key, doer, transport.NewManagementCoordinator(nil), ctx, cpaadmin.WithLocalManaged(true))

	config, err := client.Config(ctx)
	recordDTO(t, "Config", config, err, canaries)
	if err == nil {
		if len(config.Settings) == 0 {
			t.Errorf("Config.Settings is empty")
		}
		if len(config.PoolCounts) != 8 {
			t.Errorf("Config.PoolCounts length = %d, want 8", len(config.PoolCounts))
		}
		if config.ClientKeyCount != 2 {
			t.Errorf("Config.ClientKeyCount = %d, want 2", config.ClientKeyCount)
		}
		if config.Routing["strategy"] != "round-robin" {
			t.Errorf("Config.Routing[strategy] = %v, want round-robin", config.Routing["strategy"])
		}
		if config.ProxyHostMasked != "proxy.example.invalid:1080" {
			t.Errorf("Config.ProxyHostMasked = %q, want proxy.example.invalid:1080", config.ProxyHostMasked)
		}
	}

	authFiles, err := client.AuthFiles(ctx)
	recordDTO(t, "AuthFiles", authFiles, err, canaries)
	if err == nil {
		if len(authFiles) != 4 {
			t.Errorf("AuthFiles length = %d, want 4", len(authFiles))
		}
		foundCooldowns := false
		foundIDTokenSummary := false
		for i, entry := range authFiles {
			if entry.MaskedRawJSON == "" {
				t.Errorf("AuthFiles[%d].MaskedRawJSON is empty", i)
			}
			if entry.ID == "antigravity-oauth-cooling" {
				foundCooldowns = true
				cooldowns, ok := entry.Cooldowns.([]any)
				if !ok || len(cooldowns) != 3 {
					t.Errorf("AuthFiles cooldown entry Cooldowns type/length = %T/%v, want []any length 3", entry.Cooldowns, entry.Cooldowns)
				}
			}
			if entry.ID == "codex-oauth-primary" {
				foundIDTokenSummary = true
				if entry.IDTokenSummary == nil || entry.IDTokenSummary.PlanType != "pro" {
					t.Errorf("AuthFiles codex entry IDTokenSummary = %#v, want plan type pro", entry.IDTokenSummary)
				}
			}
		}
		if !foundCooldowns {
			t.Errorf("AuthFiles missing antigravity-oauth-cooling entry")
		}
		if !foundIDTokenSummary {
			t.Errorf("AuthFiles missing codex-oauth-primary entry")
		}
	}

	models, err := client.AuthFileModels(ctx, fixtureAuthFileName)
	recordDTO(t, "AuthFileModels", models, err, canaries)
	if err == nil {
		if models.Name != fixtureAuthFileName {
			t.Errorf("AuthFileModels.Name = %q, want %q", models.Name, fixtureAuthFileName)
		}
		if len(models.Models) != 3 {
			t.Errorf("AuthFileModels model count = %d, want 3", len(models.Models))
		}
	}

	poolNames := []string{"gemini", "interactions", "claude", "openai-compatibility", "codex", "xai", "meta", "vertex"}
	allProviders := []cpaadmin.ProviderEntry{}
	providersByPool := map[string][]cpaadmin.ProviderEntry{}
	for _, pool := range poolNames {
		entries, err := client.Providers(ctx, pool)
		recordDTO(t, "Providers("+pool+")", entries, err, canaries)
		if err == nil {
			if len(entries) == 0 {
				t.Errorf("Providers(%s) returned no entries", pool)
			}
			providersByPool[pool] = entries
			allProviders = append(allProviders, entries...)
		}
	}
	if len(providersByPool["claude"]) == 0 {
		t.Errorf("Providers(claude) returned no entries")
	}
	if len(providersByPool["openai-compatibility"]) == 0 {
		t.Errorf("Providers(openai-compatibility) returned no entries")
	}
	if entries := providersByPool["openai-compatibility"]; len(entries) > 0 && entries[0].KeyCount != 2 {
		t.Errorf("Providers(openai-compatibility)[0].KeyCount = %d, want 2", entries[0].KeyCount)
	}
	routeIndex := cpaadmin.BuildModelRouteIndex(allProviders)
	recordDTO(t, "ModelRouteIndex", routeIndex, nil, canaries)
	if len(routeIndex) == 0 {
		t.Errorf("ModelRouteIndex is empty")
	}

	apiKeys, err := client.APIKeys(ctx)
	recordDTO(t, "APIKeys", apiKeys, err, canaries)
	if err == nil {
		if apiKeys.Count != 2 || len(apiKeys.Keys) != 2 {
			t.Errorf("APIKeys count/keys = %d/%d, want 2/2", apiKeys.Count, len(apiKeys.Keys))
		}
	}

	usage, err := client.APIKeyUsage(ctx)
	recordDTO(t, "APIKeyUsage", usage, err, canaries)
	if err == nil && len(usage) == 0 {
		t.Errorf("APIKeyUsage is empty")
	}

	oauthRules, err := client.OAuthRules(ctx)
	recordDTO(t, "OAuthRules", oauthRules, err, canaries)
	if err == nil {
		if len(oauthRules.ExcludedModels) == 0 {
			t.Errorf("OAuthRules.ExcludedModels is empty")
		}
		if len(oauthRules.ModelAlias) == 0 {
			t.Errorf("OAuthRules.ModelAlias is empty")
		}
		if len(oauthRules.RequestScopedErrors) == 0 {
			t.Errorf("OAuthRules.RequestScopedErrors is empty")
		}
	}

	plugins, err := client.Plugins(ctx)
	recordDTO(t, "Plugins", plugins, err, canaries)
	if err == nil && len(plugins) != 3 {
		t.Errorf("Plugins length = %d, want 3", len(plugins))
	}

	pluginConfig, redactedFields, err := client.PluginConfig(ctx, "freetier2api")
	recordDTO(t, "PluginConfig", pluginConfig, err, canaries)
	if err == nil {
		if pluginConfig == "" {
			t.Errorf("PluginConfig is empty")
		}
		if redactedFields == 0 {
			t.Errorf("PluginConfig redacted field count = 0, want positive")
		}
	}

	pluginStore, err := client.PluginStore(ctx)
	recordDTO(t, "PluginStore", pluginStore, err, canaries)
	if err == nil && len(pluginStore) != 3 {
		t.Errorf("PluginStore length = %d, want 3", len(pluginStore))
	}

	logs, err := client.Logs(ctx, "", 0, 200)
	recordDTO(t, "Logs", logs, err, canaries)
	if err == nil {
		if logs.LineCount != 3 || len(logs.Lines) != 3 {
			t.Errorf("Logs line count/lines = %d/%d, want 3/3", logs.LineCount, len(logs.Lines))
		}
		if logs.NextCursor == "" {
			t.Errorf("Logs.NextCursor is empty")
		}
	}

	errorLogs, err := client.ErrorLogs(ctx)
	recordDTO(t, "ErrorLogs", errorLogs, err, canaries)
	if err == nil {
		if len(errorLogs) != 2 {
			t.Errorf("ErrorLogs length = %d, want 2", len(errorLogs))
		} else if errorLogs[0].Name != fixtureErrorLogName {
			t.Errorf("ErrorLogs[0].Name = %q, want %q", errorLogs[0].Name, fixtureErrorLogName)
		}
	}

	errorLog, err := client.ErrorLog(ctx, fixtureErrorLogName)
	recordDTO(t, "ErrorLog", errorLog, err, canaries)
	if err == nil {
		assertFixtureDiagnosis(t, "ErrorLog", errorLog)
	}

	requestLog, err := client.RequestLog(ctx, fixtureRequestLogID)
	recordDTO(t, "RequestLog", requestLog, err, canaries)
	if err == nil {
		assertFixtureDiagnosis(t, "RequestLog", requestLog)
	}

	meta := client.Meta()
	recordDTO(t, "Meta", meta, nil, canaries)
	if meta.Version != "v8.1.40" || meta.Commit != "8f22abcb" || meta.BuildDate != "2026-10-13T17:55:58Z" {
		t.Errorf("Meta version/commit/buildDate = %q/%q/%q", meta.Version, meta.Commit, meta.BuildDate)
	}

	totalCalls := 0
	for _, count := range doer.calls {
		totalCalls += count
	}
	if len(doer.calls) != 23 || totalCalls != 23 {
		t.Errorf("fixture routes/calls = %d/%d, want 23/23; calls=%v", len(doer.calls), totalCalls, doer.calls)
	}
}

func assertFixtureDiagnosis(t *testing.T, label string, diagnosis cpaadmin.ErrorLogDiagnosis) {
	t.Helper()
	if diagnosis.RequestInfo["Version"] != "v7.3.12-3-plus" {
		t.Errorf("%s RequestInfo[Version] = %q, want v7.3.12-3-plus", label, diagnosis.RequestInfo["Version"])
	}
	if diagnosis.RequestInfo["URL"] != "/v1/chat/completions" {
		t.Errorf("%s RequestInfo[URL] = %q, want /v1/chat/completions", label, diagnosis.RequestInfo["URL"])
	}
	if diagnosis.RequestInfo["Method"] != "POST" {
		t.Errorf("%s RequestInfo[Method] = %q, want POST", label, diagnosis.RequestInfo["Method"])
	}
	if diagnosis.Status != 429 {
		t.Errorf("%s Status = %d, want 429", label, diagnosis.Status)
	}
	if len(diagnosis.Headers) == 0 {
		t.Errorf("%s Headers is empty", label)
	}
	if diagnosis.Truncated {
		t.Errorf("%s unexpectedly marked truncated", label)
	}
}
