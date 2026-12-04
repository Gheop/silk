package pass

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/path"
)

// presentationProps are CSS properties that exist as SVG 1.1 presentation
// attributes with identical value syntax. Only these may move from an
// inline style onto the element.
var presentationProps = map[string]bool{
	"fill": true, "fill-opacity": true, "fill-rule": true,
	"stroke": true, "stroke-width": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-miterlimit": true,
	"stroke-dasharray": true, "stroke-dashoffset": true, "stroke-opacity": true,
	"opacity": true, "color": true, "display": true, "visibility": true,
	"filter": true, "clip-path": true, "clip-rule": true, "mask": true,
	"marker-start": true, "marker-mid": true, "marker-end": true,
	"stop-color": true, "stop-opacity": true,
	"flood-color": true, "flood-opacity": true, "lighting-color": true,
	"font-family": true, "font-size": true, "font-style": true,
	"font-variant": true, "font-weight": true, "font-stretch": true,
	"letter-spacing": true, "word-spacing": true, "text-anchor": true,
	"text-decoration": true, "dominant-baseline": true, "baseline-shift": true,
	"direction": true, "writing-mode": true,
	"color-interpolation": true, "color-interpolation-filters": true,
	"shape-rendering": true, "text-rendering": true, "image-rendering": true,
	"color-rendering": true, "paint-order": true, "vector-effect": true,
}

// colorProps take color values.
var colorProps = map[string]bool{
	"fill": true, "stroke": true, "color": true, "stop-color": true,
	"flood-color": true, "lighting-color": true,
}

// defaultValues maps a property to its SVG initial value(s), normalized
// lowercase. Dropping a declaration set to its initial value changes
// nothing — unless the property inherits and an ancestor overrides it, or
// a stylesheet/use could (callers check).
var defaultValues = map[string][]string{
	"fill":              {"black", "#000", "#000000"},
	"fill-opacity":      {"1"},
	"fill-rule":         {"nonzero"},
	"stroke":            {"none"},
	"stroke-width":      {"1"},
	"stroke-linecap":    {"butt"},
	"stroke-linejoin":   {"miter"},
	"stroke-miterlimit": {"4"},
	"stroke-dasharray":  {"none"},
	"stroke-dashoffset": {"0"},
	"stroke-opacity":    {"1"},
	"opacity":           {"1"},
	"stop-opacity":      {"1"},
	"flood-opacity":     {"1"},
	"clip-rule":         {"nonzero"},
	"visibility":        {"visible"},
	"display":           {"inline"},
	// SVG text is never justified, so normal spacing is exactly 0.
	"letter-spacing": {"normal", "0", "0px"},
	"word-spacing":   {"normal", "0", "0px"},
	"font-style":     {"normal"},
	"font-weight":    {"normal", "400"},
	"font-variant":   {"normal"},
	"font-stretch":   {"normal", "100%"},
}

// inheritedProps inherit in SVG; their defaults are only removable when no
// ancestor sets them and nothing (stylesheet, use) could re-parent the
// element under different values.
var inheritedProps = map[string]bool{
	"fill": true, "fill-opacity": true, "fill-rule": true,
	"stroke": true, "stroke-width": true, "stroke-linecap": true,
	"stroke-linejoin": true, "stroke-miterlimit": true,
	"stroke-dasharray": true, "stroke-dashoffset": true, "stroke-opacity": true,
	"color": true, "clip-rule": true, "visibility": true,
	"letter-spacing": true, "word-spacing": true,
	"font-style": true, "font-weight": true, "font-variant": true,
	"font-stretch": true,
}

// geoAttrs lists per-element geometric attributes that tolerate the same
// rounding as path coordinates: absolute values, error bounded by the
// precision tolerance, no drift. The root <svg> (document size), viewBox,
// and filter regions are deliberately absent. Gradient and pattern geometry
// is only absolute under userSpaceOnUse; in the default objectBoundingBox
// units a value is a fraction of the painted element's box, and a stop
// offset always is, so those are reformatted exactly (see bboxRelative).
var geoAttrs = map[string][]string{
	"rect":           {"x", "y", "width", "height", "rx", "ry"},
	"circle":         {"cx", "cy", "r"},
	"ellipse":        {"cx", "cy", "rx", "ry"},
	"line":           {"x1", "y1", "x2", "y2"},
	"use":            {"x", "y", "width", "height"},
	"image":          {"x", "y", "width", "height"},
	"linearGradient": {"x1", "y1", "x2", "y2"},
	"radialGradient": {"cx", "cy", "r", "fx", "fy", "fr"},
	"pattern":        {"x", "y", "width", "height"},
	"stop":           {"offset"},
	"text":           {"x", "y", "dx", "dy", "rotate"},
	"tspan":          {"x", "y", "dx", "dy", "rotate"},
	"polygon":        {"points"},
	"polyline":       {"points"},
}

