package silk

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/fidelity"
)

var corpusDir = func() string {
	if d := os.Getenv("SILK_CORPUS"); d != "" {
		return d
	}
	return "testdata/corpus"
}()

func corpusSVGs(t *testing.T) []string {
	t.Helper()
	if _, err := os.Stat(corpusDir); err != nil {
		t.Skipf("corpus not available: %v", err)
	}
	var files []string
	filepath.WalkDir(corpusDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(path) == ".svg" {
			files = append(files, path)
		}
		return nil
	})
	if len(files) == 0 {
		t.Skip("corpus contains no SVG files")
	}
	return files
}

// The corpus gate: every corpus file must optimize deterministically,
// idempotently, never grow, and render pixel-identically.
func TestCorpus(t *testing.T) {
	corpusGate(t, Options{Precision: 3, RemoveGeneratedIDs: true})
}

// The optional passes trade Inkscape fidelity and geometric slack for
// size; their output must still pass the same gate.
func TestCorpusWithOptions(t *testing.T) {
	corpusGate(t, Options{Precision: 3, RemoveGeneratedIDs: true, LooseRounding: true, RemoveEditorOnly: true})
}

// librsvgWrongInput lists corpus files that librsvg renders wrongly while
// silk's output renders right, as in resvg and Chrome: comparing the two
// would blame silk for librsvg's mistake.
var librsvgWrongInput = map[string]string{
	// librsvg 2.63 squashes an SVG image drawn under a group that skews
	// it; on the image itself, where silk moves the transform, it is right.
	"tests_structure_image_external-svg-with-transform.svg": "skewed SVG image",
}

func corpusGate(t *testing.T, opts Options) {
	for _, f := range corpusSVGs(t) {
		f := f
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			in, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			out, err := Optimize(in, opts)
			if err != nil {
				t.Fatalf("Optimize: %v", err)
			}
			if len(out) > len(in) {
				t.Errorf("grew: %d -> %d bytes", len(in), len(out))
			}
			again, err := Optimize(in, opts)
			if err != nil || !bytes.Equal(out, again) {
				t.Error("not deterministic")
			}
			twice, err := Optimize(out, opts)
			if err != nil {
				t.Fatalf("re-optimize: %v", err)
			}
			if !bytes.Equal(out, twice) {
				i := 0
				for i < len(out) && i < len(twice) && out[i] == twice[i] {
					i++
				}
				lo := max(0, i-30)
				t.Errorf("not idempotent at byte %d: %q vs %q",
					i, out[lo:min(len(out), i+30)], twice[lo:min(len(twice), i+30)])
			}
			fidelity.Compare(t, filepath.Base(f), in, out)
			// Called only when it can run: its skip would end this test
			// before the browser pass below.
			_, wrong := librsvgWrongInput[filepath.Base(f)]
			if !wrong && (fidelity.LibrsvgPath() != "" || os.Getenv("SILK_REQUIRE_LIBRSVG") != "") {
				fidelity.CompareLibrsvg(t, filepath.Base(f), in, out)
			}
			// The browser pass over the whole corpus takes minutes: opt-in,
			// run nightly rather than on every push.
			if os.Getenv("SILK_CHROME_CORPUS") != "" {
				fidelity.CompareChrome(t, filepath.Base(f), in, out)
			}
		})
	}
}

func TestTotality(t *testing.T) {
	hostile := []string{
		"",
		"   ",
		"not xml at all",
		"<svg",
		"<svg>",
		"<svg></svg",
		"<svg><path d=\"M0 0",
		"\x00\x01\x02",
		"<svg xmlns=\"a\"><path d=\"M0 0l" + strings.Repeat("1 ", 100000) + "\"/></svg>",
		"<svg>" + strings.Repeat("<g>", 20000),
		"<a></b>",
	}
	for _, in := range hostile {
		out, err := Optimize([]byte(in), DefaultOptions())
		if err == nil {
			if _, err2 := Optimize(out, DefaultOptions()); err2 != nil {
				t.Errorf("%.40q: output does not re-optimize: %v", in, err2)
			}
		}
	}
	// Deep but balanced nesting must not crash either.
	deep := strings.Repeat("<g>", 5000) + `<path d="M0 0h1"/>` + strings.Repeat("</g>", 5000)
	if _, err := Optimize([]byte(deep), DefaultOptions()); err != nil {
		t.Errorf("deep nesting: %v", err)
	}
}

