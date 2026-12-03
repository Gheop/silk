// Package pass hosts the document-level optimization passes. Each pass is an
// isolated function over the dom tree; anything it cannot prove safe it
// leaves byte-untouched.
package pass

import (
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/path"
)

// PathCache memoizes optimized path data across passes and pipeline
// iterations: the global fixed-point loop re-optimizes mostly unchanged
// documents, and the merge pass needs the same predictions the path pass
// computes. The mutex only matters during the parallel prewarm; the passes
// themselves run single-threaded.
type PathCache struct {
	mu sync.Mutex
	m  map[pathCacheKey]pathCacheVal

	// hulls holds each path's subpath hulls for merging (nil when
	// unavailable). It outlives a pipeline round: every round retests the
	// neighbours that did not merge. Only MergePaths, which runs on one
	// goroutine, touches it.
	hulls map[pathCacheKey][]hull

	// LooseRounding is passed to every path optimization. Set it before the
	// first use: the cached results depend on it.
	LooseRounding bool
}

type pathCacheKey struct {
	d string
	pathMode
}

// pathMode is how one path element's data may be rewritten: its precision
// and which geometry-changing steps its rendering context allows.
type pathMode struct {
	prec      int
	noops     bool
	collinear bool
	round     bool
	thin      bool
	cubics    bool
}

type pathCacheVal struct {
	out   string
	ok    bool
	box   bbox // control bbox of the emitted geometry
	boxOK bool
}

func NewPathCache() *PathCache {
	return &PathCache{m: map[pathCacheKey]pathCacheVal{}, hulls: map[pathCacheKey][]hull{}}
}

// optimize returns the emitted encoding for d under the given options: the
// local byte fixed point of the path optimizer, so re-optimizing the result
// changes nothing. ok is false when the path data does not parse. Both the
// input and the fixed point are cached, which makes the global pipeline
// iterations nearly free.
func (c *PathCache) optimize(d string, m pathMode) (string, bool) {
	key := pathCacheKey{d, m}
	c.mu.Lock()
	v, hit := c.m[key]
	c.mu.Unlock()
	if hit {
		return v.out, v.ok
	}
	cs, err := path.Parse([]byte(d))
	if err != nil {
		c.store(key, pathCacheVal{})
		return "", false
	}
	cur := d
	for range 5 {
		out, emitted := path.OptimizeEmitted(cs, path.Options{Precision: m.prec, RemoveNoops: m.noops, KeepCubics: m.cubics, MergeCollinear: m.collinear, RoundStroke: m.round, ThinStroke: m.thin, LooseRounding: c.LooseRounding})
		// Comparing does not copy out; cur already holds the fixed point's
		// bytes, so only a round that changes the text pays for a string.
		if string(out) == cur {
			// The emitted command list is in hand: measuring the bbox here
			// costs one walk, and spares the merge pass any re-parsing.
			box, boxOK := controlBBox(emitted)
			v := pathCacheVal{cur, true, box, boxOK}
			c.store(key, v)
			c.store(pathCacheKey{cur, m}, v)
			return cur, true
		}
		cur = string(out)
		cs = emitted
	}
	// No fixed point within the bound: leaving the data untouched is the
	// only stable answer.
	box, boxOK := controlBBox(cs)
	c.store(key, pathCacheVal{d, true, box, boxOK})
	return d, true
}

// emittedBBox returns the control bbox of the geometry the path pass emits
// for d, computing (and caching) it on demand.
func (c *PathCache) emittedBBox(d string, m pathMode) (bbox, bool) {
	c.optimize(d, m)
	c.mu.Lock()
	v := c.m[pathCacheKey{d, m}]
	c.mu.Unlock()
	return v.box, v.ok && v.boxOK
}

func (c *PathCache) store(key pathCacheKey, v pathCacheVal) {
	c.mu.Lock()
	c.m[key] = v
	c.mu.Unlock()
}

