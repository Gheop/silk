package pass

import (
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func TestPruneStyles(t *testing.T) {
	run := func(in string) string {
		doc := parse(t, in)
		PruneStyles(doc, Analyze(doc))
		return string(dom.Serialize(doc))
	}
	const shapes = `<rect class="fil0 str0" width="1" height="1"/><circle id="dot" r="1"/>`
	for _, tc := range []struct{ name, css, want string }{
		{"unused class goes", `.fil0{fill:red} .fil1{fill:none} .str0{stroke:#999}`, `.fil0{fill:red} .str0{stroke:#999}`},
		{"unused id goes", `#dot{fill:red}#gone{fill:blue}`, `#dot{fill:red}`},
		{"one live selector keeps the rule", `.gone, .fil0 {fill:red}`, `.gone, .fil0 {fill:red}`},
		{"compound with a missing class goes", `rect.fil0.gone{fill:red}rect{stroke:red}`, `rect{stroke:red}`},
		{"descendant with a missing class goes", `.gone rect{fill:red}`, ``},
		{"type selectors stay", `ellipse{fill:red}`, `ellipse{fill:red}`},
		{"pseudo-classes keep the class test", `.gone:hover{fill:red}.fil0:hover{fill:blue}`, `.fil0:hover{fill:blue}`},
		{":not inverts: kept", `:not(.gone){fill:red}`, `:not(.gone){fill:red}`},
		{"attribute selectors kept", `[class~=gone]{fill:red}`, `[class~=gone]{fill:red}`},
		{"escapes kept", `.g\6f ne{fill:red}`, `.g\6f ne{fill:red}`},
		{"nesting kept", `.fil0{& .gone{fill:red}}`, `.fil0{& .gone{fill:red}}`},
		{"media block pruned inside", `@media print{.gone{fill:red}.fil0{fill:blue}}`, `@media print{.fil0{fill:blue}}`},
		{"empty media block goes", `.fil0{fill:red}@media print{.gone{fill:red}}`, `.fil0{fill:red}`},
		{"other at-rules stay", `@font-face{font-family:x;src:url(x.woff)}@import url(a.css);.gone{fill:red}`, `@font-face{font-family:x;src:url(x.woff)}@import url(a.css);`},
		{"braces in strings", `.gone{content:"}"}.fil0{fill:red}`, `.fil0{fill:red}`},
		{"comment-only stylesheet goes", `/* note */.gone{fill:red}`, ``},
		{"unbalanced text left alone", `.gone{fill:red`, `.gone{fill:red`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := run(`<svg xmlns="http://www.w3.org/2000/svg"><style>` + tc.css + `</style>` + shapes + `</svg>`)
			want := `<style>` + tc.want + `</style>`
			if tc.want == "" {
				if strings.Contains(got, "<style") {
					t.Errorf("empty stylesheet kept: %s", got)
				}
				return
			}
			if !strings.Contains(got, want) {
				t.Errorf("got %s\nwant %s", got, want)
			}
		})
	}
}

func TestPruneStylesStandsDown(t *testing.T) {
	const css = `.gone{fill:red}`
	for name, in := range map[string]string{
		"script":       `<svg xmlns="http://www.w3.org/2000/svg"><script>x()</script><style>` + css + `</style><rect/></svg>`,
		"event":        `<svg xmlns="http://www.w3.org/2000/svg"><style>` + css + `</style><rect onclick="f()"/></svg>`,
		"animation":    `<svg xmlns="http://www.w3.org/2000/svg"><style>` + css + `</style><rect><set attributeName="class" to="gone"/></rect></svg>`,
		"entities":     `<svg xmlns="http://www.w3.org/2000/svg"><style>rect &gt; .gone{fill:red}</style><rect/></svg>`,
		"other type":   `<svg xmlns="http://www.w3.org/2000/svg"><style type="text/less">` + css + `</style><rect/></svg>`,
		"split chunks": `<svg xmlns="http://www.w3.org/2000/svg"><style>.a{fill:red}<![CDATA[` + css + `]]></style><rect/></svg>`,
	} {
		t.Run(name, func(t *testing.T) {
			doc := parse(t, in)
			PruneStyles(doc, Analyze(doc))
			if got := string(dom.Serialize(doc)); got != in {
				t.Errorf("changed:\n%s\n%s", in, got)
			}
		})
	}
}

func TestPruneStylesCDATA(t *testing.T) {
	doc := parse(t, `<svg xmlns="http://www.w3.org/2000/svg"><style><![CDATA[ .a > .b{fill:red} .gone{fill:blue} ]]></style><g class="a"><rect class="b"/></g></svg>`)
	PruneStyles(doc, Analyze(doc))
	got := string(dom.Serialize(doc))
	if !strings.Contains(got, `<![CDATA[ .a > .b{fill:red} ]]>`) {
		t.Errorf("got %s", got)
	}
	doc = parse(t, `<svg xmlns="http://www.w3.org/2000/svg"><style><![CDATA[.c{fill:teal} .dead{fill:red}]]></style><rect class="c"/></svg>`)
	PruneStyles(doc, Analyze(doc))
	if got := string(dom.Serialize(doc)); !strings.Contains(got, `<![CDATA[.c{fill:teal}]]>`) {
		t.Errorf("gap left before ]]>: %s", got)
	}
}
