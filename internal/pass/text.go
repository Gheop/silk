package pass

import (
	"strconv"
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

// DropRepeatedTextPositions removes the x and y of a text's leading tspan
// when they repeat the text's own: both place the same first character.
// Editors write the position twice, on the text and on its first line.
//
// The text keeps its copy. Were the tspan hidden (a page rule can set
// display:none on it), the characters after it still start where they did.
func DropRepeatedTextPositions(doc *dom.Node, refs *Refs) {
	if refs.Dynamic() {
		return
	}
	doc.Walk(func(n *dom.Node) bool {
		if n.Kind == dom.KindElement && n.Name == "text" {
			dropRepeatedPositions(n, refs)
		}
		return true
	})
}

func dropRepeatedPositions(text *dom.Node, refs *Refs) {
	first := leadingTspan(text, refs)
	if first == nil || setsChunkProps(first) {
		return
	}
	for _, axis := range [...]string{"x", "y"} {
		v, ok := first.AttrValue(axis)
		if !ok {
			continue
		}
		// A single plain number: a list positions later characters too,
		// and a unit like em resolves against each element's own font.
		own, ok := plainNumber(v)
		if !ok {
			continue
		}
		// The text's first value places the same character; without one
		// the text starts at 0.
		base := 0.0
		if tv, has := text.AttrValue(axis); has {
			fields := strings.FieldsFunc(tv, func(r rune) bool {
				return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
			})
			if len(fields) == 0 {
				continue
			}
			if base, ok = plainNumber(fields[0]); !ok {
				continue
			}
		} else if text.HasAttr(axis) {
			continue // opaque value
		}
		if own != base {
			continue
		}
		isAxis := func(p string) bool { return p == axis }
		if refs.Animates(text, isAxis) || refs.Animates(first, isAxis) {
			continue
		}
		first.RemoveAttr(axis)
	}
}

// chunkProps decide how a text chunk is laid out. librsvg takes them from
// the element whose x or y starts the chunk: a tspan that sets one of them
// and loses its position would have the text's value applied instead.
var chunkProps = [...]string{"text-anchor", "direction", "writing-mode", "unicode-bidi"}

// setsChunkProps reports whether e sets a chunk property, as an attribute
// or in its style; an unreadable style counts as setting one.
func setsChunkProps(e *dom.Node) bool {
	for _, p := range chunkProps {
		if e.HasAttr(p) {
			return true
		}
	}
	if e.HasAttr("style") {
		s, ok := e.AttrValue("style")
		if !ok {
			return true
		}
		for _, p := range chunkProps {
			if strings.Contains(s, p) {
				return true
			}
		}
	}
	return false
}

// leadingTspan returns the tspan that holds the first character of text,
// when nothing before it can render one: only comments and whitespace that
// collapses away.
func leadingTspan(text *dom.Node, refs *Refs) *dom.Node {
	for _, c := range text.Children {
		switch c.Kind {
		case dom.KindComment, dom.KindProcInst:
			continue
		case dom.KindText:
			if strings.TrimLeft(string(c.Raw()), " \t\r\n") != "" || !collapsesSpace(text, refs) {
				return nil
			}
		case dom.KindElement:
			if c.Name == "tspan" {
				return c
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

// collapsesSpace reports whether leading whitespace in e is dropped: no
// xml:space="preserve" and no white-space property in scope. Page CSS
// could set white-space, so it keeps every space.
func collapsesSpace(e *dom.Node, refs *Refs) bool {
	if refs.PageCSS {
		return false
	}
	for ; e != nil && e.Kind == dom.KindElement; e = e.Parent {
		if e.HasAttr("white-space") {
			return false
		}
		if e.HasAttr("style") {
			if s, ok := e.AttrValue("style"); !ok || strings.Contains(s, "white-space") {
				return false
			}
		}
		if e.HasAttr("xml:space") {
			v, ok := e.AttrValue("xml:space")
			return ok && v == "default"
		}
	}
	return true
}

// plainNumber parses an SVG number without unit; ParseFloat alone would
// also take Inf, NaN and hexadecimal forms.
func plainNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.Trim(s, "0123456789.+-eE") != "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}