func TestOptimizeDoesNotMutateInput(t *testing.T) {
	in := []byte(`<svg><path d="M0 0 L10 10"/></svg>`)
	orig := append([]byte(nil), in...)
	if _, err := Optimize(in, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, orig) {
		t.Error("input buffer was mutated")
	}
}

func TestKeepUnusedCSS(t *testing.T) {
	in := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><style>.c{fill:teal}.is-active{fill:red}</style><rect class="c" width="1" height="1"/></svg>`)
	opts := DefaultOptions()
	out, err := Optimize(in, opts)
	if err != nil || bytes.Contains(out, []byte("is-active")) {
		t.Fatalf("dead rule kept by default: %s (%v)", out, err)
	}
	opts.KeepUnusedCSS = true
	out, err = Optimize(in, opts)
	if err != nil || !bytes.Contains(out, []byte(".is-active{fill:red}")) {
		t.Fatalf("KeepUnusedCSS dropped the rule: %s (%v)", out, err)
	}
}

func TestKeepUnusedCSSKeepsPagePaint(t *testing.T) {
	// A host page's CSS (.icon{fill:currentColor;stroke-width:.1em}) can
	// read color and font-size where nothing in the document does.
	in := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20" color="red"><g color="blue"><path class="icon" style="font-size:4px;fill:red" d="M0 0h10v10H0z"/></g><path color="green" d="M0 0h5v5H0z"/></svg>`)
	opts := DefaultOptions()
	out, err := Optimize(in, opts)
	if err != nil || bytes.Contains(out, []byte("color=")) || bytes.Contains(out, []byte("font-size")) {
		t.Fatalf("standalone: unread color or font-size kept: %s (%v)", out, err)
	}
	opts.KeepUnusedCSS = true
	out, err = Optimize(in, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`color="red"`, `color="blue"`, `color="green"`, `font-size`} {
		if !bytes.Contains(out, []byte(want)) {
			t.Errorf("KeepUnusedCSS dropped %s: %s", want, out)
		}
	}
}

func TestKeepUnusedCSSKeepsTextResets(t *testing.T) {
	// A page that inlines the SVG in a bold heading makes its text bold:
	// font-weight="normal" resets that, and line-height can reach it too.
	in := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><text x="1" y="9" font-weight="normal" style="line-height:2">a</text></svg>`)
	opts := DefaultOptions()
	out, err := Optimize(in, opts)
	if err != nil || bytes.Contains(out, []byte("font-weight")) || bytes.Contains(out, []byte("line-height")) {
		t.Fatalf("standalone: inert text properties kept: %s (%v)", out, err)
	}
	opts.KeepUnusedCSS = true
	out, err = Optimize(in, opts)
	if err != nil || !bytes.Contains(out, []byte(`font-weight="normal"`)) || !bytes.Contains(out, []byte("line-height")) {
		t.Fatalf("KeepUnusedCSS dropped a text reset: %s (%v)", out, err)
	}
}

func TestKeepRasterImages(t *testing.T) {
	// An uncompressed PNG: the recompressor shrinks it.
	img := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	var b bytes.Buffer
	(&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&b, img)
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
	in := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><image width="40" height="40" href="` + uri + `"/></svg>`)
	opts := DefaultOptions()
	out, err := Optimize(in, opts)
	if err != nil || bytes.Contains(out, []byte(uri)) {
		t.Fatalf("image not recompressed by default (%v)", err)
	}
	opts.KeepRasterImages = true
	out, err = Optimize(in, opts)
	if err != nil || !bytes.Contains(out, []byte(uri)) {
		t.Fatalf("KeepRasterImages changed the image (%v)", err)
	}
}

func TestDefaultOptions(t *testing.T) {
	o := DefaultOptions()
	if o.Precision != 3 || !o.Multipass || !o.RemoveGeneratedIDs || o.LooseRounding || o.RemoveEditorOnly {
		t.Errorf("unexpected defaults: %+v", o)
	}
}

