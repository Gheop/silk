package pass

import (
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func TestDropRepeatedTextPositions(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"both repeat",
			`<svg><text x="10" y="20"><tspan x="10" y="20">A</tspan><tspan x="10" y="40">B</tspan></text></svg>`,
			`<svg><text x="10" y="20"><tspan>A</tspan><tspan x="10" y="40">B</tspan></text></svg>`},
		{"one axis differs",
			`<svg><text x="10" y="20"><tspan x="10" y="30">A</tspan></text></svg>`,
			`<svg><text x="10" y="20"><tspan y="30">A</tspan></text></svg>`},
		{"same number, other spelling",
			`<svg><text x="10" y="20"><tspan x="10.0" y="2e1">A</tspan></text></svg>`,
			`<svg><text x="10" y="20"><tspan>A</tspan></text></svg>`},
		{"text without position starts at 0",
			`<svg><text><tspan x="0" y="5">A</tspan></text></svg>`,
			`<svg><text><tspan y="5">A</tspan></text></svg>`},
		{"first value of the text's list",
			`<svg><text x="10 20 30" y="20"><tspan x="10">A</tspan>BC</text></svg>`,
			`<svg><text x="10 20 30" y="20"><tspan>A</tspan>BC</text></svg>`},
		{"collapsed whitespace and a comment before",
			"<svg><text x=\"1\" y=\"2\">\n  <!-- line --><tspan x=\"1\" y=\"2\">A</tspan></text></svg>",
			"<svg><text x=\"1\" y=\"2\">\n  <!-- line --><tspan>A</tspan></text></svg>"},
		// Kept: something else holds the first character.
		{"character before",
			`<svg><text x="10" y="20">A<tspan x="10" y="20">B</tspan></text></svg>`,
			`<svg><text x="10" y="20">A<tspan x="10" y="20">B</tspan></text></svg>`},
		{"preserved space before",
			`<svg><text x="10" y="20" xml:space="preserve"> <tspan x="10" y="20">A</tspan></text></svg>`,
			`<svg><text x="10" y="20" xml:space="preserve"> <tspan x="10" y="20">A</tspan></text></svg>`},
		{"white-space style before",
			`<svg><g style="white-space:pre"><text x="10"> <tspan x="10">A</tspan></text></g></svg>`,
			`<svg><g style="white-space:pre"><text x="10"> <tspan x="10">A</tspan></text></g></svg>`},
		{"second tspan",
			`<svg><text x="10" y="20"><tspan y="5">A</tspan><tspan x="10" y="20">B</tspan></text></svg>`,
			`<svg><text x="10" y="20"><tspan y="5">A</tspan><tspan x="10" y="20">B</tspan></text></svg>`},
		{"other element first",
			`<svg><text x="10"><textPath href="#p">A</textPath><tspan x="10">B</tspan></text></svg>`,
			`<svg><text x="10"><textPath href="#p">A</textPath><tspan x="10">B</tspan></text></svg>`},
		// Kept: librsvg lays the chunk out with the text's anchor once the
		// tspan loses the position that starts it.
		{"anchor on the tspan",
			`<svg><text x="100" y="40"><tspan x="100" y="40" text-anchor="middle">A</tspan></text></svg>`,
			`<svg><text x="100" y="40"><tspan x="100" y="40" text-anchor="middle">A</tspan></text></svg>`},
		{"direction in the tspan's style",
			`<svg><text x="100"><tspan x="100" style="direction:rtl">A</tspan></text></svg>`,
			`<svg><text x="100"><tspan x="100" style="direction:rtl">A</tspan></text></svg>`},
		{"writing-mode on the tspan",
			`<svg><text x="100"><tspan x="100" writing-mode="tb">A</tspan></text></svg>`,
			`<svg><text x="100"><tspan x="100" writing-mode="tb">A</tspan></text></svg>`},
		// Kept: the values do not place the same character the same way.
		{"list on the tspan",
			`<svg><text x="10"><tspan x="10 20">AB</tspan></text></svg>`,
			`<svg><text x="10"><tspan x="10 20">AB</tspan></text></svg>`},
		{"font-relative unit",
			`<svg><text x="1em" font-size="10"><tspan x="1em" font-size="20">A</tspan></text></svg>`,
			`<svg><text x="1em" font-size="10"><tspan x="1em" font-size="20">A</tspan></text></svg>`},
		{"different value",
			`<svg><text x="10"><tspan x="11">A</tspan></text></svg>`,
			`<svg><text x="10"><tspan x="11">A</tspan></text></svg>`},
		{"animated",
			`<svg><text x="10"><tspan x="10">A<animate attributeName="x" to="50" dur="1s"/></tspan></text></svg>`,
			`<svg><text x="10"><tspan x="10">A<animate attributeName="x" to="50" dur="1s"/></tspan></text></svg>`},
		{"script",
			`<svg><script>0</script><text x="10"><tspan x="10">A</tspan></text></svg>`,
			`<svg><script>0</script><text x="10"><tspan x="10">A</tspan></text></svg>`},
	}
	for _, c := range cases {
		doc := parse(t, c.in)
		DropRepeatedTextPositions(doc, Analyze(doc))
		if got := string(dom.Serialize(doc)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestDropRepeatedTextPositionsPageCSS(t *testing.T) {
	// The pass runs for a page too, but leading whitespace stays: a page
	// rule could set white-space and give it a width.
	in := "<svg><text x=\"1\"><tspan x=\"1\">A</tspan></text><text x=\"1\"> <tspan x=\"1\">B</tspan></text></svg>"
	want := "<svg><text x=\"1\"><tspan>A</tspan></text><text x=\"1\"> <tspan x=\"1\">B</tspan></text></svg>"
	doc := parse(t, in)
	refs := Analyze(doc)
	refs.PageCSS = true
	DropRepeatedTextPositions(doc, refs)
	if got := string(dom.Serialize(doc)); got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}
