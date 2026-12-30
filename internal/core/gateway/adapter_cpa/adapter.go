package adapter_cpa

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"cpa-quota-mygo/internal/core/gateway/translator"
	"cpa-quota-mygo/internal/core/ports"
)

const defaultMaxReplayBufferBytes = 16 * 1024 * 1024

var _ ports.ExecutionAdapter = (*Adapter)(nil)

// Options customizes Core-level execution orchestration over ports.CPASDKDriver.
type Options struct {
	// TargetProtocol optionally resolves the upstream wire protocol for a model.
	// Returning empty or the same protocol as req.Protocol preserves homogeneous
	// raw passthrough with zero JSON re-encoding.
	TargetProtocol func(model string) ports.WireProtocol
	// ModelAlias optionally maps a requested model to an upstream model name when
	// performing heterogeneous translation.
	ModelAlias func(model string) string
	// ShouldRetryStatus decides whether an upstream HTTP status is retryable
	// prior to downstream response publication. Defaults to 429 and 500/502/503/504.
	ShouldRetryStatus func(statusCode int) bool
	// ShouldRetryError decides whether a pre-publish transport error is retryable.
	ShouldRetryError func(err error) bool
	// MaxReplayBufferBytes limits body buffering for replayable requests (default 16 MiB).
	MaxReplayBufferBytes int64
}

// Adapter implements ports.ExecutionAdapter in Core by delegating upstream
// transport strictly through the narrow ports.CPASDKDriver interface.
type Adapter struct {
	driver ports.CPASDKDriver
	opts   Options
}

// New constructs a Core ExecutionAdapter backed by driver.
func New(driver ports.CPASDKDriver, opts Options) *Adapter {
	if opts.ShouldRetryStatus == nil {
		opts.ShouldRetryStatus = defaultRetryableStatus
	}
	if opts.ShouldRetryError == nil {
		opts.ShouldRetryError = defaultRetryableError
	}
	if opts.MaxReplayBufferBytes <= 0 {
		opts.MaxReplayBufferBytes = defaultMaxReplayBufferBytes
	}
	return &Adapter{
		driver: driver,
		opts:   opts,
	}
}

func (a *Adapter) Name() string {
	if a == nil || a.driver == nil {
		return "adapter_cpa"
	}
	return a.driver.Name()
}

func (a *Adapter) Ready() bool {
	return a != nil && a.driver != nil && a.driver.Ready()
}

func (a *Adapter) Models(ctx context.Context) ([]string, error) {
	if !a.Ready() {
		return nil, ports.ErrDriverNotReady
	}
	return a.driver.Models(ctx)
}

func (a *Adapter) ReloadCredentials(ctx context.Context) error {
	if a == nil || a.driver == nil {
		return ports.ErrDriverNotReady
	}
	return a.driver.ReloadCredentials(ctx)
}

func (a *Adapter) Close() error {
	if a == nil || a.driver == nil {
		return nil
	}
	return a.driver.Close()
}

