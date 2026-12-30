package main

import (
	"context"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/storage"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
)

var legacyPrefsMu sync.Mutex

type preferences struct {
	file   string
	bridge connection.SingleNodePreferencesBridge
}

func (p preferences) MigrateLegacy(
	ctx context.Context,
	store *storage.ChatStore,
	vault ports.SecretStore,
) (connection.MigrationResult, error) {
	legacyPrefsMu.Lock()
	defer legacyPrefsMu.Unlock()
	if p.file == "" {
		return connection.MigrationResult{Skipped: true}, nil
	}
	return connection.MigrateLegacyConnectionFile(ctx, p.file, store, vault)
}

func (p preferences) Load() (v ports.ConnectionPreferences, e error) {
	legacyPrefsMu.Lock()
	defer legacyPrefsMu.Unlock()
	if p.file != "" {
		f, err := os.Open(p.file)
		if os.IsNotExist(err) {
			if p.bridge != nil {
				return p.bridge.LegacyPreferencesSnapshot()
			}
			return v, nil
		}
		if err != nil {
			return v, ports.ErrStorageUnavailable
		}
		b, readErr := io.ReadAll(io.LimitReader(f, 65537))
		closeErr := f.Close()
		if readErr != nil || closeErr != nil || len(b) > 65536 || json.Unmarshal(b, &v) != nil {
			return v, ports.ErrStorageUnavailable
		}
		return v, nil
	}
	if p.bridge != nil {
		return p.bridge.LegacyPreferencesSnapshot()
	}
	return v, ports.ErrStorageUnavailable
}

func (p preferences) Save(v ports.ConnectionPreferences) error {
	legacyPrefsMu.Lock()
	defer legacyPrefsMu.Unlock()
	if p.bridge != nil {
		if p.file == "" {
			return p.bridge.SaveLegacyPreferences(v)
		}
		if _, err := os.Stat(p.file); os.IsNotExist(err) {
			return p.bridge.SaveLegacyPreferences(v)
		}
	}
	if p.file == "" {
		return ports.ErrStorageUnavailable
	}
	f, e := os.CreateTemp(filepath.Dir(p.file), "cpa-prefs-*")
	if e != nil {
		return ports.ErrStorageUnavailable
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(v)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil || ce != nil || os.Rename(f.Name(), p.file) != nil {
		return ports.ErrStorageUnavailable
	}
	return nil
}
