package pass

import (
	"strconv"
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

const xlinkNS = "http://www.w3.org/1999/xlink"

// ShareGradientStops writes each list of gradient stops once. Editors copy
// the same stops into every gradient that uses them (an Illustrator montage
// repeats one ramp in hundreds of gradients); here the gradients that carry
// an identical list lose their stops and point to one bare gradient that
// holds them, through xlink:href.
//
// A gradient without stops of its own takes the stops of the gradient its
// href names, and also every attribute that gradient defines and it does not.
// The holder defines nothing but its id, so the members inherit the stops
// and nothing else. Only gradients without an href of their own take part:
// for them the href is new and carries nothing but those stops.
//
// For a page (PageCSS) the holder is one of the members, so no new id is
// written that could match one of the page's: a bare member, or one whose
// every attribute each other member sets too, so they inherit nothing from
// it. A page rule that selects stops through the id of a member that gives
// them up stops matching; one through a class or an ancestor still does.
func ShareGradientStops(doc *dom.Node, refs *Refs) {
	// A stylesheet can select stops by position or by their gradient's id,
	// and a script can read them: moving stops would change what matches.
	if refs.Dynamic() {
		return
	}
	root := rootSVG(doc)
	if root == nil || !xlinkUsable(doc, root) {
		return
	}
	type group struct {
		members []*dom.Node
		stops   int // serialized length of one stop list
	}
	groups := map[string]*group{}
	var order []string
	ids := map[string]bool{}
	parents := map[*dom.Node]string{}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		if id, ok := n.AttrValue("id"); ok {
			ids[id] = true
		}
		if key, ok := stopKey(n); ok {
			stopsLen := len(key) - len(n.Name)
			if refs.PageCSS {
				// A page rule can reach the stops through a class on the
				// gradient (.brand stop) or through an ancestor (#icon
				// stop): keep classed gradients out, and the holder under
				// the same parent as its members.
				if n.HasAttr("class") {
					return false
				}
				if _, seen := parents[n.Parent]; !seen {
					parents[n.Parent] = strconv.Itoa(len(parents)) + ":"
				}
				key = parents[n.Parent] + key
			}
			g := groups[key]
			if g == nil {
				g = &group{stops: stopsLen}
				groups[key] = g
				order = append(order, key)
			}
			g.members = append(g.members, n)
			return false
		}
		return true
	})
	next := 0
	freshID := func() string {
		for {
			id := strconv.FormatInt(int64(next), 36)
			next++
			// A letter first keeps the id a valid CSS identifier; an id that
			// something already references (even dangling) is never reused.
			id = "g" + id
			if !ids[id] && !refs.ConcretelyUsedID(id) {
				ids[id] = true
				return id
			}
		}
	}
	declared := false
	for _, key := range order {
		g := groups[key]
		if len(g.members) < 2 {
			continue
		}
		var holder *dom.Node
		for _, m := range g.members {
			if bare(m) {
				holder = m
				break
			}
		}
		if holder == nil && refs.PageCSS {
			if holder = coveredMember(g.members); holder == nil {
				continue
			}
		}
		// Exact byte balance. Each member that drops its stops loses them
		// and its end tag, and gains "/>" and ` xlink:href="#ID"`; a new
		// holder costs its own tags; the namespace declaration is paid once.
		name := g.members[0].Name
		idLen := 4 // a fresh id: "g" and up to three base-36 digits
		if holder != nil {
			hid, _ := holder.AttrValue("id")
			idLen = len(hid)
		}
		endTag := len(name) + 3
		perMember := g.stops + endTag - 1 - (14 + idLen)
		gain := (len(g.members) - 1) * perMember
		if holder == nil {
			// The first member's stops move into the holder, so they stay.
			gain += perMember - g.stops - (len(name) + idLen + 8 + endTag)
		}
		if !declared && !root.HasAttr("xmlns:xlink") {
			gain -= len(` xmlns:xlink=""`) + len(xlinkNS)
		}
		if gain <= 0 {
			continue
		}
		if holder == nil {
			first := g.members[0]
			holder = &dom.Node{Kind: dom.KindElement, Name: first.Name, Parent: first.Parent}
			holder.SetAttr("id", freshID())
			holder.Children = first.Children
			for _, c := range holder.Children {
				c.Parent = holder
			}
			first.Children = nil
			insertBefore(first.Parent, holder, first)
		}
		hid, _ := holder.AttrValue("id")
		for _, m := range g.members {
			if m == holder {
				continue
			}
			for _, c := range m.Children {
				c.Parent = nil
			}
			m.Children = nil
			m.SelfClosing = true
			m.SetAttr("xlink:href", "#"+hid)
		}
		if !declared && !root.HasAttr("xmlns:xlink") {
			root.SetAttr("xmlns:xlink", xlinkNS)
		}
		declared = true
	}
}

