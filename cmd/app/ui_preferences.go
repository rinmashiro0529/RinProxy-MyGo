package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/ports"
)

// Separate from connection preferences: only allowlisted cosmetic fields.
type uiPreferences struct{ file string }

const maxUIPreferences = 64 << 10

func (p uiPreferences) Load() (app.UIPreferences, error) {
	d := app.DefaultUIPreferences()
	if p.file == "" {
		return d, ports.ErrStorageUnavailable
	}
	f, e := os.Open(p.file)
	if os.IsNotExist(e) {
		return d, nil
	}
	if e != nil {
		return d, ports.ErrStorageUnavailable
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, maxUIPreferences+1))
	if e != nil || len(b) > maxUIPreferences {
		return d, ports.ErrStorageUnavailable
	}
	v, e := app.DecodeUIPreferences(b)
	if e != nil {
		return d, ports.ErrStorageUnavailable
	}
	return v, nil
}
func (p uiPreferences) Save(v app.UIPreferences) error {
	b, e := json.Marshal(v.Normalize())
	if p.file == "" || e != nil || len(b) > maxUIPreferences {
		return ports.ErrStorageUnavailable
	}
	f, e := os.CreateTemp(filepath.Dir(p.file), "cpa-ui-*")
	if e != nil {
		return ports.ErrStorageUnavailable
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil || ce != nil || os.Rename(f.Name(), p.file) != nil {
		return ports.ErrStorageUnavailable
	}
	return nil
}
