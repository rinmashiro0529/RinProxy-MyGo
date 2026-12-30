package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

const (
	DefaultWebSearchMode      = "quick"
	DefaultWebSearchMaxRounds = 6
)

type WebSearchConfig struct {
	Revision                int64
	Mode                    string
	MaxRounds               int
	SearchChain, FetchChain []string
	UpdatedAt               int64
}

func (s *ChatStore) ReadWebSearchConfig(ctx context.Context) (WebSearchConfig, bool, error) {
	var cfg WebSearchConfig
	err := s.roTx(ctx, func(q sqlQueryer) error {
		var search, fetch string
		err := q.QueryRowContext(ctx, `SELECT revision,mode,max_rounds,search_chain_json,fetch_chain_json,updated_at FROM websearch_config WHERE id=1`).Scan(&cfg.Revision, &cfg.Mode, &cfg.MaxRounds, &search, &fetch, &cfg.UpdatedAt)
		if err != nil {
			return err
		}
		if err = json.Unmarshal([]byte(search), &cfg.SearchChain); err != nil {
			return err
		}
		return json.Unmarshal([]byte(fetch), &cfg.FetchChain)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return WebSearchConfig{Mode: DefaultWebSearchMode, MaxRounds: DefaultWebSearchMaxRounds}, false, nil
	}
	if err != nil {
		return WebSearchConfig{}, false, err
	}
	return cfg, true, nil
}

// providerChain preserves fallback order and never emits a JSON null chain.
func providerChain(ids []string) ([]string, error) {
	if len(ids) > 8 {
		return nil, ErrInvalid
	}
	chain := make([]string, 0, len(ids))
	seen := idSet{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if !seen.add(id) {
			return nil, ErrInvalid
		}
		chain = append(chain, id)
	}
	return chain, nil
}

// SaveWebSearchConfig treats revision zero as the initial insert; a stale draft
// never replaces a newer configuration. Neither operation writes library state.
func (s *ChatStore) SaveWebSearchConfig(ctx context.Context, cfg WebSearchConfig, expectedRevision int64) (WebSearchConfig, error) {
	if (cfg.Mode != "quick" && cfg.Mode != "agent") || cfg.MaxRounds < 1 || cfg.MaxRounds > 10 {
		return WebSearchConfig{}, ErrInvalid
	}
	var err error
	if cfg.SearchChain, err = providerChain(cfg.SearchChain); err != nil {
		return WebSearchConfig{}, err
	}
	if cfg.FetchChain, err = providerChain(cfg.FetchChain); err != nil {
		return WebSearchConfig{}, err
	}
	search, _ := json.Marshal(cfg.SearchChain)
	fetch, _ := json.Marshal(cfg.FetchChain)
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		cfg.UpdatedAt = now()
		if expectedRevision == 0 {
			cfg.Revision = 1
			_, err := tx.ExecContext(ctx, `INSERT INTO websearch_config(id,revision,mode,max_rounds,search_chain_json,fetch_chain_json,updated_at) VALUES(1,1,?,?,?,?,?)`, cfg.Mode, cfg.MaxRounds, string(search), string(fetch), cfg.UpdatedAt)
			return err
		}
		err := tx.QueryRowContext(ctx, `UPDATE websearch_config SET revision=revision+1,mode=?,max_rounds=?,search_chain_json=?,fetch_chain_json=?,updated_at=? WHERE id=1 AND revision=? RETURNING revision`, cfg.Mode, cfg.MaxRounds, string(search), string(fetch), cfg.UpdatedAt, expectedRevision).Scan(&cfg.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		return err
	})
	if err != nil {
		return WebSearchConfig{}, err
	}
	return cfg, nil
}
