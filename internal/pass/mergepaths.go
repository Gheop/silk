package pass

import (
	"math"
	"strconv"
	"strings"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/path"
)

// MergePaths joins adjacent <path> siblings that share every attribute and
// provably paint independently. Merging reorders painting (all fill, then
// all stroke, in one element) and joins windings, so the shapes must stay
// apart by more than the stroke reach: their bounding boxes, or failing
// that the convex hulls of their subpaths.
func MergePaths(doc *dom.Node, refs *Refs, prec int, cache *PathCache) {
	if refs.HasScript {
		return
	}
	m := merger{refs: refs, prec: prec, docSafe: noopSafeDoc(doc), cache: cache}
	if refs.HasStylesheet {
		// Only sheets that cannot tell the two paths apart, nor change when
		// one goes, leave the decision to the attributes.
		sheet, ok := readMergeSheet(doc)
		if !ok {
			return
		}
		m.sheet = sheet
	}
	m.prepareHulls(doc)
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		m.mergeChildren(n)
		return true
	})
	// The merged data was born after PrewarmPaths: optimize it on all
	// cores now, or OptimizePaths would do it one path at a time.
	cache.optimizeAll(m.joined)
}

type merger struct {
	refs    *Refs
	prec    int
	docSafe bool
	cache   *PathCache
	sheet   *mergeSheet // nil without a stylesheet
	joined  []pathCacheKey
}

func (m *merger) mergeChildren(parent *dom.Node) {
	if parent.Kind == dom.KindElement && localName(parent.Name) == "switch" {
		return
	}
	// A paint server inherited from an ancestor resolves against each
	// child's own bounding box, exactly like one the child sets itself.
	if inheritsPaintServer(parent) {
		return
	}
	i := 0
	for i < len(parent.Children)-1 {
		a := parent.Children[i]
		// Extend a chain from a as far as it goes, accumulating the pieces;
		// the joined d is written once at the end, so an n-element chain
		// costs O(total bytes) instead of re-concatenating per step.
		var parts []string
		var acc *mergeAcc
		for i < len(parent.Children)-1 {
			b := parent.Children[i+1]
			ok, union, dbNorm := m.canMerge(a, b, acc)
			if !ok {
				break
			}
			if parts == nil {
				first := &union.pieces[0]
				da := m.joinable(first.d, first.mode)
				parts = []string{da}
			}
			parts = append(parts, dbNorm)
			acc = union
			parent.RemoveChild(b)
		}
		if parts != nil {
			joined := strings.Join(parts, "")
			a.SetAttr("d", joined)
			m.joined = append(m.joined, pathCacheKey{joined, acc.pieces[0].mode})
		}
		i++
	}
}

// mergeAcc is the geometry of a chain merged so far: its overall box and
// each piece, whose hulls are only computed when boxes overlap.
type mergeAcc struct {
	box    bbox
	pieces []mergePiece
}

type mergePiece struct {
	d     string
	mode  pathMode
	box   bbox
	hulls []hull
	state int8 // 0 hulls not computed, 1 computed, -1 unavailable
}

// canMerge decides whether b can fold into a (with acc carrying the chain's
// geometry) and returns the grown accumulator plus b's path data normalized
// for concatenation. It mutates no node. All geometry comes from the path
// cache: the merge decision is taken on what will actually be emitted.
func (m *merger) canMerge(a, b *dom.Node, acc *mergeAcc) (bool, *mergeAcc, string) {
	da, db, modeA, modeB, inflate, ok := m.pair(a, b)
	if !ok {
		return false, nil, ""
	}
	if acc == nil {
		box, bok := m.cache.emittedBBox(da, modeA)
		if !bok {
			return false, nil, ""
		}
		acc = &mergeAcc{box: box, pieces: []mergePiece{{d: da, mode: modeA, box: box}}}
	}
	bb, okBB := m.cache.emittedBBox(db, modeB)
	if !okBB {
		return false, nil, ""
	}
	pb := mergePiece{d: db, mode: modeB, box: bb}
	if !m.apart(acc, &pb, inflate) {
		return false, nil, ""
	}
	// The pieces are joined as the path pass wrote them: the merged path,
	// often thousands of pieces long and optimized on one goroutine, then
	// starts next to its fixed point. Normalization re-parses b's data: it
	// runs last, only for merges that will actually happen, as failed
	// attempts vastly outnumber merges.
	dbNorm, okN := normalizeForJoin(m.joinable(db, modeB))
	if !okN {
		return false, nil, ""
	}
	acc.box = bbox{
		min(acc.box.minX, bb.minX), min(acc.box.minY, bb.minY),
		max(acc.box.maxX, bb.maxX), max(acc.box.maxY, bb.maxY),
	}
	acc.pieces = append(acc.pieces, pb)
	return true, acc, dbNorm
}

