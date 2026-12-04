// Package silk shrinks SVG documents by rewriting path geometry and
// structure, in pure Go. The output renders identically to the input: any
// construct that cannot be optimized provably safely is emitted unchanged.
package silk

import (
	"bytes"
	"math"
	"strconv"
	"strings"

	"github.com/Gheop/silk/internal/dom"
	"github.com/Gheop/silk/internal/pass"
)

// Options controls the optimizer. The zero value is safe and conservative:
// no rounding, and at most 4 rounds to reach the byte fixed point.
type Options struct {
	// Precision is the maximum number of decimal places kept for coordinates
	// and path data. 0 means exact (no rounding). Rounding is the single
	// biggest lever and the main fidelity risk, so it is opt-in and bounded.
	Precision int

	// TransformPrecision overrides Precision for transform matrices when > 0
	// (matrices tolerate more rounding than geometry visible at 1:1).
	TransformPrecision int

	// The pipeline always reruns until its output stops changing (that
	// byte fixed point is what makes the result idempotent), up to 4
	// rounds. Multipass raises the bound to MaxPasses (default 8, capped at
	// 64) so documents that keep shrinking get the extra rounds.
	Multipass bool
	MaxPasses int

	// RemoveGeneratedIDs drops the ids an editor numbered (path1234,
	// g5678-3, XMLID_12_) when nothing in the document references them.
	// Named ids stay. Leave it off when another file or a page may still
	// link to such an id (sprite.svg#path1234).
	RemoveGeneratedIDs bool

	// RemoveUnusedIDs also drops named ids (icon-home, logo) that nothing
	// in the document references, like svgo. Turn it on only when no other
	// file or page links into the SVG (sprite.svg#icon-home). Off by
	// default.
	RemoveUnusedIDs bool

	// LooseRounding lets a coordinate drop its last decimal when the error
	// stays under 0.9 unit of that decimal, like svgo's default rounding,
	// instead of the half unit of plain rounding. Smaller path data, about
	// twice the geometric error. Arcs, tiny segments and closing points
	// keep plain rounding. Off by default.
	LooseRounding bool

	// RemoveEditorOnly deletes content that only an editor draws: Inkscape
	// flowed text (flowRoot) and mesh gradients. Browsers, resvg and librsvg
	// render none of it, so the output looks the same there; reopened in
	// Inkscape, the file loses that text and those gradients. Off by
	// default.
	RemoveEditorOnly bool

	// KeepUnusedCSS keeps the style rules that no element of the document
	// can match. By default they go: every selector of the rule needs a
	// class or an id that no element carries. It also keeps the color and
	// text properties that nothing in the document reads, since the page's
	// CSS may (fill:currentColor, stroke-width:.1em). Turn it on when the
	// SVG is inlined into an HTML page that may style it.
	KeepUnusedCSS bool

	// KeepRasterImages leaves PNG and JPEG images embedded as data URIs as
	// written. By default they are recompressed without changing a decoded
	// pixel, which costs time on image-heavy files: 0.28 s of 0.34 s on an
	// infographic carrying nine PNGs.
	KeepRasterImages bool
}

// DefaultOptions returns the recommended configuration.
func DefaultOptions() Options {
	return Options{Precision: 3, Multipass: true, RemoveGeneratedIDs: true}
}

// Optimize returns a size-optimized SVG.
//
// Guarantees:
//   - Visually lossless: the result renders identically to the input within
//     the configured precision tolerance.
//   - Deterministic: identical (svg, opts) always yields byte-identical
//     output for a given Go version. Embedded PNG images go through
//     compress/flate, whose output may change between Go releases.
//   - Idempotent: Optimize(Optimize(x)) == Optimize(x), byte for byte.
//   - Total: never panics, never loops forever, even on hostile input.
//
// On unparseable input it returns (nil, error) so the caller can fall back
// to its own minifier.
func Optimize(svg []byte, opts Options) ([]byte, error) {
	// Idempotence requires a byte fixed point: some decisions (shorthand
	// eligibility, merge safety) are threshold-sensitive and could otherwise
	// flip when re-run on their own output. The pipeline reruns until the
	// bytes stabilize; Multipass only raises how many shrinking iterations
	// are allowed before that point.
	bound := 4
	if opts.Multipass {
		bound = 8
		if opts.MaxPasses > 0 {
			// A round may grow before the next shrinks again; the loop is
			// bounded by this cap whatever the caller asks for.
			bound = min(opts.MaxPasses, 64)
		}
	}
	cache := pass.NewPathCache()
	cache.LooseRounding = opts.LooseRounding
	out, err := optimizeOnce(svg, opts, cache)
	if err != nil {
		return nil, err
	}
	for range bound {
		next, err := optimizeOnce(out, opts, cache)
		if err != nil {
			break
		}
		if bytes.Equal(next, out) {
			if len(out) >= len(svg) {
				return clone(svg), nil
			}
			return out, nil
		}
		out = next
	}
	// No fixed point within the bound: the input is the only answer that is
	// both safe and idempotent.
	return clone(svg), nil
}