// numericRoundProps are presentation properties whose values are plain
// numbers (or number lists) safe to round and minify. stroke-dasharray,
// stroke-width and stroke-miterlimit are deliberately absent: a dasharray
// rounding error accumulates by the repeat count along the stroke, a
// stroke-width error is amplified without bound by miter joins at
// needle-sharp corners (miter length is width/sin(θ/2)), and miterlimit is
// a threshold, not a quantity: rounding 1.9996 to 2 flips a bevel into a
// miter spike at a 60° corner. All three are reformatted exactly instead.
var numericRoundProps = map[string]bool{
	"stroke-dashoffset": true,
	"opacity":           true, "fill-opacity": true,
	"stroke-opacity": true, "stop-opacity": true, "flood-opacity": true,
}

// exactNumericProps are reformatted at exact precision, never rounded.
var exactNumericProps = map[string]bool{
	"stroke-dasharray": true, "stroke-width": true, "stroke-miterlimit": true,
}

// OptimizePresentation rewrites styling to its shortest equivalent form:
// inline styles become presentation attributes (shorter, and only when no
// stylesheet could outrank them), initial-value declarations drop, colors
// take their shortest spelling, and numeric attributes round to the
// configured precision.
func OptimizePresentation(doc *dom.Node, refs *Refs, prec int) {
	var colorUsers map[*dom.Node]bool
	if !refs.Dynamic() && !refs.PageCSS && hasColorAttr(doc) {
		colorUsers = map[*dom.Node]bool{}
		markColorUsers(doc, colorUsers)
	}
	inertLayout := !refs.Dynamic() && !refs.PageCSS && !wrapsText(doc)
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement {
			return true
		}
		var held []heldAttr
		if refs.attrSelectors != nil {
			held = holdSelected(n, refs.attrSelectors)
		}
		optimizeStyleAttr(n, refs, prec, inertLayout)
		dropTextProps(n, refs)
		if colorUsers != nil && n.HasAttr("color") && !colorUsers[n] && !inheritsCurrentColor(n) {
			// color only feeds currentColor: with no use of it here or
			// below, none inherited from above, and no <use> that could
			// import one, it paints nothing.
			n.RemoveAttr("color")
		}
		if localName(n.Name) == "style" {
			minifyStylesheetText(n)
		}
		if names, ok := geoAttrs[localName(n.Name)]; ok {
			gp := prec
			if prec >= 0 && bboxRelative(n) {
				gp = -1 // a fraction of an arbitrary box: no absolute tolerance
			} else if prec >= 0 {
				if bump, bok := scaleBump(refs, n); !bok {
					gp = -1 // unbounded amplification: reformat exactly
				} else {
					gp = bumpedPrec(prec, bump)
				}
			}
			for _, name := range names {
				roundAttr(n, name, gp)
			}
		}
		// Walk the element's few attributes rather than every known
		// property. The phases keep their order (a value rounded to 1 is
		// then dropped as a default); within a phase the decisions are
		// independent of one another.
		var buf [8]string
		names := attrNames(n, buf[:0])
		for _, name := range names {
			if numericRoundProps[name] {
				roundAttr(n, name, prec)
			}
		}
		for _, name := range names {
			if !exactNumericProps[name] {
				continue
			}
			if name == "stroke-dasharray" && dasharrayHasNegative(n) {
				// A negative value (even -0) makes the whole list invalid
				// and the stroke renders solid; normalizing the sign away
				// would validate the list and turn the dashes on.
				continue
			}
			roundAttr(n, name, -1)
		}
		optimizeColorAttrs(n, refs, names)
		restoreHeld(n, held)
		return true
	})
}

// heldAttr is an attribute a stylesheet selector reads, as it was before
// the element's rewrite.
type heldAttr struct {
	name, value       string
	present, readable bool
}