// pair runs the checks that depend on a and b alone and returns what the
// geometric test needs: both path data, their modes and the stroke reach.
func (m *merger) pair(a, b *dom.Node) (da, db string, modeA, modeB pathMode, inflate float64, ok bool) {
	if a.Kind != dom.KindElement || b.Kind != dom.KindElement ||
		localName(a.Name) != "path" || localName(b.Name) != "path" {
		return
	}
	if a.HasAttr("id") || b.HasAttr("id") {
		return
	}
	// Children (title, desc, animations) belong to one path: joining would
	// drop the absorbed ones and extend an animation over new geometry.
	if len(a.Children) > 0 || len(b.Children) > 0 {
		return
	}
	// marker-start/end render at the ends of the whole path, not of each
	// subpath: joining two marker-carrying paths silently deletes the
	// markers at the seam even when every attribute matches.
	if !markerSafeElement(m.refs, a) || !markerSafeElement(m.refs, b) {
		return
	}
	if !sameAttrsExceptD(a, b) {
		return
	}
	// Equal attributes and a shared parent: whatever reaches a reaches b.
	if m.sheet != nil && !m.sheet.allowsMerge(a) {
		return
	}
	da, okA := a.AttrValue("d")
	db, okB := b.AttrValue("d")
	if !okA || !okB {
		return
	}
	inflate, ok = strokeReach(a)
	if !ok {
		return
	}
	return da, db, pathOptions(m.refs, a, m.prec, m.docSafe), pathOptions(m.refs, b, m.prec, m.docSafe), inflate, true
}

// apart reports whether b's geometry stays more than twice the stroke
// reach away from every piece of the chain. Boxes decide when they can;
// overlapping boxes fall back to the convex hulls of the subpaths, which
// separate shapes nested in each other's boxes, like map regions.
func (m *merger) apart(acc *mergeAcc, b *mergePiece, inflate float64) bool {
	coarsest := b.mode.prec
	for i := range acc.pieces {
		coarsest = min(coarsest, acc.pieces[i].mode.prec)
	}
	if disjoint(acc.box, b.box, inflate+clearance(coarsest, coarsest)/2) {
		return true
	}
	for i := range acc.pieces {
		p := &acc.pieces[i]
		c := clearance(p.mode.prec, b.mode.prec)
		if disjoint(p.box, b.box, inflate+c/2) {
			continue
		}
		// Exact coordinates have no grid to size the clearance on.
		if p.mode.prec < 0 || b.mode.prec < 0 || !m.hulls(p) || !m.hulls(b) {
			return false
		}
		gap := 2*inflate + c
		for _, hp := range p.hulls {
			for _, hb := range b.hulls {
				if !hullsApart(hp, hb, gap) {
					return false
				}
			}
		}
	}
	return true
}

// joinable returns the text a piece joins a merged path with: the path
// pass's output, or the input under exact coordinates, where the output's
// relative values would add up to float noise once rebased.
func (m *merger) joinable(d string, mode pathMode) string {
	if mode.prec < 0 {
		return d
	}
	out, _ := m.cache.optimize(d, mode)
	return out
}

// hullClearance is the gap, in grid units per side, that shapes must keep
// to merge. Precision follows the drawing's size,
// so this is about a pixel when the drawing fills 512 pixels: shapes that
// close share no pixel, and one element would blend their edges as a
// single coverage where two elements composite them (a seam along a
// shared diagonal moved 512 pixels by 64/255). It also covers rounding:
// merged, later subpaths are written relative to new neighbours and can
// round to the other side of a grid line, which must not flip the next
// round's decision.
const hullClearance = 100

// clearance is the gap two pieces at the given precisions must keep
// beyond the stroke reach. Exact coordinates keep none: there the boxes
// alone decide, and only when disjoint.
func clearance(precA, precB int) float64 {
	if precA < 0 || precB < 0 {
		return 0
	}
	return hullClearance * (gridUnit(precA) + gridUnit(precB))
}

// gridUnit is one unit of the coordinate grid at prec decimals.
func gridUnit(prec int) float64 {
	return math.Pow(10, -float64(prec))
}

