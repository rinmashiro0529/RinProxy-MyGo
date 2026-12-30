package scanner

import (
	"encoding/json/jsontext"
	"io"
	"strings"
	"sync"

	"cpa-quota-mygo/internal/core/ports"
)

const (
	topKeyModel uint8 = 1 << iota
	topKeyStream
	topKeyPrevRespID
	topKeyMessages
	topKeyInput
	topKeyContents
)

// TurnAnchor records shallow structural traits of a turn element inside the
// two-slot sliding tail window [2]TurnAnchor.
type TurnAnchor struct {
	Index            int
	Role             string
	ItemType         string
	HasThinkingSig   bool
	HasRedactedThink bool
	HasEncrypted     bool
	HasToolCall      bool
	HasToolResult    bool
}

// ScanResult holds the single-pass streaming admission & structural analysis
// result over an admitted SlabBuffer.
type ScanResult struct {
	Model                 string
	ModelValStart         int64
	ModelValEnd           int64
	Stream                bool
	HasStream             bool
	PreviousResponseID    string
	Protocol              ports.WireProtocol
	Continuation          ports.ContinuationKind
	HasThinkingSignature  bool
	HasRedactedThinking   bool
	HasEncryptedContent   bool
	HasPreviousResponseID bool
	HasToolContinuation   bool
	TailTurns             [2]TurnAnchor
	TurnCount             int
}

const maxPooledDecoderBodyBytes = 256 * 1024

var decoderPool = sync.Pool{
	New: func() any {
		return jsontext.NewDecoder(strings.NewReader(""), jsontext.AllowDuplicateNames(true))
	},
}

// ScanRequest performs a single-pass streaming scan of the JSON request body
// stored in slab using Go 1.27.3 encoding/json/jsontext without building a DOM.
func ScanRequest(slab *SlabBuffer) (ScanResult, error) {
	if slab == nil || slab.released || slab.Len() == 0 {
		return ScanResult{}, ErrInvalidJSON
	}

	rd := slab.Reader()
	var dec *jsontext.Decoder
	pooled := slab.Len() <= maxPooledDecoderBodyBytes
	if pooled {
		dec = decoderPool.Get().(*jsontext.Decoder)
		dec.Reset(rd, jsontext.AllowDuplicateNames(true))
		defer func() {
			dec.Reset(strings.NewReader(""), jsontext.AllowDuplicateNames(true))
			decoderPool.Put(dec)
		}()
	} else {
		dec = jsontext.NewDecoder(rd, jsontext.AllowDuplicateNames(true))
	}

	openTok, err := dec.ReadToken()
	if err != nil || openTok.Kind() != '{' {
		return ScanResult{}, ErrInvalidJSON
	}
	if dec.StackDepth() > MaxNestingDepth {
		return ScanResult{}, ErrComplexityLimit
	}

	var (
		res           ScanResult
		seenTop       uint8
		hasValidModel bool
		modelInvalid  bool
	)

	for {
		k := dec.PeekKind()
		if k == '}' {
			if _, err := dec.ReadToken(); err != nil {
				return ScanResult{}, ErrInvalidJSON
			}
			break
		}
		if k == 0 {
			_, _ = dec.ReadToken()
			return ScanResult{}, ErrInvalidJSON
		}

		keyTok, err := dec.ReadToken()
		if err != nil || keyTok.Kind() != '"' {
			return ScanResult{}, ErrInvalidJSON
		}

		switch keyTok.String() {
		case "model":
			if seenTop&topKeyModel != 0 {
				return ScanResult{}, ErrDuplicateKey
			}
			seenTop |= topKeyModel
			val, err := dec.ReadValue()
			if err != nil {
				return ScanResult{}, ErrInvalidJSON
			}
			end := dec.InputOffset()
			start := end - int64(len(val))
			if val.Kind() != '"' {
				modelInvalid = true
				continue
			}
			unquoted, err := jsontext.AppendUnquote(nil, val)
			if err != nil {
				return ScanResult{}, ErrInvalidJSON
			}
			if len(unquoted) == 0 {
				modelInvalid = true
				continue
			}
			res.Model = string(unquoted)
			res.ModelValStart = start
			res.ModelValEnd = end
			hasValidModel = true

		case "stream":
			if seenTop&topKeyStream != 0 {
				return ScanResult{}, ErrDuplicateKey
			}
			seenTop |= topKeyStream
			switch dec.PeekKind() {
			case 't', 'f':
				tok, err := dec.ReadToken()
				if err != nil {
					return ScanResult{}, ErrInvalidJSON
				}
				res.Stream = tok.Bool()
				res.HasStream = true
			default:
				if err := skipBounded(dec); err != nil {
					return ScanResult{}, err
				}
			}

		case "previous_response_id":
			if seenTop&topKeyPrevRespID != 0 {
				return ScanResult{}, ErrDuplicateKey
			}
			seenTop |= topKeyPrevRespID
			if res.Protocol == "" {
				res.Protocol = ports.ProtocolOpenAIResponses
			}
			if dec.PeekKind() == '"' {
				val, err := dec.ReadValue()
				if err != nil {
					return ScanResult{}, ErrInvalidJSON
				}
				unquoted, err := jsontext.AppendUnquote(nil, val)
				if err != nil {
					return ScanResult{}, ErrInvalidJSON
				}
				if len(unquoted) > 0 {
					res.PreviousResponseID = string(unquoted)
					res.HasPreviousResponseID = true
				}
			} else {
				if err := skipBounded(dec); err != nil {
					return ScanResult{}, err
				}
			}

		case "messages":
			if seenTop&topKeyMessages != 0 {
				return ScanResult{}, ErrDuplicateKey
			}
			seenTop |= topKeyMessages
			if res.Protocol == "" {
				res.Protocol = ports.ProtocolOpenAIChat
			}
			if err := scanTurnsContainer(dec, &res); err != nil {
				return ScanResult{}, err
			}

		case "input":
			if seenTop&topKeyInput != 0 {
				return ScanResult{}, ErrDuplicateKey
			}
			seenTop |= topKeyInput
			res.Protocol = ports.ProtocolOpenAIResponses
			if err := scanTurnsContainer(dec, &res); err != nil {
				return ScanResult{}, err
			}

		case "contents":
			if seenTop&topKeyContents != 0 {
				return ScanResult{}, ErrDuplicateKey
			}
			seenTop |= topKeyContents
			res.Protocol = ports.ProtocolGemini
			if err := scanTurnsContainer(dec, &res); err != nil {
				return ScanResult{}, err
			}

		default:
			if err := skipBounded(dec); err != nil {
				return ScanResult{}, err
			}
		}
	}

	// Ensure only RFC 8259 whitespace follows the root object up to EOF.
	if _, err := dec.ReadToken(); err != io.EOF {
		return ScanResult{}, ErrInvalidJSON
	}

	if !hasValidModel || modelInvalid {
		return ScanResult{}, ErrInvalidModel
	}

	if res.HasPreviousResponseID ||
		res.HasThinkingSignature ||
		res.HasRedactedThinking ||
		res.HasEncryptedContent ||
		res.HasToolContinuation {
		res.Continuation = ports.LockedContinuation
	} else {
		res.Continuation = ports.CleanTurnBoundary
	}

	return res, nil
}