// stopKey returns the serialized stops of a gradient that may share them:
// a linear or radial gradient without href, whose children are all plain
// stops (no id, no animation, nothing that resolves against the gradient
// element: currentColor, inherit, custom properties).
func stopKey(n *dom.Node) (string, bool) {
	name := n.Name
	if name != "linearGradient" && name != "radialGradient" {
		return "", false
	}
	if n.HasAttr("href") || n.HasAttr("xlink:href") || len(n.Children) == 0 {
		return "", false
	}
	for _, a := range n.Attrs {
		if _, ok := a.Value(); !ok {
			return "", false
		}
	}
	for _, c := range n.Children {
		if c.Kind != dom.KindElement || c.Name != "stop" || len(c.Children) > 0 {
			return "", false
		}
		for _, a := range c.Attrs {
			v, ok := a.Value()
			if !ok || a.Name == "id" || a.Name == "xml:id" || a.Name == "class" {
				return "", false
			}
			lv := strings.ToLower(v)
			if strings.Contains(lv, "currentcolor") || strings.Contains(lv, "inherit") || strings.Contains(lv, "var(") {
				return "", false
			}
		}
	}
	// Grouping by element too keeps every href between gradients of one
	// type, the case all renderers resolve alike.
	key := dom.Serialize(&dom.Node{Kind: dom.KindDocument, Children: n.Children})
	return name + string(key), true
}

// bare reports whether a gradient defines nothing but its id, so pointing
// at it passes on its stops alone.
func bare(n *dom.Node) bool {
	return len(n.Attrs) == 1 && n.Attrs[0].Name == "id"
}

// coveredMember returns the first member with an id whose attributes the
// other members all set too: pointing at it passes on its stops alone.
func coveredMember(members []*dom.Node) *dom.Node {
	for _, m := range members {
		if id, ok := m.AttrValue("id"); !ok || id == "" {
			continue
		}
		covered := true
		for _, o := range members {
			if o == m {
				continue
			}
			for _, a := range m.Attrs {
				if a.Name != "id" && !o.HasAttr(a.Name) {
					covered = false
					break
				}
			}
			if !covered {
				break
			}
		}
		if covered {
			return m
		}
	}
	return nil
}

func rootSVG(doc *dom.Node) *dom.Node {
	for _, c := range doc.Children {
		if c.Kind == dom.KindElement {
			if c.Name == "svg" {
				return c
			}
			return nil
		}
	}
	return nil
}

// xlinkUsable reports whether xlink:href can be written anywhere in the
// document: the prefix is either unbound or bound to the XLink namespace
// on every element that declares it.
func xlinkUsable(doc *dom.Node, root *dom.Node) bool {
	ok := true
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		if v, has := n.AttrValue("xmlns:xlink"); has && v != xlinkNS {
			ok = false
		} else if !has && n.HasAttr("xmlns:xlink") {
			ok = false // opaque value
		}
		return ok
	})
	return ok
}

func insertBefore(parent, n, ref *dom.Node) {
	for i, c := range parent.Children {
		if c == ref {
			parent.Children = append(parent.Children[:i], append([]*dom.Node{n}, parent.Children[i:]...)...)
			return
		}
	}
	parent.Children = append(parent.Children, n)
}
