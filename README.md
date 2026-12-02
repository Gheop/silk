# silk

`silk` makes SVG files smaller without changing what they look like. It
rewrites path geometry and document structure in pure Go — no cgo, no Node
toolchain — and any construct it cannot prove safe to rewrite is emitted
byte-for-byte unchanged. It is built for services that optimize
user-supplied SVGs in-process, where a visual change, a panic, or a
multi-second subprocess per file is not an option.

[![ci](https://github.com/Gheop/silk/actions/workflows/ci.yml/badge.svg)](https://github.com/Gheop/silk/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/Gheop/silk.svg)](https://pkg.go.dev/github.com/Gheop/silk)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

## Quick start

Run the container image. It reads an SVG on stdin and writes the optimized
SVG to stdout:

```
docker run -i ghcr.io/gheop/silk < input.svg > output.svg
```

Or call the library from Go:

```go
out, err := silk.Optimize(svgBytes, silk.DefaultOptions())
if err != nil {
    // input was not parseable XML; fall back to your own minifier
}
```

## Installation

silk needs Go 1.26 or later.

### Go module

Add the library to your project:

```
go get github.com/Gheop/silk
```

### CLI

Install the command:

```
go install github.com/Gheop/silk/cmd/silk@latest
```

You can also run it without installation:

```
go run github.com/Gheop/silk/cmd/silk@latest input.svg > output.svg
```

### Container image

The image is published to two registries. Each release tag `vX.Y.Z`
publishes `X.Y.Z` and updates `latest`:

```
docker pull ghcr.io/gheop/silk:0.7.1
docker pull registry.gitlab.com/gheop/silk:0.7.1
```

The image is built from `scratch` and contains only the static binary.

### From source

```
git clone https://github.com/Gheop/silk
cd silk
go build ./cmd/silk
```

## Usage

### Library

Call `Optimize` with the SVG bytes and the options:

```go
out, err := silk.Optimize(svgBytes, silk.DefaultOptions())
```

On success, `out` holds the optimized document. On unparseable input, the
function returns `(nil, error)`. The input bytes are never modified.

### CLI

The command reads one file, or stdin when you give no file. It writes the
result to stdout:

```
silk input.svg > output.svg
silk < input.svg > output.svg
silk -precision 2 input.svg > output.svg
```

### Container

The container reads stdin and writes stdout. Pass CLI flags after the
image name:

```
docker run -i ghcr.io/gheop/silk:0.7.1 -precision 2 < input.svg > output.svg
```

## Configuration

### Library options

```go
out, err := silk.Optimize(svgBytes, silk.Options{Precision: 3, Multipass: true})
```

| Field | Type | Zero value means | Description |
|---|---|---|---|
| `Precision` | `int` | exact, no rounding | Maximum number of decimal places kept for coordinates and path data. Rounding is the biggest size lever and the main fidelity risk, so it is opt-in and bounded. |
| `TransformPrecision` | `int` | transforms stay exact | Rounds transform translation components when > 0. By default transforms are only rewritten losslessly: rounding a group translation shifts whole subtrees coherently, which sub-pixel patterns turn into visible moiré. |
| `Multipass` | `bool` | at most 4 rounds | The pipeline always reruns until its output stops changing (that byte fixed point is what makes the result idempotent), up to 4 rounds. `Multipass` raises the bound to `MaxPasses`. |
| `MaxPasses` | `int` | 8 when `Multipass` is set | Upper bound on rounds, capped at 64. |

`DefaultOptions()` returns `{Precision: 3, Multipass: true}`. The zero
value of `Options` is safe and conservative: exact numbers, no rounding,
at most 4 rounds.

### CLI flags

| Flag | Default | Description |
|---|---|---|
| `-precision N` | `3` | Decimal places kept for coordinates; `0` keeps exact values. |
| `-transform-precision N` | `0` | Decimal places for transform translations; `0` keeps exact values. |
| `-single-pass` | off | Allow at most 4 rounds to reach a stable output instead of 8. |

### Environment variables

| Variable | Used by | Description |
|---|---|---|
| `SILK_CORPUS` | tests only | Path to a directory of SVG files for the fidelity and round-trip test suites. Defaults to `testdata/corpus`, the committed 158-file subset of the W3C and resvg test suites. The library and CLI read no environment variables. |

## What it does

Path data (`d` attributes): shortest-form numbers, minimal separators,
absolute↔relative per command, shorthands (`H`/`V`/`S`/`T`, implicit
repeats), flat curves rewritten as lines (control points inside the
tolerance tube of the chord), collinear line runs folded, runs of cubics
tracing a common circle rewritten as arcs, elevated quadratics demoted to
`Q`/`T`, removal of no-op segments and empty subpaths when provably
invisible, precision rounding with drift-free error tracking (every delta
is taken against the emitted point). Basic shapes (`line`, sharp `rect`,
`polyline`, `polygon`) re-encode as paths when no stylesheet or script
could address them by type, which also lets adjacent identical ones merge.

Structure: comment/metadata/editor-namespace removal (Inkscape, Illustrator,
Sketch, …), unreferenced definitions inside `<defs>`, insignificant
whitespace (between elements and inside tags, including between structural
elements under `xml:space="preserve"` — it only governs text), empty
containers, group collapsing, transform-list flattening, merging of adjacent
paths with identical attributes and provably disjoint geometry, namespace
declarations that are redundant (re-declared in scope) or unused, and inert
attributes (`version`, zero viewport offsets, `xml:space` that provably
cannot change text rendering). Embedded font glyph outlines get the same
shortest-form re-encoding as visible paths.

Styling: inline `style` becomes presentation attributes when no stylesheet
could outrank them, declarations set to their initial value drop (with
inheritance analysis), colors take their shortest spelling, numeric
attributes (shape geometry, `points`, opacities, stroke metrics) round to
the configured precision, and `<style>` sheets lose their indentation (never
touched when they carry strings or escapes).

A reference graph (ids targeted by `url(#…)`, `href`, `aria-*`, stylesheet
text) marks everything referenced as untouchable. A `<style>` element
disables structural element removal and merging entirely — selectors are not
resolved, so anything they might match is preserved.

Out of scope: sanitization (scripts, event handlers, external references are
not removed — run a sanitizer first), rasterization, SVG generation, and
animation.

## Guarantees

- **Visually lossless.** The result renders identically to the input within
  the configured precision tolerance, verified pixel-by-pixel over a corpus
  of 100 real-world files. Fidelity-sensitive spots automatically keep more
  precision than asked: tiny segments whose direction stroke joins amplify,
  near-degenerate arcs, almost-closed subpaths; segment removal stays off
  under filters, whose regions sample the geometry.
- **Deterministic.** Identical `(svg, opts)` yields byte-identical output.
- **Idempotent.** `Optimize(Optimize(x)) == Optimize(x)`, byte for byte. The
  pipeline runs to a byte fixed point; if none is reached the input is
  returned unchanged.
- **Total.** Never panics, never loops forever, bounded memory — including
  on malformed, hostile, or truncated input (fuzzed, with a fuzz smoke run
  on every CI push). On unparseable input it returns `(nil, error)` so the
  caller can fall back.

## Benchmark

Corpus: 100 real-world SVGs (scans, line art, illustrations, diagrams,
icons), compared against `svgo` (via `npx svgo`, default settings). Size is
percent of input after optimization, lower is better.

| File | Input | silk | svgo |
|---|---:|---:|---:|
| 2024-08-17…ReconstHisto-d.svg | 1.6 MiB | **31.2 %** | 43.4 % |
| OSSMS-Vaivre.svg | 5.3 MiB | **36.0 %** | 50.6 % |
| SFI.svg | 2.3 MiB | 56.4 % | **52.9 %** |
| Coloriage-TDF-Citadelle.svg | 514 KiB | **32.9 %** | 47.3 % |
| Ruler_illustration.svg | 52 KiB | **37.2 %** | 37.7 % |
| CrystalTreeofLife_SVG.svg | 592 KiB | 11.9 % | **11.0 %** |
| Jade_dragon.svg | 211 KiB | 40.4 % | **33.6 %** |
| Feedback_Punkteabfrage.svg | 611 KiB | 27.8 % | **27.1 %** |
| Lo-Fi_House_Vinyl_Cover.svg | 2.1 MiB | 34.2 % | 34.2 % |
| Le_Fritkot_BW.svg | 304 KiB | 65.2 % | **53.6 %** |
| Fuehrung.svg | 333 KiB | **55.0 %** | fails to parse |
| **Whole corpus (100 files)** | 42.3 MiB | **64.6 %** | 65.6 % |
| **Median ratio** | | 60.0 % | **57.0 %** |

Fidelity, measured with the bundled resvg pixel harness on the same corpus:
silk passes all 100 files. svgo fails 9 of them — one does not parse (DTD
entity limits), one loses its entire background (a dark textured infographic
comes back white, 73 % of pixels wrong), and seven exceed the pixel
tolerance, mostly dashed and hairline line art.

Speed, same machine (silk v0.7.2, svgo 4.1.0 on Node 26): silk optimizes
the 90-file `formats` subset in about 1.7 s in-process (Go API) against
about 23.5 s for svgo (Node API, startup excluded), about 14× faster. CLI
to CLI, one process per file, it is 2.2 s against 77 s (svgo's own binary;
through `npx` every call costs more); Node's startup dominates on small
files (2 ms against 266 ms for a 6 KiB file). svgo runs single-pass by
default, silk multipass, so the gap is measured against silk doing more
work.

### Where the remaining median gap comes from

svgo's per-file median edge (1.3 points) is concentrated in passes silk
rejects deliberately, plus one honest remainder:

- **id renaming and removal.** svgo renames every id (`#petal` → `#a`) and
  deletes unreferenced ones. On files that reference an id repeatedly this
  is worth 10+ points — and it breaks every external consumer of the file
  (`sprite.svg#icon`, CSS `url(file.svg#filter)`). silk treats ids as
  public API.
- **Deleting content it does not recognize.** svgo drops legacy or foreign
  elements outright (Inkscape `<flowRoot>` text, mesh gradient internals).
  When that content is invisible to the renderer the bytes are free; when
  it is not, you get the wiped background above. silk only removes what is
  provably inert.
- **Merging overlapping paths.** svgo merges same-styled paths whose
  geometry overlaps; with fill rules and opacity in play that reorders and
  double-paints. silk merges only provably disjoint geometry.
- **The honest remainder: curve rewriting depth.** svgo still converts more
  curve shapes than silk (ellipse-fitting arcs, aggressive shorthand use at
  the tolerance boundary). silk closed most of this in v0.4.0 — circular
  cubic runs become arcs, elevated quadratics demote — and keeps the rest
  conservative because that margin is exactly where svgo's twelve
  tolerance failures live (dash phase drift, flattened hairlines).

Speed per file, CLI including process startup: the 6 KiB file in ~2 ms,
the 1.5 MiB single-path scans in ~70 ms, the 5.3 MiB corpus outlier in
~240 ms (in-process, a small icon takes ~18 µs). The `svgo` CLI needs
0.27-1.8 s for the same three files — 7-120× slower for a service invoking
it per image.

To reproduce, run `scripts/bench.sh CORPUS_DIR` — it builds the CLI,
runs silk and svgo on every `.svg` under `CORPUS_DIR`, and prints
per-file sizes, timings, totals, and medians. svgo is taken from `$SVGO`,
else from `PATH`, else run through `npx`; `npx` adds about a second per
file, so give it a local binary for the timings
(`SVGO=/path/to/svgo scripts/bench.sh CORPUS_DIR`).

## Development and tests

Correctness is proven by rendering: the test suite renders original and
optimized documents with [resvg] at 512 px and compares pixels, composited
over black and over white so that only differences some background could
display are counted. At most
0.2 % of pixels may differ by more than 8/255 per channel, and at most
0.02 % by more than 64/255; when not a single pixel exceeds 64/255, up to
0.5 % may carry the smaller anti-aliasing shifts. Any corpus file beyond
that fails the suite.

A headless Chrome gives a second opinion on `testdata/semantic`, a small
corpus built around behaviours where a browser and resvg disagree or that
resvg does not exercise: markers on basic shapes, a `<g>` inside
`<clipPath>`, CSS `clip-path: inset()`, threshold properties such as
`stroke-miterlimit`, nested viewports. Each file is checked with both
renderers; the browser is the reference. The browser pass keeps the same
strong-pixel gate and allows more sub-64/255 shifts, because Skia
anti-aliases a stroked `<rect>` and the same shape as a `<path>`
differently along the whole perimeter. A nightly workflow runs the browser
over the whole committed corpus. Behaviours no rasterizer can show
(animations, scripts, sprite sheets, titles) are covered by unit tests on
the passes instead.

```
# resvg must be on PATH; Chrome or Chromium is picked up when present
# (tests skip cleanly without either, SILK_CHROME overrides the lookup)
go test ./...
```

The corpus is not distributed with the repository. Point the fidelity and
round-trip suites at any directory of SVG files:

```
SILK_CORPUS=/path/to/svgs go test ./...
```

Without a corpus, the corpus-driven tests skip and the unit tests still
run.

Fuzzing: `go test -fuzz=FuzzOptimize .` exercises the whole optimizer;
`go test -fuzz=FuzzParse ./internal/path/` exercises the path grammar. CI
(GitHub Actions) runs `gofmt`, `go vet`, the test suite with both
renderers, the race detector and a 20-second fuzz smoke on every push; a
`v*` tag also runs the suite on GitLab and publishes the container images
to both registries.

[resvg]: https://github.com/linebender/resvg

## Used by

silk is the SVG stage of [patu.dev](https://patu.dev), an asset compression
API: POST a raw file, get the optimized bytes back. The benchmark corpus
above is drawn from its real-world workload.

## Contributing

Open an issue before a large change; the safety guarantees constrain which
optimizations are acceptable, and it is cheaper to discuss the gate first.
Before you send a pull request, run `gofmt`, `go vet ./...`, and
`go test ./...` — CI enforces all three.

The reference corpus is not public, but any directory of real-world SVG
files works. [Wikimedia Commons](https://commons.wikimedia.org/wiki/Category:SVG_files)
hosts millions of freely licensed SVGs across every authoring tool and
style; download a mixed sample (maps, line art, diagrams, icons) and point
the suite at it:

```
SILK_CORPUS=/path/to/your/svgs go test ./...
```

## License

MIT — see [LICENSE](LICENSE).

## Changelog

### v0.7.2 — Half the memory, faster on small files, byte-identical output (2026-12-02)

- Performance only, output byte-identical on the reference corpus and on
  the 17,001-file stress corpus.
- Memory allocated per pass over the 100-file corpus halved (2.50 →
  1.17 GB): the path number arenas grow with the path instead of jumping
  to 32 KiB blocks, line merging and arc conversion no longer copy paths
  they leave unchanged, and start-tag attributes are collected once.
- Presentation attributes: each element walks its own attributes instead
  of every known property.
- Wall time: −24 % on a small icon, −20 % on many-path files, −11 % on the
  100-file corpus; large single paths unchanged.
- The CI allocation budget is tightened to the new figures.
- README: speed comparison against svgo re-measured.

### v0.7.1 — Faster path emission, byte-identical output (2026-09-25)

- Performance only, output byte-identical on the reference corpus and on
  a 17,008-file stress corpus: each path argument is rounded once per
  command, and the winning encoding is written straight from that
  rounding instead of being rounded again to emit it and to track it.
  −6.9 % instructions; wall time −8.3 % on a 1.5 MiB path and −4.7 % on
  the 100-file corpus.
- The arc conversion code is split into small functions (no behaviour
  change), and its per-run buffer is reused.

### v0.7.0 — Rendering guards from a full audit, hostile-input bounds, browser fidelity check (2026-09-25)

- Fixed: merging two paths dropped the absorbed path's children
  (`<title>`, `<desc>`, animations) and extended an animation over the
  merged geometry. Paths with children are no longer merged.
- Fixed: a `<g>` inside `<clipPath>` was unwrapped; browsers ignore a
  group there, so an empty clip became a visible one.
- Fixed: a `<rect>` under `marker-*` properties was converted to a path,
  which made browsers draw the markers on it.
- Fixed: `clip-path`, `mask` and `filter` in CSS syntax (`inset()`,
  `blur()`...) no longer allow a merge; they resolve against the element's
  own box like `url()` references do. Same for `vector-effect`.
- Fixed: unreferenced `<symbol>` elements were deleted from `<defs>`; a
  sprite sheet is addressed from other documents, so they now stay.
- Fixed: SMIL animations are part of the safety analysis: animated
  `href`/`values` count as id references, an animated stroke keeps
  zero-length segments, animated markers and dashes pin precision, and
  inherited defaults survive under an animated ancestor.
- Fixed: a `<script>` element or an event handler attribute now freezes
  every structural pass (defs pruning, group collapsing, path merging,
  style-to-attribute rewriting), like a stylesheet does.
- Fixed: `stroke-miterlimit` is reformatted exactly (it is a threshold:
  1.9996 rounded to 2 turned a bevel into a miter spike), and a negative
  dash entry written with commas is detected like one written with spaces.
- Fixed: stop offsets, gradient and pattern geometry in bounding-box units
  and `gradientTransform` translations are kept exact; a rounding there
  scaled with the painted element.
- Fixed: nested `<svg>` viewports with a viewBox and inline CSS transforms
  now raise coordinate precision like `transform` attributes do; group
  attributes are no longer pushed onto a nested viewport.
- Fixed: a smooth curve kept after a converted arc run could reflect the
  wrong control point; coordinates beyond 1e15 are rejected instead of
  overflowing to `+Inf` in the output; an overflowing transform matrix is
  left as authored.
- Fixed: `&#10;`, `&#9;` and `&#13;` in attribute values survive
  re-serialization; a processing instruction closed like an element is a
  parse error instead of vanishing.
- Hostile input: entity expansion is bounded (156 KiB of input took 4.6 GB
  of memory), unwrapping thousands of sibling groups is linear (50 000
  groups: 11 s → 0.6 s), arc conversion is skipped on stroked paths where
  it could never succeed (a 5 000-cubic stroked circle: 18 s → 0.03 s),
  and long collinear runs fold in linear time (100 000 vertices: 25 s →
  50 ms). `MaxPasses` is capped at 64.
- Testing: a headless Chrome renders `testdata/semantic` alongside resvg
  (it catches the marker, clipPath and `inset()` cases resvg cannot), the
  race detector runs in CI, and the allocation budget is measured on the
  committed corpus whatever `SILK_CORPUS` points at.
- Minimum Go is 1.26; the container image runs unprivileged; `-h` exits 0.
- Output on the reference corpus grows by 0.08 % from the refused merges
  and the exact gradient geometry.

### v0.6.2 — Faster number handling, byte-identical output (2026-09-25)

- Performance only, output byte-identical on the whole reference corpus:
  path numbers with a mantissa below 2^53 are parsed in one scan, the
  encoding-candidate search prunes on a tighter exact lower bound,
  attribute values are escaped by runs, start tags are rescanned only in
  the gaps between attributes, and decimal formatting rounds once and
  emits two digits per division. −17 % instructions on the corpus,
  −19 % wall time on a 1.5 MiB path, −10 % on icons, −6.5 % on the
  100-file corpus.
- README: speed comparison against svgo (about 10× in-process, 14× CLI
  to CLI on the reference corpus).

### v0.6.1 — Fewer allocations, fidelity gate in CI, hardened tooling (2026-09-06)

- Performance, with byte-identical output on the whole corpus: merge
  candidates are no longer re-parsed before the cheap rejections, the
  collinear-merge pass batches its allocations, and serialization
  pre-sizes its buffer. On the reference corpus: −14 % allocated bytes,
  −26 % allocations, and −12.5 % wall time on merge-heavy documents.
- The pixel-fidelity and round-trip suites now run in CI on a committed,
  redistributable 158-file corpus (W3C SVG 1.1 and resvg test suites,
  attributions in `testdata/corpus/README.md`); previously they only ran
  against a private corpus on the maintainer's machine.
- CI installs resvg from a pinned, checksum-verified release with retries,
  and tests on both the declared minimum Go (1.26) and current stable.
  An allocation budget test fails the suite on regressions.
- Fixed: the CLI exits non-zero when writing its output fails (a closed
  pipe or full disk used to yield a truncated document with exit 0); the
  command is now covered by tests.
- Fixed: the corpus round-trip test compares UTF-16 files after
  transcoding, as the format contract intends.
- `scripts/bench.sh` takes its corpus from the argument or `SILK_CORPUS`.
- Dependency: tdewolff/parse v2.8.16. The arc machinery moved to its own
  file; no behavior change.

### v0.6.0 — UTF-16 input, differential render fuzzing, scale-aware precision (2026-08-12)

- New: UTF-16 documents (CorelDRAW exports, some Windows tools) transcode
  to UTF-8 on parse, with the prolog's encoding declaration rewritten to
  match. Several renderers refuse UTF-16 outright, so these files become
  both smaller (the transcoding alone halves them) and more portable.
- New: coordinate precision now follows the document's scale — a root
  viewBox spanning a few units (drawings exported in physical units) and
  subtrees under large cumulative transforms both get the extra decimals
  their amplification calls for.
- The corpus grew again, to 17,001 files (16 Wikimedia categories across
  8 authoring toolchains, plus the W3C and resvg suites), and a
  differential render fuzzer now generates adversarial documents and
  pixel-compares them after optimization. Eight fixes came out of it:
- Fixed: a family of rounding-residual corruptions — the consumer derives
  curve tangents, join angles, auto-oriented marker rotations and dash
  phase from vertices as emitted, and a vertex's rounding residual could
  dominate any of those when the direction-carrying vector was tiny.
  Every endpoint (buffered movetos included) now rounds finely enough for
  the residual to vanish against the next command's first vector.
- Fixed: paths carrying markers keep exact coordinates (no finite
  precision bounds an auto-oriented marker's rotation), and dashed paths
  keep two extra decimals (phase error accumulates along the stroke).
- Fixed: a negative stroke-dasharray value — even `-0` — invalidates the
  list and the stroke renders solid; normalizing the sign away would have
  turned the dashes on.
- Fixed: zero-length segments and degenerate control handles survive
  rounding intact on strokable paths; the elevated-quadratic demotion is
  restricted to provably unstroked geometry (renderers tessellate
  quadratics and cubics differently at large sizes).
- Benchmark on the 100-file corpus: 64.6 % of input in total (svgo:
  65.6 %), per-file median 60.0 % (svgo: 57.0 %) — about a point of
  median paid for the marker, dash and transform-scale guarantees.

### v0.5.0 — Sixteen rendering fixes from a 7,648-file stress campaign (2026-08-12)

- The test corpus grew from 100 to 7,648 files: 5,384 real-world SVGs from
  Wikimedia Commons plus the W3C SVG 1.1 and resvg test suites. Every
  fidelity failure was root-caused; silk now passes the pixel gate on
  99.4 % of the corpus with not a single strongly-differing file left
  (the remainder is sub-tolerance anti-aliasing drift).
- Fixed: direct children of `<switch>` are no longer unwrapped, removed or
  merged — only the first eligible child renders, so the child list is
  semantic. Illustrator's switch+foreignObject pattern lost up to 97 % of
  its pixels.
- Fixed: paths carrying markers no longer merge; marker-start/end render
  at the ends of the whole path, so joining deleted arrowheads at the seam.
- Fixed: nearly closed elliptical arcs (tiny chord, large-arc flag) now
  keep their exact chord — rounding rotated the whole figure by up to
  hundreds of times the tolerance. Generated arcs are validated against
  the renderer's centre reconstruction, closing the same instability for
  circles emitted as half-turn arc pairs.
- Fixed: `stroke-width` is never rounded (miter joins at needle-sharp
  corners amplify a width error without bound), and the kappa-tolerance
  arc conversion is restricted to provably unstroked geometry.
- Fixed: several style-rewriting precedence errors — an initial-value
  declaration shadowing a different-valued attribute or stylesheet rule is
  kept; `marker`/`font` longhands stay beside their CSS-only shorthand;
  non-lowercase property spellings are left untouched.
- Fixed: XML comments inside `<style>` are kept (some renderers discard
  the whole sheet when present, so removing them activated dead rules),
  non-ASCII ids referenced from stylesheets are no longer truncated, and
  unreferenced `<defs>` entries survive when a stylesheet exists — used
  content matches structural selectors in its original tree position.
- Fixed: a DTD internal subset pins namespace declarations (entity text
  can use any prefix), shape-to-path conversion preserves the namespace
  prefix, group transforms stay off `transform-origin` carriers,
  `xml:space` survives on `<tref>`, smooth-shorthand reflection breaks at
  movetos, and zero-length control handles survive rounding.
- The fidelity harness now measures pixels composited over extreme
  backgrounds, so alpha-edge artifacts no longer count as differences no
  background could display. Under this fairer metric svgo fails 9 of the
  100 benchmark files (measured 14 under the old one).
- Output sizes are unchanged: 64.4 % of input in total, 58.6 % median.

### v0.4.0 — Arc and quadratic conversion, shape-to-path, corpus doubled (2026-07-03)

- New: runs of cubic curves tracing a common circle become endpoint arcs
  (with the radius snapped to the round number the drawing meant), and
  cubics that are elevated quadratics demote to `Q`/`T` — the biggest
  remaining svgo levers, implemented under the pixel-fidelity gate.
- New: `line`, sharp-cornered `rect`, `polyline` and `polygon` re-encode as
  paths when no stylesheet or script could address them by type; adjacent
  identical shapes then merge (a 941-line ruler drops from 97 % to 37 %).
- New: fill-only paths skip the tiny-segment precision escalation that
  protects stroke joins — a 2.3 MiB fill-heavy trace drops 14 points.
- Fixed: attribute number lists were minified with path-style separator
  elision, which CSS reads as one malformed token (`stroke-dasharray`
  silently disabled, dashed lines rendering solid).
- Fixed: `stroke-dasharray` values are no longer rounded — a period error
  accumulates by the repeat count along the stroke and shifts far dashes.
- Fixed: arcs near the degenerate half-turn now reproduce the exact input
  chord; rounding either endpoint moved such arcs without bound (visible
  on Inkscape ellipses exported as two half-turn arcs).
- Fixed: the last point before a closepath no longer leaks raw float64
  text (up to 20 decimals) in rare configurations.
- The corpus doubled to 100 files (42.3 MiB): silk 64.3 % of input vs svgo
  65.6 %; per-file median 58.3 % vs 57.0 %. Fidelity: silk passes 100/100,
  svgo fails 14 (one parse failure, one wiped background, twelve over
  pixel tolerance).

### v0.3.0 — Namespace and xml:space cleanup, glyph outlines, close-vector encoding (2026-07-03)

- Fixed: the last point before a closepath was emitted with full float64
  precision when the closing vector was small (up to 20 decimals per
  number); it now takes the fewest decimals that still pin the closing
  direction. Line-art outputs shrink up to 5 %.
- New: whitespace between structural elements is removed under
  `xml:space="preserve"` too — the attribute only governs text content.
  The attribute itself drops when the text it covers renders identically
  either way, along with `version`, zero viewport offsets, redundant
  re-declared namespaces, and namespace prefixes nothing uses.
- New: embedded SVG font glyphs (`<glyph>`, `<missing-glyph>`) get the same
  shortest-form path re-encoding as visible paths.
- New: `<style>` sheet indentation collapses when provably safe (no strings,
  escapes, or markup in the sheet).
- Whole corpus drops from 63.6 % to 62.6 % of input; median from 64.3 % to
  60.7 %. Illustrator-generated files gain the most (Pictomago -23 pts,
  Fuehrung -10 pts, Feedback -5 pts).
- Slightly faster on big files (~10 % on the 1.5 MiB scans) — less
  whitespace and shorter numbers to carry through the pipeline.

### v0.2.0 — Styling passes, curve straightening, big speedups (2026-07-02)

- New: inline styles convert to presentation attributes, default-valued
  declarations drop, colors shorten, numeric attributes round.
- New: flat curves become lines and collinear line runs fold, within the
  same tolerance budget as coordinate rounding.
- New: unreferenced `<defs>` entries and editor blobs behind DTD entities
  (Illustrator `<i:pgf>`) are now found and removed.
- Whole-corpus output is now smaller than svgo's total (63.6 % vs 64.6 % of
  input); median gap narrowed to ~4.6 points with fidelity svgo does not
  match.
- 2-4× faster: allocation churn cut ~7×, losing encoding candidates are
  costed arithmetically instead of being formatted, merge decisions reuse
  cached geometry.
- CI on GitHub Actions and GitLab, and a container image published to both
  registries.

### v0.1.0 — Initial release (2026-07-02)

- Path-data optimizer: shortest encodings, drift-free rounding, automatic
  extra precision where rounding is visually amplified.
- Structural passes: cleanup, group collapsing, transform flattening,
  adjacent-path merging, all gated by a reference-safety graph.
- Pixel-fidelity test harness (resvg) and 50-file corpus gate.
- Guarantees: deterministic, idempotent, total; unparseable input reports an
  error instead of risking the document.

## README changelog

| Version | Date       | Changes                                                       |
|---------|------------|---------------------------------------------------------------|
| 1.0.1   | 2026-12-02 | Document how the bench script picks its svgo binary           |
| 1.0.0   | 2026-12-02 | Start the README changelog, re-measure the svgo speed figures |
