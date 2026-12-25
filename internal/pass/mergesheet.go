package pass

import (
	"slices"
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

// mergeSheet is a document's stylesheets, read for MergePaths: the rules
// whose subject could be some element, with their declarations.
type mergeSheet struct {
	rules []sheetRule

	// strokes indexes the subjects of the rules that set something about
	// strokes, markers or filters, each under one of its simple selectors
	// (see strokeKey), so that testing an element costs a few lookups.
	strokes map[string]bool

	// plain is set when those rules set nothing but plainStroke properties.
	plain bool
}

type sheetRule struct {
	subjects []compound // the last compound of each selector
	decls    []decl
}

// compound is a selector's subject: an optional element name, id and
// classes. Anything richer makes the sheet unreadable.
type compound struct {
	before  string // the selector text leading to the subject
	typ     string // "" or "*" for any element
	id      string
	classes []string
}

// readMergeSheet reads every stylesheet of the document. ok is false when
// one could tell two elements with equal attributes and the same parent
// apart, or would change when one of them goes: selectors on siblings,
// attributes, state or position (+ ~ [ ] and pseudo-classes), external
// sheets, imports, and anything the reader does not follow.
func readMergeSheet(doc *dom.Node) (*mergeSheet, bool) {
	sheet := &mergeSheet{}
	ok := true
	doc.Walk(func(n *dom.Node) bool {
		if !ok {
			return false
		}
		switch {
		case n.Kind == dom.KindProcInst && n.Name == "xml-stylesheet":
			ok = false
		case n.Kind == dom.KindElement && localName(n.Name) == "style":
			css, cok := styleText(n)
			ok = cok && sheet.read(css)
			return false
		}
		return ok
	})
	return sheet, ok
}

// styleText returns the CSS of a <style> element held in plain text or one
// CDATA section, the shapes PruneStyles also reads.
func styleText(s *dom.Node) (string, bool) {
	if t, ok := s.AttrValue("type"); ok {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" && t != "text/css" {
			return "", false
		}
	}
	var b strings.Builder
	for _, c := range s.Children {
		raw := string(c.Raw())
		switch c.Kind {
		case dom.KindText:
			if strings.Contains(raw, "&") {
				return "", false
			}
		case dom.KindCDATA:
			if !strings.HasPrefix(raw, "<![CDATA[") || !strings.HasSuffix(raw, "]]>") {
				return "", false
			}
			raw = raw[len("<![CDATA[") : len(raw)-len("]]>")]
		default:
			return "", false
		}
		b.WriteString(raw)
	}
	return b.String(), true
}

// read adds the rules of one stylesheet.
func (s *mergeSheet) read(css string) bool {
	css, ok := stripStrings(css)
	if !ok || strings.ContainsAny(css, "\\<") {
		return false
	}
	return s.block(css)
}

// stripStrings replaces comments by a space and quoted strings by a plain
// word, so that nothing inside them reads as syntax. The strings of a
// readable sheet are font names and url() targets, which no caller compares;
// a selector or at-rule that quotes one is refused for its brackets or its
// name.
func stripStrings(css string) (string, bool) {
	var b strings.Builder
	for {
		i := strings.IndexAny(css, "/\"'")
		if i < 0 {
			b.WriteString(css)
			return b.String(), true
		}
		b.WriteString(css[:i])
		css = css[i:]
		if css[0] == '/' {
			if !strings.HasPrefix(css, "/*") {
				b.WriteByte('/')
				css = css[1:]
				continue
			}
			j := strings.Index(css[2:], "*/")
			if j < 0 {
				return "", false
			}
			b.WriteByte(' ')
			css = css[2+j+2:]
			continue
		}
		j := strings.IndexByte(css[1:], css[0])
		if j < 0 || strings.ContainsAny(css[1:1+j], "\\\n") {
			return "", false
		}
		b.WriteString("_")
		css = css[1+j+1:]
	}
}

// block reads a list of rules, descending into @media and @supports, whose
// conditions apply to every element alike.
func (s *mergeSheet) block(css string) bool {
	for {
		css = strings.TrimSpace(css)
		if css == "" {
			return true
		}
		open := strings.IndexByte(css, '{')
		if open < 0 {
			return false
		}
		prelude := strings.TrimSpace(css[:open])
		if strings.HasPrefix(prelude, "@") {
			name := prelude[1:]
			if k := strings.IndexAny(name, " \t\r\n\f("); k >= 0 {
				name = name[:k]
			}
			end := matchBrace(css, open, len(css))
			if end < 0 {
				return false
			}
			switch strings.ToLower(name) {
			case "media", "supports":
				if !s.block(css[open+1 : end]) {
					return false
				}
			case "font-face":
			default:
				return false
			}
			css = css[end+1:]
			continue
		}
		closing := strings.IndexByte(css[open+1:], '}')
		if closing < 0 {
			return false
		}
		body := css[open+1 : open+1+closing]
		if strings.ContainsRune(body, '{') {
			return false
		}
		rule, ok := parseRule(prelude, body)
		if !ok {
			return false
		}
		s.rules = append(s.rules, rule)
		css = css[open+1+closing+1:]
	}
}

