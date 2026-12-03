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
		if got, _ := noopSafeElement(p); got != c.want {
			t.Errorf("%s: got %v, want %v", c.svg, got, c.want)
		}
	}
}
