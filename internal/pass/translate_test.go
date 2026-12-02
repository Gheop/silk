package pass

import (
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func foldDoc(t *testing.T, in string) string {
	t.Helper()
	doc := parse(t, in)
	refs := Analyze(doc)
	cache := NewPathCache()
	FoldTranslates(doc, refs, 3, cache)
	OptimizePaths(doc, refs, 3, cache)
	return string(dom.Serialize(doc))
}

func TestFoldTranslateIntoPath(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"lines", `<svg><path transform="translate(10 20)" d="M0 0H5V5L0 5z"/></svg>`,
			`<svg><path d="M10 20h5v5h-5z"/></svg>`},
		{"leading relative moveto", `<svg><path transform="translate(10 20)" d="m1 1 4 0 0 4z"/></svg>`,
			`<svg><path d="M11 21h4v4z"/></svg>`},
		{"curves and arcs", `<svg><path transform="translate(100 0)" d="M0 0C0 10 10 10 10 0S20-10 20 0Q25 5 30 0T40 0A5 5 0 0 1 50 0"/></svg>`,
			`<svg><path d="M100 0c0 10 10 10 10 0s10-10 10 0q5 5 10 0t10 0a5 5 0 0110 0"/></svg>`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := foldDoc(t, c.in); got != c.want {
				t.Errorf("\n got %s\nwant %s", got, c.want)
			}
		})
	}
}

func TestFoldTranslateStandsDown(t *testing.T) {
	const d = `d="M0 0h5v5H0z"`
	cases := []struct{ name, in string }{
		{"rotation", `<svg><path transform="rotate(45)" ` + d + `/></svg>`},
		{"scale", `<svg><path transform="translate(10 20)scale(2)" ` + d + `/></svg>`},
		{"own paint server", `<svg><linearGradient id="g" gradientUnits="userSpaceOnUse"/><path fill="url(#g)" transform="translate(10 20)" ` + d + `/></svg>`},
		{"inherited paint server", `<svg><linearGradient id="g"/><g stroke="url(#g)"><path transform="translate(10 20)" ` + d + `/></g></svg>`},
		{"clip-path", `<svg><clipPath id="c"><path d="M0 0h1v1z"/></clipPath><path clip-path="url(#c)" transform="translate(10 20)" ` + d + `/></svg>`},
		{"mask", `<svg><mask id="m"/><path mask="url(#m)" transform="translate(10 20)" ` + d + `/></svg>`},
		{"filter", `<svg><filter id="f"/><path filter="url(#f)" transform="translate(10 20)" ` + d + `/></svg>`},
		{"inline style", `<svg><path style="transform:none" transform="translate(10 20)" ` + d + `/></svg>`},
		{"stylesheet", `<svg><style>path{transform:none}</style><path transform="translate(10 20)" ` + d + `/></svg>`},
		{"referenced", `<svg><path id="p" transform="translate(10 20)" ` + d + `/><text><textPath href="#p">a</textPath></text></svg>`},
		{"animated", `<svg><path transform="translate(10 20)" ` + d + `><animateTransform attributeName="transform" type="rotate" to="90"/></path></svg>`},
		{"offset off the grid", `<svg><path transform="translate(2.86771 133.566)" ` + d + `/></svg>`},
		{"exact coordinates", `<svg><marker id="m"/><path marker-mid="url(#m)" transform="translate(10.1 20)" ` + d + `/></svg>`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := foldDoc(t, c.in); !strings.Contains(got, "transform=") {
				t.Errorf("translate folded: %s", got)
			}
		})
	}
}