// prepareHulls computes in parallel the hulls the merge decisions will ask
// for: those of adjacent candidates whose boxes overlap. Other lookups,
// against earlier pieces of a chain, fall back to computing on demand.
func (m *merger) prepareHulls(doc *dom.Node) {
	var keys []pathCacheKey
	queued := map[pathCacheKey]bool{}
	queue := func(k pathCacheKey) {
		if _, done := m.cache.hulls[k]; !done && !queued[k] {
			queued[k] = true
			keys = append(keys, k)
		}
	}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement || localName(n.Name) == "switch" {
			return true
		}
		for i := 0; i+1 < len(n.Children); i++ {
			da, db, modeA, modeB, inflate, ok := m.pair(n.Children[i], n.Children[i+1])
			if !ok {
				continue
			}
			ba, okA := m.cache.emittedBBox(da, modeA)
			bb, okB := m.cache.emittedBBox(db, modeB)
			if okA && okB && !disjoint(ba, bb, inflate) {
				queue(pathCacheKey{da, modeA})
				queue(pathCacheKey{db, modeB})
			}
		}
		return true
	})
	found := make([][]hull, len(keys))
	parallelFor(len(keys), func(i int) { found[i] = m.cache.computeHulls(keys[i]) })
	for i, k := range keys {
		m.cache.storeHulls(k, found[i])
	}
}

// computeHulls returns the subpath hulls of the geometry the path pass
// emits for key, or nil. Safe for concurrent use.
func (c *PathCache) computeHulls(key pathCacheKey) []hull {
	out, ok := c.optimize(key.d, key.pathMode)
	if !ok {
		return nil
	}
	cs, err := path.Parse([]byte(out))
	if err != nil {
		return nil
	}
	if hs, hok := subpathHulls(cs); hok {
		return hs
	}
	return nil
}

// storeHulls records hulls for d and for the data the path pass writes in
// its place, which is what the next pipeline round reads.
func (c *PathCache) storeHulls(key pathCacheKey, hs []hull) {
	c.hulls[key] = hs
	if out, ok := c.optimize(key.d, key.pathMode); ok {
		c.hulls[pathCacheKey{out, key.pathMode}] = hs
	}
}

// hulls looks up a piece's subpath hulls, computing them if no earlier
// lookup did.
func (m *merger) hulls(p *mergePiece) bool {
	if p.state == 0 {
		key := pathCacheKey{p.d, p.mode}
		hs, seen := m.cache.hulls[key]
		if !seen {
			hs = m.cache.computeHulls(key)
			m.cache.storeHulls(key, hs)
		}
		p.hulls, p.state = hs, -1
		if hs != nil {
			p.state = 1
		}
	}
	return p.state == 1
}

// normalizeForJoin prepares path data for concatenation after another path:
// a leading lowercase moveto is absolute by definition at the start of path
// data, so it must become explicit. The rewrite goes through a parse because
// the moveto's implicit repeats are relative linetos and must stay that way
// — a plain m->M text swap would turn them absolute. Only this (small) piece
// is parsed; the accumulated left side never is, so chains stay linear.
// Joining valid path data that starts with a moveto onto valid path data is
// always valid: a command letter needs no separator.
func normalizeForJoin(db string) (string, bool) {
	cs, err := path.Parse([]byte(db))
	if err != nil || len(cs) == 0 {
		return "", false
	}
	if cs[0].Op == 'M' {
		return db, true
	}
	if cs[0].Op != 'm' {
		return "", false
	}
	cs[0].Op = 'M'
	return string(path.Serialize(nil, cs, -1)), true
}

// blockedAttrs on either path always prevent merging: they depend on the
// element's own geometry or identity.
func blockedAttr(name, value string) bool {
	if strings.HasPrefix(name, "marker") || name == "pathLength" || name == "style" {
		return true
	}
	// Whatever their syntax (url(), inset(), blur()...), these resolve
	// against the element's own bounding box or identity.
	// vector-effect="non-scaling-stroke" makes the stroke width a viewport
	// quantity the user-space reach estimate cannot bound.
	switch name {
	case "clip-path", "mask", "filter", "transform-origin", "vector-effect":
		return true
	}
	// Bounding-box-relative units make gradients, patterns, clips and masks
	// resolve differently against the merged geometry.
	return strings.Contains(value, "url(")
}

