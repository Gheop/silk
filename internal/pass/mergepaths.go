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
	if refs.Dynamic() {
		return
	}
	m := merger{refs: refs, prec: prec, docSafe: noopSafeDoc(doc), cache: cache}
	m.prepareHulls(doc)
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		m.mergeChildren(n)
		return true
	})
}

type merger struct {
	refs    *Refs
	prec    int
	docSafe bool
	cache   *PathCache
}

func (m *merger) mergeChildren(parent *dom.Node) {
	if parent.Kind == dom.KindElement && localName(parent.Name) == "switch" {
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
				da, _ := a.AttrValue("d")
				parts = []string{da}
			}
			parts = append(parts, dbNorm)
			acc = union
			parent.RemoveChild(b)
		}
		if parts != nil {
			a.SetAttr("d", strings.Join(parts, ""))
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
	// Normalization re-parses b's data: it runs last, only for merges that
	// will actually happen — failed attempts vastly outnumber merges.
	dbNorm, okN := normalizeForJoin(db)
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
	// Covers the stroke body plus the default miter reach (limit 4).
	limit := 4.0
	if v, lok := a.AttrValue("stroke-miterlimit"); lok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > limit {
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
	strokeSeen, widthSeen := false, false
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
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
			case "style":
				if !vok || strings.Contains(v, "stroke") {
					return false, 0, false
				}
			}
		}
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

// walkControlPoints calls add with every absolute point that bounds the
// geometry: anchors, curve controls, and a square around each arc. subpath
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
			add(ax(c.Args[0]), ay(c.Args[1]))
			c2x, c2y = ax(c.Args[2]), ay(c.Args[3])
			add(c2x, c2y)
			cx, cy = ax(c.Args[4]), ay(c.Args[5])
			add(cx, cy)
			wasC = true
		case 's':
			if prevC {
				add(2*cx-c2x, 2*cy-c2y)
			}
			c2x, c2y = ax(c.Args[0]), ay(c.Args[1])
			add(c2x, c2y)
			cx, cy = ax(c.Args[2]), ay(c.Args[3])
			add(cx, cy)
			wasC = true
		case 'q':
			qcx, qcy = ax(c.Args[0]), ay(c.Args[1])
			add(qcx, qcy)
			cx, cy = ax(c.Args[2]), ay(c.Args[3])
			add(cx, cy)
			wasQ = true
		case 't':
			if prevQ {
				qcx, qcy = 2*cx-qcx, 2*cy-qcy
			} else {
				qcx, qcy = cx, cy
			}
			add(qcx, qcy)
			cx, cy = ax(c.Args[0]), ay(c.Args[1])
			add(cx, cy)
			wasQ = true
		case 'a':
			r := 2*max(math.Abs(c.Args[0]), math.Abs(c.Args[1])) +
				math.Hypot(ax(c.Args[5])-cx, ay(c.Args[6])-cy)
			add(cx-r, cy-r)
			add(cx+r, cy+r)
			cx, cy = ax(c.Args[5]), ay(c.Args[6])
			add(cx+r, cy+r)
			add(cx-r, cy-r)
		}
		prevC, prevQ = wasC, wasQ
	}
}