// PrewarmPaths fills the cache for every path in the document concurrently.
// Results are deterministic — each entry is a pure function of its key — so
// only wall-clock time changes.
func PrewarmPaths(doc *dom.Node, refs *Refs, prec int, cache *PathCache) {
	docSafe := noopSafeDoc(doc)
	var jobs []pathCacheKey
	seen := map[pathCacheKey]bool{}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement || !pathDataElements[localName(n.Name)] {
			return true
		}
		d, ok := n.AttrValue("d")
		if !ok {
			return true
		}
		key := pathCacheKey{d, pathOptions(refs, n, prec, docSafe)}
		if !seen[key] {
			seen[key] = true
			jobs = append(jobs, key)
		}
		return true
	})
	cache.optimizeAll(jobs)
}

// optimizeAll fills the cache for every key, concurrently when there is
// more than one.
func (c *PathCache) optimizeAll(jobs []pathCacheKey) {
	parallelFor(len(jobs), func(i int) {
		c.optimize(jobs[i].d, jobs[i].pathMode)
	})
}

// parallelFor runs fn(0) … fn(n-1) on all cores. Callers keep the results
// deterministic by writing only to index-owned slots or to the cache, whose
// entries are pure functions of their keys.
func parallelFor(n int, fn func(int)) {
	if n < 2 {
		for i := range n {
			fn(i)
		}
		return
	}
	workers := min(runtime.GOMAXPROCS(0), n)
	var wg sync.WaitGroup
	next := make(chan int, n)
	for i := range n {
		next <- i
	}
	close(next)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				fn(i)
			}
		}()
	}
	wg.Wait()
}

// pathDataElements carry path data in a d attribute. Font glyphs draw in a
// context (text stroke, unsupported renderers) the document doesn't show, so
// they only ever get the conservative re-encoding, never segment surgery.
var pathDataElements = map[string]bool{
	"path": true, "glyph": true, "missing-glyph": true,
}

// pathOptions resolves the effective options for one path element.
func pathOptions(refs *Refs, n *dom.Node, prec int, docSafe bool) pathMode {
	if localName(n.Name) != "path" {
		return pathMode{prec: prec}
	}
	if prec >= 0 {
		bump, ok := scaleBump(n)
		if !ok {
			return pathMode{prec: -1} // unbounded amplification: keep exact
		}
		prec = min(prec+bump, 8)
	}
	if !markerSafeElement(refs, n) {
		// An orient="auto" marker takes its rotation from vertex tangents,
		// whose length can be smaller than the rounding residual of the
		// shared vertex: no finite precision bounds the rotation, so paths
		// that concretely carry markers keep exact coordinates.
		return pathMode{prec: -1}
	}
	if !dashSafeElement(refs, n) && prec >= 0 {
		prec = min(prec+dashBump(n), 10)
	}
	if underFilter(n) || !dashSafeElement(refs, n) {
		// A filter's primitives sample relative to the geometry, so segment
		// removal and vertex merging (which can change the tight bbox) stay
		// off; plain coordinate rounding measures within tolerance even
		// through feTurbulence on the corpus. The same holds for dashes.
		// Under a filter a round stroke still moves with the path; dashes
		// cut it at points that depend on the path length.
		if !dashSafeElement(refs, n) {
			return pathMode{prec: prec}
		}
		return pathMode{prec: prec, round: docSafe && roundStrokeElement(n), thin: docSafe && thinStrokeElement(n, prec)}
	}
	noops, styled := noopSafeElement(n)
	return pathMode{
		prec:      prec,
		noops:     docSafe && noops,
		cubics:    docSafe && noops && styled,
		collinear: docSafe && markerSafeElement(refs, n),
		round:     docSafe && roundStrokeElement(n),
		thin:      docSafe && thinStrokeElement(n, prec),
	}
}

// thinStrokeWidth is the widest stroke, in units of the rounding
// tolerance, whose joins and ends stay put under the relaxed tiny-segment
// precision: a tangent off by 5% moves them by about width × 5%.
var thinStrokeWidth = 2000.0

