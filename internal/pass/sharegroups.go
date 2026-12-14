package pass

import (
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

// sharableAttrs are inherited presentation attributes: set once on a group,
// they reach every child exactly as if each child set them. opacity and
// transform are absent (a group composites its children as one layer, and
// moves them together), and so is everything that does not inherit.
var sharableAttrs = map[string]bool{
	"color": true, "fill": true, "fill-opacity": true, "fill-rule": true,
	"stroke": true, "stroke-width": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-miterlimit": true,
	"stroke-dasharray": true, "stroke-dashoffset": true, "stroke-opacity": true,
	"font-family": true, "font-size": true, "font-style": true,
	"font-weight": true, "font-variant": true, "font-stretch": true,
	"letter-spacing": true, "word-spacing": true, "text-anchor": true,
	"shape-rendering": true, "text-rendering": true, "clip-rule": true,
	"paint-order": true,
}

// groupableChild lists the elements a run may hold: rendered leaves whose
// inherited properties come from their parent. Groups stay out: their
// attributes are what CollapseGroups moves, and the two passes would trade
// them back and forth over rounds.
var groupableChild = map[string]bool{
	"path": true, "rect": true, "circle": true, "ellipse": true, "line": true,
	"polyline": true, "polygon": true, "text": true, "use": true,
	"image": true,
}

// ShareGroupAttrs wraps runs of consecutive siblings that repeat the same
// inherited attributes in a group that sets them once: plotting tools write
// fill, stroke and stroke-width on each of thousands of shapes. Painting
// order is unchanged, and each child inherits from the new group exactly
// the values it set itself.
func ShareGroupAttrs(doc *dom.Node, refs *Refs) {
	// Selectors can match by structure (g > path, :first-child) and scripts
	// can walk the tree; an animation may set an attribute a child gives up.
	// Page CSS (KeepUnusedCSS) can match by structure too.
	if refs.Dynamic() || refs.HasAnimation || refs.PageCSS {
		return
	}
	var walk func(n *dom.Node)
	walk = func(n *dom.Node) {
		for _, c := range n.Children {
			if c.Kind == dom.KindElement {
				walk(c)
			}
		}
		if n.Kind == dom.KindElement && (n.Name == "g" || n.Name == "svg") {
			shareRuns(n, refs)
		}
	}
	walk(doc)
}

// shareRuns groups the runs among n's children, greedily: from each child,
// the longest stretch whose common attributes save the most bytes.
func shareRuns(n *dom.Node, refs *Refs) {
	kids := n.Children
	attrsOf := make([]map[string]string, len(kids))
	for i, c := range kids {
		attrsOf[i] = sharedCandidates(c, refs)
	}
	var out []*dom.Node
	for i := 0; i < len(kids); {
		common := attrsOf[i]
		bestEnd, bestGain := i, 0
		var best map[string]string
		// A run stops at a child that cannot join (nil) or once nothing is
		// common; a child that cannot join starts none.
		for j := i + 1; len(common) > 0 && j < len(kids) && attrsOf[j] != nil; j++ {
			common = intersect(common, attrsOf[j])
			size := 0
			for k, v := range common {
				size += len(k) + len(v) + 4 // ` k="v"`
			}
			// The children drop their copies; the group costs its two tags.
			if gain := (j-i)*size - len("<g></g>"); gain > bestGain {
				bestEnd, bestGain, best = j, gain, common
			}
		}
		if best == nil {
			out = append(out, kids[i])
			i++
			continue
		}
		g := &dom.Node{Kind: dom.KindElement, Name: "g", Parent: n}
		// Attribute order follows the first child, for stable output.
		for _, a := range kids[i].Attrs {
			if v, ok := best[a.Name]; ok {
				g.SetAttr(a.Name, v)
			}
		}
		for k := i; k <= bestEnd; k++ {
			c := kids[k]
			for name := range best {
				c.RemoveAttr(name)
			}
			c.Parent = g
			g.Children = append(g.Children, c)
		}
		// The members may share more among themselves (a stroke under the
		// common fill): group them now, or the next round would, one level
		// of nesting per round.
		shareRuns(g, refs)
		out = append(out, g)
		i = bestEnd + 1
	}
	n.Children = out
}

// sharedCandidates returns the sharable attributes of a child that may join
// a run, or nil when it may not: a referenced element (a <use> elsewhere
// draws it under other inherited values) or one with inline CSS.
func sharedCandidates(c *dom.Node, refs *Refs) map[string]string {
	if c.Kind != dom.KindElement || !groupableChild[c.Name] {
		return nil
	}
	if id, ok := c.AttrValue("id"); ok && refs.UsedID(id) {
		return nil
	}
	if c.HasAttr("style") || c.HasAttr("class") {
		return nil
	}
	m := map[string]string{}
	for _, a := range c.Attrs {
		if !sharableAttrs[a.Name] {
			continue
		}
		v, ok := a.Value()
		if !ok {
			return nil
		}
		lv := strings.ToLower(v)
		// currentColor would resolve against the group's color in some
		// renderers rather than each child's.
		if strings.Contains(lv, "inherit") || strings.Contains(lv, "var(") || strings.Contains(lv, "currentcolor") {
			continue
		}
		// A length in font units (letter-spacing=".05em") resolves against
		// the font size of the element that sets it: on the group it would
		// resolve once, against the group's size, for children whose sizes
		// differ. A percentage may resolve against something else again.
		// font-size itself is relative to the parent, which stays the same.
		if lengthAttrs[a.Name] && fontRelative(lv) {
			continue
		}
		m[a.Name] = v
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

func intersect(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		if b[k] == v {
			out[k] = v
		}
	}
	return out
}

// lengthAttrs are the sharable attributes whose lengths resolve against the
// element that sets them. font-size resolves against the parent's, which a
// new group leaves unchanged; colors hold percentages that are not lengths.
var lengthAttrs = map[string]bool{
	"stroke-width": true, "stroke-dasharray": true, "stroke-dashoffset": true,
	"letter-spacing": true, "word-spacing": true,
}

// fontRelative reports a value holding a length in font units or a
// percentage.
func fontRelative(v string) bool {
	if strings.Contains(v, "%") {
		return true
	}
	for i := 0; i+1 < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			if v[i] != '.' {
				continue
			}
		}
		rest := v[i+1:]
		for _, u := range [...]string{"em", "ex", "ch", "rem", "cap", "ic", "lh", "rlh"} {
			if strings.HasPrefix(rest, u) {
				return true
			}
		}
	}
	return false
}