func pushTurnAnchor(res *ScanResult, anchor TurnAnchor) {
	if res.TurnCount < 2 {
		res.TailTurns[res.TurnCount] = anchor
	} else {
		res.TailTurns[0] = res.TailTurns[1]
		res.TailTurns[1] = anchor
	}
	res.TurnCount++
}

func scanTurnsContainer(dec *jsontext.Decoder, res *ScanResult) error {
	switch dec.PeekKind() {
	case '[':
		if _, err := dec.ReadToken(); err != nil {
			return ErrInvalidJSON
		}
		if dec.StackDepth() > MaxNestingDepth {
			return ErrComplexityLimit
		}
		for idx := 0; dec.PeekKind() != ']'; idx++ {
			if dec.PeekKind() == 0 {
				_, _ = dec.ReadToken()
				return ErrInvalidJSON
			}
			anchor := TurnAnchor{Index: idx}
			if err := scanMessageNode(dec, &anchor, res, true, false); err != nil {
				return err
			}
			pushTurnAnchor(res, anchor)
		}
		if _, err := dec.ReadToken(); err != nil {
			return ErrInvalidJSON
		}
		return nil

	case '{':
		anchor := TurnAnchor{Index: 0}
		if err := scanMessageNode(dec, &anchor, res, true, false); err != nil {
			return err
		}
		pushTurnAnchor(res, anchor)
		return nil

	case '"':
		if err := dec.SkipValue(); err != nil {
			return ErrInvalidJSON
		}
		pushTurnAnchor(res, TurnAnchor{Index: 0, Role: "user"})
		return nil

	default:
		return skipBounded(dec)
	}
}

