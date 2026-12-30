package translator

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"cpa-quota-mygo/internal/core/ports"
)

// ContentBlockKind is the discriminator for CanonicalContentBlock.
type ContentBlockKind string

const (
	BlockText             ContentBlockKind = "text"
	BlockImageURL         ContentBlockKind = "image_url"
	BlockImageBase64      ContentBlockKind = "image_base64"
	BlockToolUse          ContentBlockKind = "tool_use"
	BlockToolResult       ContentBlockKind = "tool_result"
	BlockThinking         ContentBlockKind = "thinking"
	BlockRedactedThinking ContentBlockKind = "redacted_thinking"
	BlockEncryptedContent ContentBlockKind = "encrypted_content"
)

// CanonicalContentBlock is a discriminated-union content block shared across wire protocols.
type CanonicalContentBlock struct {
	Kind ContentBlockKind

	// BlockText
	Text string

	// BlockImageURL / BlockImageBase64
	ImageURL   string
	MediaType  string
	Base64Data string

	// BlockToolUse / BlockToolResult
	ToolCallID string
	ToolName   string
	ToolInput  json.RawMessage
	IsError    bool

	// BlockThinking
	ThinkingText      string
	ThinkingSignature string

	// BlockRedactedThinking
	RedactedData string

	// BlockEncryptedContent
	EncryptedContent string
}

// CanonicalMessage represents one normalized turn in a conversation.
type CanonicalMessage struct {
	Role   string // "system", "user", "assistant", "tool"
	Blocks []CanonicalContentBlock
}

// CanonicalTool describes a function/tool declaration.
type CanonicalTool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	Strict      bool
}

// ToolChoiceKind is the discriminator for CanonicalToolChoice.
type ToolChoiceKind string

const (
	ToolChoiceUnspecified ToolChoiceKind = ""
	ToolChoiceAuto        ToolChoiceKind = "auto"
	ToolChoiceNone        ToolChoiceKind = "none"
	ToolChoiceRequired    ToolChoiceKind = "required"
	ToolChoiceSpecific    ToolChoiceKind = "specific"
	ToolChoiceUnsupported ToolChoiceKind = "unsupported"
)

// CanonicalToolChoice captures tool selection constraints across protocols.
type CanonicalToolChoice struct {
	Kind                   ToolChoiceKind
	ToolName               string
	DisableParallelToolUse *bool
	Raw                    json.RawMessage
}

// StructuredConstraint captures JSON / schema output constraints.
type StructuredConstraint struct {
	Kind   string // "json_object", "json_schema", "custom"
	Name   string
	Schema json.RawMessage
	Strict bool
}

// CanonicalRequest is the lossless discriminated-union intermediate representation
// for cross-protocol translation.
type CanonicalRequest struct {
	SourceProtocol        ports.WireProtocol
	Model                 string
	Stream                bool
	System                []CanonicalContentBlock
	Messages              []CanonicalMessage
	Tools                 []CanonicalTool
	ToolChoice            *CanonicalToolChoice
	StructuredOutput      *StructuredConstraint
	Temperature           *float64
	TopP                  *float64
	MaxTokens             *int
	Stop                  []string
	PreviousResponseID    string
	HasEncryptedReasoning bool
	HasThinkingSignature  bool
	HasRedactedThinking   bool
	UnsupportedFeatures   []string
}

// CanonicalUsage normalizes token usage metrics across protocols.
type CanonicalUsage struct {
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

// CanonicalResponse represents a non-streaming assistant completion.
type CanonicalResponse struct {
	ID           string
	Model        string
	Role         string
	Blocks       []CanonicalContentBlock
	FinishReason string // "stop", "length", "tool_calls", "content_filter"
	Usage        CanonicalUsage
}

// StreamEventKind is the discriminator for CanonicalStreamEvent.
type StreamEventKind string

const (
	EventMessageStart  StreamEventKind = "message_start"
	EventTextDelta     StreamEventKind = "text_delta"
	EventThinkingDelta StreamEventKind = "thinking_delta"
	EventToolCallStart StreamEventKind = "tool_call_start"
	EventToolCallDelta StreamEventKind = "tool_call_delta"
	EventMessageDelta  StreamEventKind = "message_delta"
	EventMessageStop   StreamEventKind = "message_stop"
	EventError         StreamEventKind = "error"
)

// CanonicalStreamEvent is the discriminated-union streaming chunk representation.
type CanonicalStreamEvent struct {
	Kind          StreamEventKind
	ResponseID    string
	Model         string
	Index         int
	Text          string
	Thinking      string
	ToolCallID    string
	ToolName      string
	ToolArgsDelta string
	FinishReason  string
	Usage         *CanonicalUsage
	ErrorMessage  string
}

// UnsupportedConversionError maps non-lossless cross-protocol features to HTTP 422 unsupported_feature.
type UnsupportedConversionError struct {
	HTTPStatus     int
	Code           string
	SourceProtocol ports.WireProtocol
	TargetProtocol ports.WireProtocol
	Reason         string
	Features       []string
}

func newUnsupportedConversionError(src, dst ports.WireProtocol, reason string, features ...string) *UnsupportedConversionError {
	return &UnsupportedConversionError{
		HTTPStatus:     http.StatusUnprocessableEntity,
		Code:           "unsupported_feature",
		SourceProtocol: src,
		TargetProtocol: dst,
		Reason:         reason,
		Features:       append([]string(nil), features...),
	}
}

func (e *UnsupportedConversionError) Error() string {
	if e == nil {
		return ports.ErrUnsupportedConversion.Error()
	}
	feat := strings.Join(e.Features, ",")
	if feat != "" {
		return fmt.Sprintf("unsupported_feature (422) %s->%s [%s]: %s", e.SourceProtocol, e.TargetProtocol, feat, e.Reason)
	}
	return fmt.Sprintf("unsupported_feature (422) %s->%s: %s", e.SourceProtocol, e.TargetProtocol, e.Reason)
}

func (e *UnsupportedConversionError) Unwrap() error {
	return ports.ErrUnsupportedConversion
}

// StatusCode returns HTTP 422 Unprocessable Entity.
func (e *UnsupportedConversionError) StatusCode() int {
	if e == nil || e.HTTPStatus == 0 {
		return http.StatusUnprocessableEntity
	}
	return e.HTTPStatus
}

// IsUnsupportedConversion reports whether err unwraps to ports.ErrUnsupportedConversion.
func IsUnsupportedConversion(err error) bool {
	return errors.Is(err, ports.ErrUnsupportedConversion)
}
