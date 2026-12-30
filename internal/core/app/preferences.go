package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Cosmetic renderer choices only. Never add secrets, server addresses,
// account identities or anything that must survive a corrupt file.
type UIPreferences struct {
	ThemeMode            string `json:"themeMode"`
	QuotaDisplayMode     string `json:"quotaDisplayMode"`
	QuotaView            string `json:"quotaView"`
	ChatSidebarOpen      bool   `json:"chatSidebarOpen"`
	MessageStyle         string `json:"messageStyle"`
	ReadingSerif         bool   `json:"readingSerif"`
	MessageFontSize      int    `json:"messageFontSize"`
	UsageSamplingEnabled bool   `json:"usageSamplingEnabled"`
	ShowDiagnosticFields bool   `json:"showDiagnosticFields"`
}

type UIPreferenceStore interface {
	Load() (UIPreferences, error)
	Save(UIPreferences) error
}

var ErrPreferences = errors.New("preferencesUnavailable")

func DefaultUIPreferences() UIPreferences {
	return UIPreferences{ThemeMode: "system", QuotaDisplayMode: "remaining", QuotaView: "table", ChatSidebarOpen: true, MessageStyle: "bubbles", MessageFontSize: 15, UsageSamplingEnabled: true}
}

// Normalize replaces each value outside its allowlist with that field's default.
func (p UIPreferences) Normalize() UIPreferences {
	d := DefaultUIPreferences()
	oneOf := func(v *string, fallback string, allowed ...string) {
		if !slices.Contains(allowed, *v) {
			*v = fallback
		}
	}
	oneOf(&p.ThemeMode, d.ThemeMode, "system", "light", "dark")
	oneOf(&p.QuotaDisplayMode, d.QuotaDisplayMode, "remaining", "used")
	oneOf(&p.QuotaView, d.QuotaView, "cards", "table")
	oneOf(&p.MessageStyle, d.MessageStyle, "bubbles", "flow")
	if !slices.Contains([]int{14, 15, 16}, p.MessageFontSize) {
		p.MessageFontSize = d.MessageFontSize
	}
	return p
}

func pick[T any](raw map[string]json.RawMessage, key string, dst *T) {
	r, ok := raw[key]
	var v T
	if ok && !bytes.Equal(bytes.TrimSpace(r), []byte("null")) && json.Unmarshal(r, &v) == nil {
		*dst = v
	}
}

// DecodeUIPreferences requires a JSON object. Keys match exactly; unknown keys
// are ignored and a missing, null or mistyped value keeps its default.
func DecodeUIPreferences(b []byte) (UIPreferences, error) {
	v := DefaultUIPreferences()
	var raw map[string]json.RawMessage
	if json.Unmarshal(b, &raw) != nil || raw == nil {
		return v, ErrPreferences
	}
	pick(raw, "themeMode", &v.ThemeMode)
	pick(raw, "quotaDisplayMode", &v.QuotaDisplayMode)
	pick(raw, "quotaView", &v.QuotaView)
	pick(raw, "chatSidebarOpen", &v.ChatSidebarOpen)
	pick(raw, "messageStyle", &v.MessageStyle)
	pick(raw, "readingSerif", &v.ReadingSerif)
	pick(raw, "messageFontSize", &v.MessageFontSize)
	pick(raw, "usageSamplingEnabled", &v.UsageSamplingEnabled)
	pick(raw, "showDiagnosticFields", &v.ShowDiagnosticFields)
	return v.Normalize(), nil
}
