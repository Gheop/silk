package pass

import (
	"math"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func runMerge(t *testing.T, in string) string {
	t.Helper()
	doc := parse(t, in)
	MergePaths(doc, Analyze(doc), -1, NewPathCache())
	return string(dom.Serialize(doc))
}

func TestMergePaths(t *testing.T) {
	cases := []struct{ in, want string }{
		// Disjoint fills with identical attributes merge; a leading relative
		// moveto in the second path is absolute by definition and stays so.
		{`<svg><path fill="red" d="M0 0h1v1H0z"/><path fill="red" d="m10 10h1v1h-1z"/></svg>`,
			`<svg><path fill="red" d="M0 0h1v1H0zM10 10h1v1h-1z"/></svg>`},
		// Chains collapse into one.
		{`<svg><path d="M0 0h1"/><path d="M10 0h1"/><path d="M20 0h1"/></svg>`,
			`<svg><path d="M0 0h1M10 0h1M20 0h1"/></svg>`},
		// Different attributes: no merge.
		{`<svg><path fill="red" d="M0 0h1"/><path fill="blue" d="M10 0h1"/></svg>`,
			`<svg><path fill="red" d="M0 0h1"/><path fill="blue" d="M10 0h1"/></svg>`},
		// An intervening painted element breaks adjacency.
		{`<svg><path d="M0 0h1"/><rect/><path d="M10 0h1"/></svg>`,
			`<svg><path d="M0 0h1"/><rect/><path d="M10 0h1"/></svg>`},
		// An id blocks the merge.
		{`<svg><path id="a" d="M0 0h1"/><path d="M10 0h1"/></svg>`,
			`<svg><path id="a" d="M0 0h1"/><path d="M10 0h1"/></svg>`},
		// url() references block the merge (bounding-box-relative units).
		{`<svg><path fill="url(#g)" d="M0 0h1"/><path fill="url(#g)" d="M10 0h1"/></svg>`,
			`<svg><path fill="url(#g)" d="M0 0h1"/><path fill="url(#g)" d="M10 0h1"/></svg>`},
		// Overlapping evenodd fills must not merge: overlap becomes a hole.
		{`<svg><path fill-rule="evenodd" d="M0 0h10v10H0z"/><path fill-rule="evenodd" d="M5 5h10v10H5z"/></svg>`,
			`<svg><path fill-rule="evenodd" d="M0 0h10v10H0z"/><path fill-rule="evenodd" d="M5 5h10v10H5z"/></svg>`},
		// Disjoint evenodd is fine.
		{`<svg><path fill-rule="evenodd" d="M0 0h1v1H0z"/><path fill-rule="evenodd" d="M10 10h1v1h-1z"/></svg>`,
			`<svg><path fill-rule="evenodd" d="M0 0h1v1H0zM10 10h1v1h-1z"/></svg>`},
		// Overlapping strokes must not merge (paint order changes).
		{`<svg><path stroke="red" d="M0 0h10v10H0z"/><path stroke="red" d="M5 5h10v10H5z"/></svg>`,
			`<svg><path stroke="red" d="M0 0h10v10H0z"/><path stroke="red" d="M5 5h10v10H5z"/></svg>`},
		// Nearby strokes: bounding boxes inflate by the stroke; too close
		// does not merge, far enough does.
		{`<svg><path stroke="red" stroke-width="4" d="M0 0h10"/><path stroke="red" stroke-width="4" d="M0 3h10"/></svg>`,
			`<svg><path stroke="red" stroke-width="4" d="M0 0h10"/><path stroke="red" stroke-width="4" d="M0 3h10"/></svg>`},
		{`<svg><path stroke="red" stroke-width="4" d="M0 0h10"/><path stroke="red" stroke-width="4" d="M0 50h10"/></svg>`,
			`<svg><path stroke="red" stroke-width="4" d="M0 0h10M0 50h10"/></svg>`},
		// Partial opacity with overlap: no merge (double-painting shows).
		{`<svg><path fill-opacity=".5" d="M0 0h10v10H0z"/><path fill-opacity=".5" d="M5 5h10v10H5z"/></svg>`,
			`<svg><path fill-opacity=".5" d="M0 0h10v10H0z"/><path fill-opacity=".5" d="M5 5h10v10H5z"/></svg>`},
		// A sheet of class rules that only paint fills leaves the decision
		// to the geometry.
		{`<svg><style>.a{fill:red}</style><path class="a" d="M0 0h1"/><path class="a" d="M10 0h1"/></svg>`,
			`<svg><style>.a{fill:red}</style><path class="a" d="M0 0h1M10 0h1"/></svg>`},
		// Selectors on position or state could tell the paths apart, or
		// change when one goes.
		{`<svg><style>path:first-child{fill:red}</style><path d="M0 0h1"/><path d="M10 0h1"/></svg>`,
			`<svg><style>path:first-child{fill:red}</style><path d="M0 0h1"/><path d="M10 0h1"/></svg>`},
		{`<svg><style>path+path{fill:red}</style><path d="M0 0h1"/><path d="M10 0h1"/></svg>`,
			`<svg><style>path+path{fill:red}</style><path d="M0 0h1"/><path d="M10 0h1"/></svg>`},
		{`<svg><style>[d]{fill:red}</style><path d="M0 0h1"/><path d="M10 0h1"/></svg>`,
			`<svg><style>[d]{fill:red}</style><path d="M0 0h1"/><path d="M10 0h1"/></svg>`},
		// A stroke or marker from the sheet, on the path or inherited, is
		// beyond the attribute checks.
		{`<svg><style>.a{stroke:red;stroke-width:9}</style><path class="a" d="M0 0h1"/><path class="a" d="M10 0h1"/></svg>`,
			`<svg><style>.a{stroke:red;stroke-width:9}</style><path class="a" d="M0 0h1"/><path class="a" d="M10 0h1"/></svg>`},
		{`<svg><style>g{marker-end:url(#m)}</style><g><path d="M0 0h1"/><path d="M10 0h1"/></g></svg>`,
			`<svg><style>g{marker-end:url(#m)}</style><g><path d="M0 0h1"/><path d="M10 0h1"/></g></svg>`},
		// A rule for another class or element type does not reach the paths.
		{`<svg><style>.b{stroke:red}rect{filter:url(#f)}</style><path class="a" d="M0 0h1"/><path class="a" d="M10 0h1"/></svg>`,
			`<svg><style>.b{stroke:red}rect{filter:url(#f)}</style><path class="a" d="M0 0h1M10 0h1"/></svg>`},
		// Paint servers resolve against each element's box.
		{`<svg><style>.a{fill:url(#g)}</style><path class="a" d="M0 0h1"/><path class="a" d="M10 0h1"/></svg>`,
			`<svg><style>.a{fill:url(#g)}</style><path class="a" d="M0 0h1"/><path class="a" d="M10 0h1"/></svg>`},
		// A script can do anything.
		{`<svg><script>x()</script><path d="M0 0h1"/><path d="M10 0h1"/></svg>`,
			`<svg><script>x()</script><path d="M0 0h1"/><path d="M10 0h1"/></svg>`},
		// Markers block the merge (vertices change).
		{`<svg><path marker-mid="url(#m)" d="M0 0h1"/><path marker-mid="url(#m)" d="M10 0h1"/></svg>`,
			`<svg><path marker-mid="url(#m)" d="M0 0h1"/><path marker-mid="url(#m)" d="M10 0h1"/></svg>`},
	}
	for _, tc := range cases {
		if got := runMerge(t, tc.in); got != tc.want {
			t.Errorf("MergePaths(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}
}

func TestMergePathsKeepsSwitchChildren(t *testing.T) {
	// Direct children of <switch> are alternatives, not layers: only the
	// first eligible one renders, so merging would graft never-rendered
	// geometry onto it.
	in := `<svg><switch><path d="M0 0h1" systemLanguage="fr"/><path d="M10 0h1"/></switch></svg>`
	if got := runMerge(t, in); got != in {
		t.Errorf("switch children merged:\n got: %q\nwant: %q", got, in)
	}
}

func TestMergePathsKeepsMarkerCarriers(t *testing.T) {
	// marker-end renders at the end of the whole path: joining two such
	// paths deletes the marker at the seam even with identical attributes.
	in := `<svg><path marker-end="url(#m)" d="M0 0h1"/><path marker-end="url(#m)" d="M10 0h1"/><marker id="m"><path d="M0 0h1v1z"/></marker></svg>`
	if got := runMerge(t, in); got != in {
		t.Errorf("marker paths merged:\n got: %q\nwant: %q", got, in)
	}
}

func TestMergePathsKeepsPathsWithChildren(t *testing.T) {
	// A title or an animation belongs to its own path: merging would drop
	// the absorbed path's children and animate geometry that was static.
	for _, in := range []string{
		`<svg><path fill="red" d="M0 0h1"><animate attributeName="fill" to="blue"/></path><path fill="red" d="M9 0h1"/></svg>`,
		`<svg><path d="M0 0h1"><title>one</title></path><path d="M9 0h1"><title>two</title></path></svg>`,
	} {
		if got := runMerge(t, in); got != in {
			t.Errorf("paths with children merged:\n got: %q\nwant: %q", got, in)
		}
	}
}

func TestMergePathsKeepsVectorEffect(t *testing.T) {
	// Under non-scaling-stroke the user-space stroke width says nothing
	// about the rendered reach, so overlap cannot be ruled out.
	in := `<svg><g transform="scale(.1)"><path vector-effect="non-scaling-stroke" stroke="red" d="M0 0h1"/><path vector-effect="non-scaling-stroke" stroke="red" d="M9 0h1"/></g></svg>`
	if got := runMerge(t, in); got != in {
		t.Errorf("non-scaling-stroke paths merged:\n got: %q\nwant: %q", got, in)
	}
}

func TestMergePathsKeepsBBoxRelativeCSS(t *testing.T) {
	// clip-path: inset() and friends are relative to the element's own
	// bounding box even without a url() reference.
	in := `<svg><path clip-path="inset(0 50% 0 0)" d="M0 0h1"/><path clip-path="inset(0 50% 0 0)" d="M9 0h1"/></svg>`
	if got := runMerge(t, in); got != in {
		t.Errorf("inset-clipped paths merged:\n got: %q\nwant: %q", got, in)
	}
}

func TestMergePathsSeparatesByHulls(t *testing.T) {
	merge := func(in string, prec int) string {
		doc := parse(t, in)
		MergePaths(doc, Analyze(doc), prec, NewPathCache())
		return string(dom.Serialize(doc))
	}
	// Two triangles share a box but lie on either side of its diagonal,
	// 0.74 apart: at 3 decimals their hulls clear the 0.2 margin.
	in := `<svg><path fill="red" d="M0 0h10L0 9z"/><path fill="red" d="M10 10H0l10-9z"/></svg>`
	want := `<svg><path fill="red" d="M0 0h10L0 9M10 10H0l10-9"/></svg>`
	if got := merge(in, 3); got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	// At 2 decimals the margin is 2 units: too close to merge, as are
	// exact coordinates, which have no grid to size it on.
	for _, prec := range []int{2, -1} {
		if got := merge(in, prec); got != in {
			t.Errorf("prec %d: close neighbours merged: %s", prec, got)
		}
	}
	// Disjoint boxes keep the same margin: squares 0.05 apart would blend
	// their facing edges into one coverage.
	in2 := `<svg><path fill="red" d="M0 0h1v1H0z"/><path fill="red" d="M1.05 0h1v1h-1z"/></svg>`
	if got := merge(in2, 3); got != in2 {
		t.Errorf("close boxes merged: %s", got)
	}
	in2 = `<svg><path fill="red" d="M0 0h1v1H0z"/><path fill="red" d="M2 0h1v1H2z"/></svg>`
	if got := merge(in2, 3); got == in2 {
		t.Errorf("distant boxes not merged: %s", got)
	}
	// Touching triangles stay apart: touching shapes may cancel windings
	// or blend their shared edge.
	in = `<svg><path fill="red" d="M0 0h10L0 10z"/><path fill="red" d="M10 10H0l10-10z"/></svg>`
	if got := merge(in, 3); got != in {
		t.Errorf("touching hulls merged: %s", got)
	}
	// A stroke widens the reach: the miter reach of a width-1 stroke spans
	// the 0.74 gap.
	in = `<svg><path fill="red" stroke="#000" d="M0 0h10L0 9z"/><path fill="red" stroke="#000" d="M10 10H0l10-9z"/></svg>`
	if got := merge(in, 3); got != in {
		t.Errorf("stroked neighbours merged: %s", got)
	}
}

func TestHullsApart(t *testing.T) {
	sq := func(x, y float64) hull {
		return convexHull([]point{{x, y}, {x + 1, y}, {x + 1, y + 1}, {x, y + 1}, {x + .5, y + .5}})
	}
	if got := len(sq(0, 0).pts); got != 4 {
		t.Fatalf("square hull has %d points", got)
	}
	if !hullsApart(sq(0, 0), sq(2, 0), 0.5) || hullsApart(sq(0, 0), sq(2, 0), 1) {
		t.Error("gap of 1 between squares misjudged")
	}
	seg := convexHull([]point{{0, 0}, {10, 10}})
	if !hullsApart(seg, convexHull([]point{{6, 4}}), 0) || hullsApart(seg, convexHull([]point{{5, 5}}), 0) {
		t.Error("point against a diagonal segment misjudged")
	}
}

func TestAddArcHoldsTheArc(t *testing.T) {
	// A half circle from (0,0) to (2,0) drawn clockwise on screen (sweep 1)
	// bulges up to (1,-1); the other sweep bulges down.
	for _, c := range []struct {
		sweep      bool
		wantY, bad float64
	}{{true, -1, 0.5}, {false, 1, -0.5}} {
		var pts []point
		if !addArc(func(x, y float64) { pts = append(pts, point{x, y}) }, 0, 0, 1, 1, 0, false, c.sweep, 2, 0) {
			t.Fatal("arc refused")
		}
		h := convexHull(append(pts, point{0, 0}))
		if !hullContains(h, point{1, c.wantY}) || hullContains(h, point{1, c.bad}) {
			t.Errorf("sweep %v: hull %v misses the bulge", c.sweep, h.pts)
		}
	}
	// Points of rotated elliptical arcs, scaled up or not, stay inside;
	// the center form honours the flags and passes through both ends.
	for _, r := range []float64{1, 4} {
		for _, large := range []bool{false, true} {
			for _, sweep := range []bool{false, true} {
				x0, y0, x, y := 3.0, 1.0, -2.0, 4.0
				e, ok := arcCenter(x0, y0, 2*r, r, 30, large, sweep, x, y)
				if !ok {
					t.Fatal("center refused")
				}
				if sx, sy := e.at(e.theta, 1); math.Hypot(sx-x0, sy-y0) > 1e-9 {
					t.Errorf("start (%v, %v)", sx, sy)
				}
				if ex, ey := e.at(e.theta+e.delta, 1); math.Hypot(ex-x, ey-y) > 1e-9 {
					t.Errorf("end (%v, %v)", ex, ey)
				}
				if (math.Abs(e.delta) > math.Pi) != large && r == 4 || (e.delta > 0) != sweep {
					t.Errorf("r %v large %v sweep %v: delta %v", r, large, sweep, e.delta)
				}
				var pts []point
				addArc(func(x, y float64) { pts = append(pts, point{x, y}) }, x0, y0, 2*r, r, 30, large, sweep, x, y)
				h := convexHull(append(pts, point{x0, y0}))
				for k := 0; k <= 200; k++ {
					px, py := e.at(e.theta+e.delta*float64(k)/200, 1)
					if !hullContains(h, point{px, py}) {
						t.Errorf("r %v large %v sweep %v: (%v, %v) outside", r, large, sweep, px, py)
						break
					}
				}
			}
		}
	}
}

func hullContains(h hull, p point) bool {
	n := len(h.pts)
	for i := range n {
		a, b := h.pts[i], h.pts[(i+1)%n]
		if (b.x-a.x)*(p.y-a.y)-(b.y-a.y)*(p.x-a.x) < -1e-9 {
			return false
		}
	}
	return true
}

func TestMergePathsReadsAncestorStyle(t *testing.T) {
	// Outlined text under a style that only sizes a stroke nobody paints
	// merges like any fill.
	in := `<svg><g style="stroke-width:2;stroke-linejoin:round"><path fill="red" d="M0 0h1v1H0z"/><path fill="red" d="M5 0h1v1H5z"/></g></svg>`
	if got := runMerge(t, in); got == in {
		t.Errorf("unstroked paths under a stroke-width style not merged: %s", got)
	}
	// A painted stroke whose miter limit or width comes from a style has
	// an unknown reach: the paths stay apart.
	for _, style := range []string{"stroke-miterlimit:40", "stroke-width:9"} {
		in = `<svg><g style="` + style + `"><path fill="red" stroke="#000" d="M0 0h1v1H0z"/><path fill="red" stroke="#000" d="M5 0h1v1H5z"/></g></svg>`
		if got := runMerge(t, in); got != in {
			t.Errorf("%s: stroked paths merged: %s", style, got)
		}
	}
	// A miter limit set on an ancestor widens the reach: width 4 at the
	// default limit reaches 8 and merges at a gap of 50, at limit 20 it
	// reaches 40 and does not. An invalid limit on the path falls back to
	// the ancestor's.
	for _, lim := range []string{``, ` stroke-miterlimit="x"`} {
		in = `<svg><g stroke-miterlimit="20"><path stroke="red" stroke-width="4"` + lim + ` d="M0 0h10"/><path stroke="red" stroke-width="4"` + lim + ` d="M0 50h10"/></g></svg>`
		if got := runMerge(t, in); got != in {
			t.Errorf("%q: paths within an inherited miter reach merged: %s", lim, got)
		}
	}
	// A style that paints the stroke blocks it too.
	in = `<svg><g style="stroke:#000"><path fill="red" d="M0 0h1v1H0z"/><path fill="red" d="M5 0h1v1H5z"/></g></svg>`
	if got := runMerge(t, in); got != in {
		t.Errorf("paths under a stroke style merged: %s", got)
	}
}

func TestMergePathsKeepsInheritedPaintServers(t *testing.T) {
	// A pattern or gradient set on the group still resolves against each
	// path's own bounding box: merging would stretch it over both.
	in := `<svg><g fill="url(#p)"><path d="M0 0h10v10H0z"/><path d="M50 0h10v10H50z"/></g><pattern id="p" width=".5" height=".5"><path d="M0 0h1v1H0z"/></pattern></svg>`
	if got := runMerge(t, in); got != in {
		t.Errorf("paths under an inherited paint server merged:\n got: %q\nwant: %q", got, in)
	}
}
