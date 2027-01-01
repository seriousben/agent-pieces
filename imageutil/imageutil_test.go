package imageutil

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestResizeForModelKeepsASmallImage(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	out, mediaType, note, err := ResizeForModel(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if mediaType != "image/png" || note != "8x8" || len(out) == 0 {
		t.Fatalf("got %q %q %d bytes", mediaType, note, len(out))
	}
}

func TestResizeForModelShrinksATallImage(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4000, 100))); err != nil {
		t.Fatal(err)
	}
	_, mediaType, note, err := ResizeForModel(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if mediaType != "image/png" || note != "2000x50 (resized from 4000x100)" {
		t.Fatalf("got %q %q", mediaType, note)
	}
}