func parseRule(prelude, body string) (sheetRule, bool) {
	if prelude == "" || strings.ContainsAny(prelude, ":[]+~()|&%@") {
		return sheetRule{}, false
	}
	var r sheetRule
	for _, sel := range strings.Split(prelude, ",") {
		sel = strings.TrimSpace(sel)
		before := ""
		if k := strings.LastIndexAny(sel, " \t\r\n\f>"); k >= 0 {
			before, sel = sel[:k+1], sel[k+1:]
		}
		c, ok := parseCompound(sel)
		if !ok {
			return sheetRule{}, false
		}
		c.before = before
		r.subjects = append(r.subjects, c)
	}
	decls, ok := parseDecls(body)
	if !ok {
		return sheetRule{}, false
	}
	r.decls = decls
	return r, true
}

// parseCompound reads `type`, `*`, `.class` and `#id` pieces.
func parseCompound(sel string) (compound, bool) {
	var c compound
	if sel == "" {
		return c, false
	}
	i := 0
	if sel[0] == '*' {
		c.typ, i = "*", 1
	}
	for i < len(sel) {
		kind := sel[i]
		if kind == '.' || kind == '#' {
			i++
		} else if i != 0 {
			return c, false
		}
		j := i
		for j < len(sel) && isIdentByte(sel[j]) {
			j++
		}
		if j == i {
			return c, false
		}
		name := sel[i:j]
		switch kind {
		case '.':
			c.classes = append(c.classes, name)
		case '#':
			if c.id != "" {
				return c, false
			}
			c.id = name
		default:
			c.typ = name
		}
		i = j
	}
	return c, true
}

// mayMatch reports whether the compound could match n; ancestors in the
// selector are ignored, which only widens the answer.
func (c *compound) mayMatch(n *dom.Node) bool {
	if c.typ != "" && c.typ != "*" && c.typ != localName(n.Name) {
		return false
	}
	if c.id != "" {
		if id, ok := n.AttrValue("id"); !ok || strings.TrimSpace(id) != c.id {
			return false
		}
	}
	if len(c.classes) == 0 {
		return true
	}
	v, ok := n.AttrValue("class")
	if !ok {
		return false
	}
	have := strings.Fields(v)
	for _, want := range c.classes {
		if !slices.Contains(have, want) {
			return false
		}
	}
	return true
}

// allowsMerge reports whether the rules that may reach n leave merging it
// with an identical sibling as safe as the attributes alone say. On n
// itself only properties that paint each shape alike are allowed; on an
// ancestor, only inherited properties are a concern: strokes and markers,
// which the attribute checks cannot see, and paint servers, which resolve
// against each element's bounding box.
func (s *mergeSheet) allowsMerge(n *dom.Node) bool {
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		for i := range s.rules {
			r := &s.rules[i]
			if !r.reaches(e) {
				continue
			}
			for _, d := range r.decls {
				if e == n && !sameOnMergedShape(d) || e != n && inheritedHazard(d) {
					return false
				}
			}
		}
	}
	return true
}

func (r *sheetRule) reaches(n *dom.Node) bool {
	for i := range r.subjects {
		if r.subjects[i].mayMatch(n) {
			return true
		}
	}
	return false
}

// sameOnMergedShape lists the properties that paint two disjoint shapes
// the same whether they are one element or two.
func sameOnMergedShape(d decl) bool {
	if strings.Contains(d.val, "url(") {
		return false
	}
	switch d.prop {
	case "fill", "fill-opacity", "fill-rule", "opacity", "color",
		"mix-blend-mode", "isolation", "visibility", "display":
		return true
	case "stroke":
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(d.val), "!important")) == "none"
	}
	return false
}

func inheritedHazard(d decl) bool {
	if strings.HasPrefix(d.prop, "marker") {
		return true
	}
	if d.prop == "stroke" {
		return !sameOnMergedShape(d)
	}
	if strings.HasPrefix(d.prop, "stroke-") {
		return true
	}
	return strings.Contains(d.val, "url(") && (d.prop == "fill" || d.prop == "color")
}

