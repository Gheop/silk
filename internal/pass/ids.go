package pass

import (
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

// RemoveGeneratedIDs drops the ids an editor generated when nothing in the
// document references them: Inkscape numbers every element after its name
// (path1234, g5678, duplicates as path1234-7-2), Illustrator writes
// XMLID_12_. Such counters are not names a page or another file links to,
// and drawings carry thousands of them. Named ids (icon-home, logo) stay,
// and so do ids on symbol and view, the elements outside references exist
// for.
//
// Scripts and SMIL timing (begin="path12.click") address ids by name, and
// some stylesheet selectors match ids without a #id token: the pass then
// stands down.
//
// With named set, unreferenced named ids go too: only another file or a
// page can still need them, which the caller rules out.
func RemoveGeneratedIDs(doc *dom.Node, refs *Refs, named bool) {
	if refs.HasScript || refs.HasAnimation || refs.idSelectors {
		return
	}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind != dom.KindElement || !n.HasAttr("id") {
			return true
		}
		switch localName(n.Name) {
		case "symbol", "view":
			return true
		}
		id, ok := n.AttrValue("id")
		if ok && (named || generatedID(id)) && !refs.ConcretelyUsedID(id) {
			n.RemoveAttr("id")
		}
		return true
	})
}

// generatedID reports whether id has the shape of an editor counter: an SVG
// element name (or layer), digits, and optional -N or _N copy suffixes; or
// Illustrator's XMLID_N_.
func generatedID(id string) bool {
	if rest, ok := strings.CutPrefix(id, "XMLID_"); ok {
		digits, ok := strings.CutSuffix(rest, "_")
		return ok && allDigits(digits)
	}
	i := 0
	for i < len(id) && (id[i]|0x20) >= 'a' && (id[i]|0x20) <= 'z' {
		i++
	}
	if !generatedPrefixes[strings.ToLower(id[:i])] {
		return false
	}
	rest := id[i:]
	if rest != "" && (rest[0] == '-' || rest[0] == '_') {
		rest = rest[1:] // Layer_1
	}
	for {
		j := 0
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
		}
		if j == 0 {
			return false
		}
		rest = rest[j:]
		if rest == "" {
			return true
		}
		if rest[0] != '-' && rest[0] != '_' {
			return false
		}
		rest = rest[1:]
	}
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// generatedPrefixes are the lowercased element names editors number, plus
// the layer groups Inkscape and Illustrator create.
var generatedPrefixes = map[string]bool{
	"a": true, "circle": true, "clippath": true, "defs": true, "desc": true,
	"ellipse": true, "feblend": true, "fecolormatrix": true,
	"fecomponenttransfer": true, "fecomposite": true,
	"feconvolvematrix": true, "fediffuselighting": true,
	"fedisplacementmap": true, "fedistantlight": true, "fedropshadow": true,
	"feflood": true, "fefunca": true, "fefuncb": true, "fefuncg": true,
	"fefuncr": true, "fegaussianblur": true, "feimage": true, "femerge": true,
	"femergenode": true, "femorphology": true, "feoffset": true,
	"fepointlight": true, "fespecularlighting": true, "fespotlight": true,
	"fetile": true, "feturbulence": true, "filter": true, "flowpara": true,
	"flowregion": true, "flowroot": true, "foreignobject": true, "g": true,
	"image": true, "layer": true, "line": true, "lineargradient": true,
	"marker": true, "mask": true, "metadata": true, "path": true,
	"pattern": true, "polygon": true, "polyline": true,
	"radialgradient": true, "rect": true, "stop": true, "style": true, "svg": true,
	"switch": true, "text": true, "textpath": true, "title": true,
	"tspan": true, "use": true,
}
