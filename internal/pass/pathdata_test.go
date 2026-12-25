package pass

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Gheop/silk/internal/dom"
)

func TestOptimizeGlyphPaths(t *testing.T) {
	in := `<svg><defs><font><font-face font-family="f"/><missing-glyph d="M 10 , 10 L 20 10 L 20 20"/><glyph unicode="a" d="M 100.0 200.0 C 100 300 200 300 200.0 200.0"/></font></defs><text font-family="f">a</text></svg>`
	doc := parse(t, in)
	cache := NewPathCache()
	OptimizePaths(doc, Analyze(doc), 3, cache)
	got := string(dom.Serialize(doc))
	want := `<svg><defs><font><font-face font-family="f"/><missing-glyph d="M10 10h10v10"/><glyph unicode="a" d="M100 200c0 100 100 100 100 0"/></font></defs><text font-family="f">a</text></svg>`
	if got != want {
		t.Errorf("OptimizePaths glyphs\n got: %q\nwant: %q", got, want)
	}
}

func TestMarkerPathsKeepExactCoordinates(t *testing.T) {
	// An orient="auto" marker rotates with vertex tangents that can be
	// shorter than any rounding residual: no finite precision bounds the
	// rotation, so marker-carrying paths are re-encoded exactly.
	doc := parse(t, `<svg><path marker-mid="url(#m)" d="M10.005 1L10.0049 1.000000063L20 2"/><marker id="m"><path d="M0 0h1v1z"/></marker></svg>`)
	OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
	out := string(dom.Serialize(doc))
	if !strings.Contains(out, "10.0049 1.000000063") {
		t.Errorf("marker path rounded: %q", out)
	}
}

func TestRoundStrokeResolution(t *testing.T) {
	// A tiny segment drops its escalated precision only when the stroke is
	// round at joins and caps, resolved through ancestors and inherit, and
	// never when a style attribute, a stylesheet or a <use> could set them.
	// The miter limit keeps the thin-stroke slack out of the way.
	const d = `stroke-width="9" d="M0 0L10 10L10.0123456 10.0234567L20 0"`
	cases := []struct {
		name, svg string
		round     bool
	}{
		{"own attributes", `<svg><path stroke="red" stroke-linejoin="round" stroke-linecap="round" ` + d + `/></svg>`, true},
		{"inherited", `<svg><g stroke-linejoin="round" stroke-linecap="round"><path stroke="red" stroke-linecap="inherit" ` + d + `/></g></svg>`, true},
		{"butt caps", `<svg><path stroke="red" stroke-linejoin="round" ` + d + `/></svg>`, false},
		{"miter joins", `<svg><g stroke-linejoin="round"><path stroke="red" stroke-linejoin="miter" stroke-linecap="round" ` + d + `/></g></svg>`, false},
		{"style attribute", `<svg><g style="stroke-linejoin:miter"><path stroke="red" stroke-linejoin="round" stroke-linecap="round" ` + d + `/></g></svg>`, false},
		{"stylesheet", `<svg><style>path{stroke-linejoin:miter}</style><path stroke="red" stroke-linejoin="round" stroke-linecap="round" ` + d + `/></svg>`, false},
		{"use", `<svg><path id="p" stroke="red" stroke-linejoin="round" stroke-linecap="round" ` + d + `/><use href="#p"/></svg>`, false},
		{"dashes", `<svg><path stroke="red" stroke-dasharray="2" stroke-linejoin="round" stroke-linecap="round" ` + d + `/></svg>`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := parse(t, c.svg)
			OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
			out := string(dom.Serialize(doc))
			if relaxed := strings.Contains(out, ".012.023"); relaxed != c.round {
				t.Errorf("round=%v, got %s", c.round, out)
			}
		})
	}
}

func TestThinStrokeResolution(t *testing.T) {
	// At precision 3 the slack applies up to a width of 1, scaled by the
	// miter limit past 4, resolved through ancestors.
	cases := []struct {
		name, svg string
		thin      bool
	}{
		{"default width", `<svg><path stroke="red"/></svg>`, true},
		{"own width", `<svg><path stroke="red" stroke-width=".5px"/></svg>`, true},
		{"inherited wide", `<svg><g stroke-width="3"><path stroke="red" stroke-width="inherit"/></g></svg>`, false},
		{"miter limit", `<svg><path stroke="red" stroke-width=".5" stroke-miterlimit="10"/></svg>`, false},
		{"percentage", `<svg><path stroke="red" stroke-width="1%"/></svg>`, false},
		{"style attribute", `<svg><g style="stroke-width:9"><path stroke="red"/></g></svg>`, false},
		{"non-scaling", `<svg><path stroke="red" vector-effect="non-scaling-stroke"/></svg>`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := parse(t, c.svg)
			var p *dom.Node
			doc.Walk(func(n *dom.Node) bool {
				if n.Kind == dom.KindElement && n.Name == "path" {
					p = n
				}
				return true
			})
			if got := thinStrokeElement(p, 3); got != c.thin {
				t.Errorf("thin = %v, want %v", got, c.thin)
			}
		})
	}
}

