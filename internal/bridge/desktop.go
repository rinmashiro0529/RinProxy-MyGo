package bridge

import (
	"context"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/app"
	"github.com/egoist/mygo"
)

type DesktopService struct {
	mainAccess
	desktop    *app.DesktopWorkspace
	links      LinkActions
	confirming *atomic.Bool
}
type LinkActions struct {
	Confirm              func(app.ExternalLink) (bool, error)
	Open                 func(string) error
	SetContentProtection func(bool)
}
type LinkResult struct {
	Status string `json:"status"`
}

func (s DesktopService) OpenExternalLink(ctx context.Context, rawURL string) (LinkResult, error) {
	if s.caller(ctx) == 0 {
		return LinkResult{}, errCaller
	}
	link, e := app.ValidateExternalLink(rawURL)
	if e != nil {
		return LinkResult{"rejected"}, nil
	}
	if !s.confirming.CompareAndSwap(false, true) {
		return LinkResult{"busy"}, nil
	}
	defer s.confirming.Store(false)
	if s.links.Confirm == nil || s.links.Open == nil {
		return LinkResult{"failed"}, nil
	}
	ok, e := s.links.Confirm(link)
	if e != nil {
		return LinkResult{"failed"}, nil
	}
	if !ok || ctx.Err() != nil {
		return LinkResult{"cancelled"}, nil
	}
	if e = s.links.Open(link.URL); e != nil {
		return LinkResult{"failed"}, nil
	}
	return LinkResult{"opened"}, nil
}
func NewDesktopServiceWithLinks(d *app.DesktopWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr, l LinkActions) DesktopService {
	return DesktopService{mainAccess{page: p, handle: h}, d, l, new(atomic.Bool)}
}

func NewDesktopService(d *app.DesktopWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) DesktopService {
	return NewDesktopServiceWithLinks(d, p, h, LinkActions{})
}
func (s DesktopService) GetState(ctx context.Context) app.DesktopStateDTO {
	if s.caller(ctx) == 0 {
		return app.DesktopStateDTO{}
	}
	v, _, _ := s.desktop.Watch()
	return v
}
func (s DesktopService) SetSharingEnabled(ctx context.Context, enabled bool) (app.DesktopStateDTO, error) {
	if s.caller(ctx) == 0 {
		return app.DesktopStateDTO{}, errCaller
	}
	return s.desktop.SetSharing(enabled), nil
}
func (s DesktopService) SetPrivacyShield(ctx context.Context, enabled bool) (app.DesktopStateDTO, error) {
	if s.caller(ctx) == 0 {
		return app.DesktopStateDTO{}, errCaller
	}
	state := s.desktop.SetPrivacyShield(enabled)
	if s.links.SetContentProtection != nil {
		s.links.SetContentProtection(enabled)
	}
	return state, nil
}
func (s DesktopService) HandleDeepLink(ctx context.Context, rawURL string) (app.DeepLinkResultDTO, error) {
	if s.caller(ctx) == 0 {
		return app.DeepLinkResultDTO{}, errCaller
	}
	return s.desktop.Navigate(rawURL)
}
func (s DesktopService) SendTestNotification(ctx context.Context, category string, correlationUuid string) (app.NotificationResultDTO, error) {
	if s.caller(ctx) == 0 {
		return app.NotificationResultDTO{}, errCaller
	}
	return s.desktop.Notify(ctx, category, correlationUuid)
}
func (s DesktopService) Watch(ctx context.Context, ch *mygo.Channel[app.DesktopStateDTO]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, ch, s.desktop.Watch)
}
