package pass

import (
	"strings"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/path"
)

// FoldTranslates moves a pure translate on a path into its path data when
// that is shorter: adding the offset to every absolute coordinate draws the
// same geometry in the parent's user space. Exporters often repeat one
// translate on thousands of sibling paths.
//
// The offset only stays invisible where nothing else reads the element's
// user space: paint servers (a userSpaceOnUse gradient would stay put while
// the shape moves), clipping, masking and filtering on the element, inline
// CSS (a CSS transform overrides the attribute), and anything a stylesheet,
// script or animation could change. Referenced paths stay too: textPath and
// mpath read path data, and renderers disagree on whether the referenced
// element's transform applies.
func FoldTranslates(doc *dom.Node, refs *Refs, prec int, cache *PathCache) {
	if prec < 0 || refs.Dynamic() || refs.HasAnimation {
		return
	}
	docSafe := noopSafeDoc(doc)
	var folds []fold
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind == dom.KindElement && localName(n.Name) == "path" {
			if f, ok := foldCandidate(n, refs, prec, docSafe); ok {
				folds = append(folds, f)
			}
		}
		return true
	})
	// Shifting and optimizing the data is the expensive part, and exporters
	// put the same translate on thousands of paths: run it on all cores,
	// like the prewarm. Each before key is already cached by the prewarm.
	parallelFor(len(folds), func(i int) {
		f := &folds[i]
		cs, err := path.Parse([]byte(f.before.d))
		if err != nil || len(cs) == 0 {
			return
		}
		translatePath(cs, f.dx, f.dy)
		f.after = f.before
		f.after.d = string(path.Serialize(nil, cs, -1))
		f.shifted = true
		cache.optimize(f.after.d, f.after.prec, f.after.noops, f.after.collinear)
	})
	for _, f := range folds {
		if !f.shifted {
			continue
		}
		before, ok := cache.optimize(f.before.d, f.before.prec, f.before.noops, f.before.collinear)
		if !ok {
			continue
		}
		after, ok := cache.optimize(f.after.d, f.after.prec, f.after.noops, f.after.collinear)
		if !ok || len(after) >= len(before)+len(f.transform)+len(` transform=""`) {
			continue
		}
		f.n.SetAttr("d", after)
		f.n.RemoveAttr("transform")
	}
}

// fold is a path whose translate may move into its data: the offset and
// the cache keys of its current and shifted data.
type fold struct {
	n             *dom.Node
	transform     string
	dx, dy        float64
	before, after pathCacheKey
	shifted       bool // after is set: the data parsed
}

// foldAttrBlockers read the element's own user space or override its
// transform.
var foldAttrBlockers = [...]string{
	"style", "clip-path", "mask", "filter", "transform-origin", "transform-box",
}

func foldCandidate(n *dom.Node, refs *Refs, prec int, docSafe bool) (fold, bool) {
	if !n.HasAttr("transform") || !n.HasAttr("d") {
		return fold{}, false
	}
	tv, ok := n.AttrValue("transform")
	if !ok {
		return fold{}, false
	}
	d, ok := n.AttrValue("d")
	if !ok {
		return fold{}, false
	}
	for _, a := range foldAttrBlockers {
		if n.HasAttr(a) {
			return fold{}, false
		}
	}
	if n.HasAttr("id") {
		if id, ok := n.AttrValue("id"); !ok || refs.UsedID(id) {
			return fold{}, false
		}
	}
	if paintsFromServer(n) {
		return fold{}, false
	}
	m, err := parseTransformList(tv)
	if err != nil || !m.finite() || m.a != 1 || m.b != 0 || m.c != 0 || m.d != 1 {
		return fold{}, false
	}
	p, noops, collinear := pathOptions(refs, n, prec, docSafe)
	if p < 0 || quantizeTo(m.e, p) != m.e || quantizeTo(m.f, p) != m.f {
		// The offset must sit on the coordinate grid: then rounding a
		// shifted coordinate equals shifting the rounded one, and the
		// emitted geometry is the one the transform drew. An offset with
		// more decimals would move the whole path by its rounding residue,
		// and exact coordinates would carry the float noise of the sum.
		return fold{}, false
	}
	return fold{
		n:         n,
		transform: tv,
		dx:        m.e,
		dy:        m.f,
		before:    pathCacheKey{d, p, noops, collinear},
	}, true
}

// translatePath shifts every absolute coordinate of cs by (dx, dy).
// Relative commands move with their start point, and a leading relative
// moveto is absolute.
func translatePath(cs []path.Cmd, dx, dy float64) {
	for i, c := range cs {
		switch c.Op {
		case 'M', 'L', 'T', 'C', 'S', 'Q':
			for j := 0; j+1 < len(c.Args); j += 2 {
				c.Args[j] += dx
				c.Args[j+1] += dy
			}
		case 'H':
			c.Args[0] += dx
		case 'V':
			c.Args[0] += dy
		case 'A':
			c.Args[5] += dx
			c.Args[6] += dy
		case 'm':
			if i == 0 {
				c.Args[0] += dx
				c.Args[1] += dy
			}
		}
	}
}

// paintsFromServer reports whether the element's fill or stroke may come
// from a paint server, set on itself or inherited.
func paintsFromServer(n *dom.Node) bool {
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		for _, name := range [...]string{"fill", "stroke", "style"} {
			if !e.HasAttr(name) {
				continue
			}
			if v, ok := e.AttrValue(name); !ok || strings.Contains(v, "url(") {
				return true
			}
		}
	}
	return false
}