func TestGeneratedIDsFollowTheOption(t *testing.T) {
	in := []byte(`<svg><path id="path1234" d="M0 0h1v1z"/><path id="logo" d="M2 0h1v1z"/></svg>`)
	out, err := Optimize(in, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("path1234")) || !bytes.Contains(out, []byte(`id="logo"`)) {
		t.Errorf("defaults: want path1234 gone and logo kept: %s", out)
	}
	opts := DefaultOptions()
	opts.RemoveGeneratedIDs = false
	if out, err = Optimize(in, opts); err != nil || !bytes.Contains(out, []byte(`id="path1234"`)) {
		t.Errorf("RemoveGeneratedIDs off: id dropped: %s", out)
	}
}

func TestZeroValueOptionsAreExact(t *testing.T) {
	in := []byte(`<svg><path d="M0.123456789 0 L10 10"/></svg>`)
	out, err := Optimize(in, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte(".123456789")) {
		t.Errorf("zero options must not round: %s", out)
	}
}

// TestGroupPresentationSurvivesShapeConversion guards a suspected regression
// where a <g>'s presentation attributes (fill, stroke, stroke-width) push
// onto a lone shape child and then vanish when that child is rewritten to a
// <path>, leaving the stroke to fall back to the SVG defaults (fill:black,
// stroke:none) instead of rendering. Both CollapseGroups and ConvertShapes
// already carry these attributes across in isolation (see
// internal/pass/groups_test.go and internal/pass/shapes_test.go); this test
// exercises them together through the public API.
func TestGroupPresentationSurvivesShapeConversion(t *testing.T) {
	cases := []string{
		`<svg viewBox="0 0 100 100"><g fill="none" stroke="black" stroke-width="4"><polyline points="10,10 90,10 90,90"/></g></svg>`,
		`<svg viewBox="0 0 100 100"><g fill="none" stroke="black" stroke-width="4"><line x1="10" y1="10" x2="90" y2="90"/></g></svg>`,
	}
	for _, in := range cases {
		out, err := Optimize([]byte(in), DefaultOptions())
		if err != nil {
			t.Fatalf("Optimize(%q): %v", in, err)
		}
		if !bytes.Contains(out, []byte(`stroke-width="4"`)) {
			t.Errorf("stroke-width dropped: in=%q out=%s", in, out)
		}
		hasStroke := bytes.Contains(out, []byte(`stroke="black"`)) ||
			bytes.Contains(out, []byte(`stroke="#000"`)) ||
			bytes.Contains(out, []byte(`stroke="#000000"`))
		if !hasStroke {
			t.Errorf("stroke color dropped: in=%q out=%s", in, out)
		}
	}
}

func TestUnparseableReturnsError(t *testing.T) {
	if _, err := Optimize([]byte(`<a></b>`), DefaultOptions()); err == nil {
		t.Error("expected error for mismatched tags")
	}
	if _, err := Optimize(nil, DefaultOptions()); err == nil {
		t.Error("expected error for empty input")
	}
}

