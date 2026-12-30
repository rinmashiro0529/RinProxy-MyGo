package app

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	desktopUUID  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	accountAlias = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errDeepLink  = errors.New("invalid_deep_link")
)

type DeepLinkResultDTO struct {
	Workspace string `json:"workspace"`
	AccountID string `json:"accountId"`
	SessionID string `json:"sessionId"`
}

// ParseDeepLink has no access to any command handler, transport or credentials.
func ParseDeepLink(raw string) (DeepLinkResultDTO, error) {
	var zero DeepLinkResultDTO
	q, ok := strings.CutPrefix(raw, "cpaquota://open?")
	if !ok || len(raw) > 512 || strings.ContainsAny(q, "#%+;") {
		return zero, errDeepLink
	}
	for _, part := range strings.Split(q, "&") {
		if part == "" {
			return zero, errDeepLink
		}
	}
	values, err := url.ParseQuery(q)
	if err != nil {
		return zero, errDeepLink
	}
	v := DeepLinkResultDTO{Workspace: values.Get("workspace")}
	switch v.Workspace {
	case "quotas", "usage", "chat", "accounts", "connection":
	default:
		return zero, errDeepLink
	}
	for k, vs := range values {
		if len(vs) != 1 {
			return zero, errDeepLink
		}
		switch k {
		case "workspace":
		case "accountId":
			if (v.Workspace != "quotas" && v.Workspace != "accounts") || !accountAlias.MatchString(vs[0]) {
				return zero, errDeepLink
			}
			v.AccountID = vs[0]
		default:
			return zero, errDeepLink
		}
	}
	return v, nil
}

type SharedProjectionDTO struct {
	AccountCount int    `json:"accountCount"`
	Label        string `json:"label"`
}
type NotificationResultDTO struct {
	Category        string `json:"category"`
	CorrelationUUID string `json:"correlationUuid"`
	Status          string `json:"status"`
}
type DesktopStateDTO struct {
	Seq                    string                 `json:"seq"`
	TrayAvailable          bool                   `json:"trayAvailable"`
	NotificationsAvailable bool                   `json:"notificationsAvailable"`
	NotificationPermission string                 `json:"notificationPermission"`
	SharingEnabled         bool                   `json:"sharingEnabled"`
	PrivacyShield          bool                   `json:"privacyShield"`
	SharedProjection       *SharedProjectionDTO   `json:"sharedProjection"`
	PendingNavigation      *DeepLinkResultDTO     `json:"pendingNavigation"`
	LastNotice             *NotificationResultDTO `json:"lastNotice"`
}

// The native notification adapter receives a validated value, never arbitrary
// renderer-supplied text. The UUID is correlation only, not a session command.
type LocalNotice struct{ id, body, route string }

func (n LocalNotice) ID() string            { return n.id }
func (LocalNotice) Title() string           { return "CPA Quota" }
func (n LocalNotice) Body() string          { return n.body }
func (n LocalNotice) NavigationURL() string { return n.route }

type NoticeSender func(context.Context, LocalNotice) string

type DesktopWorkspace struct {
	mu       sync.Mutex
	s        DesktopStateDTO
	change   chan struct{}
	accounts int
	seq      uint64
	send     NoticeSender
}

func NewDesktopWorkspace(send NoticeSender) *DesktopWorkspace {
	return &DesktopWorkspace{s: DesktopStateDTO{Seq: "1", NotificationPermission: "unavailable"}, seq: 1, change: make(chan struct{}), send: send}
}
func (d *DesktopWorkspace) changed() {
	d.seq++
	d.s.Seq = strconv.FormatUint(d.seq, 10)
	close(d.change)
	d.change = make(chan struct{})
}
func (d *DesktopWorkspace) Watch() (DesktopStateDTO, <-chan struct{}, <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.s, d.change, nil
}
func (d *DesktopWorkspace) SetAvailable(tray, notify bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.s.TrayAvailable = tray
	d.s.NotificationsAvailable = notify
	if !notify {
		d.s.NotificationPermission = "unavailable"
	} else if d.s.NotificationPermission == "unavailable" {
		d.s.NotificationPermission = "unknown"
	}
	d.changed()
}

// This process-local slot is the only shared projection; nothing is written to
// disk. Disabling and clearing it are one publication under the same lock.
func (d *DesktopWorkspace) SetSharing(enabled bool) DesktopStateDTO {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.s.SharingEnabled = enabled
	d.s.SharedProjection = nil
	if enabled {
		d.s.SharedProjection = &SharedProjectionDTO{d.accounts, "Accounts (identities hidden)"}
	}
	d.changed()
	return d.s
}
func (d *DesktopWorkspace) SetPrivacyShield(enabled bool) DesktopStateDTO {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.s.PrivacyShield = enabled
	d.changed()
	return d.s
}
func (d *DesktopWorkspace) PrivacyShield() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.s.PrivacyShield
}
func (d *DesktopWorkspace) UpdateAccountCount(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n == d.accounts {
		return
	}
	d.accounts = n
	if d.s.SharingEnabled {
		d.s.SharedProjection = &SharedProjectionDTO{n, "Accounts (identities hidden)"}
		d.changed()
	}
}
func (d *DesktopWorkspace) Navigate(raw string) (DeepLinkResultDTO, error) {
	v, e := ParseDeepLink(raw)
	if e != nil {
		return v, e
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.s.PendingNavigation = &v
	d.changed()
	return v, nil
}
func (d *DesktopWorkspace) Notify(ctx context.Context, category, id string) (NotificationResultDTO, error) {
	var r NotificationResultDTO
	if !desktopUUID.MatchString(id) {
		return r, errors.New("invalid_notification")
	}
	n := LocalNotice{id: id}
	switch category {
	case "quota":
		n.body = "Local quota summary updated."
		n.route = "cpaquota://open?workspace=quotas"
	default:
		return r, errors.New("invalid_notification")
	}
	d.mu.Lock()
	available := d.s.NotificationsAvailable
	d.mu.Unlock()
	r = NotificationResultDTO{category, id, "unavailable"}
	if available && d.send != nil {
		switch result := d.send(ctx, n); result {
		case "submitted", "notificationDenied":
			r.Status = result
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.s.NotificationsAvailable {
		if r.Status == "notificationDenied" {
			d.s.NotificationPermission = "denied"
		} else if r.Status == "submitted" {
			d.s.NotificationPermission = "unknown"
		}
	}
	d.s.LastNotice = &r
	d.changed()
	return r, nil
}
