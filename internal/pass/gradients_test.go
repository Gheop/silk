package pass

import (
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func runShareStops(t *testing.T, in string) string {
	t.Helper()
	doc := parse(t, in)
	ShareGradientStops(doc, Analyze(doc))
	return string(dom.Serialize(doc))
}

// stops is a ramp long enough for sharing to pay.
const stops = `<stop offset="0" stop-color="#ff3405"/><stop offset=".25" stop-color="#f22d05"/><stop offset=".5" stop-color="#d31b02"/><stop offset="1" stop-color="#9e0000"/>`

func TestShareGradientStops(t *testing.T) {
	cases := []struct{ in, want string }{
		// Identical ramps move to a new bare holder; members keep their
		// geometry and point to it.
		{`<svg><defs><linearGradient id="a" x2="1">` + stops + `</linearGradient><linearGradient id="b" y2="1">` + stops + `</linearGradient></defs></svg>`,
			`<svg xmlns:xlink="http://www.w3.org/1999/xlink"><defs><linearGradient id="g0">` + stops + `</linearGradient><linearGradient id="a" x2="1" xlink:href="#g0"/><linearGradient id="b" y2="1" xlink:href="#g0"/></defs></svg>`},
		// A bare member already holds the ramp: no new element.
		{`<svg xmlns:xlink="http://www.w3.org/1999/xlink"><linearGradient id="h">` + stops + `</linearGradient><linearGradient id="b" y2="1">` + stops + `</linearGradient></svg>`,
			`<svg xmlns:xlink="http://www.w3.org/1999/xlink"><linearGradient id="h">` + stops + `</linearGradient><linearGradient id="b" y2="1" xlink:href="#h"/></svg>`},
	}
	for _, tc := range cases {
		if got := runShareStops(t, tc.in); got != tc.want {
			t.Errorf("ShareGradientStops(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}
}

func TestShareGradientStopsLeavesUnsafeGradients(t *testing.T) {
	cases := []string{
		// An href already set: its inherited attributes would change.
		`<svg><linearGradient id="a" href="#z">` + stops + `</linearGradient><linearGradient id="b">` + stops + `</linearGradient></svg>`,
		// Stops that resolve against their gradient (currentColor).
		`<svg><linearGradient id="a" color="red"><stop offset="0" stop-color="currentColor"/>` + stops + `</linearGradient><linearGradient id="b"><stop offset="0" stop-color="currentColor"/>` + stops + `</linearGradient></svg>`,
		// A stylesheet may select stops by structure.
		`<svg><style>stop{stop-color:red}</style><linearGradient id="a">` + stops + `</linearGradient><linearGradient id="b" x2="1">` + stops + `</linearGradient></svg>`,
		// Linear and radial ramps stay apart.
		`<svg><linearGradient id="a">` + stops + `</linearGradient><radialGradient id="b">` + stops + `</radialGradient></svg>`,
		// The xlink prefix is bound elsewhere.
		`<svg xmlns:xlink="urn:other"><linearGradient id="a" x2="1">` + stops + `</linearGradient><linearGradient id="b">` + stops + `</linearGradient></svg>`,
		// A short ramp does not pay for the href.
		`<svg><linearGradient id="a" x2="1"><stop offset="0"/></linearGradient><linearGradient id="b"><stop offset="0"/></linearGradient></svg>`,
	}
	for _, in := range cases {
		if got := runShareStops(t, in); got != in {
			t.Errorf("ShareGradientStops changed %q\n got: %q", in, got)
		}
	}
}

func TestShareGradientStopsAvoidsReferencedIDs(t *testing.T) {
	// g0 is referenced (dangling): the holder must not take that id.
	in := `<svg><rect fill="url(#g0)"/><linearGradient id="a" x2="1">` + stops + `</linearGradient><linearGradient id="b" y2="1">` + stops + `</linearGradient></svg>`
	got := runShareStops(t, in)
	if !strings.Contains(got, `<linearGradient id="g1">`) {
		t.Errorf("holder id: got %q", got)
	}
}

func TestShareGradientStopsForPage(t *testing.T) {
	run := func(in string) string {
		doc := parse(t, in)
		refs := Analyze(doc)
		refs.PageCSS = true
		ShareGradientStops(doc, refs)
		return string(dom.Serialize(doc))
	}
	cases := []struct{ name, in, want string }{
		// No new id: the member whose attributes the other sets too holds
		// the ramp.
		{"member holds",
			`<svg><linearGradient id="a" x2="1" gradientTransform="rotate(9)">` + stops + `</linearGradient><linearGradient id="b" x2="2">` + stops + `</linearGradient></svg>`,
			`<svg xmlns:xlink="http://www.w3.org/1999/xlink"><linearGradient id="a" x2="1" gradientTransform="rotate(9)" xlink:href="#b"/><linearGradient id="b" x2="2">` + stops + `</linearGradient></svg>`},
		// Each member sets something the other lacks: it would inherit it.
		{"no member covered",
			`<svg><linearGradient id="a" x2="1">` + stops + `</linearGradient><linearGradient id="b" y2="1">` + stops + `</linearGradient></svg>`,
			`<svg><linearGradient id="a" x2="1">` + stops + `</linearGradient><linearGradient id="b" y2="1">` + stops + `</linearGradient></svg>`},
	}
	for _, c := range cases {
		if got := run(c.in); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestShareGradientStopsForPageKeepsSelectorPaths(t *testing.T) {
	cases := map[string]string{
		// .brand stop{} would lose its match.
		"class": `<svg><linearGradient id="a" class="brand" x2="1">` + stops + `</linearGradient><linearGradient id="b" class="brand" x2="2">` + stops + `</linearGradient></svg>`,
		// #icon stop{} would lose the member's stops, moved outside #icon.
		"parents": `<svg><g id="icon"><linearGradient id="a" x2="1">` + stops + `</linearGradient></g><g id="other"><linearGradient id="b" x2="2">` + stops + `</linearGradient></g></svg>`,
	}
	for name, in := range cases {
		doc := parse(t, in)
		refs := Analyze(doc)
		refs.PageCSS = true
		ShareGradientStops(doc, refs)
		if got := string(dom.Serialize(doc)); got != in {
			t.Errorf("%s: changed\n got %s", name, got)
		}
	}
}
