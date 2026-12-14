package pass

import (
	"strings"

	"github.com/Gheop/silk/internal/dom"
)

// PruneStyles removes the style rules that no element of the document can
// match: every selector of the rule requires a class or an id that no
// element carries. A <style> left with nothing but whitespace and comments
// goes too, which lifts the stylesheet pessimism off the other passes.
//
// Scripts and animations can add classes and ids at run time, so they turn
// the pass off. Anything the scanner does not fully understand (escapes,
// functional pseudo-classes such as :not(.x), attribute selectors,
// nesting, entity-encoded text) keeps its rule.
func PruneStyles(doc *dom.Node, refs *Refs) {
	if refs.HasScript || refs.HasAnimation || !refs.HasStylesheet {
		return
	}
	classes := map[string]bool{}
	ids := map[string]bool{}
	var styles []*dom.Node
	ok := true
	doc.Walk(func(n *dom.Node) bool {
		if !ok || n.Kind != dom.KindElement {
			return ok
		}
		if localName(n.Name) == "style" {
			styles = append(styles, n)
		}
		for i := range n.Attrs {
			a := &n.Attrs[i]
			if a.Name != "class" && a.Name != "id" {
				continue
			}
			v, clean := a.Value()
			if !clean {
				ok = false // an opaque value could name anything
				return false
			}
			if a.Name == "id" {
				ids[strings.TrimSpace(v)] = true
				continue
			}
			for _, tok := range strings.Fields(v) {
				classes[tok] = true
			}
		}
		return true
	})
	if !ok {
		return
	}
	live := func(sel string) bool { return selectorMayMatch(sel, classes, ids) }
	for _, s := range styles {
		pruneStyleElement(s, live)
	}
}

func pruneStyleElement(s *dom.Node, live func(string) bool) {
	if t, ok := s.AttrValue("type"); ok {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" && t != "text/css" {
			return
		}
	}
	var body *dom.Node
	for _, c := range s.Children {
		switch c.Kind {
		case dom.KindText:
			if strings.TrimSpace(string(c.Raw())) == "" {
				continue
			}
		case dom.KindCDATA:
		default:
			return // comments or markup inside <style>: leave it alone
		}
		if body != nil {
			return // a rule could span several chunks
		}
		body = c
	}
	if body == nil {
		return
	}
	raw := string(body.Raw())
	css, prefix, suffix := raw, "", ""
	if body.Kind == dom.KindCDATA {
		if !strings.HasPrefix(raw, "<![CDATA[") || !strings.HasSuffix(raw, "]]>") {
			return
		}
		prefix, suffix = "<![CDATA[", "]]>"
		css = raw[len(prefix) : len(raw)-len(suffix)]
	} else if strings.Contains(raw, "&") {
		return // entity-encoded text: the scanner would read the wrong CSS
	}
	out, changed := pruneRules(css, live)
	if !changed {
		return
	}
	if cssEmpty(out) {
		s.Parent.RemoveChild(s)
		return
	}
	body.SetText(prefix + out + suffix)
}

// pruneRules deletes the rules whose selectors cannot match. It returns the
// input unchanged when the text does not scan cleanly.
func pruneRules(css string, live func(string) bool) (string, bool) {
	var cut [][2]int
	if !scanRules(css, 0, len(css), live, &cut) || len(cut) == 0 {
		return css, false
	}
	var b strings.Builder
	b.Grow(len(css))
	last := 0
	for _, c := range cut {
		// The whitespace that led into a dead rule goes with it, so the
		// survivors do not collect the gaps.
		b.WriteString(strings.TrimRight(css[last:c[0]], " \t\r\n\f"))
		last = c[1]
	}
	b.WriteString(css[last:])
	return b.String(), true
}

// scanRules walks the rule list in css[i:end] and records the spans of dead
// rules. Grouping at-rules (@media, @supports) are scanned recursively and
// cut whole when nothing survives inside; every other at-rule is kept.
func scanRules(css string, i, end int, live func(string) bool, cut *[][2]int) bool {
	for {
		i = skipSpaceAndComments(css, i, end)
		if i < 0 {
			return false
		}
		if i >= end {
			return true
		}
		start := i
		if css[i] == '}' || css[i] == ';' {
			return false
		}
		if css[i] == '@' {
			j := i + 1
			for j < end && (isIdentByte(css[j])) {
				j++
			}
			name := strings.ToLower(css[i+1 : j])
			stop, found := scanUntil(css, j, end, "{;")
			if stop < 0 {
				return false
			}
			if !found || css[stop] == ';' {
				i = stop + 1 // a statement at-rule (@import, @charset)
				continue
			}
			close := matchBrace(css, stop, end)
			if close < 0 {
				return false
			}
			if name == "media" || name == "supports" {
				before := len(*cut)
				if !scanRules(css, stop+1, close, live, cut) {
					return false
				}
				if len(*cut) > before && innerEmpty(css, stop+1, close, (*cut)[before:]) {
					*cut = append((*cut)[:before], [2]int{start, close + 1})
				}
			}
			i = close + 1
			continue
		}
		open, found := scanUntil(css, i, end, "{;}")
		if open < 0 || !found || css[open] != '{' {
			return false
		}
		close := matchBrace(css, open, end)
		if close < 0 {
			return false
		}
		if !preludeMayMatch(css[start:open], live) {
			*cut = append(*cut, [2]int{start, close + 1})
		}
		i = close + 1
	}
}