func TestDashedPathsPrecisionFollowsSubpathLength(t *testing.T) {
	// Dash phase integrates subpath length, and the pattern restarts at
	// every subpath: the extra decimals follow the longest subpath.
	seg := "L4.160073040064538 8.320"
	cases := []struct {
		name, d, want string
	}{
		{"one segment", "M0 0" + seg, "4.16 8.32"},
		{"ten segments", "M0 0" + strings.Repeat(seg, 10), "4.16 8.32"},
		{"many short subpaths", strings.Repeat("M0 0"+strings.Repeat(seg, 5)+"z", 50), "4.16 8.32"},
		{"fifty segments", "M0 0" + strings.Repeat(seg, 50), "4.1601 8.32"},
		{"thousand segments", "M0 0" + strings.Repeat(seg, 1000), "4.16007 8.32"},
		{"closed subpaths do not chain", strings.Repeat("M0 0"+strings.Repeat(seg, 9)+"z", 3) + "M0 0" + strings.Repeat(seg, 9), "4.16 8.32"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := parse(t, `<svg><path stroke="red" stroke-dasharray="3.55 7.167" d="`+c.d+`"/></svg>`)
			OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
			out := string(dom.Serialize(doc))
			if !strings.Contains(out, c.want) {
				t.Errorf("want %q in %.200q", c.want, out)
			}
		})
	}
}

func TestScaledSubtreesKeepPrecision(t *testing.T) {
	// A ×200 cumulative transform turns a half-thousandth rounding into a
	// 0.1-unit displacement: precision follows the amplification.
	doc := parse(t, `<svg><g transform="scale(200)"><path d="M0.0016033 0.023L1.0004567 2.0001234"/></g></svg>`)
	OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
	out := string(dom.Serialize(doc))
	if !strings.Contains(out, ".0016 ") && !strings.Contains(out, ".0016.") && !strings.Contains(out, ".0016L") {
		t.Errorf("scaled path rounded at base precision: %q", out)
	}
}

func TestScaleBumpSeesNestedViewports(t *testing.T) {
	// A nested svg mapping a 1-unit viewBox onto 1000 px amplifies a
	// coordinate rounding a thousandfold: the precision follows.
	in := `<svg width="1000" height="1000"><svg viewBox="0 0 1 1" width="1000" height="1000"><path d="M.12345 .12345L.5 .5"/></svg></svg>`
	doc := parse(t, in)
	OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
	if got := string(dom.Serialize(doc)); !strings.Contains(got, ".12345") {
		t.Errorf("coordinates rounded inside a magnifying nested viewport: %q", got)
	}
	// A CSS transform is a scale the scan cannot parse: exact.
	in = `<svg><g style="transform:scale(1000)"><path d="M.12345 .12345L.5 .5"/></g></svg>`
	doc = parse(t, in)
	OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
	if got := string(dom.Serialize(doc)); !strings.Contains(got, ".12345") {
		t.Errorf("coordinates rounded under an inline CSS transform: %q", got)
	}
}

