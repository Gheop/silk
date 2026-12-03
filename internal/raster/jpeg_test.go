package raster

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
)

func sameJPEGPixels(t *testing.T, a, b []byte) {
	t.Helper()
	ia, err := jpeg.Decode(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	ib, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("output does not decode: %v", err)
	}
	if ia.Bounds() != ib.Bounds() {
		t.Fatalf("bounds %v != %v", ia.Bounds(), ib.Bounds())
	}
	for y := ia.Bounds().Min.Y; y < ia.Bounds().Max.Y; y++ {
		for x := ia.Bounds().Min.X; x < ia.Bounds().Max.X; x++ {
			if ia.At(x, y) != ib.At(x, y) {
				t.Fatalf("pixel %d,%d: %v != %v", x, y, ia.At(x, y), ib.At(x, y))
			}
		}
	}
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestJPEGColorAndGray(t *testing.T) {
	rgb := image.NewRGBA(image.Rect(0, 0, 83, 47))
	gray := image.NewGray(image.Rect(0, 0, 83, 47))
	for y := range 47 {
		for x := range 83 {
			rgb.Set(x, y, color.RGBA{uint8(x * 3), uint8(y * 5), uint8(x ^ y), 255})
			gray.SetGray(x, y, color.Gray{uint8(x*y + x)})
		}
	}
	for name, img := range map[string]image.Image{"4:2:0 color": rgb, "gray": gray} {
		in := encodeJPEG(t, img)
		out, ok := OptimizeJPEG(in)
		if !ok || len(out) >= len(in) {
			t.Fatalf("%s: no gain: ok=%v %d -> %d", name, ok, len(in), len(out))
		}
		sameJPEGPixels(t, in, out)
		if again, ok := OptimizeJPEG(out); ok && len(again) < len(out) {
			t.Errorf("%s: second run still shrinks: %d -> %d", name, len(out), len(again))
		}
	}
}

func TestJPEGRestartIntervals(t *testing.T) {
	// jpegtran -restart 3: an RST marker every 3 MCUs.
	in, err := os.ReadFile("testdata/restart.jpg")
	if err != nil {
		t.Fatal(err)
	}
	out, ok := OptimizeJPEG(in)
	if !ok {
		t.Fatal("no gain")
	}
	if i := bytes.Index(in, []byte{0xFF, 0xDD, 0, 4}); i < 0 || !bytes.Contains(out, in[i:i+6]) {
		t.Error("DRI lost or changed")
	}
	sameJPEGPixels(t, in, out)
}

func TestJPEGMetadata(t *testing.T) {
	in := encodeJPEG(t, image.NewGray(image.Rect(0, 0, 16, 16)))
	seg := func(m byte, body string) []byte {
		n := len(body) + 2
		return append([]byte{0xFF, m, byte(n >> 8), byte(n)}, body...)
	}
	exif := seg(0xE1, "Exif\x00\x00orientation")
	icc := seg(0xE2, "ICC_PROFILE\x00\x01\x01fake")
	xmp := seg(0xE1, "http://ns.adobe.com/xap/1.0/\x00<x/>")
	com := seg(0xFE, "made with something")
	with := append(append([]byte{0xFF, 0xD8}, bytes.Join([][]byte{exif, icc, xmp, com}, nil)...), in[2:]...)
	out, ok := OptimizeJPEG(with)
	if !ok {
		t.Fatal("no gain")
	}
	if !bytes.Contains(out, exif) || !bytes.Contains(out, icc) {
		t.Error("EXIF or ICC dropped")
	}
	if bytes.Contains(out, []byte("xap/1.0")) || bytes.Contains(out, []byte("made with")) {
		t.Error("XMP or comment kept")
	}
	sameJPEGPixels(t, with, out)
}

func TestJPEGRefusals(t *testing.T) {
	prog, err := os.ReadFile("testdata/progressive.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := OptimizeJPEG(prog); ok {
		t.Error("rewrote a progressive JPEG")
	}
	in := encodeJPEG(t, image.NewGray(image.Rect(0, 0, 40, 40)))
	for name, bad := range map[string][]byte{
		"truncated":   in[:len(in)-10],
		"garbage":     []byte("\xFF\xD8not a jpeg"),
		"trailing":    append(append([]byte(nil), in...), 0, 1, 2),
		"empty":       nil,
		"no scan":     {0xFF, 0xD8, 0xFF, 0xD9},
		"cut in scan": append(append([]byte(nil), in[:len(in)-40]...), 0xFF, 0xD9),
	} {
		if _, ok := OptimizeJPEG(bad); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func FuzzOptimizeJPEG(f *testing.F) {
	img := image.NewRGBA(image.Rect(0, 0, 20, 12))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 13)
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	f.Add(b.Bytes())
	if r, err := os.ReadFile("testdata/restart.jpg"); err == nil {
		f.Add(r)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		out, ok := OptimizeJPEG(in)
		if !ok {
			return
		}
		if len(out) >= len(in) {
			t.Fatalf("grew: %d -> %d", len(in), len(out))
		}
		ia, err := jpeg.Decode(bytes.NewReader(in))
		if err != nil {
			return
		}
		ib, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("input decodes, output does not: %v", err)
		}
		for y := ia.Bounds().Min.Y; y < ia.Bounds().Max.Y; y++ {
			for x := ia.Bounds().Min.X; x < ia.Bounds().Max.X; x++ {
				if ia.At(x, y) != ib.At(x, y) {
					t.Fatalf("pixel %d,%d differs", x, y)
				}
			}
		}
	})
}
