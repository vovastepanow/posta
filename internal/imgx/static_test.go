package imgx

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestValidateStatic(t *testing.T) {
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	for _, tc := range []struct {
		name string
		encode func(*bytes.Buffer) error
	}{
		{"jpeg", func(b *bytes.Buffer) error { return jpeg.Encode(b, img, nil) }},
		{"png", func(b *bytes.Buffer) error { return png.Encode(b, img) }},
		{"gif", func(b *bytes.Buffer) error { return gif.Encode(b, img, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := tc.encode(&b); err != nil {
				t.Fatal(err)
			}
			if err := ValidateStatic(b.Bytes()); err != nil {
				t.Fatal(err)
			}
			if ValidateStatic(b.Bytes()[:b.Len()-1]) == nil {
				t.Fatal("truncated container accepted")
			}
		})
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{img, img}, Delay: []int{1, 1}}); err != nil {
		t.Fatal(err)
	}
	if ValidateStatic(b.Bytes()) == nil {
		t.Fatal("multi-frame GIF accepted as static")
	}
	b.Reset()
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	// Insert an animation declaration at a real chunk boundary.
	chunk := []byte{0, 0, 0, 8, 'a', 'c', 'T', 'L', 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0}
	apng := append(append(append([]byte{}, raw[:33]...), chunk...), raw[33:]...)
	if ValidateStatic(apng) == nil {
		t.Fatal("APNG accepted as static")
	}
}

func TestStaticWebPAnimationMarker(t *testing.T) {
	raw := []byte{'R','I','F','F',22,0,0,0,'W','E','B','P','V','P','8','X',10,0,0,0,2,0,0,0,0,0,0,0,0,0}
	if staticWebP(raw) {
		t.Fatal("animated WebP accepted")
	}
}