func TestScaleBumpShrinks(t *testing.T) {
	// Under ×0.25 a local rounding shrinks fourfold: one decimal less
	// keeps it within the unscaled budget on a large canvas. ×0.5 keeps
	// all three, and so does ×0.25 on a 43-unit canvas, where a unit is
	// a dozen pixels at the usual display size.
	for _, c := range []struct{ viewBox, transform, want string }{
		{"0 0 1000 800", "scale(.25)", "M1.23 1.23 5 5"},
		{"0 0 800 1000", "matrix(.26458333 0 0 .26458333 6 5)", "M1.23 1.23 5 5"},
		{"0 0 1000 1000", "scale(.5)", "M1.235 1.235 5 5"},
		{"0 0 1000 1000", "scale(.01)", "M1.2 1.2 5 5"},
		{"0 0 43 20", "scale(.25)", "M1.235 1.235 5 5"},
		{"0 0 43 20", "scale(.01)", "M1.23 1.23 5 5"},
	} {
		in := `<svg viewBox="` + c.viewBox + `"><g transform="` + c.transform + `"><path d="M1.23456 1.23456L5 5"/></g></svg>`
		doc := parse(t, in)
		OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
		if got := string(dom.Serialize(doc)); !strings.Contains(got, `d="`+c.want+`"`) {
			t.Errorf("%s %s: got %q, want d=%q", c.viewBox, c.transform, got, c.want)
		}
	}
	// Ancestors shrink only what they draw in place: a path a <use>
	// draws elsewhere, or one inside a clipPath, keeps every decimal.
	for _, in := range []string{
		`<svg viewBox="0 0 1000 1000"><g transform="scale(.01)"><path id="p" d="M1.23456 1.23456L5 5"/></g><use href="#p" transform="scale(100)"/></svg>`,
		`<svg viewBox="0 0 1000 1000"><g id="g" transform="scale(.01)"><path d="M1.23456 1.23456L5 5"/></g><use href="#g" transform="scale(100)"/></svg>`,
		`<svg viewBox="0 0 1000 1000"><clipPath id="c"><g transform="scale(.01)"><path d="M1.23456 1.23456L5 5"/></g></clipPath><rect width="9" height="9" clip-path="url(#c)"/></svg>`,
	} {
		doc := parse(t, in)
		OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
		if got := string(dom.Serialize(doc)); !strings.Contains(got, `d="M1.235 1.235 5 5"`) {
			t.Errorf("shrunk a path drawn by reference: %q", got)
		}
	}
}

func TestDashesOfUnstrokedPathsNeedNoDecimals(t *testing.T) {
	// A dash pattern on a path nothing strokes draws nothing: plain
	// precision. A stroke from an ancestor, a <use> or an animation keeps
	// the dash decimals.
	// Long enough for the dash bump: past ten segments per subpath.
	d := `d="M1.23456 1.23456` + strings.Repeat("l1 2", 100) + `"`
	for _, c := range []struct{ in, want string }{
		{`<svg viewBox="0 0 100 100"><path stroke-dasharray="1 2" ` + d + `/></svg>`, "M1.235 1.235"},
		{`<svg viewBox="0 0 100 100"><g stroke="red"><path stroke-dasharray="1 2" ` + d + `/></g></svg>`, "M1.2346 1.2346"},
		{`<svg viewBox="0 0 100 100"><path id="p" stroke-dasharray="1 2" ` + d + `/><use href="#p" stroke="red"/></svg>`, "M1.2346 1.2346"},
		{`<svg viewBox="0 0 100 100"><path stroke-dasharray="1 2" ` + d + `><set attributeName="stroke" to="red"/></path></svg>`, "M1.2346 1.2346"},
	} {
		doc := parse(t, c.in)
		OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
		if got := string(dom.Serialize(doc)); !strings.Contains(got, `d="`+c.want) {
			t.Errorf("%s: got %q, want d=%q...", c.in, got, c.want)
		}
	}
}

func TestScaleBumpShrinkKeepsADecimalOnShapes(t *testing.T) {
	// Under ×0.0001 a shape's geometry keeps one decimal: rounding a
	// radius to an integer could zero it, and a negative precision would
	// mean "exact".
	in := `<svg viewBox="0 0 1000 1000"><g transform="scale(.0001)"><circle cx="1.23456" cy="2" r=".23456"/></g></svg>`
	doc := parse(t, in)
	OptimizePresentation(doc, Analyze(doc), 3)
	if got := string(dom.Serialize(doc)); !strings.Contains(got, `cx="1.2"`) || !strings.Contains(got, `r=".2"`) {
		t.Errorf("got %q, want cx=1.2 r=.2", got)
	}
}

func TestPathOptionsLinearInSiblings(t *testing.T) {
	// The marker and dash guards walk ancestors for every path; looking at
	// each ancestor's children while doing so made a parent with tens of
	// thousands of shapes quadratic (a 1 MiB corpus file took 10 minutes).
	var sb strings.Builder
	sb.WriteString("<svg>")
	for i := range 40000 {
		fmt.Fprintf(&sb, `<path d="M%d 0h1"/>`, i)
	}
	sb.WriteString("</svg>")
	doc := parse(t, sb.String())
	start := time.Now()
	OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
	if el := time.Since(start); el > 3*time.Second {
		t.Errorf("40k sibling paths took %v", el)
	}
}

