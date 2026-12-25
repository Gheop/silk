package pass

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/path"
)

// ConvertShapes rewrites line, sharp-cornered rect, polyline and polygon
// elements as equivalent paths: the d encoding is shorter than the attribute
// form, and identical adjacent shapes then merge like any other paths. A
// script can address elements by type name and disables the pass; so does a
// stylesheet, unless its rules read the same whatever the element is called.
// Geometry with units or percentages stays as authored.
func ConvertShapes(doc *dom.Node, refs *Refs) {
	if refs.HasScript {
		return
	}
	var sheet *mergeSheet
	if refs.HasStylesheet {
		if sheet = refs.stylesheet(); sheet == nil {
			return
		}
	}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		name := localName(n.Name)
		switch name {
		case "line", "rect", "polyline", "polygon":
			if geometryAnimated(refs, n) || sheet != nil && !sheet.readsAsPath(n, refs.PageCSS) {
				return true
			}
		}
		switch name {
		case "line":
			convertLine(n)
		case "rect":
			// Chrome antialiases a rect's fractional edges its own way: up
			// to 72/255 off the same path. Under a stylesheet, where the
			// path rarely merges with a neighbour, that would buy under 0.01 %.
			if sheet == nil {
				convertRect(n, refs)
			}
		case "polyline":
			convertPoly(n, false)
		case "polygon":
			convertPoly(n, true)
		}
		return true
	})
}

// geometryAnimated reports whether an animation may set an attribute the
// conversion removes: a child of n does, or n is the target of a reference
// in a document that animates.
func geometryAnimated(refs *Refs, n *dom.Node) bool {
	if !refs.HasAnimation {
		return false
	}
	if id, ok := n.AttrValue("id"); n.HasAttr("id") && (!ok || refs.ConcretelyUsedID(id)) {
		return true
	}
	return refs.Animates(n, func(name string) bool {
		switch name {
		case "", "x", "y", "width", "height", "rx", "ry", "x1", "y1", "x2", "y2", "points":
			return true
		}
		return false
	})
}

// shapeNum parses a unitless coordinate attribute; missing means its SVG
// default of zero. Units, percentages, or anything else abort the rewrite.
func shapeNum(n *dom.Node, name string) (float64, bool) {
	if !n.HasAttr(name) {
		return 0, true
	}
	v, ok := n.AttrValue(name)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	return f, err == nil
}

// shapeSize reads the width and height attributes, which must both be set.
func shapeSize(n *dom.Node) (w, h float64, ok bool) {
	w, okW := shapeNum(n, "width")
	h, okH := shapeNum(n, "height")
	return w, h, okW && okH && n.HasAttr("width") && n.HasAttr("height")
}

func becomePath(n *dom.Node, d []byte, drop ...string) {
	for _, name := range drop {
		n.RemoveAttr(name)
	}
	n.SetAttr("d", string(d))
	// Keep the namespace prefix: a prefixed shape resolves through the
	// prefix, and dropping it would rebind the element to whatever default
	// namespace is in scope.
	prefix := n.Name[:len(n.Name)-len(localName(n.Name))]
	n.Rename(prefix + "path")
}

func convertLine(n *dom.Node) {
	x1, ok1 := shapeNum(n, "x1")
	y1, ok2 := shapeNum(n, "y1")
	x2, ok3 := shapeNum(n, "x2")
	y2, ok4 := shapeNum(n, "y2")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return
	}
	d := path.AppendNumberList([]byte("M"), []float64{x1, y1}, -1)
	d = path.AppendNumberList(append(d, 'L'), []float64{x2, y2}, -1)
	becomePath(n, d, "x1", "y1", "x2", "y2")
}

func convertRect(n *dom.Node, refs *Refs) {
	if n.HasAttr("rx") || n.HasAttr("ry") {
		return // rounded corners need arcs; out of scope
	}
	if n.HasAttr("style") {
		// Browsers read a rect's geometry from CSS too (style="rx:4px").
		v, ok := n.AttrValue("style")
		decls, parsed := parseDecls(v)
		if !ok || !parsed || slices.ContainsFunc(decls, shapeGeometry) {
			return
		}
	}
	// Browsers draw markers on path, line, polyline and polygon only: a
	// rect under a marker property would grow markers once converted.
	if !markerSafeElement(refs, n) {
		return
	}
	x, ok1 := shapeNum(n, "x")
	y, ok2 := shapeNum(n, "y")
	w, h, ok3 := shapeSize(n)
	if !ok1 || !ok2 || !ok3 || w <= 0 || h <= 0 {
		return
	}
	d := path.AppendNumberList([]byte("M"), []float64{x, y}, -1)
	d = path.AppendNumberList(append(d, 'h'), []float64{w}, -1)
	d = path.AppendNumberList(append(d, 'v'), []float64{h}, -1)
	d = path.AppendNumberList(append(d, 'h'), []float64{-w}, -1)
	becomePath(n, append(d, 'z'), "x", "y", "width", "height")
}

func convertPoly(n *dom.Node, closed bool) {
	v, ok := n.AttrValue("points")
	if !ok {
		return
	}
	vals, ok := parsePoints(nil, v)
	if !ok || len(vals) < 4 || len(vals)%2 != 0 {
		return
	}
	d := path.AppendNumberList([]byte("M"), vals, -1)
	if closed {
		d = append(d, 'z')
	}
	becomePath(n, d, "points")
}
