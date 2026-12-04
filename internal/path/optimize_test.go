package path

import (
	"bytes"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func opt(t *testing.T, d string, o Options) string {
	t.Helper()
	cs, err := Parse([]byte(d))
	if err != nil {
		t.Fatalf("Parse(%q): %v", d, err)
	}
	out := Optimize(cs, o)
	if _, err := Parse(out); err != nil {
		t.Fatalf("Optimize(%q) = %q does not re-parse: %v", d, out, err)
	}
	return string(out)
}

var exact = Options{Precision: -1}

func TestOptimizeEncodingChoices(t *testing.T) {
	cases := []struct {
		in   string
		o    Options
		want string
	}{
		// Relative wins on large coordinates.
		{"M100 100L110 110", exact, "M100 100l10 10"},
		// Axis-aligned linetos become h/v.
		{"M0 0L10 0", exact, "M0 0h10"},
		{"M0 0L0 10", exact, "M0 0v10"},
		{"M0 0H10V10", exact, "M0 0h10v10"},
		// Smooth cubic when the control mirrors the previous one. (Controls
		// are perturbed off the exact-quadratic degeneracy.)
		{
			"M0 0C10 11 20 10 30 0C40 -10 50 -9 60 0",
			exact,
			"M0 0c10 11 20 10 30 0s20-9 30 0",
		},
		// A cubic that is exactly an elevated quadratic stays a cubic, even
		// unstroked: Skia and tiny-skia flatten a quadratic to about 1/8 px
		// and a cubic four times finer, which moved glyph edges of outlined
		// text past the gate on 63 stress files.
		{
			"M0 0C10 10 20 10 30 0C40 -10 50 -10 60 0",
			Options{Precision: -1, RemoveNoops: true},
			"M0 0c10 10 20 10 30 0s20-10 30 0",
		},
		{
			"M0 0C10 10 20 10 30 0C40 -10 50 -10 60 0",
			exact,
			"M0 0c10 10 20 10 30 0s20-10 30 0",
		},
		// A fill closes its subpaths itself: a last line back to the start
		// becomes z, and a z goes when the path ends or the next moveto is
		// no longer without it. Strokable paths keep both.
		{
			"M10 10H30V30H10V10M60 10H80V30H60V10",
			Options{Precision: -1, RemoveNoops: true},
			"M10 10h20v20H10zm50 0h20v20H60",
		},
		{"M10 10H30V30H10V10", exact, "M10 10h20v20H10V10"},
		{
			"M0 0C5 5 5 0 0 0ZM9 9H10V10Z",
			Options{Precision: -1, RemoveNoops: true},
			"M0 0c5 5 5 0 0 0M9 9h1v1",
		},
		{"M0 0C5 5 5 0 0 0ZM9 9H10V10Z", exact, "M0 0c5 5 5 0 0 0zM9 9h1v1z"},
		// A line back to the start before more drawing stays a line.
		{
			"M0 0H10V10H0V0L5 5",
			Options{Precision: -1, RemoveNoops: true},
			"M0 0h10v10H0V0l5 5",
		},
		// Smooth quadratic.
		{"M0 0Q5 5 10 0Q15 -5 20 0", exact, "M0 0q5 5 10 0t10 0"},
		// First cubic with control at the current point is smooth too.
		{"M0 0C0 0 20 10 30 0", exact, "M0 0s20 10 30 0"},
		// Arc stays an arc, flags repack.
		{"M0 0A5 5 0 0 1 10 10", exact, "M0 0a5 5 0 0110 10"},
		// Absolute wins when relative deltas are longer (and rides the
		// implicit repeat after the moveto).
		{"M100.5 100.5L0 0", exact, "M100.5 100.5 0 0"},
		// Rounding.
		{"M0 0L1.23456 7.891011", Options{Precision: 2}, "M0 0l1.23 7.89"},
		// Implicit repeats survive.
		{"M0 0L1 2L3 4L5 6", exact, "M0 0l1 2 2 2 2 2"},
		// z is preserved and lowercased.
		{"M0 0L5 5Z", exact, "M0 0l5 5z"},
	}
	for _, tc := range cases {
		if got := opt(t, tc.in, tc.o); got != tc.want {
			t.Errorf("Optimize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOptimizeNoopRemoval(t *testing.T) {
	on := Options{Precision: -1, RemoveNoops: true}
	cases := []struct {
		in   string
		o    Options
		want string
	}{
		{"M0 0L0 0L10 10", on, "M0 0l10 10"},
		// Gate off: the zero-length segment survives (as a shorthand).
		{"M0 0L0 0L10 10", exact, "M0 0h0l10 10"},
		// Empty subpaths drop, including their close.
		{"M0 0L5 5M10 10M20 20L30 30", on, "M0 0l5 5M20 20l10 10"},
		{"M0 0L5 5M10 10z", on, "M0 0l5 5"},
		{"M0 0L5 5M10 10", on, "M0 0l5 5"},
		// Duplicate close.
		{"M0 0L5 5zz", on, "M0 0l5 5z"},
		// A zero-length segment before a smooth command must stay: removing
		// it would change the smooth command's reflected control point.
		// (Both flat curves legitimately become lines here.)
		{
			"M0 0C1 1 2 2 3 3L3 3S5 5 6 6",
			on,
			"M0 0l3 3h0l3 3",
		},
		// Zero-length curve drops when nothing reflects off it.
		{"M0 0C0 0 0 0 0 0L5 5", on, "M0 0l5 5"},
		// The subpath start moves with a replaced moveto.
		{"M1 1M2 2l1 1zl3 0", on, "M2 2l1 1zh3"},
	}
	for _, tc := range cases {
		if got := opt(t, tc.in, tc.o); got != tc.want {
			t.Errorf("Optimize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// In exact mode the emitted commands must replay to bit-identical geometry.
func TestOptimizeExactGeometry(t *testing.T) {
	paths := []string{
		"M100 100L110 110H5V-3l-2-2z",
		"M0 0C10 11 20 10 30 0C40 -10 50 -9 60 0S80 10 90 0",
		"M0 0Q5 5 10 0Q15 -5 20 0T30 0t5 5",
		"M0 0A5 5 30 1 0 10 10a2 2 0 015 5",
		"M.5.5l.1.1c.1.2 .2.2 .3.3",
		"M1e3 1e-3L2e3 5",
	}
	for _, p := range paths {
		cs, _ := Parse([]byte(p))
		out := Optimize(cs, exact)
		back, err := Parse(out)
		if err != nil {
			t.Errorf("%q -> %q: %v", p, out, err)
			continue
		}
		a, b := trace(cs), trace(back)
		if len(a) != len(b) {
			t.Errorf("%q -> %q: trace length %d != %d", p, out, len(a), len(b))
			continue
		}
		for i := range a {
			if a[i] != b[i] {
				t.Errorf("%q -> %q: trace[%d] = %v, want %v", p, out, i, b[i], a[i])
			}
		}
	}
}

// Rounding error must not accumulate across long runs of relative commands.
func TestOptimizeNoDrift(t *testing.T) {
	d := "M0 0"
	for range 1000 {
		d += "l.333 0"
	}
	cs, _ := Parse([]byte(d))
	out := Optimize(cs, Options{Precision: 2})
	back, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	tr := trace(back)
	endX := tr[len(tr)-1][0]
	if math.Abs(endX-333.0) > 0.005 {
		t.Errorf("end x = %v, want 333 within 0.005", endX)
	}
}

// trace replays a command list, returning every consumer-visible absolute
// point (control points included, reflections resolved).
func trace(cs []Cmd) [][2]float64 {
	var out [][2]float64
	var cx, cy, sx, sy float64
	var c2x, c2y, qcx, qcy float64
	prevC, prevQ := false, false
	for _, c := range cs {
		rel := c.Op >= 'a'
		ax := func(v float64) float64 {
			if rel {
				return cx + v
			}
			return v
		}
		ay := func(v float64) float64 {
			if rel {
				return cy + v
			}
			return v
		}
		wasC, wasQ := false, false
		switch c.Op | 0x20 {
		case 'm':
			cx, cy = ax(c.Args[0]), ay(c.Args[1])
			sx, sy = cx, cy
		case 'z':
			cx, cy = sx, sy
		case 'l', 't':
			if c.Op|0x20 == 't' {
				tx, ty := cx, cy
				if prevQ {
					tx, ty = 2*cx-qcx, 2*cy-qcy
				}
				qcx, qcy = tx, ty
				out = append(out, [2]float64{tx, ty})
				wasQ = true
			}
			cx, cy = ax(c.Args[0]), ay(c.Args[1])
		case 'h':
			cx = ax(c.Args[0])
		case 'v':
			if rel {
				cy += c.Args[0]
			} else {
				cy = c.Args[0]
			}
		case 'c':
			out = append(out, [2]float64{ax(c.Args[0]), ay(c.Args[1])})
			c2x, c2y = ax(c.Args[2]), ay(c.Args[3])
			out = append(out, [2]float64{c2x, c2y})
			cx, cy = ax(c.Args[4]), ay(c.Args[5])
			wasC = true
		case 's':
			tx, ty := cx, cy
			if prevC {
				tx, ty = 2*cx-c2x, 2*cy-c2y
			}
			out = append(out, [2]float64{tx, ty})
			c2x, c2y = ax(c.Args[0]), ay(c.Args[1])
			out = append(out, [2]float64{c2x, c2y})
			cx, cy = ax(c.Args[2]), ay(c.Args[3])
			wasC = true
		case 'q':
			qcx, qcy = ax(c.Args[0]), ay(c.Args[1])
			out = append(out, [2]float64{qcx, qcy})
			cx, cy = ax(c.Args[2]), ay(c.Args[3])
			wasQ = true
		case 'a':
			out = append(out, [2]float64{c.Args[0], c.Args[1]})
			out = append(out, [2]float64{c.Args[3], c.Args[4]})
			cx, cy = ax(c.Args[5]), ay(c.Args[6])
		}
		prevC, prevQ = wasC, wasQ
		out = append(out, [2]float64{cx, cy})
	}
	return out
}

func TestStraightCurvesToLines(t *testing.T) {
	cases := []struct {
		in   string
		o    Options
		want string
	}{
		// Control points on the chord: the curve is the segment.
		{"M0 0C1 1 2 2 3 3", exact, "M0 0l3 3"},
		{"M0 0Q5 0 10 0", exact, "M0 0h10"},
		// Slightly off the chord but within tolerance at precision 2.
		{"M0 0C1 0.001 2 -0.001 3 0", Options{Precision: 2}, "M0 0h3"},
		// Genuinely curved stays a curve.
		{"M0 0C0 5 3 5 3 0", exact, "M0 0c0 5 3 5 3 0"},
		// Controls beyond the endpoints: loops back, not straight.
		{"M0 0C-5 0 8 0 3 0", exact, "M0 0c-5 0 8 0 3 0"},
		// A smooth follower blocks the rewrite of its predecessor (the
		// reflected control would vanish); the smooth itself, also inside
		// the tube, becomes a line.
		{"M0 0C1 1 2 2 3 3S5 5 6 6", exact, "M0 0c1 1 2 2 3 3l3 3"},
	}
	for _, tc := range cases {
		if got := opt(t, tc.in, tc.o); got != tc.want {
			t.Errorf("straight(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCollinearLineMerge(t *testing.T) {
	on := Options{Precision: -1, MergeCollinear: true}
	cases := []struct {
		in   string
		o    Options
		want string
	}{
		{"M0 0l1 0l2 0l3 0", on, "M0 0h6"},
		{"M0 0h1h2v3v4", on, "M0 0h3v7"},
		// Not collinear: kept.
		{"M0 0l1 0l0 1", on, "M0 0h1v1"},
		// Reversal is not collinear (the stroke doubles back); the two
		// segments survive as an implicit h repeat.
		{"M0 0l5 0l-2 0", on, "M0 0h5-2"},
		// Gate off: nothing merges.
		{"M0 0l1 0l2 0", exact, "M0 0h1 2"},
	}
	for _, tc := range cases {
		if got := opt(t, tc.in, tc.o); got != tc.want {
			t.Errorf("collinear(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestCollinearLongRun keeps the run test linear: re-checking every vertex
// per candidate made a 100k-vertex polyline take tens of seconds.
func TestCollinearLongRun(t *testing.T) {
	const n = 200000
	var sb strings.Builder
	sb.WriteString("M0 0")
	for range n {
		sb.WriteString("l1 1")
	}
	start := time.Now()
	got := opt(t, sb.String(), Options{Precision: 3, MergeCollinear: true})
	if want := "M0 0l2e5 2e5"; got != want {
		t.Errorf("long run = %.40q, want %q", got, want)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Errorf("long run took %v: the run test is no longer linear", el)
	}
}

func TestZeroHandleSurvivesRounding(t *testing.T) {
	// A control point exactly on its anchor is a degenerate handle ("no
	// tangent"); the drift-free rebasing residue must not turn it into a
	// tiny handle pointing in an arbitrary direction — stroke caps and
	// joins render that direction.
	// At the start of a path, s encodes the zero handle exactly (the
	// derived reflection is the current point itself).
	out := opt(t, "M146.7591 175.40436c0 0-7.82302-4.71921-11.60407-14.51191", Options{Precision: 3})
	if !strings.HasPrefix(out, "M146.759 175.404s") {
		t.Errorf("start zero handle: %s", out)
	}
	// Mid-path the reflection differs, so the c form must pin the handle to
	// the emitted anchor instead of emitting the rebasing residue.
	out = opt(t, "M.12345.12345c2 0 4 2 4.6789 4.6789c0 0-1.5-3-4.1234-5.1234", Options{Precision: 2})
	if !strings.Contains(out, " 0 0-1.5") || strings.Contains(out, "e-") {
		t.Errorf("mid-path zero handle lost: %s", out)
	}
}

func TestNearlyClosedArcKeepsExactChord(t *testing.T) {
	// A large-arc whose chord is tiny relative to the radii is a nearly
	// closed ellipse: a chord error δ rotates the figure by δ·r/l. The
	// re-based chord carries the start point's rounding residue, so the
	// chord must be emitted exactly.
	out := opt(t, "M10.0004 20.0007l50 0a9.8571424 13.714286 0 1 1 0.007 0.0203",
		Options{Precision: 3})
	if !strings.Contains(out, ".007 .0203") && !strings.Contains(out, ".007.0203") {
		t.Errorf("nearly-closed arc chord not exact: %s", out)
	}
}

func TestDroppedNoopKeepsReflectionBase(t *testing.T) {
	// Dropping a zero-length lineto emits nothing, so a following curve's
	// smooth-reflection base is still the previous cubic — not the current
	// point. Encoding it as s would hand the consumer the wrong tangent.
	out := opt(t, "M.659 58.017C.701 65.322 2.962 79.175 17.133 87.332L17.133 87.332"+
		"C17.133 87.332 11.181 76.229 21.86 65.486",
		Options{Precision: 3, RemoveNoops: true})
	if strings.Contains(out, "s") {
		t.Errorf("s emitted against a dropped-noop reflection base: %s", out)
	}
}

func TestNoSmoothShorthandAcrossMoveto(t *testing.T) {
	// A moveto breaks the smooth-reflection chain: a T after m takes its
	// control from the current point and renders a straight line. The
	// pre-moveto position coinciding with the control must not qualify it.
	out := opt(t, "M10,60 Q90,60 90,140 Q10,140 10,60 Z M10,140 Q10,60 90,60 Q90,140 10,140 Z",
		Options{Precision: 3})
	if strings.Contains(out, "t") {
		t.Errorf("t emitted across a moveto: %s", out)
	}
}

func TestNoFlattenOfDegenerateHandlesWhenStrokable(t *testing.T) {
	// A control on its anchor zeroes the endpoint tangent; flattening to a
	// line gives the joint a sharp angle that a stroked miter renders as a
	// spike the input never drew.
	d := "M0 0c1 2 3 4 5.4321 6.4321c.2 .4 .2 .4 .2 .4c0 0 .3-.5 .9-1.2"
	out := opt(t, d, Options{Precision: 3})
	if strings.Contains(out, "l") || strings.Contains(out, "h") || strings.Contains(out, "v") {
		t.Errorf("degenerate-handle curve flattened on strokable path: %s", out)
	}
	// Provably unstroked (RemoveNoops precondition): flattening is fine.
	out2 := opt(t, d, Options{Precision: 3, RemoveNoops: true})
	if !strings.ContainsAny(out2, "lhv") {
		t.Errorf("flatten expected on unstroked path: %s", out2)
	}
}

func TestRoundStrokeRelaxesTinyLinesOnly(t *testing.T) {
	// A tiny segment keeps its escalated precision under a miter stroke
	// and drops it under a round one; a tiny curve keeps it under both.
	line := "M0 0L10 10L10.0123456 10.0234567L20 0"
	if got, want := opt(t, line, Options{Precision: 3, RoundStroke: true}), "M0 0l10 10 .012.023L20 0"; got != want {
		t.Errorf("round line: got %s, want %s", got, want)
	}
	curve := "M0 0L10 10C10.0051234 10.0123456 10.0123456 10.0234567 10.0234567 10.0123456L20 0"
	if a, b := opt(t, curve, Options{Precision: 3}), opt(t, curve, Options{Precision: 3, RoundStroke: true}); a != b {
		t.Errorf("round stroke changed a tiny curve: %s vs %s", a, b)
	}
}

func TestThinStrokeRelaxesTinySegmentsByOneDecimal(t *testing.T) {
	d := "M0 0L10 10L10.0123456 10.0234567L20 0"
	if got, want := opt(t, d, Options{Precision: 3}), "M0 0l10 10 .0123.0235L20 0"; got != want {
		t.Errorf("default: got %s, want %s", got, want)
	}
	if got, want := opt(t, d, Options{Precision: 3, ThinStroke: true}), "M0 0l10 10 .012.023L20 0"; got != want {
		t.Errorf("thin: got %s, want %s", got, want)
	}
}

func TestEndpointPrecisionFollowsNextTangent(t *testing.T) {
	// The next command's start tangent is derived from this endpoint as
	// emitted; a residual comparable to a tiny tangent rotates it (huge
	// stroke joins, auto-oriented markers). The shared vertex must round
	// finely enough for the residual to vanish against the tangent.
	out := opt(t, "M0 0L426.446 1584 3664.54 2140.0243C3664.5410720661184 2140.02427 4203 1988 1.8011 -214.61756",
		Options{Precision: 3})
	if !strings.Contains(out, "556.0243") || !strings.Contains(out, ".00107") {
		t.Errorf("shared vertex rounded coarser than the next tangent: %s", out)
	}
}

func TestDoublyDegenerateCubicKeepsOutgoingTangent(t *testing.T) {
	// c1 and c2 both on the start anchor: the outgoing tangent falls to
	// the endpoint delta. Preserving c2's absolute position while the
	// anchor rounds would leave it behind the new anchor and flip the
	// tangent a stroked miter renders.
	out := opt(t, "M0 0S0.025 60 49.90692559271088 40.16"+
		"C49.90692559271088 40.16 49.90692559271088 40.16 49.907 40.16047", Options{Precision: 3})
	if strings.Contains(out, "e-") {
		t.Errorf("residual leaked into a degenerate handle: %s", out)
	}
}

// strayHandles parses d the way a float64 consumer does (librsvg: relative
// offsets summed onto the current point, smooth controls reflected) and
// lists every curve control lying off an anchor by less than gap: a
// tangent of that length is rounding residue, and Cairo strokes and miters
// along it, where Skia and tiny-skia ignore it.
func strayHandles(t *testing.T, d string, gap float64) []string {
	t.Helper()
	cs, err := Parse([]byte(d))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	var x, y, sx, sy, rx, ry, qx, qy float64
	stray := func(c Cmd, px, py, ax, ay float64) {
		if dx, dy := px-ax, py-ay; (dx != 0 || dy != 0) && math.Abs(dx) < gap && math.Abs(dy) < gap {
			out = append(out, fmt.Sprintf("%v: control (%g,%g) off anchor by (%g,%g)", c, px, py, dx, dy))
		}
	}
	prev := byte(0)
	for _, c := range cs {
		ox, oy := 0.0, 0.0
		if c.Op >= 'a' {
			ox, oy = x, y
		}
		op := c.Op | 0x20
		var nx, ny float64
		switch op {
		case 'm', 'l', 't':
			nx, ny = ox+c.Args[0], oy+c.Args[1]
		case 'h':
			nx, ny = ox+c.Args[0], y
		case 'v':
			nx, ny = x, oy+c.Args[0]
		case 'z':
			nx, ny = sx, sy
		case 'c':
			nx, ny = ox+c.Args[4], oy+c.Args[5]
		case 's', 'q':
			nx, ny = ox+c.Args[2], oy+c.Args[3]
		case 'a':
			nx, ny = ox+c.Args[5], oy+c.Args[6]
		}
		switch op {
		case 'c', 's':
			c1x, c1y := x, y
			if op == 'c' {
				c1x, c1y = ox+c.Args[0], oy+c.Args[1]
			} else if prev == 'c' || prev == 's' {
				c1x, c1y = 2*x-rx, 2*y-ry
			}
			i := 0
			if op == 'c' {
				i = 2
			}
			c2x, c2y := ox+c.Args[i], oy+c.Args[i+1]
			stray(c, c1x, c1y, x, y)
			stray(c, c1x, c1y, nx, ny)
			stray(c, c2x, c2y, x, y)
			stray(c, c2x, c2y, nx, ny)
			rx, ry = c2x, c2y
		case 'q', 't':
			cx, cy := x, y
			if op == 'q' {
				cx, cy = ox+c.Args[0], oy+c.Args[1]
			} else if prev == 'q' || prev == 't' {
				cx, cy = 2*x-qx, 2*y-qy
			}
			stray(c, cx, cy, x, y)
			stray(c, cx, cy, nx, ny)
			qx, qy = cx, cy
		}
		x, y = nx, ny
		if op == 'm' {
			sx, sy = x, y
		}
		prev = op
	}
	return out
}

func TestCoincidentControlsStayOnTheirAnchors(t *testing.T) {
	// Each input has controls exactly on their anchors. Rounding the
	// anchors must carry those controls along, or librsvg strokes the
	// residue as a tangent: a miter spike or a notch at a corner the input
	// drew straight.
	cases := []string{
		// First control on the END anchor, equal to the reflection of the
		// previous curve in exact arithmetic only.
		"M742.99897,309.45489 L756.0158200000003,307.70871000000005" +
			"c-4.39943 1.6941-8.39253 2.76584-10.38923 3.30175" +
			"c-1.9967 .53591-1.9967 .53591-1.9967 .53591c0 0 0 0 0 0c0 0 0 0-.63092-2.09152z",
		// Both controls on a start reached by relative sums, before a
		// close that wants the absolute form.
		"M719.43072,325.23451 L706.63781,328.2058100000001" +
			"c4.21917-2.10321 8.0928-3.54838 10.02976-4.27101" +
			"c1.93695-.72264 1.93695-.72264 1.93695-.72264c0 0 0 0 0 0c0 0 0 0 .8262 2.02235z",
	}
	for _, d := range cases {
		for _, prec := range []int{3, 4} {
			out := opt(t, d, Options{Precision: prec})
			for _, s := range strayHandles(t, out, 0.01) {
				t.Errorf("precision %d: %s\n  in:  %s\n  out: %s", prec, s, d, out)
			}
		}
	}
}

func TestShortHandleKeepsItsOffset(t *testing.T) {
	// A control a hair off its anchor follows the anchor as emitted, at
	// its exact offset: its direction is the tangent librsvg strokes, and
	// resvg too once it is long enough. Here the first control sits on the
	// start and the second 3e-6 below it, along the chord.
	out := opt(t, "M107.92486,51.676586l-5.57323,-3e-6c0,0 0,3e-6 0,6.687895l5.57323 0z", Options{Precision: 3})
	if !strings.Contains(out, "s0 3e-6") {
		t.Errorf("second control lost its offset from the start: %s", out)
	}
	// A first control 2e-4 off the start, across the chord.
	out = opt(t, "M107.92486,51.676586l-5.57323,0c.0002 .0002 .5 6 0 6.687895l5.57323 0z", Options{Precision: 3})
	if !strings.Contains(out, "c2e-4 2e-4") {
		t.Errorf("first control lost its offset from the start: %s", out)
	}
}

func TestDoublyDegenerateCurveKeepsRelativeZeroHandle(t *testing.T) {
	// Both controls on the start: the relative form writes the second
	// one as an exact "0 0", no costlier than before the fix.
	out := opt(t, "M709.38281 317.21037c4.21917-2.10321 8.0928-3.54838 10.02976-4.27101"+
		"c0 0 0 0-5.17 8.99365l-2-9", Options{Precision: 3})
	if !strings.Contains(out, "0 0-5.17 8.994") {
		t.Errorf("doubly degenerate curve lost its zero handle: %s", out)
	}
}

func TestArcCandidateBoundDoesNotOvercount(t *testing.T) {
	// After a flag no separator is written, so the absolute form here is
	// one byte shorter than the relative one and must not be pruned.
	got := opt(t, "M.5 0A5 5 30 1 1 10 10", Options{Precision: 3})
	if want := "M.5 0A5 5 30 1110 10"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// absoluteLines rewrites every line segment as the absolute L that
// mergeCollinear's fold loop emits for it, without folding anything.
func absoluteLines(cs []Cmd) []Cmd {
	out := make([]Cmd, 0, len(cs))
	var cx, cy, spX, spY float64
	for _, c := range cs {
		rel := c.Op >= 'a'
		var ox, oy float64
		if rel {
			ox, oy = cx, cy
		}
		switch c.Op | 0x20 {
		case 'l':
			cx, cy = ox+c.Args[0], oy+c.Args[1]
		case 'h':
			cx = ox + c.Args[0]
		case 'v':
			cy = oy + c.Args[0]
		case 'm':
			cx, cy = ox+c.Args[0], oy+c.Args[1]
			spX, spY = cx, cy
			out = append(out, c)
			continue
		case 'z':
			cx, cy = spX, spY
			out = append(out, c)
			continue
		default:
			n := len(c.Args)
			cx, cy = ox+c.Args[n-2], oy+c.Args[n-1]
			out = append(out, c)
			continue
		}
		out = append(out, Cmd{Op: 'L', Args: []float64{cx, cy}})
	}
	return out
}

// eagerMergeCollinear is mergeCollinear as it was before it learned to hand
// unfolded input through: every line comes out as an absolute L.
func eagerMergeCollinear(cs []Cmd, tol float64) []Cmd {
	out := make([]Cmd, 0, len(cs))
	var cx, cy float64
	var spX, spY float64 // subpath start, for closepath
	var run lineRun
	inRun := false

	var arena []float64 // shared backing for emitted Args: block allocations
	arenaBlock := 8     // most paths flush a handful of runs; big ones double up
	flush := func(endX, endY float64) {
		if len(arena) < 2 {
			arena = make([]float64, arenaBlock)
			arenaBlock = min(arenaBlock*4, 4096)
		}
		args := arena[:2:2]
		arena = arena[2:]
		args[0], args[1] = endX, endY
		out = append(out, Cmd{Op: 'L', Args: args})
	}
	endRun := func() {
		if inRun {
			flush(cx, cy)
			inRun = false
		}
	}

	for _, c := range cs {
		rel := c.Op >= 'a'
		var nx, ny float64
		isLine := false
		switch c.Op | 0x20 {
		case 'l':
			isLine = true
			nx, ny = c.Args[0], c.Args[1]
			if rel {
				nx, ny = cx+nx, cy+ny
			}
		case 'h':
			isLine = true
			nx, ny = c.Args[0], cy
			if rel {
				nx = cx + c.Args[0]
			}
		case 'v':
			isLine = true
			nx, ny = cx, c.Args[0]
			if rel {
				ny = cy + c.Args[0]
			}
		}
		if !isLine {
			endRun()
			out = append(out, c)
			// Track the current point across non-line commands.
			switch c.Op | 0x20 {
			case 'm':
				if rel {
					cx, cy = cx+c.Args[0], cy+c.Args[1]
				} else {
					cx, cy = c.Args[0], c.Args[1]
				}
				spX, spY = cx, cy
			case 'z':
				cx, cy = spX, spY
			case 'c', 's', 'q', 't', 'a':
				n := len(c.Args)
				x, y := c.Args[n-2], c.Args[n-1]
				if rel {
					x, y = cx+x, cy+y
				}
				cx, cy = x, y
			}
			continue
		}
		if inRun && run.extend(cx, cy, nx, ny, tol) {
			cx, cy = nx, ny
			continue
		}
		endRun()
		run.start(cx, cy)
		inRun = true
		cx, cy = nx, ny
	}
	endRun()
	return out
}

// mergeCollinear hands lines it does not fold through untouched instead of
// rewriting them as absolute L; the optimizer must not tell the difference,
// with or without folds elsewhere in the path.
func TestUnfoldedLinesMatchAbsoluteRewrite(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 23))
	coord := func() float64 {
		switch rng.IntN(3) {
		case 0:
			return float64(rng.IntN(2001)-1000) / 10
		case 1:
			return float64(rng.IntN(200001)-100000) / 1000
		}
		return (rng.Float64() - 0.5) * math.Pow(10, float64(rng.IntN(6)-2))
	}
	ops := []byte("lLhHvVcCsSqQtTaAzmM")
	folds := 0
	for range 20000 {
		cs := []Cmd{{Op: 'M', Args: []float64{coord(), coord()}}}
		for range 2 + rng.IntN(12) {
			op := ops[rng.IntN(len(ops))]
			if op == 'l' && rng.IntN(3) == 0 {
				// Collinear pair, so that some paths fold.
				dx, dy := coord(), coord()
				k := float64(1 + rng.IntN(3))
				cs = append(cs, Cmd{Op: 'l', Args: []float64{dx, dy}}, Cmd{Op: 'l', Args: []float64{k * dx, k * dy}})
				continue
			}
			args := make([]float64, arity(op))
			for i := range args {
				args[i] = coord()
			}
			if op|0x20 == 'a' {
				args[0], args[1] = math.Abs(args[0]), math.Abs(args[1])
				args[3], args[4] = float64(rng.IntN(2)), float64(rng.IntN(2))
			}
			cs = append(cs, Cmd{Op: op, Args: args})
		}
		abs := absoluteLines(cs)
		for _, prec := range []int{-1, 0, 1, 2, 3, 5} {
			tol := tolAt(prec) / 2
			merged := mergeCollinear(cs, tol)
			if len(merged) != len(cs) {
				folds++
			}
			if got, want := absoluteLines(merged), eagerMergeCollinear(cs, tol); !reflect.DeepEqual(got, want) {
				t.Fatalf("prec %d: %v\n  merged: %v\n  eager:  %v", prec, cs, got, want)
			}
			for _, noops := range []bool{false, true} {
				o := Options{Precision: prec, RemoveNoops: noops, MergeCollinear: true}
				got, want := Optimize(cs, o), Optimize(abs, o)
				if !bytes.Equal(got, want) {
					t.Fatalf("prec %d noops %v: %v\n  as given:    %s\n  absolutized: %s", prec, noops, cs, got, want)
				}
			}
		}
	}
	if folds < 1000 {
		t.Fatalf("only %d paths folded: the mixed case is not exercised", folds)
	}
}

func TestClosingCurveKeepsItsOwnPrecision(t *testing.T) {
	// A stroked subpath whose last curve returns exactly to its start must
	// land on the emitted start, but only that endpoint needs the start's
	// grid: the controls round like any other curve's.
	d := "m 38.561322,2.5534271 13.692617,0 c -5.044786,21.9151969 -5.059929,43.6336909 0,65.1491619 l -13.692617,0 c -12.700588,-21.716497 -12.839617,-43.432829 0,-65.1491619 z"
	out := opt(t, d, Options{Precision: 3})
	if strings.Contains(out, "12.700") || strings.Contains(out, "21.716") {
		t.Errorf("closing curve controls kept extra decimals: %s", out)
	}
	cs, err := Parse([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	var x, y, sx, sy float64
	for _, c := range cs {
		switch c.Op {
		case 'm':
			x, y = x+c.Args[0], y+c.Args[1]
			sx, sy = x, y
		case 'M':
			x, y = c.Args[0], c.Args[1]
			sx, sy = x, y
		case 'c':
			x, y = x+c.Args[4], y+c.Args[5]
		case 'C':
			x, y = c.Args[4], c.Args[5]
		case 'h':
			x += c.Args[0]
		case 'H':
			x = c.Args[0]
		case 'v':
			y += c.Args[0]
		case 'l':
			x, y = x+c.Args[0], y+c.Args[1]
		}
	}
	if math.Abs(x-sx) > 1e-9 || math.Abs(y-sy) > 1e-9 {
		t.Errorf("closing curve ends at (%v,%v), start is (%v,%v): %s", x, y, sx, sy, out)
	}
}

func TestLooseRounding(t *testing.T) {
	loose := Options{Precision: 3, LooseRounding: true}
	// 10.0004 is within 0.9 unit of 10, 12.3456 is not of 12.35 (5.6
	// units): only the first drops a decimal.
	if got := opt(t, "M10.0004 12.3456L20 20", loose); got != "M10 12.346 20 20" {
		t.Errorf("got %s", got)
	}
	// Values already on the grid never move: their distance to the coarser
	// grid is a whole number of units.
	if got := opt(t, "M10.001 12.341L20 20", loose); got != "M10.001 12.341 20 20" {
		t.Errorf("on-grid values moved: %s", got)
	}
	r := rand.New(rand.NewPCG(7, 11))
	for range 300 {
		var b strings.Builder
		b.WriteString("M0 0")
		for range 12 {
			fmt.Fprintf(&b, "C%.6f %.6f %.6f %.6f %.6f %.6f", r.Float64()*200, r.Float64()*200, r.Float64()*200, r.Float64()*200, r.Float64()*200, r.Float64()*200)
		}
		d := b.String()
		cs, _ := Parse([]byte(d))
		out := opt(t, d, loose)
		if again := opt(t, out, loose); again != out {
			t.Fatalf("not idempotent:\n%s\n%s", out, again)
		}
		oc, _ := Parse([]byte(out))
		got, want := absPoints(oc), absPoints(cs)
		if len(got) != len(want) {
			t.Fatalf("point count %d, want %d", len(got), len(want))
		}
		for i := range got {
			if math.Abs(got[i]-want[i]) > 0.9e-3+1e-12 {
				t.Fatalf("point %d off by %g: %s", i, got[i]-want[i], out)
			}
		}
	}
}

// absPoints lists every absolute coordinate of an M/m and C/c/S/s path.
func absPoints(cs []Cmd) []float64 {
	var out []float64
	var x, y float64
	for _, c := range cs {
		rel := c.Op >= 'a'
		switch c.Op | 0x20 {
		case 'm', 'c', 's', 'l':
			for i := 0; i < len(c.Args); i += 2 {
				px, py := c.Args[i], c.Args[i+1]
				if rel {
					px, py = x+px, y+py
				}
				out = append(out, px, py)
				if i+2 == len(c.Args) || c.Op|0x20 == 'm' || c.Op|0x20 == 'l' {
					x, y = px, py
				}
			}
		}
	}
	return out
}

func TestClosingPointStableAcrossForms(t *testing.T) {
	// A closing curve whose relative endpoint returns to the start only up
	// to float noise used to alternate between a short relative and a long
	// absolute encoding from one round to the next, so the pipeline never
	// reached a fixed point and kept the input.
	d, err := os.ReadFile("testdata/closing-noise.txt") // a map outline from the stress corpus
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Precision: 3}
	out := opt(t, string(d), o)
	for i := range 4 {
		next := opt(t, out, o)
		if next == out {
			return
		}
		t.Logf("round %d: %s", i, next)
		out = next
	}
	t.Errorf("no fixed point: %s", out)
}

func TestStrokedClosingLandsInFloat32(t *testing.T) {
	// Chrome sums relative offsets in float32. On this logo outline (an
	// Inkscape export, stroke width 10, miter joins) the relative closing
	// curve stopped an ulp off the start, and the stray closing segment's
	// joins drew a spike. Whatever form the closing command takes, its
	// float32 end must be the start.
	in, err := os.ReadFile("testdata/closing-float32.txt")
	if err != nil {
		t.Fatal(err)
	}
	out := opt(t, strings.TrimSpace(string(in)), Options{Precision: 3})
	assertFloat32Closes(t, out)
}

func TestSubFloat32GapCloses(t *testing.T) {
	// The closing gap of this outline (4e-5 at x≈743) is under float32
	// resolution: the subpath closes on its start, in float32 too, and the
	// result is a fixed point.
	in, err := os.ReadFile("testdata/closing-gap.txt")
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Precision: 3}
	cur := opt(t, strings.TrimSpace(string(in)), o)
	for i := 0; ; i++ {
		next := opt(t, cur, o)
		if next == cur {
			break
		}
		if i == 3 {
			t.Fatalf("no fixed point in 4 rounds:\n%s\n%s", cur, next)
		}
		cur = next
	}
	assertFloat32Closes(t, cur)
}

// assertFloat32Closes walks d the way Chrome does, summing relative offsets
// in float32, and checks that every close lands on its subpath start.
func assertFloat32Closes(t *testing.T, out string) {
	t.Helper()
	cs, err := Parse([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	var x, y, sx, sy float32
	for _, c := range cs {
		n := len(c.Args)
		rel := c.Op >= 'a'
		switch c.Op | 0x20 {
		case 'z':
			if x != sx || y != sy {
				t.Fatalf("float32 end (%v,%v) misses start (%v,%v): %s", x, y, sx, sy, out)
			}
			x, y = sx, sy
			continue
		case 'h':
			if rel {
				x += float32(c.Args[0])
			} else {
				x = float32(c.Args[0])
			}
		case 'v':
			if rel {
				y += float32(c.Args[0])
			} else {
				y = float32(c.Args[0])
			}
		default:
			if rel {
				x, y = x+float32(c.Args[n-2]), y+float32(c.Args[n-1])
			} else {
				x, y = float32(c.Args[n-2]), float32(c.Args[n-1])
			}
		}
		if c.Op|0x20 == 'm' {
			sx, sy = x, y
		}
	}
}
