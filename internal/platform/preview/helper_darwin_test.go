//go:build darwin && (amd64 || arm64)

package preview

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDarwinContentRulesAndHeadlessGate(t *testing.T) {
	if darwinOfflineRulesJSON != `[{"trigger":{"url-filter":".*"},"action":{"type":"block"}}]` {
		t.Fatalf("unexpected offline rules JSON: %s", darwinOfflineRulesJSON)
	}
	if got := darwinContentRulesJSON("offline", nil); got != darwinOfflineRulesJSON {
		t.Fatalf("offline mode returned %s", got)
	}

	cdnJSON := darwinContentRulesJSON("public-cdn", []string{"cpa.example"})
	var parsed []struct {
		Trigger struct {
			URLFilter string `json:"url-filter"`
		} `json:"trigger"`
		Action struct {
			Type string `json:"type"`
		} `json:"action"`
	}
	if err := json.Unmarshal([]byte(cdnJSON), &parsed); err != nil {
		t.Fatalf("invalid public-cdn content rules JSON: %v", err)
	}
	for _, r := range parsed {
		if r.Action.Type != "block" {
			t.Fatalf("expected block action, got %q", r.Action.Type)
		}
		if strings.Contains(r.Trigger.URLFilter, "|") || strings.Contains(r.Trigger.URLFilter, `\d`) {
			t.Fatalf("WebKit content rule regex contains unsupported syntax: %s", r.Trigger.URLFilter)
		}
	}

	t.Setenv("CPA_PREVIEW_HEADLESS_TEST", "1")
	if err := Availability(); err == nil || Supported() {
		t.Fatalf("expected headless gate to report unsupported cleanly, got err=%v", err)
	}
}
