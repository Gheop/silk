package pass

import (
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func runShareGroups(t *testing.T, in string) string {
	t.Helper()
	doc := parse(t, in)
	ShareGroupAttrs(doc, Analyze(doc))
	return string(dom.Serialize(doc))
}

func TestShareGroupAttrs(t *testing.T) {
	cases := []struct{ in, want string }{
		// A run repeating stroke and fill gets a group; opacity stays put.
		{`<svg><path fill="none" stroke="#7f7f7f" stroke-width=".2" opacity=".5" d="M0 0h1"/><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 1h1"/><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 2h1"/><rect fill="red" width="1" height="1"/></svg>`,
			`<svg><g fill="none" stroke="#7f7f7f" stroke-width=".2"><path opacity=".5" d="M0 0h1"/><path d="M0 1h1"/><path d="M0 2h1"/></g><rect fill="red" width="1" height="1"/></svg>`},
		// Members that share more among themselves nest in the same call,
		// so the next round finds nothing left to do.
		{`<svg><path fill="none" stroke="red" stroke-width=".2" d="M0 0h1"/><path fill="none" stroke="red" stroke-width=".2" d="M0 1h1"/><path fill="none" stroke="blue" stroke-width=".2" d="M0 2h1"/><path fill="none" stroke="blue" stroke-width=".2" d="M0 3h1"/></svg>`,
			`<svg><g fill="none" stroke-width=".2"><g stroke="red"><path d="M0 0h1"/><path d="M0 1h1"/></g><g stroke="blue"><path d="M0 2h1"/><path d="M0 3h1"/></g></g></svg>`},
	}
	for _, tc := range cases {
		if got := runShareGroups(t, tc.in); got != tc.want {
			t.Errorf("ShareGroupAttrs(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
		}
	}
}

func TestShareGroupAttrsLeavesUnsafeRuns(t *testing.T) {
	cases := []string{
		// A referenced child is drawn elsewhere by <use>.
		`<svg><path id="p" fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 0h1"/><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 1h1"/><use href="#p"/></svg>`,
		// A stylesheet can match by structure.
		`<svg><style>svg>path{fill:red}</style><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 0h1"/><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 1h1"/></svg>`,
		// Inside a switch a group would change which child renders.
		`<svg><switch><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 0h1"/><path fill="none" stroke="#7f7f7f" stroke-width=".2" d="M0 1h1"/></switch></svg>`,
		// Groups are CollapseGroups' business: wrapping them would trade
		// attributes back and forth over rounds.
		`<svg><g fill="none" stroke="#7f7f7f" stroke-width=".2"><path d="M0 0h1"/></g><g fill="none" stroke="#7f7f7f" stroke-width=".2"><path d="M0 1h1"/></g></svg>`,
		// em lengths resolve against each text's own font size.
		`<svg><text font-size="10" letter-spacing=".05em" x="0">a</text><text font-size="20" letter-spacing=".05em" x="9">b</text></svg>`,
		// currentColor resolves per child.
		`<svg><path color="red" fill="currentColor" d="M0 0h1"/><path color="blue" fill="currentColor" d="M0 1h1"/><path color="green" fill="currentColor" d="M0 2h1"/></svg>`,
	}
	for _, in := range cases {
		if got := runShareGroups(t, in); got != in {
			t.Errorf("ShareGroupAttrs changed %q\n got: %q", in, got)
		}
	}
}