func optimizeOnce(svg []byte, opts Options, cache *pass.PathCache) ([]byte, error) {
	doc, err := dom.Parse(svg)
	if err != nil {
		return nil, err
	}
	refs := pass.Analyze(doc)
	refs.PageCSS = opts.KeepUnusedCSS
	prec := pathPrecision(opts, doc)
	if !opts.KeepUnusedCSS {
		pass.PruneStyles(doc, refs)
	}
	if opts.RemoveEditorOnly {
		pass.RemoveEditorOnly(doc, refs)
	}
	pass.Cleanup(doc, refs)
	if opts.RemoveGeneratedIDs || opts.RemoveUnusedIDs {
		pass.RemoveGeneratedIDs(doc, refs, opts.RemoveUnusedIDs)
	}
	if !opts.KeepRasterImages {
		pass.OptimizeImages(doc, cache)
	}
	pass.OptimizePresentation(doc, refs, prec)
	pass.DropRepeatedTextPositions(doc, refs)
	pass.ShareGradientStops(doc, refs)
	pass.CollapseGroups(doc, refs)
	pass.ConvertTransforms(doc, transformPrecision(opts))
	pass.ConvertShapes(doc, refs)
	pass.PrewarmPaths(doc, refs, prec, cache)
	pass.FoldTranslates(doc, refs, prec, cache)
	pass.MergePaths(doc, refs, prec, cache)
	pass.ShareGroupAttrs(doc, refs)
	pass.OptimizePaths(doc, refs, prec, cache)
	return dom.Serialize(doc), nil
}

// pathPrecision maps the public contract (0 = exact) onto the internal one
// (negative = exact). Documents whose root viewBox spans only a few units
// (drawings exported in physical units: a CorelDRAW trace lives in 2×3
// inches) get extra decimals: the requested count is meant for the usual
// hundreds-of-units canvas, and on a two-unit canvas the same tolerance is
// a visible fraction of the whole image.
func pathPrecision(opts Options, doc *dom.Node) int {
	if opts.Precision <= 0 {
		return -1
	}
	p := opts.Precision
	if s := docScale(doc); s > 0 && s < 10 {
		if need := int(math.Ceil(5.4 - math.Log10(s))); need > p {
			p = min(need, 8)
		}
	}
	return p
}

// docScale returns the larger dimension of the root svg viewBox, falling
// back to unitless (or px) width/height; 0 when unknown.
func docScale(doc *dom.Node) float64 {
	var root *dom.Node
	for _, c := range doc.Children {
		if c.Kind == dom.KindElement {
			name := c.Name
			if i := strings.IndexByte(name, ':'); i >= 0 {
				name = name[i+1:]
			}
			if name == "svg" {
				root = c
			}
			break
		}
	}
	if root == nil {
		return 0
	}
	if vb, ok := root.AttrValue("viewBox"); ok {
		f := strings.FieldsFunc(vb, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' })
		if len(f) == 4 {
			w, err1 := strconv.ParseFloat(f[2], 64)
			h, err2 := strconv.ParseFloat(f[3], 64)
			if err1 == nil && err2 == nil {
				return max(math.Abs(w), math.Abs(h))
			}
		}
		return 0
	}
	dim := 0.0
	for _, name := range [...]string{"width", "height"} {
		v, ok := root.AttrValue(name)
		if !ok {
			continue
		}
		v = strings.TrimSuffix(strings.TrimSpace(v), "px")
		if x, err := strconv.ParseFloat(v, 64); err == nil {
			dim = max(dim, math.Abs(x))
		}
	}
	return dim
}

// transformPrecision only ever rounds transforms when explicitly asked to.
// Rounding a group translation shifts entire subtrees coherently, which
// sub-pixel patterns (fine hatching) turn into visible moiré; unlike path
// coordinates there is no content-local way to bound that effect.
func transformPrecision(opts Options) int {
	if opts.TransformPrecision > 0 {
		return opts.TransformPrecision
	}
	return -1
}

func clone(b []byte) []byte {
	return append([]byte(nil), b...)
}