// holdSelected records the attributes of n that a stylesheet selects on,
// present or not, and the style attribute they may come from:
// [opacity^="0"] stops matching once 0.2 becomes .2, and [fill] starts
// matching when a style declaration turns into an attribute.
func holdSelected(n *dom.Node, selected map[string]bool) []heldAttr {
	names := make([]string, 0, len(selected)+1)
	for name := range selected {
		names = append(names, name)
	}
	slices.Sort(names) // restored in a fixed order: the output stays deterministic
	for i := range n.Attrs {
		if name := n.Attrs[i].Name; name != localName(name) && selected[localName(name)] {
			names = append(names, name)
		}
	}
	held := make([]heldAttr, 0, len(names)+1)
	for _, name := range names {
		v, ok := n.AttrValue(name)
		held = append(held, heldAttr{name, v, n.HasAttr(name), ok})
	}
	v, ok := n.AttrValue("style")
	return append(held, heldAttr{"style", v, n.HasAttr("style"), ok})
}

// restoreHeld undoes the rewrite of the held attributes, and of the style
// attribute with them when one of them changed.
func restoreHeld(n *dom.Node, held []heldAttr) {
	if len(held) == 0 {
		return
	}
	changed := false
	for _, h := range held[:len(held)-1] {
		v, ok := n.AttrValue(h.name)
		if n.HasAttr(h.name) != h.present || (h.present && h.readable && (!ok || v != h.value)) {
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	for _, h := range held {
		switch {
		case !h.present:
			n.RemoveAttr(h.name)
		case h.readable:
			n.SetAttr(h.name, h.value)
		}
	}
}

// attrNames appends n's attribute names to dst, each once: the accessors
// act on a name's first occurrence, so a repeated name is handled once.
// The pairwise check suits the usual handful of attributes; past that a set
// keeps an element with 100k attributes linear (pairwise took 16 s).
func attrNames(n *dom.Node, dst []string) []string {
	if len(n.Attrs) > 16 {
		seen := make(map[string]bool, len(n.Attrs))
		for i := range n.Attrs {
			if name := n.Attrs[i].Name; !seen[name] {
				seen[name] = true
				dst = append(dst, name)
			}
		}
		return dst
	}
next:
	for i := range n.Attrs {
		name := n.Attrs[i].Name
		for _, seen := range dst {
			if seen == name {
				continue next
			}
		}
		dst = append(dst, name)
	}
	return dst
}

// roundAttr minifies a numeric (or number-list) attribute value, keeping the
// result only when strictly shorter.
func roundAttr(n *dom.Node, name string, prec int) {
	if !n.HasAttr(name) {
		return
	}
	v, ok := n.AttrValue(name)
	if !ok {
		return
	}
	minify := minifyNumbers
	if name == "points" {
		minify = minifyPoints
	}
	if s, ok := minify(v, prec); ok && len(s) < len(v) {
		n.SetAttr(name, s)
	}
}

// minifyPoints is minifyNumbers for a points list, with a space between
// coordinate pairs. librsvg drops the whole shape when a pair starts with
// a sign or a dot glued to the previous pair ("10 10-10 10"); within a pair
// it reads the compact form.
func minifyPoints(v string, prec int) (string, bool) {
	s, ok := minifyNumbers(v, prec)
	if !ok {
		return "", false
	}
	var vals []float64
	for _, f := range strings.FieldsFunc(v, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
	}) {
		x, err := strconv.ParseFloat(f, 64)
		if err != nil {
			return "", false
		}
		vals = append(vals, x)
	}
	if len(vals) <= 2 {
		return s, true
	}
	var out []byte
	for i := 0; i < len(vals); i += 2 {
		if i > 0 {
			out = append(out, ' ')
		}
		out = path.AppendNumberList(out, vals[i:min(i+2, len(vals))], prec)
	}
	return string(out), true
}

// minifyNumbers re-emits a comma/space separated number list (or a single
// number, tolerating a px suffix) in minimal form. Anything else — percent,
// other units, keywords — reports false.
func minifyNumbers(v string, prec int) (string, bool) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", false
	}
	if strings.HasSuffix(s, "px") && !strings.ContainsAny(s, " ,\t\n") {
		s = s[:len(s)-2]
	}
	var vals []float64
	for _, f := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
	}) {
		x, err := strconv.ParseFloat(f, 64)
		if err != nil {
			return "", false
		}
		vals = append(vals, x)
	}
	if len(vals) == 0 {
		return "", false
	}
	return string(path.AppendNumberList(nil, vals, prec)), true
}