func (a *Adapter) Execute(
	ctx context.Context,
	req ports.GatewayExecuteRequest,
	budget *ports.RetryBudget,
	barrier *ports.PublishBarrier,
) (ports.GatewayExecuteResponse, error) {
	if !a.Ready() {
		return ports.GatewayExecuteResponse{}, ports.ErrDriverNotReady
	}
	if barrier != nil && barrier.Published() {
		return ports.GatewayExecuteResponse{}, ports.ErrReplayAfterPublish
	}

	targetProto := req.Protocol
	if a.opts.TargetProtocol != nil {
		if resolved := a.opts.TargetProtocol(req.Model); resolved != "" {
			targetProto = resolved
		}
	}
	heterogeneous := targetProto != "" && req.Protocol != "" && targetProto != req.Protocol

	var bufferedBody []byte
	replayable := false
	if req.Body != nil {
		if heterogeneous || (budget != nil && budget.MaxAttempts() > 1) {
			data, err := readBounded(req.Body, a.opts.MaxReplayBufferBytes)
			if err != nil {
				return ports.GatewayExecuteResponse{}, err
			}
			bufferedBody = data
			replayable = true
		}
	} else {
		replayable = true
	}

	outReq := req
	if heterogeneous {
		targetModel := req.Model
		if a.opts.ModelAlias != nil {
			if alias := a.opts.ModelAlias(req.Model); alias != "" {
				targetModel = alias
			}
		}
		translatedBody, err := translator.TranslateRequest(translator.TranslateRequestOptions{
			SourceProtocol: req.Protocol,
			TargetProtocol: targetProto,
			Continuation:   req.Continuation,
			TargetModel:    targetModel,
			Body:           bufferedBody,
		})
		if err != nil {
			// Safety redline: never invoke driver or consume RetryBudget on 422.
			return ports.GatewayExecuteResponse{}, err
		}
		bufferedBody = translatedBody
		outReq.Protocol = targetProto
		if targetModel != "" {
			outReq.Model = targetModel
		}
		outReq.Path = defaultPathForProtocol(targetProto, outReq.Model, req.Streaming, req.Path)
		outReq.ContentLength = int64(len(bufferedBody))
	}

	var lastResp ports.GatewayExecuteResponse
	var lastErr error

	for {
		if barrier != nil && barrier.Published() {
			return ports.GatewayExecuteResponse{}, ports.ErrReplayAfterPublish
		}
		if budget != nil && budget.Remaining() <= 0 {
			if lastErr != nil {
				return ports.GatewayExecuteResponse{}, lastErr
			}
			if lastResp.StatusCode != 0 {
				return lastResp, nil
			}
			return ports.GatewayExecuteResponse{}, ports.ErrRetryBudgetExhausted
		}

		attemptReq := outReq
		if replayable && bufferedBody != nil {
			attemptReq.Body = bytes.NewReader(bufferedBody)
			attemptReq.ContentLength = int64(len(bufferedBody))
		}

		usedBefore := 0
		if budget != nil {
			usedBefore = budget.UsedAttempts()
		}

		resp, err := a.driver.Execute(ctx, attemptReq, budget, barrier)
		if err != nil {
			lastErr = err
			if !replayable || budget == nil || (barrier != nil && barrier.Published()) {
				return ports.GatewayExecuteResponse{}, err
			}
			if !a.opts.ShouldRetryError(err) || budget.Remaining() <= 0 || budget.UsedAttempts() <= usedBefore {
				return ports.GatewayExecuteResponse{}, err
			}
			continue
		}

		if a.opts.ShouldRetryStatus(resp.StatusCode) &&
			replayable &&
			budget != nil &&
			(barrier == nil || !barrier.Published()) &&
			budget.Remaining() > 0 &&
			budget.UsedAttempts() > usedBefore {
			if resp.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
				_ = resp.Body.Close()
			}
			lastResp = resp
			lastErr = nil
			continue
		}

		if heterogeneous && resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.Body != nil {
			if req.Streaming {
				resp.Body = translator.TranslateSSEStream(targetProto, req.Protocol, resp.Body)
			} else {
				rawResp, readErr := readBounded(resp.Body, a.opts.MaxReplayBufferBytes)
				_ = resp.Body.Close()
				if readErr != nil {
					return ports.GatewayExecuteResponse{}, readErr
				}
				translatedResp, transErr := translator.TranslateResponse(targetProto, req.Protocol, rawResp)
				if transErr != nil {
					return ports.GatewayExecuteResponse{}, transErr
				}
				resp.Body = io.NopCloser(bytes.NewReader(translatedResp))
			}
		}
		return resp, nil
	}
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("request body exceeds replay buffer limit (%d bytes)", limit)
	}
	return data, nil
}

func defaultRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func defaultRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ports.ErrRetryBudgetExhausted) ||
		errors.Is(err, ports.ErrReplayAfterPublish) ||
		errors.Is(err, ports.ErrDriverNotReady) ||
		errors.Is(err, ports.ErrUnsupportedConversion) {
		return false
	}
	return true
}

func defaultPathForProtocol(proto ports.WireProtocol, model string, streaming bool, fallback string) string {
	switch proto {
	case ports.ProtocolOpenAIChat:
		return "/v1/chat/completions"
	case ports.ProtocolOpenAIResponses:
		return "/v1/responses"
	case ports.ProtocolAnthropic:
		return "/v1/messages"
	case ports.ProtocolGemini:
		if model != "" {
			if streaming {
				return "/v1beta/models/" + model + ":streamGenerateContent"
			}
			return "/v1beta/models/" + model + ":generateContent"
		}
		return fallback
	default:
		return fallback
	}
}
