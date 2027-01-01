// Package imageutil provides image detection, decoding, and resizing helpers
// used to send images to vision-capable models. Images are resized to fit
// within model-friendly dimension and payload-size limits before being
// attached to a message or tool result.
package imageutil

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	// Register decoders so image.Decode handles each format. PNG and JPEG
	// register via the encoder imports above; GIF and WEBP need explicit
	// blank imports.
	_ "image/gif"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// maxDim is the maximum width or height in pixels a vision model takes.
	maxDim = 2000
	// maxBase64Bytes caps the base64-encoded payload at 4.5MB, leaving
	// headroom below Anthropic's 5MB hard limit on inline image content.
	maxBase64Bytes = 4.5 * 1024 * 1024
)

// supportedTypes maps file extensions to IANA media types for the image
// formats we can decode.
var supportedTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// SupportedType returns the media type for a file extension (including the
// leading dot) and whether it is a supported image format.
func SupportedType(ext string) (string, bool) {
	mt, ok := supportedTypes[strings.ToLower(ext)]
	return mt, ok
}

// base64Len returns the length of the base64 encoding of n bytes.
func base64Len(n int) int {
	return ((n + 2) / 3) * 4
}

// ResizeForModel decodes an image and returns bytes that fit within the model
// dimension and payload-size limits. The image type is determined from the
// decoded content, not a caller-supplied hint, so a mislabeled file is still
// handled correctly. It returns the (possibly re-encoded) bytes, their media
// type, and a short human-readable note describing the output dimensions. WEBP
// and oversized images are re-encoded to PNG or JPEG; images already within
// limits are returned unchanged.
func ResizeForModel(data []byte) (outData []byte, outMediaType, note string, err error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", fmt.Errorf("decoding image: %w", err)
	}
	bounds := img.Bounds()
	ow, oh := bounds.Dx(), bounds.Dy()

	// Fast path: within dimension and size limits and already an encodable
	// type. WEBP must be re-encoded because the standard library cannot
	// encode it.
	withinDims := ow <= maxDim && oh <= maxDim
	withinSize := base64Len(len(data)) <= maxBase64Bytes
	if withinDims && withinSize && format != "webp" {
		return data, "image/" + format, fmt.Sprintf("%dx%d", ow, oh), nil
	}

	tw, th := fitWithin(ow, oh, maxDim)
	for {
		resized := scale(img, tw, th)
		if out, outType, ok := encodeFitting(resized); ok {
			return out, outType, sizeNote(tw, th, ow, oh), nil
		}
		// Still too large at these dimensions: shrink and retry. Stop at a
		// small floor to avoid an infinite loop on pathological inputs.
		if tw <= 16 || th <= 16 {
			return nil, "", "", fmt.Errorf("image could not be encoded below the %d-byte inline limit", int(maxBase64Bytes))
		}
		tw = tw * 85 / 100
		th = th * 85 / 100
	}
}

// scale returns img resized to tw x th, or img unchanged when the target
// matches the source dimensions.
func scale(img image.Image, tw, th int) image.Image {
	bounds := img.Bounds()
	if tw == bounds.Dx() && th == bounds.Dy() {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, bounds, xdraw.Over, nil)
	return dst
}

// encodeFitting encodes img to the highest-fidelity format that fits within
// the payload-size limit: PNG first (lossless), then JPEG at descending
// quality. It returns the encoded bytes, their media type, and whether any
// candidate fit.
func encodeFitting(img image.Image) ([]byte, string, bool) {
	var pbuf bytes.Buffer
	if err := png.Encode(&pbuf, img); err == nil && base64Len(pbuf.Len()) <= maxBase64Bytes {
		return pbuf.Bytes(), "image/png", true
	}
	for _, q := range []int{90, 80, 70, 60, 50, 40} {
		var jbuf bytes.Buffer
		if err := jpeg.Encode(&jbuf, img, &jpeg.Options{Quality: q}); err == nil && base64Len(jbuf.Len()) <= maxBase64Bytes {
			return jbuf.Bytes(), "image/jpeg", true
		}
	}
	return nil, "", false
}

// fitWithin returns the largest dimensions that fit within an mxm box while
// preserving the aspect ratio of w x h.
func fitWithin(w, h, m int) (int, int) {
	if w <= m && h <= m {
		return w, h
	}
	if w >= h {
		nh := max(h*m/w, 1)
		return m, nh
	}
	nw := max(w*m/h, 1)
	return nw, m
}

// sizeNote describes the output dimensions, noting when a resize occurred.
func sizeNote(tw, th, ow, oh int) string {
	if tw == ow && th == oh {
		return fmt.Sprintf("%dx%d", tw, th)
	}
	return fmt.Sprintf("%dx%d (resized from %dx%d)", tw, th, ow, oh)
}

// LoadedImage is an image read from disk and prepared for a model.
type LoadedImage struct {
	Data      []byte
	MediaType string
	Filename  string
}

// DetectImagePaths scans a prompt for whitespace-separated tokens that resolve
// to existing image files, relative to workDir or absolute. A leading '@' (a
// common attach sigil) is tolerated. It returns the resolved absolute paths in
// order, de-duplicated, so a person can attach an image by naming its path in
// the message.
func DetectImagePaths(prompt, workDir string) []string {
	var paths []string
	seen := map[string]bool{}
	for tok := range strings.FieldsSeq(prompt) {
		tok = strings.Trim(tok, "\"'")
		tok = strings.TrimPrefix(tok, "@")
		if tok == "" {
			continue
		}
		if _, ok := SupportedType(filepath.Ext(tok)); !ok {
			continue
		}
		path := tok
		if !filepath.IsAbs(path) {
			path = filepath.Join(workDir, path)
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		paths = append(paths, path)
	}
	return paths
}

// LoadForModel reads an image file from disk and resizes it to fit model
// limits, returning it ready to attach to a message.
func LoadForModel(path string) (LoadedImage, error) {
	if _, ok := SupportedType(filepath.Ext(path)); !ok {
		return LoadedImage{}, fmt.Errorf("%s is not a supported image type", path)
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: reads an image path a person named in a prompt
	if err != nil {
		return LoadedImage{}, fmt.Errorf("reading image %s: %w", path, err)
	}
	out, outType, _, err := ResizeForModel(data)
	if err != nil {
		return LoadedImage{}, fmt.Errorf("preparing image %s: %w", path, err)
	}
	return LoadedImage{Data: out, MediaType: outType, Filename: filepath.Base(path)}, nil
}