// indexStrokes fills strokes, once.
func (s *mergeSheet) indexStrokes() {
	if s.strokes != nil {
		return
	}
	s.strokes, s.plain = map[string]bool{}, true
	for i := range s.rules {
		r := &s.rules[i]
		paints := false
		for _, d := range r.decls {
			if !leavesOutline(d) {
				paints = true
				s.plain = s.plain && plainStroke[strings.ToLower(d.prop)]
			}
		}
		if !paints {
			continue
		}
		for j := range r.subjects {
			s.strokes[strokeKey(&r.subjects[j])] = true
		}
	}
}

// strokeKey is one simple selector the compound requires, the most
// selective it has: whatever the compound matches, the key matches too.
func strokeKey(c *compound) string {
	switch {
	case len(c.classes) > 0:
		return "." + c.classes[0]
	case c.id != "":
		return "#" + c.id
	case c.typ != "":
		return c.typ
	}
	return "*"
}

// strokesReach reports whether an indexed rule may match n or an ancestor.
func (s *mergeSheet) strokesReach(n *dom.Node) bool {
	if len(s.strokes) == 0 {
		return false
	}
	if s.strokes["*"] {
		return true
	}
	for e := n; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if s.strokes[localName(e.Name)] {
			return true
		}
		for i := range e.Attrs {
			a := &e.Attrs[i]
			if a.Name != "class" && a.Name != "id" {
				continue
			}
			v, ok := a.Value()
			if !ok {
				return true
			}
			if a.Name == "id" {
				if s.strokes["#"+strings.TrimSpace(v)] {
					return true
				}
				continue
			}
			for _, class := range strings.Fields(v) {
				if s.strokes["."+class] {
					return true
				}
			}
		}
	}
	return false
}

// plainStroke lists the stroke properties under which a run of collinear
// segments paints like the segment that replaces it.
var plainStroke = map[string]bool{
	"stroke": true, "stroke-width": true, "stroke-opacity": true,
	"stroke-linecap": true, "stroke-linejoin": true, "stroke-miterlimit": true,
}

// leavesOutline lists the declarations that change nothing in how a path's
// outline is stroked, marked or filtered. Anything not listed counts as if
// it did.
func leavesOutline(d decl) bool {
	prop := strings.ToLower(d.prop)
	switch prop {
	case "fill", "fill-opacity", "fill-rule", "opacity", "color", "display",
		"visibility", "clip-path", "clip-rule", "mask", "overflow",
		"enable-background", "isolation", "mix-blend-mode", "stop-color",
		"stop-opacity", "flood-color", "flood-opacity", "letter-spacing",
		"word-spacing", "white-space", "line-height", "writing-mode",
		"direction", "unicode-bidi", "dominant-baseline",
		"alignment-baseline", "baseline-shift", "kerning", "cursor",
		"pointer-events", "shape-rendering", "image-rendering",
		"color-interpolation", "color-rendering":
		return true
	case "stroke":
		return sameOnMergedShape(d)
	}
	return strings.HasPrefix(prop, "font") || strings.HasPrefix(prop, "text-") ||
		strings.HasPrefix(prop, "-inkscape-")
}

// readsAsPath reports whether every rule treats n the same once it is
// renamed to path: a selector that may match it by its present type, or
// would by the new one, has a twin in the same rule for the other type
// ("line, rect, path {...}"). Properties that some renderers read as
// geometry on one of the two elements must not reach it. anyClass counts
// every id and class as matching, for a page that may switch them.
func (s *mergeSheet) readsAsPath(n *dom.Node, anyClass bool) bool {
	name := localName(n.Name)
	for i := range s.rules {
		r := &s.rules[i]
		for j := range r.subjects {
			c := &r.subjects[j]
			other := ""
			switch c.typ {
			case name:
				other = "path"
			case "path":
				other = name
			default:
				continue
			}
			open := *c
			open.typ = ""
			if (anyClass || open.mayMatch(n)) && !slices.ContainsFunc(r.subjects, func(t compound) bool {
				return t.typ == other && t.before == c.before && t.id == c.id && slices.Equal(t.classes, c.classes)
			}) {
				return false
			}
		}
		if r.reaches(n) && slices.ContainsFunc(r.decls, shapeGeometry) {
			return false
		}
	}
	return true
}

// shapeGeometry lists the CSS properties that set the geometry of a rect or
// of a path.
func shapeGeometry(d decl) bool {
	switch strings.ToLower(d.prop) {
	case "x", "y", "width", "height", "rx", "ry", "d", "all":
		return true
	}
	return false
}

// setsMarkers reports whether some rule sets a marker property.
func (s *mergeSheet) setsMarkers() bool {
	return slices.ContainsFunc(s.rules, func(r sheetRule) bool {
		return slices.ContainsFunc(r.decls, func(d decl) bool {
			p := strings.ToLower(d.prop)
			return strings.HasPrefix(p, "marker") || p == "all"
		})
	})
}