// minifyStylesheetText collapses whitespace runs in a <style> element's text
// to single spaces: CSS treats a run as one separator everywhere but inside
// strings, so the pass backs off from sheets carrying quotes, escapes, or
// leftover markup (CDATA wrappers).
func minifyStylesheetText(n *dom.Node) {
	for _, c := range n.Children {
		if c.Kind != dom.KindText {
			continue
		}
		raw := string(c.Raw())
		if strings.ContainsAny(raw, "\"'\\<") {
			continue
		}
		out := strings.Join(strings.Fields(raw), " ")
		if len(out) < len(raw) {
			c.SetText(out)
		}
	}
}

func optimizeStyleAttr(n *dom.Node, refs *Refs, prec int, inertLayout bool) {
	if !n.HasAttr("style") {
		return
	}
	v, ok := n.AttrValue("style")
	if !ok {
		return
	}
	decls, ok := parseDecls(v)
	if !ok {
		return
	}
	// The CSS shorthands marker and font have no attribute form, so they
	// always stay in the style. A longhand of the same family must then stay
	// beside them: inside one style attribute the later declaration wins,
	// but a style always outranks a presentation attribute, so extracting
	// the longhand would hand the shorthand a win it never had.
	pinnedFamily := map[string]bool{}
	for _, d := range decls {
		if d.prop == "marker" || d.prop == "font" {
			pinnedFamily[d.prop] = true
		}
	}
	inPinnedFamily := func(prop string) bool {
		if i := strings.IndexByte(prop, '-'); i > 0 {
			return pinnedFamily[prop[:i]]
		}
		return false
	}
	noText := !refs.Dynamic() && !refs.PageCSS && textlessShape(n) && !usesFontUnits(n)
	// kept holds the declarations that must stay in the style, moves those
	// an attribute can carry.
	var kept, moves []decl
	for _, d := range decls {
		if strings.HasPrefix(strings.ToLower(d.prop), "-inkscape-") {
			// Inkscape's private properties (-inkscape-stroke,
			// -inkscape-font-specification) only steer the editor, like
			// the inkscape: attributes the cleanup drops.
			continue
		}
		if noText && textOnlyProps[d.prop] {
			continue
		}
		if inertLayout && inertLayoutProps[d.prop] {
			continue
		}
		if strings.Contains(d.val, "!") {
			kept = append(kept, d) // !important: priority games, hands off
			continue
		}
		if strings.ContainsAny(d.val, `"'`) {
			// Quoted values (font names, url("#a")) stay as written: the
			// reference scan reads unquoted url(#a) in attributes.
			kept = append(kept, d)
			continue
		}
		if d.prop != strings.ToLower(d.prop) {
			kept = append(kept, d) // non-canonical casing: renderer-dependent
			continue
		}
		if colorProps[d.prop] {
			d.val = shortestColor(d.val)
		}
		if numericRoundProps[d.prop] || exactNumericProps[d.prop] {
			p := prec
			if exactNumericProps[d.prop] {
				p = -1
			}
			// A negative dasharray value (even -0) invalidates the list and
			// the stroke renders solid; rewriting the sign away would turn
			// the dashes on.
			negDash := d.prop == "stroke-dasharray" && dasharrayValueHasNegative(d.val)
			if s, ok := minifyNumbers(d.val, p); ok && !negDash && len(s) <= len(d.val) {
				d.val = s
			}
		}
		// A declaration is only removable when nothing it outranks could
		// resurface: a stylesheet rule (any prop, style attr wins over it) or
		// a different-valued presentation attribute on this same element.
		if !refs.Dynamic() && !declMasksAttr(n, d.prop, d.val) &&
			!inPinnedFamily(d.prop) &&
			isDroppableDefault(n, refs, d.prop, strings.ToLower(d.val)) {
			continue
		}
		// Inline style outranks stylesheet rules; a presentation attribute
		// does not. Without a stylesheet they are equivalent, and the
		// attribute form is shorter.
		if !refs.Dynamic() && presentationProps[d.prop] && !inPinnedFamily(d.prop) {
			moves = append(moves, d)
			continue
		}
		kept = append(kept, d)
	}
	if len(kept) > 0 {
		// A style written with DTD entities (style="&st1;") comes out
		// expanded once rewritten: when the declarations that must stay
		// already outgrow it, the whole style stays as written.
		size := declsLen(kept) + 9 // ` style="…"`
		for _, d := range moves {
			size += len(d.prop) + len(d.val) + 4 // ` prop="v"`
		}
		if raw := n.EntityAttrLen("style"); raw > 0 && size > raw {
			return
		}
	}
	// Presentation attributes are what the later passes read (defaults,
	// stroke analysis, merging), so they leave the style even when it stays.
	for _, d := range moves {
		n.SetAttr(d.prop, d.val)
	}
	if len(kept) == 0 {
		n.RemoveAttr("style")
		return
	}
	var b strings.Builder
	for i, d := range kept {
		if i > 0 {
			b.WriteByte(';')
		}
		b.WriteString(d.prop)
		b.WriteByte(':')
		if strings.Contains(d.val, `"`) && !strings.Contains(d.val, "'") && !containsFold(d.val, "url(") {
			// The attribute is written in double quotes, where each " costs
			// &quot;. A CSS string reads the same in single quotes.
			b.WriteString(strings.ReplaceAll(d.val, `"`, "'"))
			continue
		}
		b.WriteString(d.val)
	}
	if s := b.String(); s != v {
		n.SetAttr("style", s)
	}
}

