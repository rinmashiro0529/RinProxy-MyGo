package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cpa-quota-mygo/internal/core/app"
)

func TestUIPreferencesRoundTripAndAllowlist(t *testing.T) {
	dir := t.TempDir()
	p := uiPreferences{filepath.Join(dir, "CPAQuota.ui.json")}
	conn := filepath.Join(dir, "CPAQuota.connection.json")
	if err := os.WriteFile(conn, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if v, e := p.Load(); e != nil || v != app.DefaultUIPreferences() {
		t.Fatal("missing file must yield defaults", v, e)
	}
	want := app.UIPreferences{ThemeMode: "dark", QuotaDisplayMode: "used", QuotaView: "cards", ChatSidebarOpen: false, MessageStyle: "flow", ReadingSerif: true, MessageFontSize: 16, UsageSamplingEnabled: false, ShowDiagnosticFields: true}
	if err := p.Save(want); err != nil {
		t.Fatal(err)
	}
	if got, e := p.Load(); e != nil || got != want {
		t.Fatal("lossy round trip", got, e)
	}
	if b, e := os.ReadFile(conn); e != nil || string(b) != "unrelated" {
		t.Fatal("changed connection preferences")
	}
	if err := p.Save(app.UIPreferences{ThemeMode: "neon", QuotaDisplayMode: "https://server.invalid", QuotaView: "grid", MessageStyle: "", MessageFontSize: 40}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p.file)
	var keys map[string]any
	if json.Unmarshal(raw, &keys) != nil || strings.Contains(string(raw), "server.invalid") {
		t.Fatal("invalid value persisted", string(raw))
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"chatSidebarOpen", "messageFontSize", "messageStyle", "quotaDisplayMode", "quotaView", "readingSerif", "showDiagnosticFields", "themeMode", "usageSamplingEnabled"}) {
		t.Fatal("unexpected persisted keys", names)
	}
	d := app.DefaultUIPreferences()
	if got, _ := p.Load(); got.ThemeMode != d.ThemeMode || got.QuotaDisplayMode != d.QuotaDisplayMode || got.QuotaView != d.QuotaView || got.MessageStyle != d.MessageStyle || got.MessageFontSize != d.MessageFontSize {
		t.Fatal("allowlist fallback", got)
	}
	mixed := `{"themeMode":"light","quotaView":"neon","messageFontSize":"14","readingSerif":true,"chatSidebarOpen":null,"usageSamplingEnabled":"no","ThemeMode":"dark","serverAddress":"https://server.invalid","managementKey":"x","extra":{"nested":[1]}}`
	if err := os.WriteFile(p.file, []byte(mixed), 0600); err != nil {
		t.Fatal(err)
	}
	got, e := p.Load()
	if e != nil || got.ThemeMode != "light" || got.QuotaView != d.QuotaView || got.MessageFontSize != d.MessageFontSize || !got.ReadingSerif || got.ChatSidebarOpen != d.ChatSidebarOpen || got.UsageSamplingEnabled != d.UsageSamplingEnabled {
		t.Fatal("field-wise fallback", got, e)
	}
	if err := p.Save(got); err != nil {
		t.Fatal(err)
	}
	if raw, _ = os.ReadFile(p.file); strings.Contains(string(raw), "server.invalid") || strings.Contains(string(raw), "managementKey") {
		t.Fatal("unknown field survived a save")
	}
}

func TestUIPreferencesCorruptOversizedAndUnavailable(t *testing.T) {
	dir := t.TempDir()
	p := uiPreferences{filepath.Join(dir, "CPAQuota.ui.json")}
	for _, bad := range []string{"", "{", "null", "[]", `"dark"`, "42", `{"themeMode":"dark"} trailing`} {
		if err := os.WriteFile(p.file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if v, e := p.Load(); e == nil || v != app.DefaultUIPreferences() {
			t.Fatalf("accepted corrupt file %q: %v", bad, v)
		}
		if b, _ := os.ReadFile(p.file); string(b) != bad {
			t.Fatal("load rewrote corrupt file")
		}
	}
	big := `{"themeMode":"dark","pad":"` + strings.Repeat("x", maxUIPreferences) + `"}`
	if err := os.WriteFile(p.file, []byte(big), 0600); err != nil {
		t.Fatal(err)
	}
	if v, e := p.Load(); e == nil || v != app.DefaultUIPreferences() {
		t.Fatal("accepted oversized file")
	}
	exact := `{"themeMode":"dark","pad":"` + strings.Repeat("x", maxUIPreferences-len(`{"themeMode":"dark","pad":""}`)) + `"}`
	if err := os.WriteFile(p.file, []byte(exact), 0600); err != nil {
		t.Fatal(err)
	}
	if v, e := p.Load(); e != nil || v.ThemeMode != "dark" {
		t.Fatal("rejected file at the size cap", len(exact), e)
	}
	if err := p.Save(app.DefaultUIPreferences()); err != nil {
		t.Fatal("save must replace a bad file", err)
	}
	none := uiPreferences{}
	if _, e := none.Load(); e == nil {
		t.Fatal("no config dir must be unavailable")
	}
	if none.Save(app.DefaultUIPreferences()) == nil {
		t.Fatal("saved without a path")
	}
	missingDir := uiPreferences{filepath.Join(dir, "absent", "CPAQuota.ui.json")}
	if missingDir.Save(app.DefaultUIPreferences()) == nil {
		t.Fatal("saved into a missing directory")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "cpa-ui-") {
			t.Fatal("temporary file left behind", e.Name())
		}
	}
}