func TestReadStyleStroke(t *testing.T) {
	for _, c := range []struct {
		style string
		want  styleStroke
		ok    bool
	}{
		{"fill:#1a1a1a;stroke-width:0.04;stroke-linecap:round", styleStroke{width: true, props: true}, true},
		{"font-family:'Open Sans; Bold';fill:red", styleStroke{}, true},
		{"stroke:none;stroke-width:2", styleStroke{stroke: true, none: true, width: true, props: true}, true},
		{"STROKE: none", styleStroke{stroke: true, none: true}, true},
		{"stroke:red;stroke:none", styleStroke{stroke: true, none: true}, true},
		{"stroke:None", styleStroke{stroke: true}, true},
		{"stroke:url(#g;x)", styleStroke{stroke: true}, true},
		{"marker-end:url(#m)", styleStroke{marker: true}, true},
		{"stroke:none !important", styleStroke{}, false},
		{"fill:red/*;stroke:blue*/", styleStroke{}, false},
		{`stroke:\6e one`, styleStroke{}, false},
		{"font-family:'Open Sans;stroke:blue", styleStroke{}, false},
		{"fill:rgb(1,2,3", styleStroke{}, false},
		{"fill", styleStroke{}, false},
	} {
		got, ok := readStyleStroke(c.style)
		if ok != c.ok || ok && got != c.want {
			t.Errorf("%q: got %+v %v, want %+v %v", c.style, got, ok, c.want, c.ok)
		}
	}
}

func TestNoopSafeElementReadsStyle(t *testing.T) {
	for _, c := range []struct {
		svg  string
		want bool
	}{
		// Text converted to paths keeps the text's stroke-width and line
		// properties, with nothing to paint them.
		{`<svg><path style="fill:#000;stroke-width:0.04;stroke-linejoin:round" d="M0 0h1"/></svg>`, true},
		{`<svg><g style="stroke-width:2"><path d="M0 0h1"/></g></svg>`, true},
		{`<svg><path style="stroke:#000" d="M0 0h1"/></svg>`, false},
		{`<svg><g style="stroke:#000"><path d="M0 0h1"/></g></svg>`, false},
		// The style outranks the element's own attribute, either way.
		{`<svg><path stroke="#000" style="stroke:none" d="M0 0h1"/></svg>`, true},
		{`<svg><path stroke="none" style="stroke:#000" d="M0 0h1"/></svg>`, false},
		{`<svg><g stroke="#000"><path style="stroke:none" d="M0 0h1"/></g></svg>`, true},
		{`<svg><g style="stroke:none"><path stroke="#000" d="M0 0h1"/></g></svg>`, false},
		{`<svg><path style="marker-mid:url(#m)" d="M0 0h1"/></svg>`, false},
		{`<svg><path style="fill:red;/*x*/" d="M0 0h1"/></svg>`, false},
	} {
		doc := parse(t, c.svg)
		var p *dom.Node
		doc.Walk(func(n *dom.Node) bool {
			if n.Kind == dom.KindElement && n.Name == "path" {
				p = n
			}
			return true
		})
		if got := noopSafeElement(p); got != c.want {
			t.Errorf("%s: got %v, want %v", c.svg, got, c.want)
		}
	}
}

func TestCollinearUnderUseWithoutMarkers(t *testing.T) {
	// The middle vertex lies on the line: folding it needs collinear mode.
	const d = `M0 0L5 5L10 10`
	cases := []struct {
		name, extra string
		folds       bool
	}{
		{"no use", ``, true},
		{"use, no marker", `<use href="#p" x="20"/>`, true},
		{"use and a marker", `<use href="#p" x="20"/><marker id="m"/>`, false},
		{"use and a marker property", `<use href="#p" x="20" marker-mid="url(#x)"/>`, false},
	}
	for _, c := range cases {
		doc := parse(t, `<svg><path id="p" stroke="#000" d="`+d+`"/>`+c.extra+`</svg>`)
		OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
		got := string(dom.Serialize(doc))
		if folds := strings.Contains(got, `d="M0 0l10 10"`) || strings.Contains(got, `d="M0 0 10 10"`); folds != c.folds {
			t.Errorf("%s: folded=%v, want %v: %s", c.name, folds, c.folds, got)
		}
	}
}

func TestCollinearWithoutFixedPointFallsBack(t *testing.T) {
	// Each round folds one more vertex of this gentle staircase: no fixed
	// point within the cache's bound, so the folding is given up rather
	// than the whole optimization.
	const d = "M648.960938 573.34375L649.058594 573.324219L649.152344 573.304688L649.25 573.285156L649.34375 573.265625L649.441406 573.246094L649.535156 573.226562L649.632812 573.207031"
	c := NewPathCache()
	got, ok := c.optimize(d, pathMode{prec: 3, collinear: true})
	plain, _ := c.optimize(d, pathMode{prec: 3})
	if !ok || got != plain || len(got) >= len(d) {
		t.Errorf("got %q, want the plain optimization %q", got, plain)
	}
}

