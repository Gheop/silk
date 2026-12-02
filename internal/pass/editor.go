package pass

import "github.com/Gheop/silk/internal/dom"

// RemoveEditorOnly deletes content that only an editor draws: Inkscape
// flowed text (flowRoot, from SVG 1.2 drafts) and mesh gradients (from
// SVG 2 drafts). Browsers, resvg and librsvg render none of it, so the
// output looks the same everywhere except in Inkscape, which loses that
// text and those gradients. A paint that pointed at a removed mesh keeps
// its url(): an unresolved reference and an unsupported paint server
// render the same in browsers and resvg.
//
// A script stands the pass down, since a polyfill can draw meshes. A
// flowed text stays when something outside references an element inside
// it (a <use> can render a rect from its flowRegion).
func RemoveEditorOnly(doc *dom.Node, refs *Refs) {
	if refs.HasScript {
		return
	}
	var drop []*dom.Node
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		switch localName(n.Name) {
		case "meshgradient", "meshGradient":
			drop = append(drop, n)
			return false
		case "flowRoot":
			if !subtreeReferenced(n, refs) {
				drop = append(drop, n)
			}
			return false
		}
		return true
	})
	for _, n := range drop {
		n.Parent.RemoveChild(n)
	}
}
