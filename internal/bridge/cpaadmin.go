package bridge

import (
	"context"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"cpa-quota-mygo/internal/core/app"
	"cpa-quota-mygo/internal/core/cpaadmin"
	"cpa-quota-mygo/internal/core/ports"
	"github.com/egoist/mygo"
)

type CPAAdminService struct {
	mainAccess
	ws *app.CPAAdminWorkspace
}

func NewCPAAdminService(ws *app.CPAAdminWorkspace, p *atomic.Pointer[mygo.Page], h func() uintptr) CPAAdminService {
	return CPAAdminService{mainAccess{page: p, handle: h}, ws}
}

func (s CPAAdminService) GetSnapshot(ctx context.Context) (app.CPAAdminSnapshot, error) {
	if s.caller(ctx) == 0 {
		return app.CPAAdminSnapshot{}, errCaller
	}
	return s.ws.Snapshot(), nil
}

func (s CPAAdminService) Watch(ctx context.Context, ch *mygo.Channel[app.CPAAdminEvent]) error {
	if s.caller(ctx) == 0 {
		return errCaller
	}
	return watchSnapshots(ctx, ch, func() (app.CPAAdminEvent, <-chan struct{}, <-chan struct{}) {
		event, changed := s.ws.Watch()
		return event, changed, nil
	})
}

func (s CPAAdminService) SetReadOnlyLock(ctx context.Context, locked bool) (app.CPAAdminSnapshot, error) {
	if s.caller(ctx) == 0 {
		return app.CPAAdminSnapshot{}, errCaller
	}
	return s.ws.SetReadOnlyLock(locked), nil
}

func (s CPAAdminService) RefreshOverview(ctx context.Context) (app.CPAAdminSnapshot, error) {
	if s.caller(ctx) == 0 {
		return app.CPAAdminSnapshot{}, errCaller
	}
	return s.ws.RefreshOverview(ctx)
}

func (s CPAAdminService) RefreshSection(ctx context.Context, section string) (app.CPAAdminSnapshot, error) {
	if s.caller(ctx) == 0 {
		return app.CPAAdminSnapshot{}, errCaller
	}
	if !app.ValidCPAAdminSection(section) {
		return app.CPAAdminSnapshot{}, app.ErrInvalidCPAAdminArgument
	}
	return s.ws.RefreshSection(ctx, section)
}

func validAdminSegment(value string) bool {
	return len(value) > 0 && len(value) <= 255 && utf8.ValidString(value) && strings.TrimSpace(value) == value &&
		value != "." && value != ".." && !strings.ContainsAny(value, "/\\%?#:") && strings.IndexFunc(value, unicode.IsControl) < 0
}

func (s CPAAdminService) LoadAuthFileModels(ctx context.Context, name string) (cpaadmin.AuthFileModels, error) {
	if s.caller(ctx) == 0 {
		return cpaadmin.AuthFileModels{}, errCaller
	}
	if !validAdminSegment(name) {
		return cpaadmin.AuthFileModels{}, app.ErrInvalidCPAAdminArgument
	}
	return s.ws.LoadAuthFileModels(ctx, name)
}

func (s CPAAdminService) LoadPluginConfig(ctx context.Context, id string) (app.PluginConfigView, error) {
	if s.caller(ctx) == 0 {
		return app.PluginConfigView{}, errCaller
	}
	if !validAdminSegment(id) {
		return app.PluginConfigView{}, app.ErrInvalidCPAAdminArgument
	}
	return s.ws.LoadPluginConfig(ctx, id)
}

func (s CPAAdminService) LoadLogs(ctx context.Context, cursor string, after int64, limit int) (cpaadmin.LogsPage, error) {
	if s.caller(ctx) == 0 {
		return cpaadmin.LogsPage{}, errCaller
	}
	// Empty cursor requests the first page; nonempty cursors are URL-safe base64.
	if len(cursor) > 2048 || strings.IndexFunc(cursor, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '=')
	}) >= 0 || after < 0 || limit < 1 || limit > 2000 {
		return cpaadmin.LogsPage{}, app.ErrInvalidCPAAdminArgument
	}
	return s.ws.LoadLogs(ctx, cursor, after, limit)
}

func (s CPAAdminService) LoadErrorLog(ctx context.Context, name string) (cpaadmin.ErrorLogDiagnosis, error) {
	if s.caller(ctx) == 0 {
		return cpaadmin.ErrorLogDiagnosis{}, errCaller
	}
	if !validAdminSegment(name) {
		return cpaadmin.ErrorLogDiagnosis{}, app.ErrInvalidCPAAdminArgument
	}
	return s.ws.LoadErrorLog(ctx, name)
}

