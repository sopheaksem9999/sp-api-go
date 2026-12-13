package attachments

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"

	"github.com/HugoSmits86/nativewebp"
	_ "golang.org/x/image/webp" // registers the WebP decoder with image.Decode
)

// Fit says how a resize treats the aspect ratio.
const (
	FitContain = "contain" // scale to fit inside the box, keeping the ratio
	FitCrop    = "crop"    // scale to cover the box, then cut the centre
)

// ResizeSpec is what a resize asks for. A zero Width or Height is free.
type ResizeSpec struct {
	Width, Height int
	Fit           string
	// Format is the output: jpg, png, gif or webp. "" keeps the source's format.
	Format string
}

// Resized is the encoded result.
type Resized struct {
	Bytes []byte
	MIME  string
}

var (
	// ErrTooManyPixels means the image is larger than the pixel cap. It is
	// found from the header alone: nothing is decoded.
	ErrTooManyPixels = errors.New("attachments: image has too many pixels")
	// ErrUnsupportedImage is an image the built-in resizer cannot read or write
	// (a format other than JPEG, PNG, GIF and WebP).
	ErrUnsupportedImage = errors.New("attachments: unsupported image format")
)

// ImageResizer resizes an image. Replace the default (Core.Resizer) to use a
// codec with more formats.
type ImageResizer interface {
	// Resize decodes src and returns it resized. It must refuse an image over
	// its pixel cap from the header, before decoding.
	Resize(ctx context.Context, src []byte, spec ResizeSpec) (*Resized, error)
}

// StdResizer is the pure Go resizer on image/jpeg, image/png, image/gif and
// WebP (decoded by golang.org/x/image/webp, encoded lossless by nativewebp).
// MaxPixels is checked on the header before any pixel is decoded, so a small
// file that declares a huge canvas never allocates it.
type StdResizer struct {
	MaxPixels int64 // 0: no cap
}

// Dimensions reads width, height and the format name from the header of an
// image without decoding it.
func Dimensions(src []byte) (w, h int, format string, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return 0, 0, "", ErrUnsupportedImage
	}
	return cfg.Width, cfg.Height, format, nil
}

// Resize implements ImageResizer.
func (r StdResizer) Resize(ctx context.Context, src []byte, spec ResizeSpec) (*Resized, error) {
	w, h, format, err := Dimensions(src)
	if err != nil {
		return nil, err
	}
	if w < 1 || h < 1 || (r.MaxPixels > 0 && int64(w)*int64(h) > r.MaxPixels) {
		return nil, ErrTooManyPixels
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, ErrUnsupportedImage
	}
	tw, th := target(w, h, spec)
	var out image.Image
	if spec.Fit == FitCrop && spec.Width > 0 && spec.Height > 0 {
		out = cover(img, spec.Width, spec.Height)
	} else {
		out = scale(img, tw, th)
	}
	if spec.Format != "" {
		format = spec.Format
	}
	var buf bytes.Buffer
	switch format {
	case "jpeg", "jpg":
		err = jpeg.Encode(&buf, flatten(out), &jpeg.Options{Quality: 85})
		return &Resized{Bytes: buf.Bytes(), MIME: "image/jpeg"}, err
	case "png":
		err = png.Encode(&buf, out)
		return &Resized{Bytes: buf.Bytes(), MIME: "image/png"}, err
	case "gif":
		err = gif.Encode(&buf, out, nil)
		return &Resized{Bytes: buf.Bytes(), MIME: "image/gif"}, err
	case "webp":
		err = nativewebp.Encode(&buf, out, nil)
		return &Resized{Bytes: buf.Bytes(), MIME: "image/webp"}, err
	}
	return nil, ErrUnsupportedImage
}

// target is the size that fits w x h inside the box, keeping the ratio.
func target(w, h int, s ResizeSpec) (int, int) {
	switch {
	case s.Width > 0 && s.Height > 0:
		rw, rh := float64(s.Width)/float64(w), float64(s.Height)/float64(h)
		f := min(rw, rh)
		return max(1, int(float64(w)*f+0.5)), max(1, int(float64(h)*f+0.5))
	case s.Width > 0:
		return s.Width, max(1, int(float64(h)*float64(s.Width)/float64(w)+0.5))
	case s.Height > 0:
		return max(1, int(float64(w)*float64(s.Height)/float64(h)+0.5)), s.Height
	}
	return w, h
}

// flatten puts the image on white: JPEG has no alpha.
func flatten(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, b, src, b.Min, draw.Over)
	return dst
}

// cover scales to fill w x h and cuts the centre.
func cover(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	f := max(float64(w)/float64(sw), float64(h)/float64(sh))
	sc := scale(src, max(w, int(float64(sw)*f+0.5)), max(h, int(float64(sh)*f+0.5)))
	sb := sc.Bounds()
	x0, y0 := (sb.Dx()-w)/2, (sb.Dy()-h)/2
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), sc, image.Pt(sb.Min.X+x0, sb.Min.Y+y0), draw.Src)
	return dst
}

// scale resamples to w x h: each target pixel averages the source pixels it
// covers when shrinking, and interpolates bilinearly when enlarging.
func scale(src image.Image, w, h int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xr, yr := float64(sw)/float64(w), float64(sh)/float64(h)
	at := func(x, y int) (r, g, bl, a float64) {
		x, y = min(max(x, 0), sw-1), min(max(y, 0), sh-1)
		cr, cg, cb, ca := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
		return float64(cr), float64(cg), float64(cb), float64(ca)
	}
	for y := range h {
		for x := range w {
			var r, g, bl, a float64
			if xr > 1 || yr > 1 {
				x0, x1 := int(float64(x)*xr), max(int(float64(x+1)*xr), int(float64(x)*xr)+1)
				y0, y1 := int(float64(y)*yr), max(int(float64(y+1)*yr), int(float64(y)*yr)+1)
				n := 0.0
				for yy := y0; yy < y1 && yy < sh; yy++ {
					for xx := x0; xx < x1 && xx < sw; xx++ {
						pr, pg, pb, pa := at(xx, yy)
						r, g, bl, a, n = r+pr, g+pg, bl+pb, a+pa, n+1
					}
				}
				if n > 0 {
					r, g, bl, a = r/n, g/n, bl/n, a/n
				}
			} else {
				fx, fy := (float64(x)+0.5)*xr-0.5, (float64(y)+0.5)*yr-0.5
				x0, y0 := int(fx), int(fy)
				if fx < 0 {
					x0 = -1
				}
				if fy < 0 {
					y0 = -1
				}
				tx, ty := fx-float64(x0), fy-float64(y0)
				for i, wgt := range [4]float64{(1 - tx) * (1 - ty), tx * (1 - ty), (1 - tx) * ty, tx * ty} {
					pr, pg, pb, pa := at(x0+i%2, y0+i/2)
					r, g, bl, a = r+pr*wgt, g+pg*wgt, bl+pb*wgt, a+pa*wgt
				}
			}
			// premultiplied 16 bit -> non-premultiplied 8 bit
			if a > 0 {
				dst.SetNRGBA(x, y, color.NRGBA{R: uint8(min(r/a*255+0.5, 255)), G: uint8(min(g/a*255+0.5, 255)), B: uint8(min(bl/a*255+0.5, 255)), A: uint8(a/257 + 0.5)})
			}
		}
	}
	return dst
}
