package fidelity

import "testing"

const redRect = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="red"/></svg>`
const blueRect = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="blue"/></svg>`

// Same geometry written differently: must be within tolerance.
const redRectPath = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><path d="M0 0h10v10H0z" fill="red"/></svg>`

func TestIdenticalPasses(t *testing.T) {
	if ResvgPath() == "" {
		t.Skip("resvg not installed")
	}
	res, err := RenderDiff(t.TempDir(), []byte(redRect), []byte(redRect))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Acceptable() || res.MaxDiff != 0 {
		t.Errorf("identical renders differ: %s", res)
	}
}

func TestEquivalentGeometryPasses(t *testing.T) {
	if ResvgPath() == "" {
		t.Skip("resvg not installed")
	}
	res, err := RenderDiff(t.TempDir(), []byte(redRect), []byte(redRectPath))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Acceptable() {
		t.Errorf("equivalent renders differ: %s", res)
	}
}

func TestDifferentFails(t *testing.T) {
	if ResvgPath() == "" {
		t.Skip("resvg not installed")
	}
	res, err := RenderDiff(t.TempDir(), []byte(redRect), []byte(blueRect))
	if err != nil {
		t.Fatal(err)
	}
	if res.Acceptable() {
		t.Errorf("red vs blue accepted: %s", res)
	}
}

func TestChromeAgreesOnBasics(t *testing.T) {
	if ChromePath() == "" {
		t.Skip("chrome not installed")
	}
	same, err := RenderDiffWith(Chrome, t.TempDir(), []byte(redRect), []byte(redRectPath))
	if err != nil {
		t.Fatal(err)
	}
	if !same.Acceptable() {
		t.Errorf("equivalent renders differ in chrome: %s", same)
	}
	diff, err := RenderDiffWith(Chrome, t.TempDir(), []byte(redRect), []byte(blueRect))
	if err != nil {
		t.Fatal(err)
	}
	if diff.Acceptable() {
		t.Errorf("different renders accepted in chrome: %s", diff)
	}
}

func TestLibrsvgAgreesOnBasics(t *testing.T) {
	if LibrsvgPath() == "" {
		t.Skip("rsvg-convert not installed")
	}
	same, err := RenderDiffWith(Librsvg, t.TempDir(), []byte(redRect), []byte(redRectPath))
	if err != nil {
		t.Fatal(err)
	}
	if !same.Acceptable() {
		t.Errorf("equivalent renders differ in librsvg: %s", same)
	}
	diff, err := RenderDiffWith(Librsvg, t.TempDir(), []byte(redRect), []byte(blueRect))
	if err != nil {
		t.Fatal(err)
	}
	if diff.Acceptable() {
		t.Errorf("different renders accepted in librsvg: %s", diff)
	}
}
