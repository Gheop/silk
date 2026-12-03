package raster

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withChunks inserts chunks right after IHDR.
func withChunks(in []byte, extra ...chunk) []byte {
	var b bytes.Buffer
	b.Write(in[:33]) // signature + IHDR
	for _, c := range extra {
		writeChunk(&b, c.typ, c.data)
	}
	b.Write(in[33:])
	return b.Bytes()
}

func samePNGPixels(t *testing.T, a, b []byte) {
	t.Helper()
	ia, err := png.Decode(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	ib, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("output does not decode: %v", err)
	}
	if ia.Bounds() != ib.Bounds() {
		t.Fatalf("bounds %v != %v", ia.Bounds(), ib.Bounds())
	}
	for y := ia.Bounds().Min.Y; y < ia.Bounds().Max.Y; y++ {
		for x := ia.Bounds().Min.X; x < ia.Bounds().Max.X; x++ {
			ca := color.NRGBA64Model.Convert(ia.At(x, y))
			cb := color.NRGBA64Model.Convert(ib.At(x, y))
			if ca != cb {
				t.Fatalf("pixel %d,%d: %v != %v", x, y, ca, cb)
			}
		}
	}
}

func colorType(p []byte) byte { return p[25] }

func TestPNGFewColorsBecomesIndexed(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	cols := []color.NRGBA{{255, 0, 0, 255}, {0, 0, 255, 128}, {0, 0, 0, 0}}
	for y := range 48 {
		for x := range 64 {
			img.SetNRGBA(x, y, cols[(x/5+y/7)%3])
		}
	}
	in := encodePNG(t, img)
	out, ok := OptimizePNG(in)
	if !ok || len(out) >= len(in) {
		t.Fatalf("no gain: ok=%v %d -> %d", ok, len(in), len(out))
	}
	if colorType(out) != 3 {
		t.Errorf("color type %d, want indexed", colorType(out))
	}
	samePNGPixels(t, in, out)
	// Idempotent: the result is its own best form.
	if again, ok := OptimizePNG(out); ok && len(again) < len(out) {
		t.Errorf("second run still shrinks: %d -> %d", len(out), len(again))
	}
}

func TestPNGTransparentColorKeyBecomesIndexed(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	for y := range 40 {
		for x := range 40 {
			img.Set(x, y, color.RGBA{uint8(x % 4 * 60), 10, 20, 255})
		}
	}
	in := encodePNG(t, img)
	if colorType(in) != 2 {
		t.Fatalf("setup: color type %d, want RGB", colorType(in))
	}
	// tRNS makes (0,10,20) transparent.
	in = withChunks(in, chunk{"tRNS", []byte{0, 0, 0, 10, 0, 20}})
	out, ok := OptimizePNG(in)
	if !ok {
		t.Fatal("no gain")
	}
	samePNGPixels(t, in, out)
}

func TestPNGManyColorsStayTruecolor(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 4), uint8(y * 4), uint8(x ^ y), 255})
		}
	}
	in := encodePNG(t, img)
	out, ok := OptimizePNG(in)
	if !ok {
		t.Fatal("no gain on an uncompressed PNG")
	}
	if colorType(out) == 3 {
		t.Error("4096 colors went indexed")
	}
	samePNGPixels(t, in, out)
}

func TestPNGSixteenBit(t *testing.T) {
	img := image.NewNRGBA64(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetNRGBA64(x, y, color.NRGBA64{uint16(x * 2049), uint16(y * 1031), 7, 65535})
		}
	}
	in := encodePNG(t, img)
	out, ok := OptimizePNG(in)
	if !ok {
		t.Fatal("no gain")
	}
	if out[24] != 16 {
		t.Errorf("bit depth %d, want 16", out[24])
	}
	samePNGPixels(t, in, out)
}

func TestPNGColorChunksKeptTextDropped(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 30, 30))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7)
	}
	gama := chunk{"gAMA", []byte{0, 0, 0xb1, 0x8f}}
	iccp := chunk{"iCCP", []byte("p\x00\x00fake")}
	text := chunk{"tEXt", []byte("Software\x00some editor")}
	in := withChunks(encodePNG(t, img), gama, iccp, text)
	out, ok := OptimizePNG(in)
	if !ok {
		t.Fatal("no gain")
	}
	got, ok := parsePNG(out)
	if !ok {
		t.Fatal("output does not parse")
	}
	kept := map[string][]byte{}
	for _, c := range got {
		kept[c.typ] = c.data
	}
	if !bytes.Equal(kept["gAMA"], gama.data) || !bytes.Equal(kept["iCCP"], iccp.data) {
		t.Errorf("color chunks changed: %q %q", kept["gAMA"], kept["iCCP"])
	}
	if _, ok := kept["tEXt"]; ok {
		t.Error("tEXt kept")
	}
	samePNGPixels(t, in, out)
}

func TestPNGRefusals(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 8, 8))
	in := encodePNG(t, img)

	bad := append([]byte(nil), in...)
	bad[len(bad)-20] ^= 1 // inside IDAT: its CRC no longer matches
	if _, ok := OptimizePNG(bad); ok {
		t.Error("accepted a corrupt chunk")
	}

	// Interlaced, and absurdly large: both refused before any inflate.
	for _, edit := range []func(ih []byte){
		func(ih []byte) { ih[12] = 1 },
		func(ih []byte) { binary.BigEndian.PutUint32(ih[0:], 1<<30); binary.BigEndian.PutUint32(ih[4:], 1<<30) },
	} {
		p := append([]byte(nil), in...)
		edit(p[16:29])
		binary.BigEndian.PutUint32(p[29:], crc32.ChecksumIEEE(p[12:29]))
		if _, ok := OptimizePNG(p); ok {
			t.Error("accepted an interlaced or oversized image")
		}
	}

	if _, ok := OptimizePNG([]byte("not a png")); ok {
		t.Error("accepted garbage")
	}
	if _, ok := OptimizePNG(in[:len(in)-3]); ok {
		t.Error("accepted a truncated file")
	}
}

func FuzzOptimizePNG(f *testing.F) {
	img := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	img.Pix[3] = 255
	var b bytes.Buffer
	png.Encode(&b, img)
	f.Add(b.Bytes())
	f.Add(withChunks(b.Bytes(), chunk{"tRNS", []byte{1, 2, 3}}))
	f.Fuzz(func(t *testing.T, in []byte) {
		out, ok := OptimizePNG(in)
		if !ok {
			return
		}
		if len(out) >= len(in) {
			t.Fatalf("grew: %d -> %d", len(in), len(out))
		}
		ia, err1 := png.Decode(bytes.NewReader(in))
		ib, err2 := png.Decode(bytes.NewReader(out))
		if err1 != nil {
			return // Go's decoder may be stricter than the chunk walk
		}
		if err2 != nil {
			t.Fatalf("input decodes, output does not: %v", err2)
		}
		for y := ia.Bounds().Min.Y; y < ia.Bounds().Max.Y; y++ {
			for x := ia.Bounds().Min.X; x < ia.Bounds().Max.X; x++ {
				if color.NRGBA64Model.Convert(ia.At(x, y)) != color.NRGBA64Model.Convert(ib.At(x, y)) {
					t.Fatalf("pixel %d,%d differs", x, y)
				}
			}
		}
	})
}
