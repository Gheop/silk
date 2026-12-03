package pass

import (
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func TestGeneratedID(t *testing.T) {
	for id, want := range map[string]bool{
		"path1234": true, "g5678": true, "path3426-8-2-4-2": true,
		"linearGradient1234": true, "feGaussianBlur7367": true,
		"layer1": true, "Layer_1": true, "svg5": true, "stop5": true, "style6": true,
		"XMLID_12_": true, "rect113_2": true,
		"logo": false, "icon-home": false, "path": false, "path-1a": false,
		"pin1A": false, "Mountain_ash_22_": false, "_x30_.1.0.1": false,
		"XMLID_": false, "XMLID_12": false, "path12-": false, "chart2024": false,
		"": false,
	} {
		if got := generatedID(id); got != want {
			t.Errorf("generatedID(%q) = %v, want %v", id, got, want)
		}
	}
}

func TestRemoveGeneratedIDs(t *testing.T) {
	run := func(in string) string {
		doc := parse(t, in)
		RemoveGeneratedIDs(doc, Analyze(doc), false)
		return string(dom.Serialize(doc))
	}
	got := run(`<svg id="svg5"><g id="layer1"><path id="path12" d="M0 0"/><path id="logo" d="M0 0"/><use href="#path13"/><path id="path13" d="M0 0"/><path id="path14" fill="url(#g)"/><linearGradient id="linearGradient9"/></g><symbol id="symbol3"/><view id="view4"/></svg>`)
	for _, gone := range []string{"svg5", "layer1", "path12", "path14", "linearGradient9"} {
		if strings.Contains(got, `"`+gone+`"`) {
			t.Errorf("%s kept: %s", gone, got)
		}
	}
	for _, kept := range []string{`id="logo"`, `id="path13"`, `id="symbol3"`, `id="view4"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("%s dropped: %s", kept, got)
		}
	}
	// Name-based addressing: the pass stands down.
	for _, in := range []string{
		`<svg><path id="path12" d="M0 0"/><script>x()</script></svg>`,
		`<svg><path id="path12" d="M0 0" onclick="x()"/></svg>`,
		`<svg><path id="path12" d="M0 0"><animate begin="path12.click" attributeName="x"/></path></svg>`,
		`<svg><style>[id^=path]{fill:red}</style><path id="path12" d="M0 0"/></svg>`,
		`<svg><style>:target{fill:red}</style><path id="path12" d="M0 0"/></svg>`,
		`<svg><style>@import url(a.css);</style><path id="path12" d="M0 0"/></svg>`,
		`<?xml-stylesheet href="a.css"?><svg><path id="path12" d="M0 0"/></svg>`,
	} {
		if got := run(in); !strings.Contains(got, `id="path12"`) {
			t.Errorf("id dropped: %s", got)
		}
	}
	// A #id selector pins its target, not the others.
	got = run(`<svg><style>#path12{fill:red}</style><path id="path12" d="M0 0"/><path id="path13" d="M0 0"/></svg>`)
	if !strings.Contains(got, `id="path12"`) || strings.Contains(got, `id="path13"`) {
		t.Errorf("stylesheet case: %s", got)
	}
}

func TestRemoveUnusedNamedIDs(t *testing.T) {
	doc := parse(t, `<svg><path id="logo" d="M0 0"/><path id="pin1A" fill="url(#g)"/><linearGradient id="g"/><symbol id="icon"/><use href="#icon"/></svg>`)
	RemoveGeneratedIDs(doc, Analyze(doc), true)
	got := string(dom.Serialize(doc))
	for _, gone := range []string{"logo", "pin1A"} {
		if strings.Contains(got, `"`+gone+`"`) {
			t.Errorf("%s kept: %s", gone, got)
		}
	}
	for _, kept := range []string{`id="g"`, `id="icon"`} {
		if !strings.Contains(got, kept) {
			t.Errorf("%s dropped: %s", kept, got)
		}
	}
}