func (s CPAAdminService) LoadRequestLog(ctx context.Context, id string) (cpaadmin.ErrorLogDiagnosis, error) {
	if s.caller(ctx) == 0 {
		return cpaadmin.ErrorLogDiagnosis{}, errCaller
	}
	if !validAdminSegment(id) {
		return cpaadmin.ErrorLogDiagnosis{}, app.ErrInvalidCPAAdminArgument
	}
	return s.ws.LoadRequestLog(ctx, id)
}

func (s CPAAdminService) PromptConfirm(ctx context.Context, req app.ConfirmRequest) (app.ConfirmPromptResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.ConfirmPromptResult{}, errCaller
	}
	return s.ws.PromptConfirm(ctx, owner, req)
}

func (s CPAAdminService) PromptAdminSecret(ctx context.Context, target string) (ports.SecretInputResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return ports.SecretInputResult{}, errCaller
	}
	return s.ws.PromptAdminSecret(ctx, owner, target)
}

func (s CPAAdminService) SetAuthFileStatus(ctx context.Context, name, authIndex string, disabled bool) (app.WriteOutcome, error) {
	if s.caller(ctx) == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.SetAuthFileStatus(ctx, name, authIndex, disabled)
}

func (s CPAAdminService) PatchAuthFileFields(ctx context.Context, name string, patch cpaadmin.AuthFileFieldsPatch) (app.WriteOutcome, error) {
	if s.caller(ctx) == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.PatchAuthFileFields(ctx, name, patch)
}

func (s CPAAdminService) RefreshAuthFile(ctx context.Context, name, authIndex string, all bool, confirmHandleID string) (app.RefreshAuthResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.RefreshAuthResult{}, errCaller
	}
	return s.ws.RefreshAuthFile(ctx, owner, name, authIndex, all, confirmHandleID)
}

func (s CPAAdminService) ResetQuota(ctx context.Context, authIndex, pluginID, confirmHandleID string) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.ResetQuota(ctx, owner, authIndex, pluginID, confirmHandleID)
}

func (s CPAAdminService) UpdateRuntimeSetting(ctx context.Context, req app.RuntimeSettingUpdateRequest) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.UpdateRuntimeSetting(ctx, owner, req)
}

func (s CPAAdminService) PatchProvider(ctx context.Context, req app.ProviderPatchRequest) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.PatchProvider(ctx, owner, req)
}

func (s CPAAdminService) DeleteProvider(ctx context.Context, ref cpaadmin.ResourceRef, confirmHandleID string) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.DeleteProvider(ctx, owner, ref, confirmHandleID)
}

func (s CPAAdminService) AddClientAPIKey(ctx context.Context, secretHandleID, confirmHandleID string) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.AddClientAPIKey(ctx, owner, secretHandleID, confirmHandleID)
}

func (s CPAAdminService) ReplaceClientAPIKey(ctx context.Context, index int, secretHandleID, confirmHandleID string) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.ReplaceClientAPIKey(ctx, owner, index, secretHandleID, confirmHandleID)
}

func (s CPAAdminService) DeleteClientAPIKey(ctx context.Context, index int, confirmHandleID string) (app.WriteOutcome, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.DeleteClientAPIKey(ctx, owner, index, confirmHandleID)
}

func (s CPAAdminService) ClearLogs(ctx context.Context, confirmHandleID string) (app.ClearLogsResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.ClearLogsResult{}, errCaller
	}
	return s.ws.ClearLogs(ctx, owner, confirmHandleID)
}

func (s CPAAdminService) DistributeCredentialByRef(ctx context.Context, req app.DistributeCredentialRefRequest) (app.DistributeCredentialResult, error) {
	owner := s.caller(ctx)
	if owner == 0 {
		return app.DistributeCredentialResult{}, errCaller
	}
	return s.ws.DistributeCredentialByRef(ctx, owner, req)
}

func (s CPAAdminService) ListDesiredChanges(ctx context.Context) ([]app.DesiredChangeDTO, error) {
	if s.caller(ctx) == 0 {
		return nil, errCaller
	}
	return s.ws.ListDesiredChanges(ctx)
}

func (s CPAAdminService) ReconcileRuntimeSettingChange(ctx context.Context, changeID string) (app.WriteOutcome, error) {
	if s.caller(ctx) == 0 {
		return app.WriteOutcome{}, errCaller
	}
	return s.ws.ReconcileRuntimeSettingChange(ctx, changeID)
}
