package pass

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

// Refs is the reference-safety graph: everything an optimization pass must
// treat as untouchable. It over-approximates on purpose — a reference we
// cannot fully resolve marks its target as used.
type Refs struct {
	doc *dom.Node

	// sheet is the document's stylesheets, read on first use; nil when one
	// is unreadable.
	sheet     *mergeSheet
	sheetRead bool

	// IDs referenced by url(#...), href, aria attributes, or stylesheet text.
	ids map[string]bool

	// HasStylesheet is set when a <style> element or an xml-stylesheet
	// processing instruction exists. Selectors can restyle or re-target
	// arbitrary elements, so structural passes that remove or merge elements
	// are disabled wholesale.
	HasStylesheet bool

	// PageCSS is set by the caller when the SVG may be inlined into an HTML
	// page whose own CSS can style its elements (Options.KeepUnusedCSS).
	// Such a rule may read properties that nothing in the document reads,
	// like color through currentColor or font-size through em.
	PageCSS bool

	// HasUse is set when any <use> exists: a subtree can then be re-rendered
	// under different inherited properties.
	HasUse bool

	// opaqueUse is set when the target of some <use> cannot be read off its
	// href: undecodable, or percent-encoded.
	opaqueUse bool

	// markers is set when a <marker> element exists or an element sets a
	// marker property (attribute or style, or an unreadable style).
	markers bool

	// idSelectors is set when a stylesheet may match elements by id other
	// than through a #id token: attribute selectors on id, :target (the URL
	// fragment picks the element), or an external stylesheet.
	idSelectors bool

	// attrSelectors holds the local attribute names a stylesheet selects
	// on ([opacity^="0"], [xlink|href]): rewriting such a value, even to
	// an equal number, can change which rules match.
	attrSelectors map[string]bool

	// HasScript is set when a <script> element or an event handler
	// attribute (onclick, onload...) exists: code can address any element
	// by id, read attributes and restructure the tree, so structural passes
	// are disabled like under a stylesheet.
	HasScript bool

	// HasAnimation is set when a SMIL animation element exists: attribute
	// values then change over time, so anything decided from a static
	// value (a stroke of none, an inherited default) may not hold.
	HasAnimation bool

	// animated maps an element to the attribute names its own SMIL
	// children animate (an animation without href targets its parent).
	// Computed once here: scanning children on demand was quadratic on a
	// parent with tens of thousands of shapes.
	animated map[*dom.Node][]string
}

// Animates reports whether a SMIL child of e animates a property the
// predicate accepts. The href form (animating another element) is rare
// enough to leave to the document-wide gates.
func (r *Refs) Animates(e *dom.Node, accept func(string) bool) bool {
	return slices.ContainsFunc(r.animated[e], accept)
}

// animationElements are the SMIL elements whose attributes carry values
// (possibly id references) that only apply over time.
var animationElements = map[string]bool{
	"animate": true, "set": true, "animateTransform": true,
	"animateMotion": true, "animateColor": true,
}

// Dynamic reports that something outside the markup (a stylesheet, a
// script) can re-target or restyle arbitrary elements: passes that remove,
// merge or restructure elements must stand down.
func (r *Refs) Dynamic() bool {
	return r.HasStylesheet || r.HasScript
}

// DrawnElsewhere reports whether a <use> may draw n away from its place in
// the tree, where it inherits other values: n or an ancestor carries a
// referenced id. Everything else inherits from its ancestors alone, however
// many <use> the document holds.
func (r *Refs) DrawnElsewhere(n *dom.Node) bool {
	if !r.HasUse {
		return false
	}
	if r.opaqueUse {
		return true
	}
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		for _, name := range [...]string{"id", "xml:id"} {
			if !e.HasAttr(name) {
				continue
			}
			if id, ok := e.AttrValue(name); !ok || r.ids[strings.TrimSpace(id)] {
				return true
			}
		}
	}
	return false
}

// stylesheet returns the rules of the document's stylesheets, or nil when
// one cannot be read exactly. Passes ask for it after PruneStyles has run.
func (r *Refs) stylesheet() *mergeSheet {
	if !r.sheetRead {
		r.sheetRead = true
		if sheet, ok := readMergeSheet(r.doc); ok {
			r.sheet = sheet
		}
	}
	return r.sheet
}

// sheetStrokes reports whether a stylesheet may set a property of n, or one
// n inherits, that decides how its outline is painted. A script or the page
// can switch classes, which puts every rule within reach of every element.
func (r *Refs) sheetStrokes(n *dom.Node) bool {
	if !r.HasStylesheet {
		return false
	}
	sheet := r.stylesheet()
	if sheet == nil {
		return true
	}
	sheet.indexStrokes()
	if r.HasScript || r.PageCSS {
		return len(sheet.strokes) > 0
	}
	return sheet.strokesReach(n)
}

// sheetPlainStrokes reports whether the document's stylesheets are readable
// and, of what decides how an outline is painted, set only stroke paint,
// width, caps and joins, on any element at all.
func (r *Refs) sheetPlainStrokes() bool {
	if !r.HasStylesheet {
		return false
	}
	sheet := r.stylesheet()
	if sheet == nil {
		return false
	}
	sheet.indexStrokes()
	return sheet.plain
}

