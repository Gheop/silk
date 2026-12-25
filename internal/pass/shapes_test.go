package pass

import (
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func runShapes(t *testing.T, in string) string {
	t.Helper()
	doc := parse(t, in)
	ConvertShapes(doc, Analyze(doc))
	return string(dom.Serialize(doc))
}

func TestConvertShapes(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<svg><line x1="10" y1="0" x2="10" y2="50" stroke="red"/></svg>`,
			`<svg><path stroke="red" d="M10 0L10 50"/></svg>`},
		// Missing coordinates default to zero.
		{`<svg><line x2="5" y2="5" stroke="red"/></svg>`,
			`<svg><path stroke="red" d="M0 0L5 5"/></svg>`},
		{`<svg><rect x="1" y="2" width="30" height="40"/></svg>`,
			`<svg><path d="M1 2h30v40h-30z"/></svg>`},
		{`<svg><polygon points="1,2 3,4 5 6"/></svg>`,
			`<svg><path d="M1 2 3 4 5 6z"/></svg>`},
		// A sign or a second dot separates coordinates too.
		{`<svg><polygon points="10-5-3.5.5 7-8"/></svg>`,
			`<svg><path d="M10-5-3.5 .5 7-8z"/></svg>`},
		{`<svg><polyline points="1 2 3 4"/></svg>`,
			`<svg><path d="M1 2 3 4"/></svg>`},
		// Children move along with the renamed element.
		{`<svg><rect width="3" height="4"><title>t</title></rect></svg>`,
			`<svg><path d="M0 0h3v4h-3z"><title>t</title></path></svg>`},
		// Rounded rects, units, zero sizes, odd point counts: untouched.
		{`<svg><rect width="30" height="40" rx="3"/></svg>`,
			`<svg><rect width="30" height="40" rx="3"/></svg>`},
		{`<svg><rect style="fill:red;rx:3px" width="30" height="40"/></svg>`,
			`<svg><rect style="fill:red;rx:3px" width="30" height="40"/></svg>`},
		{`<svg><line x1="10%" y1="0" x2="1" y2="1"/></svg>`,
			`<svg><line x1="10%" y1="0" x2="1" y2="1"/></svg>`},
		{`<svg><rect width="0" height="40"/></svg>`,
			`<svg><rect width="0" height="40"/></svg>`},
		{`<svg><polygon points="1 2 3"/></svg>`,
			`<svg><polygon points="1 2 3"/></svg>`},
		// A stylesheet can match by element type: everything stays.
		{`<svg><style>line{stroke:red}</style><line x2="5" y2="5"/></svg>`,
			`<svg><style>line{stroke:red}</style><line x2="5" y2="5"/></svg>`},
	}
	for _, tc := range cases {
		if got := runShapes(t, tc.in); got != tc.want {
			t.Errorf("ConvertShapes(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}
}

func TestConvertShapesKeepsPrefix(t *testing.T) {
	// A prefixed shape resolves its namespace through the prefix; dropping
	// it on rename would rebind the element to the in-scope default.
	in := `<svg xmlns="http://www.w3.org/2000/svg"><s:g xmlns="urn:x" xmlns:s="http://www.w3.org/2000/svg"><s:rect x="1" y="1" width="2" height="3"/></s:g></svg>`
	got := runShapes(t, in)
	if !strings.Contains(got, "<s:path") {
		t.Errorf("prefix lost on shape conversion: %q", got)
	}
}

func TestConvertShapesKeepsRectUnderMarkers(t *testing.T) {
	// Markers apply to path, line, polyline and polygon in browsers, not to
	// rect: converting it would make the inherited markers appear.
	in := `<svg><g marker-start="url(#m)"><rect width="1" height="1"/></g><marker id="m"/></svg>`
	if got := runShapes(t, in); got != in {
		t.Errorf("rect under markers converted:\n got: %q\nwant: %q", got, in)
	}
}

func TestConvertShapesKeepsAnimatedGeometry(t *testing.T) {
	cases := []struct {
		body     string
		converts bool
	}{
		{`<rect width="3" height="4"><animate attributeName="x" to="5"/></rect>`, false},
		{`<polygon points="1 2 3 4 5 6"><animate attributeName="points" to="0 0 1 1 2 0"/></polygon>`, false},
		{`<line x2="5"><set to="5"/></line>`, false},
		{`<rect id="r" width="3" height="4"/><animate href="#r" attributeName="width" to="5"/>`, false},
		{`<rect width="3" height="4"><animate attributeName="fill" to="red"/></rect>`, true},
		{`<rect width="3" height="4"/><circle r="1"><animate attributeName="r" to="5"/></circle>`, true},
	}
	for _, c := range cases {
		in := `<svg>` + c.body + `</svg>`
		if got := runShapes(t, in); (got != in) != c.converts {
			t.Errorf("%s: converted=%v, want %v: %s", in, got != in, c.converts, got)
		}
	}
}

func TestConvertShapesUnderStylesheet(t *testing.T) {
	cases := []struct {
		name, css, shape string
		converts         bool
	}{
		{"class rule", `.a{fill:red}`, `<polygon class="a" points="1 2 3 4 5 6"/>`, true},
		{"rule on the type", `polygon{fill:red}`, `<polygon points="1 2 3 4 5 6"/>`, false},
		{"rule on path", `path{fill:red}`, `<polygon points="1 2 3 4 5 6"/>`, false},
		{"rule on another type", `text{fill:red}`, `<polygon points="1 2 3 4 5 6"/>`, true},
		{"rule on path of another class", `path.b{fill:red}`, `<polygon class="a" points="1 2 3 4 5 6"/>`, true},
		{"twin selectors", `line, polygon,path{fill:red}`, `<polygon points="1 2 3 4 5 6"/>`, true},
		{"twins in other contexts", `.b polygon,.c path{fill:red}`, `<polygon points="1 2 3 4 5 6"/>`, false},
		{"twins of other classes", `polygon.a,path.b{fill:red}`, `<polygon class="a" points="1 2 3 4 5 6"/>`, false},
		{"position selector", `.a:nth-of-type(2){fill:red}`, `<polygon class="a" points="1 2 3 4 5 6"/>`, false},
		{"rect", `.a{fill:red}`, `<rect class="a" width="3" height="4"/>`, true},
		{"rect rounded by a rule", `.a{rx:3px}`, `<rect class="a" width="3" height="4"/>`, false},
		{"rect sized by a rule", `rect,path{width:9px}`, `<rect width="3" height="4"/>`, false},
		{"rect under marker rules", `g{marker-start:url(#m)}`, `<rect width="3" height="4"/>`, false},
		{"rule drawing paths", `.a{d:path("M0 0h9")}`, `<rect class="a" width="3" height="4"/>`, false},
	}
	for _, c := range cases {
		in := `<svg><style>` + c.css + `</style>` + c.shape + `</svg>`
		if got := runShapes(t, in); (got != in) != c.converts {
			t.Errorf("%s: converted=%v, want %v: %s", c.name, got != in, c.converts, got)
		}
	}
	in := `<svg><style>.a{fill:red}</style><script/><rect width="3" height="4"/></svg>`
	if got := runShapes(t, in); got != in {
		t.Errorf("converted under a script: %s", got)
	}
}

func TestConvertShapesUnderPageCSS(t *testing.T) {
	// The page may add class b to the polygon later.
	in := `<svg><style>polygon.b{fill:red}</style><polygon points="1 2 3 4 5 6"/></svg>`
	doc := parse(t, in)
	refs := Analyze(doc)
	refs.PageCSS = true
	ConvertShapes(doc, refs)
	if got := string(dom.Serialize(doc)); got != in {
		t.Errorf("converted: %s", got)
	}
}