// thinStrokeElement reports whether the element's stroke is thin against
// the rounding tolerance at prec: stroke-width, scaled by the miter limit
// past its default of 4, at most thinStrokeWidth tolerances. Widths and
// limits resolve through ancestors; a unit other than px, a percentage, a
// style attribute that mentions them or a non-scaling stroke stands the
// check down.
func thinStrokeElement(n *dom.Node, prec int) bool {
	if prec < 0 {
		return false
	}
	width, limit := 1.0, 4.0
	var haveWidth, haveLimit bool
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if v, ok := e.AttrValue("style"); e.HasAttr("style") && (!ok || strings.Contains(v, "stroke-width") ||
			strings.Contains(v, "stroke-miterlimit") || strings.Contains(v, "vector-effect")) {
			return false
		}
		if e.HasAttr("vector-effect") {
			return false
		}
		for _, p := range [...]struct {
			name string
			val  *float64
			have *bool
		}{{"stroke-width", &width, &haveWidth}, {"stroke-miterlimit", &limit, &haveLimit}} {
			if *p.have || !e.HasAttr(p.name) {
				continue
			}
			v, ok := e.AttrValue(p.name)
			if !ok {
				return false
			}
			if v = strings.TrimSpace(v); v == "inherit" {
				continue
			}
			f, err := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
				return false
			}
			*p.val, *p.have = f, true
		}
	}
	return width*max(1, limit/4) <= thinStrokeWidth*0.5*math.Pow(10, -float64(prec))
}

// scaleBump returns the extra decimals the element's cumulative transform
// scale demands: a subtree scaled ×200 turns a half-thousandth rounding into
// a 0.1-unit displacement in the viewport. The bound is the product of the
// max column norms of every transform in scope; an unparseable transform
// reports ok=false (no bound at all).
func scaleBump(n *dom.Node) (int, bool) {
	s := 1.0
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		// A CSS transform in inline style is a scale this scan does not
		// parse: no bound.
		if v, ok := e.AttrValue("style"); e.HasAttr("style") && (!ok || strings.Contains(v, "transform")) {
			return 0, false
		}
		// A nested viewport maps its viewBox onto its width/height; the
		// root's scale is handled by the document-level precision.
		if localName(e.Name) == "svg" && e.Parent != nil && e.Parent.Kind == dom.KindElement && e.HasAttr("viewBox") {
			f, ok := viewportScale(e)
			if !ok {
				return 0, false
			}
			s *= f
		}
		if !e.HasAttr("transform") {
			continue
		}
		v, ok := e.AttrValue("transform")
		if !ok {
			return 0, false
		}
		m, err := parseTransformList(v)
		if err != nil {
			return 0, false
		}
		s *= max(math.Hypot(m.a, m.b), math.Hypot(m.c, m.d))
	}
	// Scales up to ×4 keep the displacement of a half-thousandth rounding
	// under two thousandths of a unit — below anything the pixel gate can
	// see. Beyond that, one decimal per decade.
	s /= 4
	bump := 0
	for s > 1 && bump < 8 {
		s /= 10
		bump++
	}
	return bump, true
}

// dashBump returns the extra decimals a dashed path needs. A dash pattern
// integrates path length, so per-segment length errors shift the phase by
// up to the segment count; the pattern restarts at every subpath, so only
// the longest subpath counts. One decimal per decade past ten segments
// keeps the shift within ten units of the last kept decimal up to a
// thousand segments, the budget the former flat two-decimal rule allowed
// at that length; longer subpaths keep two decimals as before.
func dashBump(n *dom.Node) int {
	d, ok := n.AttrValue("d")
	if !ok {
		return 2
	}
	cs, err := path.Parse([]byte(d))
	if err != nil {
		return 2
	}
	longest, run := 0, 0
	for _, c := range cs {
		switch c.Op {
		case 'M', 'm':
			run = 0
		case 'Z', 'z':
			// The closing line is a segment; whatever follows starts a
			// new subpath.
			longest = max(longest, run+1)
			run = 0
		default:
			run++
			longest = max(longest, run)
		}
	}
	switch {
	case longest <= 10:
		return 0
	case longest <= 100:
		return 1
	}
	return 2
}

// dashSafeElement reports whether the element provably carries no dash
// pattern, looking at its own and its ancestors' attributes and inline
// styles (stroke-dasharray inherits).
func dashSafeElement(refs *Refs, n *dom.Node) bool {
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if refs.Animates(e, func(p string) bool { return p == "stroke-dasharray" }) {
			return false
		}
		for i := range e.Attrs {
			a := &e.Attrs[i]
			switch a.Name {
			case "stroke-dasharray":
				if v, ok := a.Value(); !ok || strings.TrimSpace(strings.ToLower(v)) != "none" {
					return false
				}
			case "style":
				if v, ok := a.Value(); !ok || strings.Contains(v, "dasharray") {
					return false
				}
			}
		}
	}
	return true
}

