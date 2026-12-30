package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const MaxImageBytes = 20 << 20
const MaxImages = 4

var imageSlot = make(chan struct{}, 1)

type SanitizedImage struct {
	JPEG          []byte
	Thumbnail     string
	Width, Height int
}

type cancelReader struct {
	ctx context.Context
	io.Reader
}

func (r cancelReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(b)
}

// Read on the caller's goroutine so its file can be closed as soon as we
// return. The worker owns the buffered bytes and the slot until the actual
// codec finishes, even if the caller cancels during a CPU-bound resize.
func SanitizeImage(ctx context.Context, r io.Reader) (out SanitizedImage, err error) {
	select {
	case imageSlot <- struct{}{}:
	case <-ctx.Done():
		return out, ctx.Err()
	}
	data, e := io.ReadAll(io.LimitReader(cancelReader{ctx, r}, MaxImageBytes+1))
	if e != nil || ctx.Err() != nil || len(data) > MaxImageBytes {
		<-imageSlot
		switch {
		case ctx.Err() != nil:
			return out, ctx.Err()
		case e != nil:
			return out, errors.New("decodeFailed")
		default:
			return out, errors.New("tooLarge")
		}
	}
	type result struct {
		img SanitizedImage
		err error
	}
	done := make(chan result, 1)
	go func() { defer func() { <-imageSlot }(); img, err := decodeImage(ctx, data); done <- result{img, err} }()
	select {
	case <-ctx.Done():
		return out, ctx.Err()
	case v := <-done:
		return v.img, v.err
	}
}
func decodeImage(ctx context.Context, data []byte) (out SanitizedImage, err error) {
	switch http.DetectContentType(data) {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp":
	default:
		return out, errors.New("unsupportedType")
	}
	cfg, _, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil {
		return out, errors.New("decodeFailed")
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width) > 40_000_000/int64(cfg.Height) {
		return out, errors.New("dimensionsTooLarge")
	}
	img, _, e := image.Decode(cancelReader{ctx, bytes.NewReader(data)})
	if e != nil {
		return out, errors.New("decodeFailed")
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	img = fitImage(img, 1536)
	var full, thumb bytes.Buffer
	if e = jpeg.Encode(&full, img, &jpeg.Options{Quality: 80}); e != nil {
		return out, errors.New("decodeFailed")
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	if e = jpeg.Encode(&thumb, fitImage(img, 256), &jpeg.Options{Quality: 80}); e != nil {
		return out, errors.New("decodeFailed")
	}
	if e = ctx.Err(); e != nil {
		return out, e
	}
	return SanitizedImage{full.Bytes(), "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(thumb.Bytes()), img.Bounds().Dx(), img.Bounds().Dy()}, nil
}
func fitImage(src image.Image, n int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	edge := max(w, h)
	if edge <= n {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(int64(w)*int64(n)/int64(edge))), max(1, int(int64(h)*int64(n)/int64(edge)))))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	return dst
}

// ImageUse is supplied by the host for this authenticated IPC call. A nil
// commit checks a batch without consuming it (confirmation preflight).
type ImageUse func(conversation, epoch string, ids []string, commit func([][]byte) error) error
type imageUseKey struct{}

func WithImageUse(ctx context.Context, use ImageUse) context.Context {
	return context.WithValue(ctx, imageUseKey{}, use)
}
