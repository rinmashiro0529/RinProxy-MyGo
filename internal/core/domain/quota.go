package domain

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"
)

// ParseIdentityToken validates a single non-null wire identity; the inventory
// decoder distinguishes missing/null before calling and handles ID precedence.
func ParseIdentityToken(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if !json.Valid(raw) {
		return "", localError(InvalidResponse)
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s, nil
		}
	}
	n, e := strconv.ParseInt(string(raw), 10, 64)
	const max = 1<<53 - 1
	if e != nil || n < -max || n > max {
		return "", localError(InvalidResponse)
	}
	return strconv.FormatInt(n, 10), nil
}

type AccountIdentity struct{ ID, AuthIndex, Provider, CodexAccountID, ServerIdentifier string }
type QuotaWindow struct {
	ID, Title             string
	DurationSeconds       *int64
	UsedFraction          *float64
	ResetAt               *time.Time
	Allowed, LimitReached *bool
}
type QuotaMetric struct {
	ID, Label, Unit, Format, Currency string
	Value                             *float64
}
type QuotaCredits struct {
	HasCredits, Unlimited *bool
	Balance               *float64
}
type SnapshotSource string

const (
	Live    SnapshotSource = "live"
	Passive SnapshotSource = "passive"
)

type QuotaSnapshot struct {
	Source                SnapshotSource
	Plan                  string
	ObservedAt, FetchedAt *time.Time
	Windows               []QuotaWindow
	Metrics               []QuotaMetric
	Credits               *QuotaCredits
}
type QuotaAccountRecord struct {
	Identity                                   AccountIdentity
	DisplayName, Email, Status, Plan, Reader   string
	Disabled, Unavailable, SupportsPluginQuota bool
	Snapshot                                   *QuotaSnapshot
	LastError                                  *CPAError
}
type QuotaPhase string

const (
	Loading            QuotaPhase = "loading"
	Refreshing         QuotaPhase = "refreshing"
	Completed          QuotaPhase = "completed"
	Failed             QuotaPhase = "failed"
	OperationCancelled QuotaPhase = "cancelled"
)

type AccountSet map[string]struct{}
type QuotaOperation struct {
	ID                                             string
	Phase                                          QuotaPhase
	Planned, Processed, Succeeded, Failed, Skipped AccountSet
}
