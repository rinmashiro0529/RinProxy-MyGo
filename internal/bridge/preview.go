package bridge

import (
	"context"
	"errors"
	"sync/atomic"

	"cpa-quota-mygo/internal/core/chat"
	"cpa-quota-mygo/internal/platform/preview"
	"github.com/egoist/mygo"
)

type PreviewCapabilities struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}
type PreviewOpen struct {
	ConversationID string         `json:"conversationId"`
	MessageID      string         `json:"messageId"`
	BlockIndex     int            `json:"blockIndex"`
	Mode           string         `json:"mode"`
	Theme          string         `json:"theme"`
	Bounds         preview.Bounds `json:"bounds"`
}
type artifactReader interface {
	ReadArtifact(string, string, int) (chat.ArtifactBlock, error)
}
type previewHost interface {
	Open(uintptr, string, string, string, string, string, preview.Bounds) (preview.State, error)
	Change(string, string, float64, preview.Bounds) (preview.State, error)
	Export(context.Context, func(string) (string, error)) error
	Close() error
	Watch() (preview.State, <-chan struct{}, <-chan struct{})
}
type PreviewService struct {
	caller       func(context.Context) uintptr
	reader       artifactReader
	host         previewHost
	save         func(string) (string, error)
	availability func() error
}

func NewPreviewService(r *chat.Orchestrator, h *preview.Manager, p *atomic.Pointer[mygo.Page], hwnd func() uintptr, save func(string) (string, error)) PreviewService {
	return PreviewService{mainAccess{page: p, handle: hwnd}.caller, r, h, save, preview.Availability}
}
func (s PreviewService) Capabilities(ctx context.Context) (PreviewCapabilities, error) {
	if s.caller(ctx) == 0 {
		return PreviewCapabilities{}, errCaller
	}
	if err := s.availability(); err != nil {
		return PreviewCapabilities{Reason: err.Error()}, nil
	}
	return PreviewCapabilities{Supported: true}, nil
}
func (s PreviewService) Open(ctx context.Context, req PreviewOpen) (preview.State, error) {
	w := s.caller(ctx)
	if w == 0 {
		return preview.State{}, errCaller
	}
	if err := s.availability(); err != nil {
		return preview.State{}, errors.Join(preview.ErrUnavailable, err)
	}
	b, err := s.reader.ReadArtifact(req.ConversationID, req.MessageID, req.BlockIndex)
	if err != nil {
		return preview.State{}, err
	}
	return s.host.Open(w, b.Kind, b.Title, b.Code, req.Mode, req.Theme, req.Bounds)
}
func (s PreviewService) change(ctx context.Context, action, val string, n float64, b preview.Bounds) (preview.State, error) {
	if s.caller(ctx) == 0 {
		return preview.State{}, errCaller
	}
	return s.host.Change(action, val, n, b)
}
func (s PreviewService) SetDockedBounds(ctx context.Context, b preview.Bounds) (preview.State, error) {
	return s.change(ctx, "bounds", "", 0, b)
}
func (s PreviewService) SetMode(ctx context.Context, v string) (preview.State, error) {
	return s.change(ctx, "mode", v, 0, preview.Bounds{})
}
func (s PreviewService) SetNetworkMode(ctx context.Context, v string) (preview.State, error) {
	return s.change(ctx, "network", v, 0, preview.Bounds{})
}
func (s PreviewService) SetViewport(ctx context.Context, v string) (preview.State, error) {
	return s.change(ctx, "viewport", v, 0, preview.Bounds{})
}
func (s PreviewService) SetZoom(ctx context.Context, v float64) (preview.State, error) {
	return s.change(ctx, "zoom", "", v, preview.Bounds{})
}
func (s PreviewService) SetTheme(ctx context.Context, v string) (preview.State, error) {
	return s.change(ctx, "theme", v, 0, preview.Bounds{})
}
func (s PreviewService) Reload(ctx context.Context) (preview.State, error) {
	return s.change(ctx, "reload", "", 0, preview.Bounds{})
}
func (s PreviewService) OpenDevTools(ctx context.Context) (preview.State, error) {
	return s.change(ctx, "devtools", "", 0, preview.Bounds{})
}
func (s PreviewService) Export(ctx context.Context) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return s.host.Export(ctx, s.save)
}
func (s PreviewService) Close(ctx context.Context) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return s.host.Close()
}
func (s PreviewService) GetState(ctx context.Context) (preview.State, error) {
	if s.caller(ctx) == 0 {
		return preview.State{}, errCaller
	}
	v, _, _ := s.host.Watch()
	return v, nil
}
func (s PreviewService) WatchState(ctx context.Context, out *mygo.Channel[preview.State]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, out, s.host.Watch)
}