// markerSafeElement reports whether the element provably carries no markers:
// merging collinear vertices only ever shows through markers.
func markerSafeElement(refs *Refs, n *dom.Node) bool {
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if refs.Animates(e, func(p string) bool { return strings.HasPrefix(p, "marker") }) {
			return false
		}
		for i := range e.Attrs {
			a := &e.Attrs[i]
			switch a.Name {
			case "marker", "marker-start", "marker-mid", "marker-end":
				return false
			case "style":
				if v, ok := a.Value(); !ok || strings.Contains(v, "marker") {
					return false
				}
			}
		}
	}
	return true
}

// OptimizePaths rewrites every d attribute whose optimized encoding is
// strictly shorter. Unparseable path data is left as found.
func OptimizePaths(doc *dom.Node, refs *Refs, prec int, cache *PathCache) {
	docSafe := noopSafeDoc(doc)
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement || !pathDataElements[localName(n.Name)] {
			return true
		}
		d, ok := n.AttrValue("d")
		if !ok {
			return true
		}
		out, ok := cache.optimize(d, pathOptions(refs, n, prec, docSafe))
		// An empty result is only valid when the input path was itself
		// empty of any drawing.
		if ok && len(out) > 0 && len(out) < len(d) {
			n.SetAttr("d", out)
		}
		return true
	})
}

func localName(name string) string {
	if i := strings.IndexByte(name, ':'); i >= 0 {
		return name[i+1:]
	}
	return name
}

// underSwitch reports whether n is a direct child of a <switch> element.
// <switch> renders only its first eligible child, so the identity, count and
// order of its children are semantic: unwrapping, removing or merging them
// changes which subtree renders.
func underSwitch(n *dom.Node) bool {
	return n.Parent != nil && n.Parent.Kind == dom.KindElement &&
		localName(n.Parent.Name) == "switch"
}

// noopSafeDoc reports whether zero-length segments can be dropped anywhere in
// the document. A stylesheet could set stroke or markers through selectors we
// do not resolve, <use> can re-render a path under different inherited
// properties, and an animation can turn a stroke on later, so any of them
// disables removal wholesale.
func noopSafeDoc(doc *dom.Node) bool {
	safe := true
	doc.Walk(func(n *dom.Node) bool {
		switch {
		case n.Kind == dom.KindElement && localName(n.Name) == "style",
			n.Kind == dom.KindElement && localName(n.Name) == "use",
			n.Kind == dom.KindElement && animationElements[localName(n.Name)],
			n.Kind == dom.KindProcInst && n.Name == "xml-stylesheet":
			safe = false
			return false
		}
		return safe
	})
	return safe
}

// underFilter reports whether a filter applies to the element or any of its
// ancestors.
func underFilter(n *dom.Node) bool {
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if e.HasAttr("filter") {
			return true
		}
		if e.HasAttr("style") {
			if v, ok := e.AttrValue("style"); !ok || strings.Contains(v, "filter") {
				return true
			}
		}
	}
	return false
}

// noopSafeElement reports whether the element is provably unstroked and
// unmarkered: zero-length segments render nothing only then. styled reports
// that an inline style on the way declares stroke properties, as text
// converted to paths keeps its stroke-width and joins. Such outlines keep
// their cubics: on 4 of 206 stress files whose paths this reading unlocks,
// all outlined text, demoting them broke the resvg gate (306 to 1312 bad
// pixels at 512 px) while every other fill-mode change passed.
func noopSafeElement(n *dom.Node) (safe, styled bool) {
	strokeResolved := false
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		// An inline style outranks the element's own attributes.
		if e.HasAttr("style") {
			v, ok := e.AttrValue("style")
			if !ok {
				return false, false
			}
			st, ok := readStyleStroke(v)
			if !ok || st.marker {
				return false, false
			}
			styled = styled || st.stroke || st.props
			if st.stroke && !strokeResolved {
				if !st.none {
					return false, false
				}
				strokeResolved = true
			}
		}
		for i := range e.Attrs {
			a := &e.Attrs[i]
			v, ok := a.Value()
			switch a.Name {
			case "stroke":
				if !strokeResolved {
					if !ok || strings.TrimSpace(v) != "none" {
						return false, false
					}
					strokeResolved = true
				}
			case "marker", "marker-start", "marker-mid", "marker-end":
				return false, false
			}
		}
	}
	return true, styled
}

