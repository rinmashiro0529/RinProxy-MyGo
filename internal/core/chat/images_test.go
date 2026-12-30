package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"strings"
	"testing"
)

func TestImageSanitization(t *testing.T) {
	var b bytes.Buffer
	if e := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 1800, 600)), nil); e != nil {
		t.Fatal(e)
	}
	raw := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 8, 'E', 'x', 'i', 'f', 0, 0}, b.Bytes()[2:]...)
	v, e := SanitizeImage(t.Context(), bytes.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	if v.Width != 1536 || v.Height != 512 {
		t.Fatal(v.Width, v.Height)
	}
	s, ok := strings.CutPrefix(v.Thumbnail, "data:image/jpeg;base64,")
	if !ok {
		t.Fatal("thumbnail MIME")
	}
	thumb, e := base64.StdEncoding.DecodeString(s)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct {
		data []byte
		edge int
	}{{v.JPEG, 1536}, {thumb, 256}} {
		if bytes.Contains(v.data, []byte{0xff, 0xe1}) || bytes.Contains(v.data, []byte("Exif")) {
			t.Fatal("metadata survived")
		}
		img, e := jpeg.Decode(bytes.NewReader(v.data))
		if e != nil || max(img.Bounds().Dx(), img.Bounds().Dy()) != v.edge {
			t.Fatal(e)
		}
	}
}
func TestImagesCancelWaitingForSlot(t *testing.T) {
	imageSlot <- struct{}{}
	defer func() { <-imageSlot }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := SanitizeImage(ctx, strings.NewReader("")); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