func TestStrokeKnownPerElement(t *testing.T) {
	const p = `<path class="a" d="M0 0h1"/>`
	known := func(refs *Refs, doc *dom.Node) (k bool) {
		doc.Walk(func(n *dom.Node) bool {
			if v, _ := n.AttrValue("class"); n.Name == "path" && v == "a" {
				k = strokeKnown(refs, n)
			}
			return true
		})
		return k
	}
	cases := []struct {
		name, body string
		known      bool
	}{
		{"fill rule", `<style>.a{fill:red;font-family:x}</style>P`, true},
		{"quoted font", `<style>.a{font-family:'My; {Font}',"B/*"}/* don't */.b{stroke:red}</style>P`, true},
		{"quoted font before a stroke", `<style>.a{font-family:'x';stroke:red}</style>P`, false},
		{"unterminated string", `<style>.b{font-family:'x}</style>P`, false},
		{"escape in a string", `<style>.b{font-family:'\\'x'}</style>P`, false},
		{"quoted import", `<style>@import 'x.css';.b{fill:red}</style>P`, false},
		{"quoted attribute selector", `<style>[class="a"]{stroke:red}</style>P`, false},
		{"stroke none rule", `<style>.a{stroke:none}</style>P`, true},
		{"stroke rule", `<style>.a{stroke:red}</style>P`, false},
		{"stroke rule on another class", `<style>.b{stroke:red}</style>P`, true},
		{"stroke rule on the type", `<style>g > path{stroke:red}</style>P`, false},
		{"stroke rule on any", `<style>*{stroke:red}</style>P`, false},
		{"stroke rule on an ancestor", `<style>.b{stroke:red}</style><g class="x b">P</g>`, false},
		{"stroke rule on an ancestor id", `<style>#b{stroke-width:2}</style><g id="b">P</g>`, false},
		{"marker rule", `<style>.a{marker-mid:url(#m)}</style>P`, false},
		{"filter rule", `<style>.a{filter:url(#m)}</style>P`, false},
		{"unknown property", `<style>.a{all:unset}</style>P`, false},
		{"media rule", `<style>@media print{.a{stroke:red}}</style>P`, false},
		{"pseudo-class", `<style>.b:hover{stroke:red}</style>P`, false},
		{"keyframes", `<style>@keyframes k{to{stroke:red}}</style>P`, false},
		{"import", `<style>@import url(x.css);</style>P`, false},
		{"external sheet", `<?xml-stylesheet href="x.css"?>P`, false},
		{"script may switch classes", `<style>.b{stroke:red}</style><script/>P`, false},
		{"use elsewhere", `<use href="#q"/><path id="q" d="M0 0h1"/>P`, true},
		{"used", `<use href="#q"/><g id="q">P</g>`, false},
		{"animation", `<circle r="1"><set attributeName="r" to="2"/></circle>P`, false},
	}
	for _, c := range cases {
		doc := parse(t, `<svg>`+strings.Replace(c.body, "P", p, 1)+`</svg>`)
		if got := known(Analyze(doc), doc); got != c.known {
			t.Errorf("%s: known=%v, want %v", c.name, got, c.known)
		}
	}

	// A page that inlines the document can switch classes too.
	doc := parse(t, `<svg><style>.b{stroke:red}</style>`+p+`</svg>`)
	refs := Analyze(doc)
	refs.PageCSS = true
	if known(refs, doc) {
		t.Error("page CSS: stroke taken as known")
	}
}

func TestCollinearUnderPlainStrokeRules(t *testing.T) {
	cases := []struct {
		css, extra string
		folds      bool
	}{
		{`path{stroke:red;stroke-width:2}`, ``, true},
		{`path{stroke:red;stroke-dasharray:2}`, ``, false},
		{`path{stroke:red}.m{marker-mid:url(#m)}`, ``, false},
		{`path{stroke:red}.f{filter:url(#m)}`, ``, false},
		{`path{stroke:red}`, `<use href="#p"/>`, false},
		{`path:hover{stroke:red}`, ``, false},
	}
	for _, c := range cases {
		doc := parse(t, `<svg><style>`+c.css+`</style><path id="p" d="M0 0L5 5L10 10"/>`+c.extra+`</svg>`)
		OptimizePaths(doc, Analyze(doc), 3, NewPathCache())
		got := string(dom.Serialize(doc))
		if folds := !strings.Contains(got, "5 5"); folds != c.folds {
			t.Errorf("%s%s: folded=%v, want %v: %s", c.css, c.extra, folds, c.folds, got)
		}
	}
}
