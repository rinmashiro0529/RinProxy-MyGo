package ports

import "context"

// Only this in-process port transfers secret bytes. Consume transfers ownership.
type NativeSecretInput interface {
	Prompt(context.Context, uintptr, string) (SecretInputResult, error)
	Consume(uintptr, string, string) ([]byte, error)
}
type SecretInputResult struct {
	Cancelled bool   `json:"cancelled"`
	HandleID  string `json:"handleId"`
	Hint      string `json:"hint"`
}

// Saved is the restorable address. Pending lists bindings whose last write may
// have been interrupted. Neither contains keys. Save atomically replaces both.
type ConnectionPreferences struct {
	Saved   string   `json:"saved"`
	Pending []string `json:"pending"`
}
type PreferencesStore interface {
	Load() (ConnectionPreferences, error)
	Save(ConnectionPreferences) error
}