// declsLen returns the length of decls written as a style value.
func declsLen(decls []decl) int {
	l := 0
	for i, d := range decls {
		if i > 0 {
			l++
		}
		l += len(d.prop) + 1 + len(d.val)
	}
	return l
}

// hasColorAttr reports whether any element carries a color attribute: the
// only case where the color analysis has anything to remove.
func hasColorAttr(doc *dom.Node) bool {
	found := false
	doc.Walk(func(n *dom.Node) bool {
		if found {
			return false
		}
		if n.Kind == dom.KindElement {
			if n.HasAttr("color") {
				found = true
			} else if v, ok := n.AttrValue("style"); ok && strings.Contains(strings.ToLower(v), "color") {
				found = true // may move out of the style into an attribute
			}
		}
		return !found
	})
	return found
}

// markColorUsers records the elements whose subtree, themselves included,
// may read the inherited color: a currentColor value anywhere, or a <use>
// whose imported content may hold one. It reports whether n is one.
func markColorUsers(n *dom.Node, users map[*dom.Node]bool) bool {
	used := false
	if n.Kind == dom.KindElement {
		switch strings.ToLower(localName(n.Name)) {
		case "use", "feimage", "foreignobject":
			// Imported content, or HTML whose text takes color.
			used = true
		}
		for i := range n.Attrs {
			if n.Attrs[i].Name == "d" {
				continue // path data holds neither word, and can be huge
			}
			v, ok := n.Attrs[i].Value()
			// drop-shadow() without a color shadows in currentColor.
			if !ok || containsFold(v, "currentcolor") || containsFold(v, "drop-shadow") {
				used = true
				break
			}
		}
	}
	for _, c := range n.Children {
		if markColorUsers(c, users) {
			used = true
		}
	}
	if used {
		users[n] = true
	}
	return used
}

// inheritsCurrentColor reports whether an ancestor sets a property to
// currentColor: the keyword inherits as such and resolves against each
// descendant's own color.
func inheritsCurrentColor(n *dom.Node) bool {
	for e := n.Parent; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		for i := range e.Attrs {
			if v, ok := e.Attrs[i].Value(); !ok || containsFold(v, "currentcolor") {
				return true
			}
		}
	}
	return false
}