func scanMessageNode(dec *jsontext.Decoder, anchor *TurnAnchor, res *ScanResult, isElementRoot bool, parentKeyIsThinking bool) error {
	switch dec.PeekKind() {
	case '{':
		if _, err := dec.ReadToken(); err != nil {
			return ErrInvalidJSON
		}
		if dec.StackDepth() > MaxNestingDepth {
			return ErrComplexityLimit
		}

		hasThinkingContext := parentKeyIsThinking
		hasNonEmptySignature := false

		for {
			k := dec.PeekKind()
			if k == '}' {
				if _, err := dec.ReadToken(); err != nil {
					return ErrInvalidJSON
				}
				if hasThinkingContext && hasNonEmptySignature {
					anchor.HasThinkingSig = true
					res.HasThinkingSignature = true
				}
				return nil
			}
			if k == 0 {
				_, _ = dec.ReadToken()
				return ErrInvalidJSON
			}

			keyTok, err := dec.ReadToken()
			if err != nil || keyTok.Kind() != '"' {
				return ErrInvalidJSON
			}

			switch keyTok.String() {
			case "role":
				if dec.PeekKind() == '"' {
					valTok, err := dec.ReadToken()
					if err != nil {
						return ErrInvalidJSON
					}
					role := valTok.String()
					if isElementRoot {
						anchor.Role = strings.Clone(role)
					}
					if role == "tool" {
						anchor.HasToolResult = true
						res.HasToolContinuation = true
					}
				} else if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "type":
				if dec.PeekKind() == '"' {
					valTok, err := dec.ReadToken()
					if err != nil {
						return ErrInvalidJSON
					}
					typ := valTok.String()
					if isElementRoot {
						anchor.ItemType = strings.Clone(typ)
					}
					switch typ {
					case "thinking":
						hasThinkingContext = true
					case "redacted_thinking":
						anchor.HasRedactedThink = true
						res.HasRedactedThinking = true
					case "tool_result", "function_call_output":
						anchor.HasToolResult = true
						res.HasToolContinuation = true
					case "tool_use", "function_call":
						anchor.HasToolCall = true
						res.HasToolContinuation = true
					}
				} else if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "thinking":
				hasThinkingContext = true
				if dec.PeekKind() == '{' || dec.PeekKind() == '[' {
					if err := scanMessageNode(dec, anchor, res, false, true); err != nil {
						return err
					}
				} else {
					if err := dec.SkipValue(); err != nil {
						return ErrInvalidJSON
					}
				}

			case "signature":
				if dec.PeekKind() == '"' {
					nonEmpty, err := readStringIsNonEmpty(dec)
					if err != nil {
						return err
					}
					if nonEmpty {
						hasNonEmptySignature = true
					}
				} else if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "thoughtSignature", "thought_signature":
				if dec.PeekKind() == '"' {
					nonEmpty, err := readStringIsNonEmpty(dec)
					if err != nil {
						return err
					}
					if nonEmpty {
						anchor.HasThinkingSig = true
						res.HasThinkingSignature = true
					}
				} else if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "encrypted_content":
				if dec.PeekKind() == '"' {
					nonEmpty, err := readStringIsNonEmpty(dec)
					if err != nil {
						return err
					}
					if nonEmpty {
						anchor.HasEncrypted = true
						res.HasEncryptedContent = true
					}
				} else if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "tool_calls":
				if dec.PeekKind() == '[' {
					if _, err := dec.ReadToken(); err != nil {
						return ErrInvalidJSON
					}
					if dec.StackDepth() > MaxNestingDepth {
						return ErrComplexityLimit
					}
					if dec.PeekKind() != ']' && dec.PeekKind() != 0 {
						anchor.HasToolCall = true
						res.HasToolContinuation = true
					}
					for dec.PeekKind() != ']' {
						if dec.PeekKind() == 0 {
							_, _ = dec.ReadToken()
							return ErrInvalidJSON
						}
						if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
							return err
						}
					}
					if _, err := dec.ReadToken(); err != nil {
						return ErrInvalidJSON
					}
				} else if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "functionCall":
				if dec.PeekKind() == '{' {
					anchor.HasToolCall = true
					res.HasToolContinuation = true
				}
				if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			case "functionResponse":
				if dec.PeekKind() == '{' {
					anchor.HasToolResult = true
					res.HasToolContinuation = true
				}
				if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}

			default:
				if err := scanMessageNode(dec, anchor, res, false, false); err != nil {
					return err
				}
			}
		}

	case '[':
		if _, err := dec.ReadToken(); err != nil {
			return ErrInvalidJSON
		}
		if dec.StackDepth() > MaxNestingDepth {
			return ErrComplexityLimit
		}
		for dec.PeekKind() != ']' {
			if dec.PeekKind() == 0 {
				_, _ = dec.ReadToken()
				return ErrInvalidJSON
			}
			if err := scanMessageNode(dec, anchor, res, false, parentKeyIsThinking); err != nil {
				return err
			}
		}
		if _, err := dec.ReadToken(); err != nil {
			return ErrInvalidJSON
		}
		return nil

	default:
		if err := dec.SkipValue(); err != nil {
			return ErrInvalidJSON
		}
		return nil
	}
}

func readStringIsNonEmpty(dec *jsontext.Decoder) (bool, error) {
	val, err := dec.ReadValue()
	if err != nil {
		return false, ErrInvalidJSON
	}
	if val.Kind() != '"' {
		return false, nil
	}
	return len(val) > 2, nil
}

// skipBounded skips a single JSON value with zero object-tree allocation while
// enforcing MaxNestingDepth (128) across nested composite structures.
func skipBounded(dec *jsontext.Decoder) error {
	switch dec.PeekKind() {
	case '{', '[':
		baseDepth := dec.StackDepth()
		for {
			if _, err := dec.ReadToken(); err != nil {
				return ErrInvalidJSON
			}
			if dec.StackDepth() > MaxNestingDepth {
				return ErrComplexityLimit
			}
			if dec.StackDepth() <= baseDepth {
				return nil
			}
		}
	default:
		if err := dec.SkipValue(); err != nil {
			return ErrInvalidJSON
		}
		return nil
	}
}