// inheritsPaintServer reports whether n or an ancestor sets fill or stroke
// to a url() (gradient or pattern), in an attribute or an inline style.
func inheritsPaintServer(n *dom.Node) bool {
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		for _, name := range [...]string{"fill", "stroke", "style"} {
			if v, ok := e.AttrValue(name); ok && strings.Contains(v, "url(") {
				return true
			} else if !ok && e.HasAttr(name) {
				return true // opaque value: assume the worst
			}
		}
	}
	return false
}

func sameAttrsExceptD(a, b *dom.Node) bool {
	countA := 0
	for i := range a.Attrs {
		name := a.Attrs[i].Name
		if name == "d" {
			continue
		}
		countA++
		va, okA := a.Attrs[i].Value()
		vb, okB := b.AttrValue(name)
		if !okA || !okB || va != vb || !b.HasAttr(name) || blockedAttr(name, va) {
			return false
		}
	}
	countB := 0
	for i := range b.Attrs {
		if b.Attrs[i].Name != "d" {
			countB++
		}
	}
	return countA == countB
}

// strokeReach returns how far painting can extend beyond the geometry's
// bounding box. Merging is only safe for provably disjoint geometry: overlap
// cancels winding under the nonzero rule (and punches holes under evenodd),
// re-orders strokes against fills, and double-paints partial opacity.
func strokeReach(a *dom.Node) (float64, bool) {
	stroke, strokeW, ok := strokeInfo(a)
	if !ok {
		return 0, false
	}
	if !stroke {
		return 0, true
	}
	// Covers the stroke body plus the default miter reach (limit 4). The
	// limit inherits, and an invalid value falls back to the parent's, so
	// the largest limit on the ancestor chain bounds the one in effect.
	limit := 4.0
	for e := a; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if !e.HasAttr("stroke-miterlimit") {
			continue
		}
		v, lok := e.AttrValue("stroke-miterlimit")
		if !lok {
			return 0, false
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > limit {
			if math.IsInf(f, 0) {
				return 0, false
			}
			limit = f
		}
	}
	return strokeW / 2 * limit, true
}

// strokeInfo resolves whether the element can be stroked and with what
// width, walking ancestors for the nearest values. ok is false when inline
// CSS or unparseable values make the answer unknowable.
func strokeInfo(n *dom.Node) (stroked bool, width float64, ok bool) {
	width = 1 // SVG default stroke-width
	strokeSeen, widthSeen, styleProps := false, false, false
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		// An inline style outranks the element's own attributes. Its
		// stroke-* values are not read: a stroked path under one stays
		// apart, since its width or miter limit could set the reach.
		if e.HasAttr("style") {
			v, vok := e.AttrValue("style")
			if !vok {
				return false, 0, false
			}
			st, sok := readStyleStroke(v)
			if !sok || (st.stroke && !strokeSeen && !st.none) {
				return false, 0, false
			}
			if st.stroke && !strokeSeen {
				strokeSeen = true
			}
			if st.width && !widthSeen {
				widthSeen = true
			}
			styleProps = styleProps || st.props
		}
		for i := range e.Attrs {
			a := &e.Attrs[i]
			v, vok := a.Value()
			switch a.Name {
			case "stroke":
				if !strokeSeen {
					if !vok {
						return false, 0, false
					}
					strokeSeen = true
					stroked = strings.TrimSpace(v) != "none"
				}
			case "stroke-width":
				if !widthSeen {
					if !vok {
						return false, 0, false
					}
					f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
					if err != nil || f < 0 {
						return false, 0, false
					}
					widthSeen = true
					width = f
				}
			}
		}
	}
	if stroked && styleProps {
		return false, 0, false
	}
	return stroked, width, true
}

type bbox struct{ minX, minY, maxX, maxY float64 }

func disjoint(a, b bbox, inflate float64) bool {
	return a.maxX+inflate < b.minX-inflate || b.maxX+inflate < a.minX-inflate ||
		a.maxY+inflate < b.minY-inflate || b.maxY+inflate < a.minY-inflate
}

