package pass

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func TestOptimizeImagesDataURI(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for y := range 40 {
		for x := range 40 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x / 10 * 80), 0, 0, 255})
		}
	}
	var b bytes.Buffer
	(&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, img)
	enc := base64.StdEncoding.EncodeToString(b.Bytes())
	// Line breaks written as character references, as some editors do.
	wrapped := enc[:40] + "&#10;" + enc[40:]
	in := `<svg><image href="data:image/png;base64,` + wrapped + `"/><image xlink:href="data:image/gif;base64,R0lG"/></svg>`
	doc, err := dom.Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	cache := NewPathCache()
	OptimizeImages(doc, cache)
	out := string(dom.Serialize(doc))
	if len(out) >= len(in) {
		t.Fatalf("no gain: %s", out)
	}
	if !strings.Contains(out, `xlink:href="data:image/gif;base64,R0lG"`) {
		t.Errorf("GIF touched: %s", out)
	}
	_, payload, _ := strings.Cut(out, "base64,")
	payload, _, _ = strings.Cut(payload, `"`)
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	got, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for y := range 40 {
		for x := range 40 {
			if color.NRGBAModel.Convert(got.At(x, y)) != img.At(x, y) {
				t.Fatalf("pixel %d,%d changed", x, y)
			}
		}
	}
	// A second round changes nothing.
	doc2, _ := dom.Parse([]byte(out))
	OptimizeImages(doc2, cache)
	if again := string(dom.Serialize(doc2)); again != out {
		t.Error("second round changed the output")
	}
}
