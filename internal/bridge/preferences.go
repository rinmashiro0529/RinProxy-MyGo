package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

type PreferencesService struct {
	mainAccess
	store app.UIPreferenceStore
}

func NewPreferencesService(s app.UIPreferenceStore, p *atomic.Pointer[mygo.Page], h func() uintptr) PreferencesService {
	return PreferencesService{mainAccess{page: p, handle: h}, s}
}

// An unreadable, corrupt or oversized file is cosmetic: fall back to defaults.
// The next Save atomically replaces it.
func (s PreferencesService) Get(ctx context.Context) (app.UIPreferences, error) {
	if s.caller(ctx) == 0 {
		return app.UIPreferences{}, errCaller
	}
	v, e := s.store.Load()
	if e != nil {
		return app.DefaultUIPreferences(), nil
	}
	return v.Normalize(), nil
}
func (s PreferencesService) Save(ctx context.Context, preferences app.UIPreferences) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	if s.store.Save(preferences.Normalize()) != nil {
		return app.ErrPreferences
	}
	return nil
}
