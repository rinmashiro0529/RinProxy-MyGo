package app

import (
	"context"
	"cpa-quota-mygo/internal/core/connection"
	"cpa-quota-mygo/internal/core/domain"
	"cpa-quota-mygo/internal/core/ports"
	"cpa-quota-mygo/internal/core/quota"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"time"
)

type Workspace struct {
	Sessions       *connection.Manager
	input          ports.NativeSecretInput
	clock          ports.Clock
	mu             sync.Mutex
	session, store <-chan struct{}
	seq            uint64
}

func NewWorkspace(m *connection.Manager, i ports.NativeSecretInput, c ports.Clock) *Workspace {
	return &Workspace{Sessions: m, input: i, clock: c}
}
func (w *Workspace) Prompt(ctx context.Context, owner uintptr, address string) (ports.SecretInputResult, error) {
	s, e := domain.NewCPAServer(address)
	if e != nil {
		return ports.SecretInputResult{}, e
	}
	return w.input.Prompt(ctx, owner, s.Identifier())
}

type ConnectRequest struct {
	ServerAddress  string `json:"serverAddress"`
	SecretHandleID string `json:"secretHandleId"`
	Remember       bool   `json:"remember"`
}

func (w *Workspace) Connect(owner uintptr, r ConnectRequest) (connection.Receipt, error) {
	s, e := domain.NewCPAServer(r.ServerAddress)
	if e != nil {
		return connection.Receipt{}, e
	}
	b, e := w.input.Consume(owner, s.Identifier(), r.SecretHandleID)
	if e != nil {
		return connection.Receipt{}, e
	}
	return w.Sessions.Connect(s, b, r.Remember)
}

type ErrorDTO struct {
	Code    string `json:"code"`
	Scope   string `json:"scope"`
	Status  int    `json:"status"`
	RetryAt string `json:"retryAt"`
}

func failure(e *domain.CPAError) *ErrorDTO {
	if e == nil {
		return nil
	}
	return &ErrorDTO{e.Error(), string(e.Layer), e.StatusCode, stamp(e.RetryAt)}
}
func stamp(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

type WindowDTO struct {
	ID                string   `json:"id"`
	Title             string   `json:"title"`
	DurationSeconds   *string  `json:"durationSeconds"`
	UsedFraction      *float64 `json:"usedFraction"`
	RemainingFraction *float64 `json:"remainingFraction"`
	ResetAt           string   `json:"resetAt"`
	Allowed           *bool    `json:"allowed"`
	LimitReached      *bool    `json:"limitReached"`
}

func window(v *domain.QuotaWindow) *WindowDTO {
	if v == nil {
		return nil
	}
	d := &WindowDTO{ID: v.ID, Title: quota.MaskIdentifiers(v.Title), UsedFraction: v.UsedFraction, RemainingFraction: v.RemainingFraction(), ResetAt: stamp(v.ResetAt), Allowed: v.Allowed, LimitReached: v.LimitReached}
	if v.DurationSeconds != nil {
		s := strconv.FormatInt(*v.DurationSeconds, 10)
		d.DurationSeconds = &s
	}
	return d
}

type MetricDTO struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Unit     string   `json:"unit"`
	Format   string   `json:"format"`
	Currency string   `json:"currency"`
	Value    *float64 `json:"value"`
}
type CreditsDTO struct {
	HasCredits *bool    `json:"hasCredits"`
	Unlimited  *bool    `json:"unlimited"`
	Balance    *float64 `json:"balance"`
}
type AccountDetailDTO struct {
	AccountID   string      `json:"accountId"`
	DisplayName string      `json:"displayName"`
	Provider    string      `json:"provider"`
	Reader      string      `json:"reader"`
	Disabled    bool        `json:"disabled"`
	Unavailable bool        `json:"unavailable"`
	Plan        string      `json:"plan"`
	Source      string      `json:"source"`
	FetchedAt   string      `json:"fetchedAt"`
	ObservedAt  string      `json:"observedAt"`
	IsStale     bool        `json:"isStale"`
	FiveHour    *WindowDTO  `json:"fiveHour"`
	SevenDay    *WindowDTO  `json:"sevenDay"`
	Windows     []WindowDTO `json:"windows"`
	Metrics     []MetricDTO `json:"metrics"`
	Credits     *CreditsDTO `json:"credits"`
	LastError   *ErrorDTO   `json:"lastError"`
}
type QuotaOperationDTO struct {
	OperationID string `json:"operationId"`
	Phase       string `json:"phase"`
	Busy        bool   `json:"busy"`
	Planned     int    `json:"planned"`
	Processed   int    `json:"processed"`
	Succeeded   int    `json:"succeeded"`
	Failed      int    `json:"failed"`
	Skipped     int    `json:"skipped"`
}
type QuotaWorkspaceSnapshot struct {
	Epoch             string             `json:"epoch"`
	Seq               string             `json:"seq"`
	Loaded            bool               `json:"loaded"`
	Accounts          []AccountDetailDTO `json:"accounts"`
	Operation         QuotaOperationDTO  `json:"operation"`
	CapabilityWarning *ErrorDTO          `json:"capabilityWarning"`
	LastError         *ErrorDTO          `json:"lastError"`
}