// MarkerFree reports that no marker can paint anywhere: no <marker>
// element, no marker property, and nothing that could add one (a
// stylesheet, page CSS or an animation).
func (r *Refs) MarkerFree() bool {
	return !r.markers && !r.HasStylesheet && !r.PageCSS && !r.HasAnimation
}

// UsedID reports whether the id may be referenced from anywhere.
func (r *Refs) UsedID(id string) bool {
	return r.Dynamic() || r.ids[id]
}

// ConcretelyUsedID reports whether the id is actually referenced (by url(),
// href, aria, or a #id token in stylesheet text). Unlike UsedID it does not
// pessimize on the mere presence of a stylesheet: never-rendered subtrees
// (metadata, editor namespaces) cannot be made visible by CSS, so only real
// references protect them.
func (r *Refs) ConcretelyUsedID(id string) bool {
	return r.ids[id]
}

var urlRefPattern = regexp.MustCompile(`url\(\s*['"]?#([^'")]+)['"]?\s*\)`)

// CSS identifiers admit any non-ASCII character; \w would stop at the first
// multibyte rune and record a truncated id that matches nothing.
var cssHashPattern = regexp.MustCompile(`#([\pL_][\pL\pN_.-]*)`)

// cssAttrPattern captures the local name of an attribute selector, after an
// optional namespace prefix (xlink|href) but not the |= operator ([id|="a"]).
var cssAttrPattern = regexp.MustCompile(`\[\s*([-\w*]*)(\|[-\w]+)?`)

// Analyze builds the reference graph for a document.
func Analyze(doc *dom.Node) *Refs {
	r := &Refs{doc: doc, ids: map[string]bool{}}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind == dom.KindProcInst && n.Name == "xml-stylesheet" {
			r.HasStylesheet = true
			r.idSelectors = true
		}
		if n.Kind != dom.KindElement {
			return true
		}
		switch localName(n.Name) {
		case "style":
			r.HasStylesheet = true
			for _, c := range n.Children {
				for _, m := range cssHashPattern.FindAllSubmatch(c.Raw(), -1) {
					r.ids[string(m[1])] = true
				}
				for _, m := range cssAttrPattern.FindAllSubmatch(c.Raw(), -1) {
					if r.attrSelectors == nil {
						r.attrSelectors = map[string]bool{}
					}
					name := m[1]
					if len(m[2]) > 0 {
						name = m[2][1:]
					}
					r.attrSelectors[string(name)] = true
				}
				if css := c.Raw(); bytes.Contains(css, []byte("[id")) || bytes.Contains(css, []byte(":target")) || bytes.Contains(css, []byte("@import")) {
					r.idSelectors = true
				}
			}
		case "use":
			r.HasUse = true
		case "marker":
			r.markers = true
		case "script":
			r.HasScript = true
		}
		animation := animationElements[localName(n.Name)]
		if animation {
			r.HasAnimation = true
			if n.Parent != nil && !n.HasAttr("href") && !n.HasAttr("xlink:href") {
				if r.animated == nil {
					r.animated = map[*dom.Node][]string{}
				}
				// A missing attributeName animates nothing nameable; record
				// it as "" so every predicate can still refuse it.
				v, _ := n.AttrValue("attributeName")
				r.animated[n.Parent] = append(r.animated[n.Parent], strings.TrimSpace(v))
			}
		}
		for i := range n.Attrs {
			a := &n.Attrs[i]
			if strings.HasPrefix(a.Name, "on") {
				r.HasScript = true
			}
			if strings.HasPrefix(a.Name, "marker") {
				r.markers = true
			} else if a.Name == "style" {
				if v, ok := a.Value(); !ok || strings.Contains(v, "marker") {
					r.markers = true
				}
			}
			if animation {
				// An animated href or paint takes each of its values in
				// turn: every #id token is a reference.
				switch a.Name {
				case "from", "to", "by", "values":
					v, _ := a.Value()
					for _, tok := range strings.FieldsFunc(v, func(c rune) bool { return c == ';' || c == ' ' || c == '\t' || c == '\n' }) {
						if len(tok) > 1 && tok[0] == '#' {
							r.ids[tok[1:]] = true
						}
					}
				}
			}
			// The value is scanned even when it did not decode cleanly: an
			// opaque value must still pin whatever it might reference.
			v, _ := a.Value()
			switch a.Name {
			case "href", "xlink:href":
				if localName(n.Name) == "use" {
					if _, ok := a.Value(); !ok || strings.Contains(v, "%") {
						r.opaqueUse = true
					}
				}
				// URLs resolve after whitespace trimming.
				if v := strings.TrimSpace(v); len(v) > 1 && v[0] == '#' {
					r.ids[v[1:]] = true
				}
			case "aria-labelledby", "aria-describedby":
				for _, id := range strings.Fields(v) {
					r.ids[id] = true
				}
			}
			if strings.Contains(v, "url(") {
				for _, m := range urlRefPattern.FindAllStringSubmatch(v, -1) {
					r.ids[m[1]] = true
				}
			}
		}
		return true
	})
	return r
}