// styleStroke is what an inline style says about stroke paint and markers.
type styleStroke struct {
	stroke bool // a stroke declaration applies
	none   bool // and its value is exactly none
	width  bool // a stroke-width declaration applies
	props  bool // some stroke-* property is declared
	marker bool // some marker property is declared
}

// readStyleStroke reads the stroke and marker declarations of an inline
// style; other properties (font, fill, stroke-width...) paint nothing
// along the outline. Property names match in any case, as CSS reads them,
// but only the plain value none counts as no stroke. A style it cannot
// split exactly (comments, escapes, braces, unbalanced quotes) or an
// !important on stroke reports false.
func readStyleStroke(style string) (styleStroke, bool) {
	var st styleStroke
	if strings.ContainsAny(style, "\\{}") || strings.Contains(style, "/*") {
		return st, false
	}
	var quote byte
	depth, start := 0, 0
	for i := 0; i <= len(style); i++ {
		if i < len(style) {
			c := style[i]
			switch {
			case quote != 0:
				if c == quote {
					quote = 0
				}
				continue
			case c == '"' || c == '\'':
				quote = c
				continue
			case c == '(':
				depth++
				continue
			case c == ')':
				depth--
				continue
			case c != ';' || depth != 0:
				continue
			}
		}
		if quote != 0 || depth != 0 {
			return st, false
		}
		part := strings.TrimSpace(style[start:i])
		start = i + 1
		if part == "" {
			continue
		}
		colon := strings.IndexByte(part, ':')
		if colon <= 0 {
			return st, false
		}
		prop := strings.ToLower(strings.TrimSpace(part[:colon]))
		val := strings.TrimSpace(part[colon+1:])
		switch {
		case prop == "stroke":
			if strings.Contains(val, "!") {
				return st, false
			}
			st.stroke, st.none = true, val == "none"
		case strings.HasPrefix(prop, "stroke-"):
			st.props = true
			st.width = st.width || prop == "stroke-width"
		case strings.HasPrefix(prop, "marker"):
			st.marker = true
		}
	}
	return st, true
}

// roundStrokeElement reports whether the element's stroke, if any, has
// round joins and round caps, both set as attributes on it or an ancestor.
// A style attribute that mentions them stands the check down; the caller
// rules out stylesheets and <use>, through which other values could apply.
func roundStrokeElement(n *dom.Node) bool {
	var join, linecap string
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if v, ok := e.AttrValue("style"); e.HasAttr("style") && (!ok || strings.Contains(v, "stroke-line")) {
			return false
		}
		for _, p := range [...]struct {
			name string
			val  *string
		}{{"stroke-linejoin", &join}, {"stroke-linecap", &linecap}} {
			if *p.val != "" {
				continue
			}
			if v, ok := e.AttrValue(p.name); ok {
				if v = strings.TrimSpace(v); v != "inherit" {
					*p.val = v
				}
			} else if e.HasAttr(p.name) {
				return false
			}
		}
	}
	return join == "round" && linecap == "round"
}

// viewportScale returns the larger of width/viewBox-width and
// height/viewBox-height for a nested svg with a viewBox. Percentages, units
// or a missing size leave the scale unknown.
func viewportScale(e *dom.Node) (float64, bool) {
	vb, ok := e.AttrValue("viewBox")
	if !ok {
		return 0, false
	}
	f := strings.FieldsFunc(strings.TrimSpace(vb), func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' })
	if len(f) != 4 {
		return 0, false
	}
	vw, err1 := strconv.ParseFloat(f[2], 64)
	vh, err2 := strconv.ParseFloat(f[3], 64)
	if err1 != nil || err2 != nil || vw <= 0 || vh <= 0 {
		return 0, false
	}
	w, ok1 := shapeNum(e, "width")
	h, ok2 := shapeNum(e, "height")
	if !ok1 || !ok2 || !e.HasAttr("width") || !e.HasAttr("height") || w <= 0 || h <= 0 {
		return 0, false
	}
	return max(w/vw, h/vh), true
}