func alias(epoch, id string) string {
	v := sha256.Sum256([]byte(epoch + "\x00" + id))
	return hex.EncodeToString(v[:16])
}
func account(epoch string, a domain.QuotaAccountRecord, now time.Time) AccountDetailDTO {
	d := quota.Diagnose(a)
	v := AccountDetailDTO{AccountID: alias(epoch, a.Identity.ID), DisplayName: d.DisplayName, Provider: d.Provider, Reader: d.Reader, Disabled: a.Disabled, Unavailable: a.Unavailable, Plan: quota.MaskIdentifiers(a.Plan), IsStale: true, Windows: []WindowDTO{}, Metrics: []MetricDTO{}, LastError: failure(a.LastError)}
	if s := a.Snapshot; s != nil {
		v.Source = string(s.Source)
		v.FetchedAt = stamp(s.FetchedAt)
		v.ObservedAt = stamp(s.ObservedAt)
		v.IsStale = s.IsStale(now)
		if s.Plan != "" {
			v.Plan = quota.MaskIdentifiers(s.Plan)
		}
		f, g := quota.HomeWindows(a.Identity.Provider, s)
		v.FiveHour = window(f)
		v.SevenDay = window(g)
		for _, x := range s.Windows {
			v.Windows = append(v.Windows, *window(&x))
		}
		for _, m := range s.Metrics {
			v.Metrics = append(v.Metrics, MetricDTO{m.ID, quota.MaskIdentifiers(m.Label), m.Unit, m.Format, m.Currency, m.Value})
		}
		if c := s.Credits; c != nil {
			v.Credits = &CreditsDTO{c.HasCredits, c.Unlimited, c.Balance}
		}
	}
	return v
}
func (w *Workspace) QuotaWatch() (QuotaWorkspaceSnapshot, <-chan struct{}, <-chan struct{}) {
	w.mu.Lock()
	ep, op, s, ch, sc := w.Sessions.Quota()
	if ch != w.session || sc != w.store {
		w.session = ch
		w.store = sc
		w.seq++
	}
	seq := strconv.FormatUint(w.seq, 10)
	w.mu.Unlock()
	o := s.Operation
	v := QuotaWorkspaceSnapshot{Epoch: ep, Seq: seq, Loaded: s.Loaded, Operation: QuotaOperationDTO{op, string(o.Phase), s.Busy, len(o.Planned), len(o.Processed), len(o.Succeeded), len(o.Failed), len(o.Skipped)}, Accounts: []AccountDetailDTO{}, CapabilityWarning: failure(s.CapabilityWarning), LastError: failure(s.LastError)}
	now := w.clock.NowUTC()
	for _, a := range s.Accounts {
		v.Accounts = append(v.Accounts, account(ep, a, now))
	}
	return v, ch, sc
}

var ErrAccount = errors.New("account_not_found")

func (w *Workspace) Refresh(force bool, id *string) (connection.Receipt, error) {
	ep, _, s, _, _ := w.Sessions.Quota()
	if id == nil {
		return w.Sessions.Refresh(ep, nil, force)
	}
	for _, a := range s.Accounts {
		if *id == alias(ep, a.Identity.ID) {
			return w.Sessions.Refresh(ep, &a.Identity.ID, force)
		}
	}
	return connection.Receipt{}, ErrAccount
}
func (w *Workspace) Detail(id string) (AccountDetailDTO, error) {
	ep, _, s, _, _ := w.Sessions.Quota()
	for _, a := range s.Accounts {
		if id == alias(ep, a.Identity.ID) {
			return account(ep, a, w.clock.NowUTC()), nil
		}
	}
	return AccountDetailDTO{}, ErrAccount
}

type DiagnosticDTO struct {
	AccountID   string    `json:"accountId"`
	DisplayName string    `json:"displayName"`
	Email       string    `json:"email"`
	Provider    string    `json:"provider"`
	Reader      string    `json:"reader"`
	Status      string    `json:"status"`
	IsStale     bool      `json:"isStale"`
	LastSuccess string    `json:"lastSuccess"`
	LastError   *ErrorDTO `json:"lastError"`
	StatusKind  string    `json:"statusKind"`
}
type DiagnosticsSnapshotDTO struct {
	Epoch    string          `json:"epoch"`
	Accounts []DiagnosticDTO `json:"accounts"`
}

func (w *Workspace) Diagnostics() DiagnosticsSnapshotDTO {
	ep, _, s, _, _ := w.Sessions.Quota()
	out := DiagnosticsSnapshotDTO{ep, []DiagnosticDTO{}}
	for _, a := range s.Accounts {
		d := quota.Diagnose(a)
		out.Accounts = append(out.Accounts, DiagnosticDTO{alias(ep, a.Identity.ID), d.DisplayName, d.Email, d.Provider, d.Reader, d.Status, a.Snapshot.IsStale(w.clock.NowUTC()), stamp(a.Snapshot.ObservationTime()), failure(a.LastError), d.StatusKind})
	}
	return out
}