// containsFold reports whether s contains the lowercase ASCII word sub,
// ignoring case.
func containsFold(s, sub string) bool {
	lo, up := sub[0], sub[0]-'a'+'A'
	for i := 0; i+len(sub) <= len(s); i++ {
		if (s[i] == lo || s[i] == up) && strings.EqualFold(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

// textOnlyProps only change how text renders. Editors leave them on every
// shape drawn with a text tool selected, and on text converted to paths.
var textOnlyProps = map[string]bool{
	"font": true, "font-family": true, "font-size": true, "font-size-adjust": true,
	"font-stretch": true, "font-style": true, "font-variant": true, "font-weight": true,
	"font-kerning": true, "font-feature-settings": true, "font-variation-settings": true,
	"font-variant-ligatures": true, "font-variant-caps": true,
	"font-variant-numeric": true, "font-variant-east-asian": true,
	"font-variant-position": true, "font-variant-alternates": true,
	"line-height": true, "letter-spacing": true, "word-spacing": true,
	"text-anchor": true, "text-align": true, "text-align-last": true,
	"text-decoration": true, "text-decoration-line": true,
	"text-decoration-style": true, "text-decoration-color": true,
	"text-indent": true, "text-transform": true, "text-rendering": true,
	"text-orientation": true, "white-space": true, "writing-mode": true,
	"direction": true, "unicode-bidi": true, "dominant-baseline": true,
	"alignment-baseline": true, "baseline-shift": true,
	"glyph-orientation-vertical": true, "glyph-orientation-horizontal": true,
	"inline-size": true,
}

// inertLayoutProps only lay out lines of text: SVG text without
// inline-size or shape-inside is placed glyph by glyph from x and y, so
// editors' leftovers (Inkscape writes line-height:125% on every text)
// change nothing.
var inertLayoutProps = map[string]bool{
	"line-height": true, "text-align": true, "text-align-last": true,
	"text-indent": true,
}

// wrapsText reports whether any text in the document could lay out lines:
// SVG 2 wrapping (inline-size, shape-inside), SVG 2 pre-formatted text
// (white-space: pre and its kin break lines at line feeds), HTML in a
// foreignObject, or Inkscape's flowed text.
func wrapsText(doc *dom.Node) bool {
	found := false
	doc.Walk(func(n *dom.Node) bool {
		if found || n.Kind != dom.KindElement {
			return !found
		}
		if ln := localName(n.Name); ln == "foreignObject" || ln == "flowRoot" {
			found = true
			return false
		}
		for _, a := range n.Attrs {
			v, ok := a.Value()
			if a.Name == "inline-size" || a.Name == "shape-inside" || a.Name == "white-space" ||
				(a.Name == "style" && (!ok || strings.Contains(v, "inline-size") || strings.Contains(v, "shape-inside") || strings.Contains(v, "white-space"))) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// textlessShape reports whether n is a basic shape or path with no
// children: nothing inside it can be text, so text properties on it are
// dead.
func textlessShape(n *dom.Node) bool {
	switch localName(n.Name) {
	case "path", "rect", "circle", "ellipse", "line", "polyline", "polygon":
		return len(n.Children) == 0
	}
	return false
}

// usesFontUnits reports whether one of n's own values is in em, ex or ch.
// They resolve against the font: its size, and for ex and ch the glyphs
// of its family, weight and style.
func usesFontUnits(n *dom.Node) bool {
	for i := range n.Attrs {
		if n.Attrs[i].Name == "d" {
			continue
		}
		v, ok := n.Attrs[i].Value()
		if !ok {
			return true
		}
		v = strings.ToLower(v)
		for _, u := range []string{"em", "ex", "ch"} {
			for j := strings.Index(v, u); j >= 0; {
				if j > 0 && (v[j-1] >= '0' && v[j-1] <= '9' || v[j-1] == '.') {
					return true
				}
				k := strings.Index(v[j+1:], u)
				if k < 0 {
					break
				}
				j += 1 + k
			}
		}
	}
	return false
}

// dropTextProps removes text properties written as attributes on a shape
// that holds no text. An attribute selector or a script could observe
// them, so a dynamic document keeps them.
func dropTextProps(n *dom.Node, refs *Refs) {
	if refs.Dynamic() || refs.PageCSS || !textlessShape(n) || usesFontUnits(n) {
		return
	}
	for i := len(n.Attrs) - 1; i >= 0; i-- {
		name := n.Attrs[i].Name
		if textOnlyProps[name] {
			n.RemoveAttr(name)
		}
	}
}

func optimizeColorAttrs(n *dom.Node, refs *Refs, names []string) {
	for _, prop := range names {
		if !colorProps[prop] || !n.HasAttr(prop) {
			continue
		}
		v, ok := n.AttrValue(prop)
		if !ok {
			continue
		}
		if isDroppableDefault(n, refs, prop, strings.ToLower(strings.TrimSpace(v))) {
			n.RemoveAttr(prop)
			continue
		}
		if s := shortestColor(v); s != v {
			n.SetAttr(prop, s)
		}
	}
	for _, prop := range names {
		defaults, known := defaultValues[prop]
		if !known || colorProps[prop] || !n.HasAttr(prop) {
			continue
		}
		if v, ok := n.AttrValue(prop); ok {
			norm := strings.ToLower(strings.TrimSpace(v))
			for _, d := range defaults {
				if norm == d && isDroppableDefault(n, refs, prop, norm) {
					n.RemoveAttr(prop)
					break
				}
			}
		}
	}
}

// declMasksAttr reports whether a style declaration for prop shadows a
// presentation attribute with a different value on the same element. Such a
// declaration is load-bearing even at the property's initial value: dropping
// it would reveal the attribute.
func declMasksAttr(n *dom.Node, prop, val string) bool {
	if !n.HasAttr(prop) {
		return false
	}
	av, ok := n.AttrValue(prop)
	if !ok {
		return true // opaque attribute value: assume it differs
	}
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if colorProps[prop] {
			return shortestColor(s)
		}
		return s
	}
	return norm(av) != norm(val)
}

// isDroppableDefault reports whether prop:val is the property's initial
// value and removing it provably changes nothing.
func isDroppableDefault(n *dom.Node, refs *Refs, prop, val string) bool {
	defaults, known := defaultValues[prop]
	if !known {
		return false
	}
	match := false
	for _, d := range defaults {
		if val == d {
			match = true
			break
		}
	}
	if !match {
		return false
	}
	if !inheritedProps[prop] {
		return true
	}
	// The CSS of a page that inlines the SVG can set inherited text
	// properties (a bold heading): a normal weight here resets it.
	if refs.PageCSS && textOnlyProps[prop] {
		return false
	}
	// The default was possibly masking an inherited value, now or once an
	// animation sets one on an ancestor.
	if refs.HasStylesheet || refs.HasUse || refs.HasAnimation {
		return false
	}
	// The font shorthand sets every font-* longhand.
	inStyle := prop
	if strings.HasPrefix(prop, "font-") {
		inStyle = "font"
	}
	for e := n.Parent; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if e.HasAttr(prop) {
			return false
		}
		if e.HasAttr("style") {
			sv, ok := e.AttrValue("style")
			if !ok || strings.Contains(sv, inStyle) {
				return false
			}
		}
	}
	return true
}

type decl struct{ prop, val string }

// parseDecls splits an inline style into declarations. Anything beyond the
// simple `prop: value; ...` shape (comments, quotes, braces, at-rules)
// reports false and the style stays untouched. url(...) values are fine.
func parseDecls(s string) ([]decl, bool) {
	// Escapes, blocks and comments could hide a separator; quotes and
	// parentheses (font names, url()) are tracked so that a ';' inside
	// them does not split a declaration.
	if strings.ContainsAny(s, `\{}`) || strings.Contains(s, "/*") {
		return nil, false
	}
	var out []decl
	var quote byte
	depth, start := 0, 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) {
			c := s[i]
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
				if depth < 0 {
					return nil, false
				}
				continue
			case c == '/' && depth == 0:
				return nil, false // font shorthand line height, or worse
			case c != ';' || depth != 0:
				continue
			}
		}
		if quote != 0 || depth != 0 {
			return nil, false
		}
		part := strings.TrimSpace(s[start:i])
		start = i + 1
		if part == "" {
			continue
		}
		i := strings.IndexByte(part, ':')
		if i <= 0 {
			return nil, false
		}
		prop := strings.TrimSpace(part[:i])
		val := strings.TrimSpace(part[i+1:])
		if prop == "" || val == "" || strings.ContainsAny(prop, " \t('\"") {
			return nil, false
		}
		// CSS property names are case-insensitive, but some renderers only
		// recognize the lowercase spelling; normalizing the author's casing
		// would change what those renderers apply. Keep it verbatim — the
		// rewrite passes skip anything not already canonical.
		out = append(out, decl{prop, val})
	}
	return out, true
}

// shortNames maps colors to keywords shorter than any hex form.
var shortNames = map[uint32]string{
	0xff0000: "red",
	0xd2b48c: "tan",
}

// namedColors are keywords we can resolve to RGB (extend as needed; unknown
// names simply stay as written).
var namedColors = map[string]uint32{
	"black": 0x000000, "white": 0xffffff, "red": 0xff0000, "green": 0x008000,
	"blue": 0x0000ff, "yellow": 0xffff00, "cyan": 0x00ffff, "aqua": 0x00ffff,
	"magenta": 0xff00ff, "fuchsia": 0xff00ff, "gray": 0x808080,
	"grey": 0x808080, "silver": 0xc0c0c0, "maroon": 0x800000,
	"olive": 0x808000, "lime": 0x00ff00, "teal": 0x008080, "navy": 0x000080,
	"purple": 0x800080, "orange": 0xffa500, "tan": 0xd2b48c,
}

// shortestColor rewrites a color value in its shortest spelling; anything it
// does not fully understand comes back unchanged. Ties keep the input.
func shortestColor(v string) string {
	in := strings.TrimSpace(v)
	rgb, ok := parseColor(strings.ToLower(in))
	if !ok {
		return v
	}
	best := hexForm(rgb)
	if name, ok := shortNames[rgb]; ok && len(name) < len(best) {
		best = name
	}
	if len(best) < len(in) {
		return best
	}
	return v
}

func hexForm(rgb uint32) string {
	r, g, b := byte(rgb>>16), byte(rgb>>8), byte(rgb)
	const hexdigit = "0123456789abcdef"
	if r>>4 == r&0xf && g>>4 == g&0xf && b>>4 == b&0xf {
		return string([]byte{'#', hexdigit[r&0xf], hexdigit[g&0xf], hexdigit[b&0xf]})
	}
	return string([]byte{'#',
		hexdigit[r>>4], hexdigit[r&0xf],
		hexdigit[g>>4], hexdigit[g&0xf],
		hexdigit[b>>4], hexdigit[b&0xf]})
}

func parseColor(s string) (uint32, bool) {
	if rgb, ok := namedColors[s]; ok {
		return rgb, true
	}
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		switch len(h) {
		case 3:
			v, err := strconv.ParseUint(h, 16, 32)
			if err != nil {
				return 0, false
			}
			r, g, b := (v>>8)&0xf, (v>>4)&0xf, v&0xf
			return uint32(r<<20 | r<<16 | g<<12 | g<<8 | b<<4 | b), true
		case 6:
			v, err := strconv.ParseUint(h, 16, 32)
			if err != nil {
				return 0, false
			}
			return uint32(v), true
		}
		return 0, false
	}
	if strings.HasPrefix(s, "rgb(") && strings.HasSuffix(s, ")") {
		parts := strings.Split(s[4:len(s)-1], ",")
		if len(parts) != 3 {
			return 0, false
		}
		var rgb uint32
		for _, p := range parts {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || n < 0 || n > 255 {
				return 0, false
			}
			rgb = rgb<<8 | uint32(n)
		}
		return rgb, true
	}
	return 0, false
}

// dasharrayHasNegative reports whether the element's stroke-dasharray holds
// a negatively signed value — -0 included, which strconv parses to a value
// equal to zero but whose spelling carries the sign some parsers reject.
func dasharrayHasNegative(n *dom.Node) bool {
	v, ok := n.AttrValue("stroke-dasharray")
	return ok && dasharrayValueHasNegative(v)
}

// dasharrayValueHasNegative reports a negative entry (even -0) in a dash
// list, whichever separator the list uses.
func dasharrayValueHasNegative(v string) bool {
	for _, f := range strings.FieldsFunc(v, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
	}) {
		if strings.HasPrefix(f, "-") {
			return true
		}
	}
	return false
}

// bboxRelative reports whether the element's geometry is expressed as
// fractions of the referencing element's bounding box: stop offsets always,
// gradients and patterns unless their units say userSpaceOnUse. A rounding
// error there scales with the painted box (0.0004 on a 4000-unit rect moves
// a hard gradient edge by 1.6 units) and repeats with every pattern tile.
func bboxRelative(n *dom.Node) bool {
	var units string
	switch localName(n.Name) {
	case "stop":
		return true
	case "linearGradient", "radialGradient":
		units = "gradientUnits"
	case "pattern":
		units = "patternUnits"
	default:
		return false
	}
	v, ok := n.AttrValue(units)
	return !ok || strings.TrimSpace(v) != "userSpaceOnUse"
}