// innerEmpty reports whether css[from:to], once the given spans are cut,
// holds only whitespace and comments.
func innerEmpty(css string, from, to int, spans [][2]int) bool {
	var b strings.Builder
	last := from
	for _, s := range spans {
		b.WriteString(css[last:s[0]])
		last = s[1]
	}
	b.WriteString(css[last:to])
	return cssEmpty(b.String())
}

func cssEmpty(css string) bool {
	return skipSpaceAndComments(css, 0, len(css)) == len(css)
}

// skipSpaceAndComments returns the index of the next significant byte, or
// -1 on an unterminated comment.
func skipSpaceAndComments(css string, i, end int) int {
	for i < end {
		switch {
		case css[i] == ' ' || css[i] == '\t' || css[i] == '\n' || css[i] == '\r' || css[i] == '\f':
			i++
		case strings.HasPrefix(css[i:end], "/*"):
			j := strings.Index(css[i+2:end], "*/")
			if j < 0 {
				return -1
			}
			i += 2 + j + 2
		case strings.HasPrefix(css[i:end], "<!--"):
			i += 4
		case strings.HasPrefix(css[i:end], "-->"):
			i += 3
		default:
			return i
		}
	}
	return i
}

// scanUntil finds the first byte of stops outside strings, comments and
// parentheses. found reports whether one occurs before end.
func scanUntil(css string, i, end int, stops string) (int, bool) {
	depth := 0
	for i < end {
		if j := skipOpaque(css, i, end); j != i {
			if j < 0 {
				return -1, false
			}
			i = j
			continue
		}
		switch c := css[i]; {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && strings.IndexByte(stops, c) >= 0:
			return i, true
		}
		i++
	}
	return end, false
}

// matchBrace returns the index of the brace closing the block that opens at
// css[open], or -1.
func matchBrace(css string, open, end int) int {
	depth := 0
	for i := open; i < end; {
		if j := skipOpaque(css, i, end); j != i {
			if j < 0 {
				return -1
			}
			i = j
			continue
		}
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

// skipOpaque returns the index past the string, escape or comment that
// starts at css[i], i when none does, or -1 when it does not end.
func skipOpaque(css string, i, end int) int {
	switch c := css[i]; {
	case c == '"' || c == '\'':
		return skipString(css, i, end)
	case c == '\\':
		return i + 2
	case c == '/' && i+1 < end && css[i+1] == '*':
		j := strings.Index(css[i+2:end], "*/")
		if j < 0 {
			return -1
		}
		return i + 2 + j + 2
	}
	return i
}

func skipString(css string, i, end int) int {
	q := css[i]
	for j := i + 1; j < end; j++ {
		switch css[j] {
		case '\\':
			j++
		case q:
			return j + 1
		case '\n':
			return -1
		}
	}
	return -1
}

// preludeMayMatch reports whether any selector of the list could match an
// element of the document. Strings, escapes, comments, attribute selectors,
// functional pseudo-classes (:not(.x) matches where .x does not) and
// nesting are beyond the scanner: such a rule stays.
func preludeMayMatch(prelude string, live func(string) bool) bool {
	if strings.ContainsAny(prelude, "([\\\"'&@%/<\x00") {
		return true
	}
	for _, sel := range strings.Split(prelude, ",") {
		if live(sel) {
			return true
		}
	}
	return false
}

// selectorMayMatch reports whether one complex selector could match: false
// only when it requires a class or an id that no element has.
func selectorMayMatch(sel string, classes, ids map[string]bool) bool {
	if strings.TrimSpace(sel) == "" {
		return true // an empty selector is invalid CSS: keep what we do not understand
	}
	for i := 0; i < len(sel); i++ {
		c := sel[i]
		if c != '.' && c != '#' {
			continue
		}
		j := i + 1
		for j < len(sel) && isIdentByte(sel[j]) {
			j++
		}
		name := sel[i+1 : j]
		if name == "" {
			return true
		}
		if c == '.' && !classes[name] || c == '#' && !ids[name] {
			return false
		}
		i = j - 1
	}
	return true
}

func isIdentByte(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
