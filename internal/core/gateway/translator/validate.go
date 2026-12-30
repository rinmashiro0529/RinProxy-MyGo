package translator

import (
	"strings"

	"cpa-quota-mygo/internal/core/ports"
)

// ValidateConversion enforces the hard safety redlines before any heterogeneous
// protocol conversion or upstream invocation occurs. Any feature that cannot be
// represented losslessly in targetProtocol returns an *UnsupportedConversionError
// wrapping ports.ErrUnsupportedConversion (HTTP 422 unsupported_feature).
func ValidateConversion(req *CanonicalRequest, targetProtocol ports.WireProtocol, continuation ports.ContinuationKind) error {
	if req == nil {
		return newUnsupportedConversionError("", targetProtocol, "nil canonical request", "empty_request")
	}
	if !isKnownProtocol(req.SourceProtocol) || !isKnownProtocol(targetProtocol) {
		return newUnsupportedConversionError(req.SourceProtocol, targetProtocol, "unknown wire protocol", "unknown_protocol")
	}
	if req.SourceProtocol == targetProtocol {
		return nil
	}

	if continuation == ports.LockedContinuation {
		return newUnsupportedConversionError(
			req.SourceProtocol,
			targetProtocol,
			"locked stateful continuation cannot be translated across protocols",
			"locked_continuation",
		)
	}

	var reasons []string
	seen := make(map[string]struct{})
	addFeature := func(f string) {
		if f == "" {
			return
		}
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			reasons = append(reasons, f)
		}
	}

	if strings.TrimSpace(req.PreviousResponseID) != "" {
		addFeature("previous_response_id")
	}
	if req.HasThinkingSignature {
		addFeature("thinking.signature")
	}
	if req.HasRedactedThinking {
		addFeature("redacted_thinking")
	}
	if req.HasEncryptedReasoning {
		addFeature("encrypted_content")
	}
	for _, f := range req.UnsupportedFeatures {
		addFeature(f)
	}

	for _, msg := range req.Messages {
		for _, blk := range msg.Blocks {
			switch blk.Kind {
			case BlockThinking:
				if blk.ThinkingSignature != "" {
					addFeature("thinking.signature")
				}
			case BlockRedactedThinking:
				addFeature("redacted_thinking")
			case BlockEncryptedContent:
				addFeature("encrypted_content")
			case BlockImageURL:
				if targetProtocol == ports.ProtocolGemini && !strings.HasPrefix(strings.ToLower(blk.ImageURL), "data:") {
					addFeature("remote_image_url")
				}
			}
		}
	}

	if req.ToolChoice != nil {
		if req.ToolChoice.Kind == ToolChoiceUnsupported {
			addFeature("tool_choice")
		}
		if req.ToolChoice.DisableParallelToolUse != nil && *req.ToolChoice.DisableParallelToolUse {
			if targetProtocol == ports.ProtocolGemini {
				addFeature("disable_parallel_tool_use")
			}
		}
	}

	if req.StructuredOutput != nil {
		switch req.StructuredOutput.Kind {
		case "custom":
			addFeature("structured_output")
		case "json_object", "json_schema":
			if targetProtocol == ports.ProtocolAnthropic {
				addFeature("structured_output")
			} else if targetProtocol == ports.ProtocolGemini && req.StructuredOutput.Kind == "json_schema" && req.StructuredOutput.Strict {
				addFeature("strict_json_schema")
			}
		}
	}

	if len(reasons) > 0 {
		return newUnsupportedConversionError(
			req.SourceProtocol,
			targetProtocol,
			"payload contains features that cannot be losslessly mapped to target protocol",
			reasons...,
		)
	}
	return nil
}

func isKnownProtocol(p ports.WireProtocol) bool {
	switch p {
	case ports.ProtocolOpenAIChat,
		ports.ProtocolOpenAIResponses,
		ports.ProtocolAnthropic,
		ports.ProtocolGemini:
		return true
	default:
		return false
	}
}
