package pass

import (
	"math"
	"slices"

	"github.com/Gheop/silk/internal/path"
)

// hull is the convex hull of one subpath's control points, counterclockwise,
// with its bounding box. A subpath's fill and its stroke body lie inside
// it; strokes reach further, which callers add as a gap.
type hull struct {
	pts []point
	box bbox
}

type point struct{ x, y float64 }

// subpathHulls returns one convex hull per subpath of cs. ok is false when
// the data draws nothing or holds a non-finite point.
func subpathHulls(cs []path.Cmd) ([]hull, bool) {
	// One buffer holds every subpath's points; convexHull only reorders
	// its slice and returns fresh storage.
	pts := make([]point, 0, 2*len(cs))
	var starts []int
	ok := true
	walkControlPoints(cs, func(x, y float64) {
		if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
			ok = false
		}
		pts = append(pts, point{x, y})
	}, func() { starts = append(starts, len(pts)) })
	starts = append(starts, len(pts))
	hulls := make([]hull, 0, len(starts))
	for i := 1; i < len(starts); i++ {
		if starts[i] > starts[i-1] {
			hulls = append(hulls, convexHull(pts[starts[i-1]:starts[i]]))
		}
	}
	return hulls, ok && len(hulls) > 0
}

// convexHull runs Andrew's monotone chain over pts, which it reorders; the
// hull does not share pts' storage.
func convexHull(pts []point) hull {
	h := hull{box: bbox{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}}
	for _, p := range pts {
		h.box.minX = min(h.box.minX, p.x)
		h.box.minY = min(h.box.minY, p.y)
		h.box.maxX = max(h.box.maxX, p.x)
		h.box.maxY = max(h.box.maxY, p.y)
	}
	slices.SortFunc(pts, func(a, b point) int {
		if a.x != b.x {
			if a.x < b.x {
				return -1
			}
			return 1
		}
		if a.y < b.y {
			return -1
		}
		if a.y > b.y {
			return 1
		}
		return 0
	})
	pts = slices.Compact(pts)
	if len(pts) < 3 {
		h.pts = slices.Clone(pts)
		return h
	}
	cross := func(o, a, b point) float64 { return (a.x-o.x)*(b.y-o.y) - (a.y-o.y)*(b.x-o.x) }
	out := make([]point, 0, 2*len(pts))
	for _, p := range pts {
		for len(out) >= 2 && cross(out[len(out)-2], out[len(out)-1], p) <= 0 {
			out = out[:len(out)-1]
		}
		out = append(out, p)
	}
	lower := len(out) + 1
	for i := len(pts) - 2; i >= 0; i-- {
		p := pts[i]
		for len(out) >= lower && cross(out[len(out)-2], out[len(out)-1], p) <= 0 {
			out = out[:len(out)-1]
		}
		out = append(out, p)
	}
	h.pts = out[:len(out)-1]
	return h
}

// hullsApart reports whether a and b are provably more than gap apart: some
// axis, the coordinate axes or an edge normal of either hull, separates
// their projections by more than gap. Any such axis is a proof; failing to
// find one only means the shapes may be closer.
func hullsApart(a, b hull, gap float64) bool {
	if disjoint(a.box, b.box, gap/2) {
		return true
	}
	return separatedAlongEdges(a, b, gap) || separatedAlongEdges(b, a, gap)
}

func separatedAlongEdges(a, b hull, gap float64) bool {
	n := len(a.pts)
	if n < 2 {
		return false
	}
	for i := range n {
		p, q := a.pts[i], a.pts[(i+1)%n]
		dx, dy := q.x-p.x, q.y-p.y
		l := math.Hypot(dx, dy)
		if l == 0 {
			continue
		}
		// Both the edge normal and, for a two-point hull, the edge itself.
		for _, ax := range [2]point{{-dy / l, dx / l}, {dx / l, dy / l}} {
			minA, maxA := project(a.pts, ax)
			minB, maxB := project(b.pts, ax)
			if maxA+gap < minB || maxB+gap < minA {
				return true
			}
			if n > 2 {
				break
			}
		}
	}
	return false
}

func project(pts []point, ax point) (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, p := range pts {
		v := p.x*ax.x + p.y*ax.y
		lo, hi = min(lo, v), max(hi, v)
	}
	return lo, hi
}