// BenchmarkOptimizeLarge measures throughput on the largest corpus files;
// the target is well under 100 ms for the ~1.6 MB inputs.
func BenchmarkOptimizeLarge(b *testing.B) {
	f := corpusDir + "/formats/2024-08-17_12-11-58-d_ReconstHisto-Sentheim.svg"
	in, err := os.ReadFile(f)
	if err != nil {
		b.Skip(err)
	}
	opts := DefaultOptions()
	b.SetBytes(int64(len(in)))
	b.ResetTimer()
	for b.Loop() {
		if _, err := Optimize(in, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOptimizeSmall(b *testing.B) {
	in := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M12 2C6.48 2 2 6.48 2 12s4.48 10 10 10 10-4.48 10-10S17.52 2 12 2zm-2 15l-5-5 1.41-1.41L10 14.17l7.59-7.59L19 8l-9 9z"/></svg>`)
	opts := DefaultOptions()
	b.ResetTimer()
	for b.Loop() {
		if _, err := Optimize(in, opts); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkOptimizeManyPaths measures the many-small-paths shape (merge-heavy).
func BenchmarkOptimizeManyPaths(b *testing.B) {
	f := corpusDir + "/formats/E8out96g16.svg"
	in, err := os.ReadFile(f)
	if err != nil {
		b.Skip(err)
	}
	opts := DefaultOptions()
	b.SetBytes(int64(len(in)))
	b.ResetTimer()
	for b.Loop() {
		if _, err := Optimize(in, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func TestTinyViewBoxRaisesPrecision(t *testing.T) {
	// A drawing exported in physical units lives in a couple of user units;
	// the default 3 decimals would displace geometry by a visible fraction
	// of the whole canvas.
	in := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1.77469 2.93776"><path fill="#C17853" d="M0.407743 1.59755l0.0709571 0.000771788 0.0192809 -0.0208245z"/></svg>`)
	out, err := Optimize(in, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out, []byte(".40774")) {
		t.Errorf("tiny-viewBox document rounded at default precision: %s", out)
	}
}

// BenchmarkOptimizeCorpus runs the whole corpus once per iteration: the
// closest proxy for service throughput on the real workload distribution.
func BenchmarkOptimizeCorpus(b *testing.B) {
	benchCorpus(b, corpusDir)
}

// benchCorpus optimizes every SVG under dir once per iteration.
func benchCorpus(b *testing.B, dir string) {
	if _, err := os.Stat(dir); err != nil {
		b.Skip(err)
	}
	var files [][]byte
	var total int64
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(path) == ".svg" {
			if in, rerr := os.ReadFile(path); rerr == nil {
				files = append(files, in)
				total += int64(len(in))
			}
		}
		return nil
	})
	if len(files) == 0 {
		b.Skip("empty corpus")
	}
	opts := DefaultOptions()
	b.SetBytes(total)
	b.ResetTimer()
	for b.Loop() {
		for _, in := range files {
			if _, err := Optimize(in, opts); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// TestAllocationBudget fails when a change regresses the optimizer's
// allocation footprint on the committed corpus. Both counters are
// deterministic, so this guards in CI where wall time cannot. When a
// deliberate change moves the footprint, re-measure with
// `go test -run xxx -bench BenchmarkOptimizeCorpus -benchtime 1x -benchmem .`
// and adjust the budgets (reference + ~15% headroom for toolchain drift).
// raceEnabled is set by race_test.go when the race detector is on: its
// instrumentation inflates allocations, so the budget below does not apply.
var raceEnabled bool

func TestAllocationBudget(t *testing.T) {
	if raceEnabled {
		t.Skip("allocation budget is calibrated without the race detector")
	}
	// Always the committed corpus: the budget is calibrated on it, whatever
	// SILK_CORPUS points the other suites at.
	const budgetCorpus = "testdata/corpus"
	const (
		maxAllocs = 158000   // measured 137.5k (go1.27)
		maxBytes  = 28000000 // measured 24.4MB (go1.27); 12 MB of it is image recompression state
	)
	res := testing.Benchmark(func(b *testing.B) { benchCorpus(b, budgetCorpus) })
	if res.N == 0 {
		t.Skip("benchmark did not run")
	}
	if a := res.AllocsPerOp(); a > maxAllocs {
		t.Errorf("allocs/op regressed: %d > budget %d", a, maxAllocs)
	}
	if b := res.AllocedBytesPerOp(); b > maxBytes {
		t.Errorf("B/op regressed: %d > budget %d", b, maxBytes)
	}
}

// The semantic gate: documents built around behaviours where a browser and
// resvg disagree, or that resvg does not exercise (markers on basic shapes,
// invalid clipPath content, CSS clip-path syntax, threshold properties,
// text chunks librsvg anchors differently). Each is checked with the three
// renderers.
func TestSemanticCorpus(t *testing.T) {
	files, _ := filepath.Glob("testdata/semantic/*.svg")
	if len(files) == 0 {
		t.Fatal("no semantic corpus")
	}
	opts := DefaultOptions()
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			in, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			out, err := Optimize(in, opts)
			if err != nil {
				t.Fatalf("Optimize: %v", err)
			}
			if again, err := Optimize(in, opts); err != nil || !bytes.Equal(out, again) {
				t.Error("not deterministic")
			}
			if twice, err := Optimize(out, opts); err != nil || !bytes.Equal(out, twice) {
				t.Errorf("not idempotent: %v", err)
			}
			t.Run("resvg", func(t *testing.T) { fidelity.Compare(t, filepath.Base(f), in, out) })
			t.Run("chrome", func(t *testing.T) { fidelity.CompareChrome(t, filepath.Base(f), in, out) })
			t.Run("librsvg", func(t *testing.T) { fidelity.CompareLibrsvg(t, filepath.Base(f), in, out) })
		})
	}
}
