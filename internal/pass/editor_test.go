package pass

import (
	"strings"
	"testing"

	"github.com/Gheop/silk/internal/dom"
)

func TestRemoveEditorOnly(t *testing.T) {
	run := func(in string) string {
		doc := parse(t, in)
		RemoveEditorOnly(doc, Analyze(doc))
		return string(dom.Serialize(doc))
	}
	const flow = `<flowRoot id="flowRoot1"><flowRegion><rect id="rect2" width="9" height="9"/></flowRegion><flowPara>Hello</flowPara></flowRoot>`
	const mesh = `<defs><meshgradient id="m1" x="0" y="0"><meshrow><meshpatch><stop path="c 1,0 1,0 1,0" stop-color="red"/></meshpatch></meshrow></meshgradient></defs>`
	got := run(`<svg xmlns="http://www.w3.org/2000/svg">` + mesh + flow + `<rect fill="url(#m1)" width="5" height="5"/><text>kept</text></svg>`)
	for _, gone := range []string{"flowRoot", "flowPara", "meshgradient", "meshpatch"} {
		if strings.Contains(got, gone) {
			t.Errorf("%s kept: %s", gone, got)
		}
	}
	if !strings.Contains(got, `fill="url(#m1)"`) || !strings.Contains(got, "<text>kept</text>") {
		t.Errorf("rendered content changed: %s", got)
	}

	for name, in := range map[string]string{
		"script":          `<svg xmlns="http://www.w3.org/2000/svg">` + mesh + `<script>polyfill()</script></svg>`,
		"used flow child": `<svg xmlns="http://www.w3.org/2000/svg">` + flow + `<use href="#rect2"/></svg>`,
	} {
		if got := run(in); got != in {
			t.Errorf("%s: changed:\n%s\n%s", name, in, got)
		}
	}
}