// controlBBox computes a conservative bounding box from the absolute control
// points: curves lie within their control hull (reflected controls of smooth
// commands included), and arcs within their endpoints inflated by radius and
// chord bounds.
func controlBBox(cs []path.Cmd) (bbox, bool) {
	bb := bbox{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	walkControlPoints(cs, func(x, y float64) {
		bb.minX = min(bb.minX, x)
		bb.minY = min(bb.minY, y)
		bb.maxX = max(bb.maxX, x)
		bb.maxY = max(bb.maxY, y)
	}, func() {})
	if math.IsInf(bb.minX, 1) {
		return bb, false
	}
	return bb, true
}

// splitDepth is how many times walkControlPoints halves a curve before
// taking its control points: each halving keeps the curve inside their
// hull and pulls the hull toward it, two levels about as tight as the
// polygons svgo tests.
const splitDepth = 2

// addCubic adds the control points of the cubic from (x0, y0), split depth
// times by de Casteljau, ending with its end point; the start is already in.
func addCubic(add func(x, y float64), x0, y0, x1, y1, x2, y2, x3, y3 float64, depth int) {
	if depth == 0 {
		add(x1, y1)
		add(x2, y2)
		add(x3, y3)
		return
	}
	ax, ay := (x0+x1)/2, (y0+y1)/2
	bx, by := (x1+x2)/2, (y1+y2)/2
	cx, cy := (x2+x3)/2, (y2+y3)/2
	dx, dy := (ax+bx)/2, (ay+by)/2
	ex, ey := (bx+cx)/2, (by+cy)/2
	mx, my := (dx+ex)/2, (dy+ey)/2
	addCubic(add, x0, y0, ax, ay, dx, dy, mx, my, depth-1)
	addCubic(add, mx, my, ex, ey, cx, cy, x3, y3, depth-1)
}

// addQuad is addCubic for a quadratic.
func addQuad(add func(x, y float64), x0, y0, qx, qy, x2, y2 float64, depth int) {
	if depth == 0 {
		add(qx, qy)
		add(x2, y2)
		return
	}
	ax, ay := (x0+qx)/2, (y0+qy)/2
	bx, by := (qx+x2)/2, (qy+y2)/2
	mx, my := (ax+bx)/2, (ay+by)/2
	addQuad(add, x0, y0, ax, ay, mx, my, depth-1)
	addQuad(add, mx, my, bx, by, x2, y2, depth-1)
}

// addArc adds points whose hull holds the elliptical arc from (x0, y0) to
// (x, y), ending with (x, y): the arc is cut into pieces of at most 45
// degrees, and each piece lies in the triangle its ends make with the
// meeting point of its end tangents. It reports false, adding nothing,
// when the numbers do not allow the center parametrization.
func addArc(add func(x, y float64), x0, y0, rx, ry, rotDeg float64, large, sweep bool, x, y float64) bool {
	if x0 == x && y0 == y {
		return true // an arc to its own start draws nothing
	}
	if rx == 0 || ry == 0 {
		add(x, y) // a straight line, per the spec
		return true
	}
	e, ok := arcCenter(x0, y0, rx, ry, rotDeg, large, sweep, x, y)
	if !ok {
		return false
	}
	n := math.Ceil(math.Abs(e.delta) / (math.Pi / 4))
	step := e.delta / n
	reach := 1 / math.Cos(step/2)
	for i := range int(n) {
		t0 := e.theta + float64(i)*step
		add(e.at(t0+step/2, reach))
		if i == int(n)-1 {
			add(x, y)
		} else {
			add(e.at(t0+step, 1))
		}
	}
	return true
}

// arcEllipse is an arc in center form: the ellipse, its start angle and
// signed sweep.
type arcEllipse struct {
	cx, cy, rx, ry, sinPhi, cosPhi, theta, delta float64
}

// at returns the ellipse point at parameter t, scaled by s from the center.
func (e *arcEllipse) at(t, s float64) (float64, float64) {
	sn, cs := math.Sincos(t)
	ex, ey := e.rx*s*cs, e.ry*s*sn
	return e.cx + e.cosPhi*ex - e.sinPhi*ey, e.cy + e.sinPhi*ex + e.cosPhi*ey
}

// arcCenter converts an endpoint arc with nonzero radii to center form,
// SVG 1.1 appendix F.6.5, scaling radii that cannot reach.
func arcCenter(x0, y0, rx, ry, rotDeg float64, large, sweep bool, x, y float64) (arcEllipse, bool) {
	rx, ry = math.Abs(rx), math.Abs(ry)
	sinPhi, cosPhi := math.Sincos(rotDeg * math.Pi / 180)
	hx, hy := (x0-x)/2, (y0-y)/2
	x1 := cosPhi*hx + sinPhi*hy
	y1 := -sinPhi*hx + cosPhi*hy
	if l := x1*x1/(rx*rx) + y1*y1/(ry*ry); l > 1 {
		rx, ry = rx*math.Sqrt(l), ry*math.Sqrt(l)
	}
	num := rx*rx*ry*ry - rx*rx*y1*y1 - ry*ry*x1*x1
	den := rx*rx*y1*y1 + ry*ry*x1*x1
	coef := math.Sqrt(max(0, num/den))
	if large == sweep {
		coef = -coef
	}
	cxp, cyp := coef*rx*y1/ry, -coef*ry*x1/rx
	e := arcEllipse{
		cx: cosPhi*cxp - sinPhi*cyp + (x0+x)/2, cy: sinPhi*cxp + cosPhi*cyp + (y0+y)/2,
		rx: rx, ry: ry, sinPhi: sinPhi, cosPhi: cosPhi,
	}
	ux, uy := (x1-cxp)/rx, (y1-cyp)/ry
	vx, vy := (-x1-cxp)/rx, (-y1-cyp)/ry
	e.theta = math.Atan2(uy, ux)
	e.delta = math.Atan2(ux*vy-uy*vx, ux*vx+uy*vy)
	if sweep && e.delta < 0 {
		e.delta += 2 * math.Pi
	} else if !sweep && e.delta > 0 {
		e.delta -= 2 * math.Pi
	}
	sum := e.cx + e.cy + e.rx + e.ry + e.theta + e.delta
	return e, !math.IsNaN(sum) && !math.IsInf(sum, 0) && e.delta != 0
}

// walkControlPoints calls add with absolute points that bound the
// geometry: anchors, the controls of split curves, and points around
// each arc. subpath
// runs before each moveto, so a caller can split the points by subpath; the
// curves of a subpath lie in the convex hull of its points.
func walkControlPoints(cs []path.Cmd, add func(x, y float64), subpath func()) {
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
			subpath()
			cx, cy = ax(c.Args[0]), ay(c.Args[1])
			sx, sy = cx, cy
			add(cx, cy)
		case 'z':
			cx, cy = sx, sy
		case 'l':
			cx, cy = ax(c.Args[0]), ay(c.Args[1])
			add(cx, cy)
		case 'h':
			cx = ax(c.Args[0])
			add(cx, cy)
		case 'v':
			if rel {
				cy += c.Args[0]
			} else {
				cy = c.Args[0]
			}
			add(cx, cy)
		case 'c':
			c1x, c1y := ax(c.Args[0]), ay(c.Args[1])
			c2x, c2y = ax(c.Args[2]), ay(c.Args[3])
			x, y := ax(c.Args[4]), ay(c.Args[5])
			addCubic(add, cx, cy, c1x, c1y, c2x, c2y, x, y, splitDepth)
			cx, cy = x, y
			wasC = true
		case 's':
			c1x, c1y := cx, cy
			if prevC {
				c1x, c1y = 2*cx-c2x, 2*cy-c2y
			}
			c2x, c2y = ax(c.Args[0]), ay(c.Args[1])
			x, y := ax(c.Args[2]), ay(c.Args[3])
			addCubic(add, cx, cy, c1x, c1y, c2x, c2y, x, y, splitDepth)
			cx, cy = x, y
			wasC = true
		case 'q':
			qcx, qcy = ax(c.Args[0]), ay(c.Args[1])
			x, y := ax(c.Args[2]), ay(c.Args[3])
			addQuad(add, cx, cy, qcx, qcy, x, y, splitDepth)
			cx, cy = x, y
			wasQ = true
		case 't':
			if prevQ {
				qcx, qcy = 2*cx-qcx, 2*cy-qcy
			} else {
				qcx, qcy = cx, cy
			}
			x, y := ax(c.Args[0]), ay(c.Args[1])
			addQuad(add, cx, cy, qcx, qcy, x, y, splitDepth)
			cx, cy = x, y
			wasQ = true
		case 'a':
			x, y := ax(c.Args[5]), ay(c.Args[6])
			if !addArc(add, cx, cy, c.Args[0], c.Args[1], c.Args[2], c.Args[3] != 0, c.Args[4] != 0, x, y) {
				// A square around both ends that any radius scaling fits in.
				r := 2*max(math.Abs(c.Args[0]), math.Abs(c.Args[1])) + math.Hypot(x-cx, y-cy)
				add(cx-r, cy-r)
				add(cx+r, cy+r)
				add(x+r, y+r)
				add(x-r, y-r)
			}
			cx, cy = x, y
		}
		prevC, prevQ = wasC, wasQ
	}
}
