package passthrough

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
)

var (
	// ErrInvalidModelSpan indicates that [modelValStart, modelValEnd) is outside
	// the payload bounds or does not denote a non-empty JSON value span.
	ErrInvalidModelSpan = errors.New("invalid_model_span")
	// ErrNilReader indicates a nil io.ReaderAt or negative total length.
	ErrNilReader = errors.New("nil_reader_at")
)

// RewriteModelSpan performs zero-copy homogeneous model rewriting on raw bytes.
// Only the quoted JSON string span [modelValStart, modelValEnd) is replaced with
// strconv.Quote(targetModel). Prefix [0, modelValStart) and suffix [modelValEnd, len(raw))
// are streamed verbatim with zero mutation or reallocation.
//
// When targetModel is empty or raw[modelValStart:modelValEnd] already equals
// strconv.Quote(targetModel), the original payload is returned directly.
func RewriteModelSpan(raw []byte, modelValStart, modelValEnd int64, targetModel string) (io.Reader, int64, error) {
	totalLen := int64(len(raw))
	if targetModel == "" {
		return bytes.NewReader(raw), totalLen, nil
	}
	if modelValStart < 0 || modelValEnd <= modelValStart || modelValEnd > totalLen {
		return nil, 0, ErrInvalidModelSpan
	}

	quoted := strconv.Quote(targetModel)
	if string(raw[modelValStart:modelValEnd]) == quoted {
		return bytes.NewReader(raw), totalLen, nil
	}

	readers := make([]io.Reader, 0, 3)
	if modelValStart > 0 {
		readers = append(readers, bytes.NewReader(raw[:modelValStart]))
	}
	readers = append(readers, strings.NewReader(quoted))
	if modelValEnd < totalLen {
		readers = append(readers, bytes.NewReader(raw[modelValEnd:]))
	}

	newLen := totalLen - (modelValEnd - modelValStart) + int64(len(quoted))
	return io.MultiReader(readers...), newLen, nil
}

// RewriteModelSpanReaderAt performs zero-copy homogeneous model rewriting over
// an arbitrary io.ReaderAt (such as a pooled SlabBuffer) using segmented
// io.SectionReader and io.MultiReader streams.
func RewriteModelSpanReaderAt(src io.ReaderAt, totalLen, modelValStart, modelValEnd int64, targetModel string) (io.Reader, int64, error) {
	if src == nil || totalLen < 0 {
		return nil, 0, ErrNilReader
	}
	if targetModel == "" {
		return io.NewSectionReader(src, 0, totalLen), totalLen, nil
	}
	if modelValStart < 0 || modelValEnd <= modelValStart || modelValEnd > totalLen {
		return nil, 0, ErrInvalidModelSpan
	}

	quoted := strconv.Quote(targetModel)
	spanLen := modelValEnd - modelValStart
	if spanLen == int64(len(quoted)) {
		existing := make([]byte, spanLen)
		n, err := src.ReadAt(existing, modelValStart)
		if err != nil && (!errors.Is(err, io.EOF) || int64(n) != spanLen) {
			return nil, 0, err
		}
		if string(existing) == quoted {
			return io.NewSectionReader(src, 0, totalLen), totalLen, nil
		}
	}

	readers := make([]io.Reader, 0, 3)
	if modelValStart > 0 {
		readers = append(readers, io.NewSectionReader(src, 0, modelValStart))
	}
	readers = append(readers, strings.NewReader(quoted))
	if modelValEnd < totalLen {
		readers = append(readers, io.NewSectionReader(src, modelValEnd, totalLen-modelValEnd))
	}

	newLen := totalLen - spanLen + int64(len(quoted))
	return io.MultiReader(readers...), newLen, nil
}
