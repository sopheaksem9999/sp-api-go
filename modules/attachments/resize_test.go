package attachments_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeSize(t *testing.T, b []byte) (int, int) {
	t.Helper()
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

func TestResizeContainKeepsTheRatio(t *testing.T) {
	out, err := attachments.StdResizer{}.Resize(context.Background(), makePNG(t, 200, 100), attachments.ResizeSpec{Width: 50, Fit: "contain"})
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodeSize(t, out.Bytes); w != 50 || h != 25 || out.MIME != "image/png" {
		t.Fatalf("got %dx%d %s", w, h, out.MIME)
	}
}

func TestResizeCropFillsTheBox(t *testing.T) {
	out, err := attachments.StdResizer{}.Resize(context.Background(), makePNG(t, 200, 100), attachments.ResizeSpec{Width: 40, Height: 40, Fit: "crop", Format: "jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if w, h := decodeSize(t, out.Bytes); w != 40 || h != 40 || out.MIME != "image/jpeg" {
		t.Fatalf("got %dx%d %s", w, h, out.MIME)
	}
}

// bigHeaderPNG is a valid PNG header that declares a canvas of w x h pixels with
// no image data behind it: anything that decodes it first would try to allocate
// the canvas.
func bigHeaderPNG(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2
	chunk := append([]byte("IHDR"), ihdr...)
	_ = binary.Write(&b, binary.BigEndian, uint32(13))
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

func TestResizeRefusesAHugeCanvasBeforeDecoding(t *testing.T) {
	// 30000 x 30000 is 900 million pixels: decoding it would take gigabytes.
	_, err := attachments.StdResizer{MaxPixels: 25_000_000}.Resize(context.Background(), bigHeaderPNG(30000, 30000), attachments.ResizeSpec{Width: 100})
	if !errors.Is(err, attachments.ErrTooManyPixels) {
		t.Fatalf("err = %v, want ErrTooManyPixels from the header probe", err)
	}
}

func TestResizeRefusesWhatItCannotRead(t *testing.T) {
	_, err := attachments.StdResizer{}.Resize(context.Background(), []byte("RIFF\x00\x00\x00\x00WEBPVP8 "), attachments.ResizeSpec{Width: 10})
	if !errors.Is(err, attachments.ErrUnsupportedImage) {
		t.Fatalf("err = %v", err)
	}
}

// PHP encodes WebP (Intervention WebpEncoder; `webp` is the first default read
// format) and reads it. Go decodes with golang.org/x/image/webp and encodes
// lossless WebP in pure Go (nativewebp); PHP's encoder is lossy, so the bytes
// differ, the format and dimensions do not.
func TestResizeEncodesWebP(t *testing.T) {
	out, err := attachments.StdResizer{}.Resize(context.Background(), makePNG(t, 40, 20), attachments.ResizeSpec{Width: 20, Format: "webp"})
	if err != nil {
		t.Fatal(err)
	}
	if out.MIME != "image/webp" || !bytes.HasPrefix(out.Bytes, []byte("RIFF")) || !bytes.Contains(out.Bytes[:16], []byte("WEBP")) {
		t.Fatalf("mime %q, head %q", out.MIME, out.Bytes[:16])
	}
	if w, h := decodeSize(t, out.Bytes); w != 20 || h != 10 {
		t.Errorf("webp is %dx%d", w, h)
	}
}

func TestResizeReadsWebP(t *testing.T) {
	webpBytes, err := attachments.StdResizer{}.Resize(context.Background(), makePNG(t, 30, 30), attachments.ResizeSpec{Format: "webp"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := attachments.StdResizer{}.Resize(context.Background(), webpBytes.Bytes, attachments.ResizeSpec{Width: 15, Format: "png"})
	if err != nil {
		t.Fatal(err)
	}
	if out.MIME != "image/png" {
		t.Errorf("mime %q", out.MIME)
	}
	if w, h := decodeSize(t, out.Bytes); w != 15 || h != 15 {
		t.Errorf("png is %dx%d", w, h)
	}
	// no explicit format keeps the source's
	same, err := attachments.StdResizer{}.Resize(context.Background(), webpBytes.Bytes, attachments.ResizeSpec{Width: 10})
	if err != nil || same.MIME != "image/webp" {
		t.Fatalf("keep format: %v %v", same, err)
	}
}
