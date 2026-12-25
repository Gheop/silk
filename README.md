# silk

silk makes SVG files smaller without changing a single visible pixel, and
it is fast enough to run on every upload. It is a pure Go library and CLI:
a small icon takes about 18 µs in-process, a 5 MiB drawing a quarter of a
second, with no Node runtime and no cgo. Anything it cannot prove safe to
rewrite stays byte-for-byte as written.

[![ci](https://github.com/Gheop/silk/actions/workflows/ci.yml/badge.svg)](https://github.com/Gheop/silk/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/Gheop/silk.svg)](https://pkg.go.dev/github.com/Gheop/silk)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

## At a glance

Measured on 100 real-world SVGs (42.3 MiB of scans, line art, maps,
diagrams and icons), silk v0.19.0, one machine. The times were taken with
v0.18.0; v0.19.0 runs at the same speed on this corpus.

- **Size.** Output is 56.8 % of the input in total, 51.7 % per-file median.
  svgo 4.1.0 reaches 65.6 % and 57.0 %; the best of five other optimizers,
  oxvg, 64.2 % and 55.0 % (see [Benchmark](#benchmark)).
- **Fidelity.** All 100 files pass the pixel gate described in
  [Development and tests](#development-and-tests). svgo 4.1.0 fails 9 of
  them at the same gate. Three are clear failures: one file it refuses to
  parse, and two renders that Chrome rejects too, an infographic that loses
  its background (73 % of pixels wrong) and a drawing with strongly wrong
  pixels. The other six exceed the gate's anti-aliasing budget.
- **Speed in-process.** 90 files in 2.5 s through the Go API. svgo 4.1.0
  needs 23.5 s through its Node API, startup excluded: about 9× slower.
- **Speed per process.** One CLI call per file: 3.3 s for all 100 files,
  against about 47 s for the svgo CLI, about 14× slower. Node startup alone
  costs more than silk's whole run on small files: about 2 ms against about
  180 ms.
- **Safe to embed.** Deterministic, idempotent, never panics, bounded time
  and memory on hostile input.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/speed-dark.svg">
  <img alt="Time per file, CLI including process startup, median of 15 runs. 2 KiB file: silk 2.4 ms, svgo 180 ms; 6 KiB file: silk 3.0 ms, svgo 199 ms; 192 KiB file: silk 12.8 ms, svgo 345 ms; 1.6 MiB file: silk 71.3 ms, svgo 542 ms; 5.3 MiB file: silk 238 ms, svgo 1,605 ms." src="docs/speed-light.svg" width="720">
</picture>

## Quick start

Run the container image. It reads an SVG on stdin and writes the result on
stdout:

```
docker run -i ghcr.io/gheop/silk < input.svg > output.svg
```

Or call the library from Go:

```go
out, err := silk.Optimize(svgBytes, silk.DefaultOptions())
if err != nil {
    // The input is not parseable XML. Keep the original bytes.
}
```

## Installation

silk needs Go 1.26 or later.

Add the library to your module:

```
go get github.com/Gheop/silk
```

Install the CLI:

```
go install github.com/Gheop/silk/cmd/silk@latest
```

Pull the container image. Each release tag `vX.Y.Z` publishes the image tag
`X.Y.Z` and moves `latest`:

```
docker pull ghcr.io/gheop/silk:0.7.2
docker pull registry.gitlab.com/gheop/silk:0.7.2
```

The image starts from `scratch`. It contains only the static binary and
runs as an unprivileged user.

Build from source:

```
git clone https://github.com/Gheop/silk
cd silk
go build ./cmd/silk
```

## Usage

### Library

Give `Optimize` the SVG bytes and the options:

```go
out, err := silk.Optimize(svgBytes, silk.DefaultOptions())
```

On success, `out` holds the optimized document. On input that does not
parse, the function returns `(nil, error)`. The function does not modify
the input bytes.

### CLI

The command reads one file. Without a file, it reads stdin. It writes the
result to stdout:

```
silk input.svg > output.svg
silk < input.svg > output.svg
silk -precision 2 input.svg > output.svg
```

The command exits with a non-zero status when it cannot read, optimize or
write.

### Container

The container reads stdin and writes stdout. Put CLI flags after the image
name:

```
docker run -i ghcr.io/gheop/silk:0.7.2 -precision 2 < input.svg > output.svg
```

## Configuration

### Library options

```go
out, err := silk.Optimize(svgBytes, silk.Options{Precision: 3, Multipass: true})
```

| Field | Type | Zero value | Description |
|---|---|---|---|
| `Precision` | `int` | exact, no rounding | Maximum decimal places kept for coordinates and path data. Rounding is the biggest size lever, so it is opt-in and bounded. |
| `TransformPrecision` | `int` | exact | Rounds transform translations when > 0. Rounding a group translation shifts whole subtrees, which fine patterns turn into visible moiré. |
| `Multipass` | `bool` | at most 4 rounds | The pipeline reruns until its output stops changing, which makes the result idempotent. `Multipass` raises the bound to `MaxPasses`. |
| `MaxPasses` | `int` | 8 when `Multipass` is set | Upper bound on rounds, capped at 64. |
| `RemoveGeneratedIDs` | `bool` | off | Drops ids that an editor numbered (`path1234`, `g5678-3`, `XMLID_12_`) when nothing in the document references them. Named ids stay. Turn it off when another file or a page may link to such an id. |
| `RemoveUnusedIDs` | `bool` | off | Also drops named ids (`icon-home`, `logo`) that nothing in the document references, like svgo. Turn it on only when no other file or page links into the SVG (`sprite.svg#icon-home`). |
| `LooseRounding` | `bool` | off | Lets a coordinate drop its last decimal when the error stays under 0.9 unit of that decimal, like svgo's default rounding, instead of half a unit. About twice the geometric error for smaller path data. Arcs, tiny segments and closing points keep plain rounding. |
| `RemoveEditorOnly` | `bool` | off | Deletes content that only an editor draws: Inkscape flowed text (`flowRoot`) and mesh gradients. Browsers, resvg and librsvg render none of it; a file reopened in Inkscape loses that text and those gradients. |
| `KeepUnusedCSS` | `bool` | off | Keeps the style rules whose every selector needs a class or an id that no element carries, and the `color` and text properties that only the page's CSS could read. Turn it on when an HTML page that inlines the SVG may style it. Gradients with identical stops still share them, through one of the gradients and without a new id; a page rule that selects stops through the id of a gradient that gives them up (`#grad stop`) no longer matches. |
| `KeepRasterImages` | `bool` | off | Leaves PNG and JPEG images embedded as base64 data URIs as written. By default silk recompresses them without changing a decoded pixel, which costs time on image-heavy files. |

`DefaultOptions()` returns
`{Precision: 3, Multipass: true, RemoveGeneratedIDs: true}`: loose
rounding (more geometric error), editor-only removal (loses Inkscape
content) and named-id removal (breaks outside links) stay off. The zero value of `Options`
is safe: exact numbers, every id kept, and at most 4 rounds.

### CLI flags

| Flag | Default | Description |
|---|---|---|
| `-precision N` | `3` | Decimal places kept for coordinates. `0` keeps exact values. |
| `-transform-precision N` | `0` | Decimal places for transform translations. `0` keeps exact values. |
| `-single-pass` | off | Allows at most 4 rounds to reach a stable output instead of 8. |
| `-keep-ids` | off | Keeps editor-generated ids (`path1234`, `g5678`) that nothing in the document references. |
| `-remove-unused-ids` | off | Also deletes named ids that nothing in the document references. Breaks links from other files, like `sprite.svg#icon`. |
| `-loose-rounding` | off | Lets coordinates drop a decimal when the error stays under 0.9 unit of it, like svgo. |
| `-remove-editor-only` | off | Deletes content only Inkscape draws (`flowRoot` text, mesh gradients). |
| `-keep-unused-css` | off | Keeps style rules that need a class or id no element carries, and `color` and text properties for the page's CSS. |
| `-keep-raster-images` | off | Leaves embedded PNG and JPEG data as written: faster on image-heavy files, larger output. |

The library and the CLI read no environment variables.

## What it does

- **Path data.** Shortest number forms and separators, absolute or
  relative per command, shorthands (`H`, `V`, `S`, `T`, implicit repeats).
  Flat curves become lines, collinear lines fold. A path that is only
  filled lets the fill close its subpaths: a last line back to the start
  becomes `z` or goes, and a spare `z` goes. A plain `translate` on
  a path moves into its coordinates. Rounding tracks its error against
  the emitted point, so it never drifts. Under a transform that shrinks
  a subtree, coordinates keep fewer decimals, for the same error once
  scaled.
- **Shapes.** `line`, sharp `rect`, `polyline` and `polygon` become paths,
  unless a script, an animation of their geometry or a stylesheet rule on
  the element type depends on the shape. A `rect` stays a `rect` in any
  document with a stylesheet. Adjacent identical shapes then merge.
- **Structure.** Comments, metadata and editor namespaces (Inkscape,
  Illustrator, Sketch) go, with unreferenced definitions, empty containers,
  redundant groups and namespaces, and insignificant whitespace. Ids that
  an editor numbered and nothing references go too; named ids stay.
  Transform lists flatten. Gradients with the same stops share one list
  through `href`. The first `tspan` of a text drops an `x` or `y` that
  repeats the text's own, unless it sets its own `text-anchor`,
  `direction` or `writing-mode`. A run of siblings that repeat the same inherited
  attributes (fill, stroke, font) moves into a group that sets them once.
  Adjacent paths with identical attributes merge
  when about a pixel separates them: their boxes, or else the convex hulls
  of their subpaths. A stylesheet blocks this only when it could tell the
  paths apart.
- **Styling.** Inline `style` becomes presentation attributes when no
  stylesheet can outrank them. Initial values drop, colors take their
  shortest form, numeric attributes round, and `<style>` sheets lose their
  indentation. Inkscape's private `-inkscape-*` style properties go, so do
  text properties on shapes that hold no text and a `color` that no
  `currentColor` reads. `line-height` and `text-align` go when no text
  can break into lines (no `inline-size`, `shape-inside`, `white-space`
  or `foreignObject`). A style rule goes when every selector needs a class or an
  id that no element carries. An HTML page that inlines the SVG could set
  those classes or ids, or read `color` and `font-size` through
  `currentColor` and `em`; `KeepUnusedCSS` (`-keep-unused-css`) keeps such
  rules and properties.
- **Embedded images.** PNG and JPEG images inlined as base64 data URIs
  are recompressed without changing a decoded pixel. A PNG is refiltered
  and recompressed, and becomes indexed when it has at most 256 colors.
  A JPEG gets Huffman tables built for its own data, like
  `jpegtran -optimize`. Color data (gamma, ICC profiles, EXIF
  orientation) stays; text chunks, comments and XMP go. Every result is
  decoded and compared with the original before use. Interlaced PNG and
  progressive JPEG stay as written. `KeepRasterImages`
  (`-keep-raster-images`) leaves every image as written.
- **Safety first.** Everything referenced by `url(#…)`, `href`, `aria-*` or
  stylesheet text is untouchable. A script freezes the structural passes.
  So does a stylesheet for most of them; the path and shape passes read
  its rules and hold back only on the elements a rule may reach.

Out of scope: sanitization (scripts, event handlers and external
references stay; run a sanitizer first), rasterization, SVG generation and
animation.

## Guarantees

- **Visually lossless.** The result renders like the input within the
  precision tolerance. Spots where rounding is amplified (tiny segments
  under stroke joins, near-degenerate arcs, almost-closed subpaths, markers,
  dashes) automatically keep more precision; how much follows the stroke:
  a thin stroke needs one decimal less, and a tiny straight segment under
  round joins and caps needs none. The point that closes a
  stroked subpath lands on its start also in float32, as Chrome sums it.
  Under filters, segment removal stays off.
- **Deterministic.** The same `(svg, opts)` always gives the same bytes
  with a given Go version. Embedded PNG images are recompressed with Go's
  `compress/flate`, whose output can change from one Go release to the
  next: a silk built with another Go version can write different image
  bytes, with the same decoded pixels.
- **Idempotent.** `Optimize(Optimize(x)) == Optimize(x)`, byte for byte. If
  the pipeline finds no fixed point, it returns the input unchanged.
- **Total.** No panic, no endless loop, bounded memory, also on malformed,
  hostile or truncated input. Fuzzing runs in CI.

## Benchmark

The size and speed figures in [At a glance](#at-a-glance) come from
`scripts/bench.sh`. It builds the CLI, runs silk and svgo (default
settings) on every `.svg` under a directory, and prints per-file sizes,
timings, totals and medians:

```
SVGO=/path/to/svgo scripts/bench.sh CORPUS_DIR
```

The script takes svgo from `$SVGO`, else from `PATH`, else through `npx`.
`npx` adds about a second per file, so give it a local binary for timings.

The per-file chart comes from `scripts/speedchart`. It picks five corpus
files across the size range, times both CLIs with `hyperfine` (median of 15
runs) and writes a light and a dark SVG, optimized by silk. Set
`SILK_CHART` to run it after the benchmark; it prints the image's alt text
for the README:

```
SILK_CHART=docs SVGO=/path/to/svgo scripts/bench.sh CORPUS_DIR
```

svgo runs single-pass by default and silk multipass, so silk does more work
in these timings. `SILK_FLAGS` passes extra flags to silk, for example
`SILK_FLAGS="-loose-rounding -remove-editor-only"`.

Size per file, as percent of the input after optimization (lower is better;
the smallest output is in bold). The "silk + options" column adds
`-loose-rounding -remove-editor-only`:

| File | Input | silk | silk + options | svgo |
|---|---:|---:|---:|---:|
| 2024-08-17…ReconstHisto-d.svg | 1.6 MiB | 30.7 % | **30.0 %** | 43.4 % |
| OSSMS-Vaivre.svg | 5.3 MiB | 35.4 % | **34.9 %** | 50.6 % |
| SFI.svg ¹ | 2.3 MiB | 56.1 % | 54.9 % | **52.9 %** |
| Coloriage-TDF-Citadelle.svg | 514 KiB | 32.3 % | **31.8 %** | 47.3 % |
| Ruler_illustration.svg | 52 KiB | **36.0 %** | **36.0 %** | 37.7 % |
| CrystalTreeofLife_SVG.svg | 593 KiB | 11.7 % | 11.5 % | **11.0 %** |
| Jade_dragon.svg | 211 KiB | 38.9 % | 38.6 % | **33.6 %** |
| Feedback_Punkteabfrage.svg | 611 KiB | **26.3 %** | **26.3 %** | 27.1 % |
| Lo-Fi_House_Vinyl_Cover.svg | 2.1 MiB | **32.8 %** | **32.8 %** | 34.2 % |
| Le_Fritkot_BW.svg | 304 KiB | 54.8 % | 53.9 % | **53.6 %** |
| Fuehrung.svg | 333 KiB | **52.1 %** | **52.1 %** | fails to parse |
| Pedro_&_Inês_Folktale_Infographic.svg | 2.6 MiB | **68.1 %** | **68.1 %** | 97.2 % |
| NWU_Type_III_AOR_2_Swatch.svg | 2.0 MiB | **81.7 %** | **81.7 %** | 83.1 % |
| **Whole corpus (100 files)** | 42.3 MiB | 56.8 % | **56.5 %** | 65.6 % |
| **Per-file median** | | **51.7 %** | **51.7 %** | 57.0 % |
| **Files smaller than svgo's output** | | 58 | 60 | |
| **Pixel-gate failures** | | 0 | 0 | 9 |

¹ svgo's output for `SFI.svg` exceeds the anti-aliasing budget of the pixel
gate.

On the 17,008-file stress corpus, the two options save another 0.25 %. Six
files newly fail the resvg gate and one passes again; all six come from
loose rounding.

silk has the lower per-file median, but svgo still writes the smaller
file for 39 of the 100. Looser rounding closes only about a tenth of the
path-data gap. The rest comes from choices silk makes on purpose:

- Tiny segments of stroked paths keep 4 or 5 decimals (one less under a
  thin stroke), because a stroke join turns their rounding error into a
  visible spike.
- A curve with a control point on its own end point stays a curve on a
  stroked path: resvg and Chrome stroke it slightly off the straight line,
  and orient an end marker differently.
- Cubics stay cubics, even when they are exact quadratics. Chrome and
  resvg flatten a quadratic to about 1/8 pixel and a cubic about four
  times finer, which moved the edges of outlined text on 64 stress files. Arcs
  are excluded for the same reason: Chrome draws them a quarter pixel
  less precisely than cubics.
- silk keeps ids that svgo renames or deletes (this breaks
  `sprite.svg#icon` and other external references), and keeps content it
  does not recognize.
- Runs of tiny, almost collinear line segments fold only when every
  dropped point stays within half the rounding tolerance (0.00025 units
  at the default precision). oxvg simplifies such lines further: on
  ALP_and_ONP_2PP_Graph.svg it keeps 539 of 3,351 points of the main
  curve, moves the line by up to 0.0064 units (under 1/100 pixel at the
  file's size) and writes 44 % of the input against silk's 92.4 %.
- silk does not merge paths that overlap or come within about a pixel:
  overlaps double-paint under opacity, and close edges would blend into
  one antialiased edge instead of two.

### Other optimizers

`scripts/compare.sh` runs silk and every other optimizer it finds on
`PATH`, each with its default settings and one process per file. It
prints the total and median output size, the time and the files each tool
failed on:

```
scripts/compare.sh CORPUS_DIR
```

Each command comes from its variable when set (`SVGO`, `SVGO_LL`, `OXVG`,
`SVGM`, `SCOUR`, `SVGCLEANER`). A file a tool fails on counts at its input
size.

Results on the same 100 files. The gate column counts outputs that fail
the resvg pixel gate, then how many of those Chrome rejects too:

| Tool | Version | Total | Median | Not processed | Gate failures (Chrome too) | CLI time |
|---|---|---:|---:|---:|---:|---:|
| **silk** | 0.19.0 | **56.8 %** | **51.7 %** | 0 | 0 (0) | 3.3 s |
| oxvg | 0.0.10 | 64.2 % | 55.0 % | 0 | 27 (10) | 5.3 s |
| svgo | 4.1.0 | 65.6 % | 57.0 % | 1 | 8 (2) | 46.8 s |
| svgm | 0.4.0 | 65.7 % | 56.5 % | 1 | 34 (14) | 9.0 s |
| svgo-ll ¹ | 6.3.0 | 72.6 % | 69.5 % | 0 | 14 (1) | 34.2 s |
| svgcleaner | 0.9.5 | 75.5 % | 70.5 % | 6 | 0 (0) | **1.8 s** |
| scour | 0.38.2 | 78.8 % | 74.4 % | 0 | 23 (5) | 24.8 s |

¹ svgo-ll moves attributes into CSS classes, which resvg does not read:
13 of its 14 gate failures render correctly in Chrome.

## Development and tests

The suite proves correctness by rendering. It renders the original and the
optimized document with [resvg] at 512 px, over black and over white. At
most 0.2 % of pixels may differ by more than 8/255 per channel, and at
most 0.02 % by more than 64/255. When no pixel exceeds 64/255, up to 0.5 %
may carry smaller anti-aliasing shifts.

A headless Chrome checks `testdata/semantic`, where browsers and resvg
disagree (markers on basic shapes, `<g>` in `<clipPath>`, CSS
`clip-path: inset()`, threshold properties, nested viewports). The browser
is the reference there. librsvg (`rsvg-convert`), which libvips,
ImageMagick and GNOME render SVG with, checks the corpus and
`testdata/semantic` too: it anchors text differently from resvg and
Chrome. Chrome and librsvg may shift up to 3 % of pixels by less than
64/255, since their anti-aliasing moves whole edges; the 0.02 % bound on
strong differences stays. Unit tests cover what no renderer shows: animations, scripts,
sprite sheets.

Run the suite. resvg must be on `PATH`; Chrome or Chromium and
`rsvg-convert` are used when present:

```
go test ./...
```

By default the corpus tests use `testdata/corpus`, 158 redistributable
files from the W3C and resvg test suites. Point them at your own SVG files
with `SILK_CORPUS`:

```
SILK_CORPUS=/path/to/svgs go test ./...
```

| Variable | Description |
|---|---|
| `SILK_CORPUS` | Directory of SVG files for the fidelity and round-trip tests. Default: `testdata/corpus`. |
| `SILK_CHROME` | Path to the Chrome or Chromium binary. Default: looked up on `PATH`. |
| `SILK_REQUIRE_CHROME` | When set, a missing browser fails the browser tests instead of skipping them. |
| `SILK_CHROME_CORPUS` | When set, also renders the whole corpus in Chrome (slow, used by the nightly workflow). |
| `SILK_RSVG` | Path to librsvg's `rsvg-convert`. Default: looked up on `PATH`. |
| `SILK_REQUIRE_LIBRSVG` | When set, a missing `rsvg-convert` fails the librsvg checks instead of skipping them. |

Fuzz the optimizer and the path grammar:

```
go test -fuzz=FuzzOptimize .
go test -fuzz=FuzzParse ./internal/path/
```

CI (GitHub Actions) runs `gofmt`, `go vet`, the suite with the three
renderers on Go 1.26 and stable, the race detector, a 20-second fuzz run and an
allocation budget. A `v*` tag also runs the suite on GitLab and publishes
the container images.

[resvg]: https://github.com/linebender/resvg

## Used by

silk is the SVG stage of [patu.dev](https://patu.dev), an asset
compression API: send a raw file, get the optimized bytes back. The
benchmark corpus comes from its real-world workload.

## Contributing

Open an issue before a large change: the safety guarantees decide which
optimizations are acceptable. Before you send a pull request, run `gofmt`,
`go vet ./...` and `go test ./...`. CI enforces all three.

Any directory of real-world SVG files makes a good test corpus.
[Wikimedia Commons](https://commons.wikimedia.org/wiki/Category:SVG_files)
hosts millions of freely licensed SVGs; download a mixed sample and point
`SILK_CORPUS` at it.

## License

MIT, see [LICENSE](LICENSE).

## Changelog

### v0.19.0: `use` and stylesheets no longer hold back a whole document (2026-12-25)

- Fixed: a `line`, `rect`, `polyline` or `polygon` whose geometry is
  animated (`x`, `width`, `points`...) stays as written. silk turned it
  into a path, which has no such attribute, and the animation stopped.
  47 animated files of the stress corpus change.
- Fixed: a `rect` whose inline style sets its geometry
  (`style="rx:4px"`) stays a `rect`. As a path it lost its round corners.
- Changed: a `use` element used to keep every inherited default value and
  every spare path segment in the document. It now protects only the
  elements it draws: those with a referenced id, or inside one.
- Changed: a stylesheet used to block the same path rewrites everywhere.
  silk now reads its rules, and only an element that a stroke, marker or
  filter rule may reach keeps the protection. Rules that only stroke still
  let collinear segments fold. A sheet with pseudo-classes, attribute
  selectors, imports or keyframes still blocks everything.
- Changed: `line`, `polyline` and `polygon` become paths under a
  stylesheet whose rules cannot tell the difference. `rect` does not:
  Chrome antialiases its fractional edges differently.
- Changed: `points` lists that rely on signs as separators (`10-5`) are
  read. Such shapes used to be left alone.
- Stress corpus −17.1 MB (−1.43 %) over some 3,900 files; 12 files grow,
  by 1.4 KB in all. 100-file corpus: 56.9 % → 56.8 % in total, median
  51.8 % → 51.7 %, and 58 files smaller than svgo's instead of 55. The
  speed is unchanged on that corpus.
- Testing: every changed stress file went through resvg, Chrome and
  librsvg. No repeatable regression under Chrome or librsvg. Two files
  (Curve_Peano_Steinhaus_5 and 6) fail the resvg gate on soft pixels,
  where silk removes zero-length segments from a stroked path.

### v0.18.0: Collinear runs fold under `use`, smaller code (2026-12-14)

- Changed: a document with a `use` element now folds collinear path
  segments when no marker can paint anywhere in it: no `marker` element,
  no `marker` property, and no stylesheet, page CSS or animation that
  could add one. Before, any `use` turned the fold off, because a `use`
  can draw a path again under inherited markers. Stress corpus −2.2 MB
  over 454 files; the 100-file corpus loses 5.6 KB over 2 files
  (ALP_and_ONP_2PP_Graph.svg −6.8 %), and its totals stay at 56.9 % and
  51.8 %.
- Fixed: a path whose optimization finds no fixed point keeps every other
  rewrite and drops only the collinear fold. Before, it kept the input
  path data unchanged.
- Changed: the code is 6 % smaller (9,050 → 8,492 lines without comments
  or blank lines). The output is byte-identical over 17,275 files and
  four option sets, and the speed is unchanged.
- Testing: of the 454 changed stress files, none regresses under Chrome
  or librsvg. Two fail the resvg gate on soft pixels only. The geometry
  of both moves by at most 0.00035 user units. In one, resvg reacts to
  removed zero-length segments, and the difference fades at 2048 px. In
  the other, it reacts to the number of collinear vertices in thin
  round-joined strokes, which a synthetic file with identical geometry
  reproduces.

### v0.17.3: Fixes found by running librsvg over the stress corpus (2026-12-04)

- Fixed: a gradient or pattern that points to another through `href`
  inherits its transform unless it sets one. An identity
  `gradientTransform` there blocks the inheritance; silk dropped it, and
  Chrome and librsvg then rotated the gradient. It now becomes
  `scale(1)`. resvg does not inherit the transform, so its gate missed
  this.
- Fixed: an attribute that a stylesheet selector reads
  (`[opacity^="0"]`) stays as written. Rewriting `0.2` as `.2` turned
  the rule off in browsers.
- Fixed: `xml:space="preserve"` stays on text that starts or ends with a
  Unicode space such as a no-break space. librsvg strips those spaces
  without it.
- Fixed: a cubic control point on or next to its anchor stays at its
  exact offset from the written anchor. A rounding residue of 0.001 in a
  random direction became the stroke tangent in librsvg and broke miter
  joins.
- Changed: a group's transform no longer moves onto an `image`, nor onto
  a shape with coordinates above 65,536. librsvg places such an image
  wrongly under a mask, filter or clip path, and drops such a path once
  zoomed. These guards add 12 KB over the 17,008-file stress corpus.
- Testing: librsvg gets the soft-pixel budget of the Chrome check (3 %).
  Cairo measures pixel coverage in steps of 1/15, so a thin stroke moved
  by 0.004 px changes whole rows. The strong-pixel bound is unchanged.

### v0.17.2: Polygons kept under librsvg, librsvg in the fidelity gate (2026-12-04)

- Fixed: librsvg drops a whole `polygon` or `polyline` when a coordinate
  pair starts with a minus sign glued to the previous pair
  (`10 10-10 10`), though the grammar allows it. `points` now always has
  a space between pairs; within a pair the sign still glues. Of the 131
  stress files this changes, 125 rendered wrongly under librsvg with
  v0.17.1 and 1 does now, a file librsvg cannot render before
  optimization either. Longer `points` turn more polygons into paths,
  which then merge: stress corpus −128 KB.
- Testing: librsvg (`rsvg-convert`) checks the corpus and
  `testdata/semantic` next to resvg and Chrome, in CI too. Two semantic
  files hold the cases it found: a `tspan` anchor and glued point pairs.

### v0.17.1: Text anchors kept under librsvg (2026-12-04)

- Fixed: a `tspan` that sets its own `text-anchor`, `direction`,
  `writing-mode` or `unicode-bidi` lost a position that repeated its
  text's. librsvg lays a text chunk out with the properties of the element
  that holds its position, so a centered line moved right. resvg and Chrome
  render it unchanged, which is why the pixel gate missed it. Such a
  `tspan` now keeps its position. Of the 1,116 stress files the pass
  changes, 74 rendered differently under librsvg with v0.17.0, and none
  with v0.17.1. The corpus grows by 109 bytes over 2 files.

### v0.17.0: Gradient stops shared under page CSS, repeated text positions (2026-12-04)

- With `KeepUnusedCSS`, gradients with identical stops now share them
  too. No new id is written, so none can match an id of the page: one of
  the gradients keeps the stops and the others point to it. Gradients
  with a class, or under different parents, keep their own stops, so page
  rules like `.brand stop` and `#icon stop` still match. A page rule that
  selects stops through the id of a gradient that gives them up
  (`#grad stop`) no longer matches. With patu.dev's options
  (`KeepUnusedCSS`, every id kept): corpus 60.4 → 60.1 %, Prismatic-Lion
  158.6 → 42.0 KB. Stress corpus: −2.1 MB over 212 files, none larger.
- The first `tspan` of a text drops an `x` or `y` that repeats the text's
  own. It stays when a character or a preserved space comes first, when
  the value is a list or has a unit, and when it is animated. Panel-quiz
  −590 bytes each. Stress corpus: −435 KB over 1,116 files, none larger.
- In-process time is unchanged: 2.5 s for 90 files.

### v0.16.0: Shared gradient stops and group attributes, inert text properties, a comparison with five more optimizers (2026-12-04)

- Gradients with identical stop lists keep one list: the others point to
  it through `href`. Prismatic-Lion 158 → 42 KB, Autumn-Maple-Leaf
  2.76 → 2.28 MB. Stress corpus: −3.1 MB over 339 files, none larger.
- A run of siblings that repeat the same inherited attributes (fill,
  stroke, stroke-width, font) moves into a new group that sets them once.
  Plotting tools write them on each of thousands of shapes: E8out96g16
  4.61 → 4.25 MB, Mikimia-summer 227 → 187 KB. Stress corpus: −17.4 MB
  over 6,384 files. Lengths in font units and percentages stay on their
  element, and the pass stands down under animations, scripts,
  stylesheets and `KeepUnusedCSS`.
- Text properties at their initial value go (`font-style="normal"`,
  `font-weight="400"`, `letter-spacing="0px"`...), and so do
  `line-height` and `text-align` when no text can break into lines.
  `KeepUnusedCSS` keeps them: they can reset what a page sets.
  Panel-quiz 12.0 → 7.8 KB. Stress corpus: −3.0 MB over 1,416 files.
- Unreferenced definitions that only reference each other now go in one
  round: 2019_European_election −337 KB.
- Fixed: paths that inherit a gradient or a pattern from a group could
  merge, which stretches a bounding-box-relative paint server over both.
  No file of the corpora showed it before the new grouping.
- `scripts/compare.sh` compares silk with svgo, svgo-ll, oxvg, svgm, scour
  and svgcleaner; see [Other optimizers](#other-optimizers).
- 100-file corpus: 59.3 % → 56.9 % of input in total, per-file median
  52.9 % → 51.8 %; with both options 56.6 % and 51.9 %. silk writes the
  smaller file for 55 of the 100 (57 with options). Every file passes the
  resvg gate; in Chrome, OSSMS-Vaivre still exceeds the anti-aliasing
  budget, as in earlier releases.
- Cost: in-process time on 90 files 2.44 → 2.50 s; CLI time unchanged
  (3.2 s).

### v0.15.0: Lossless image recompression, fewer decimals under shrinking transforms (2026-12-03)

- PNG and JPEG images embedded as base64 data URIs are recompressed
  without changing a decoded pixel. A PNG is refiltered and recompressed,
  and becomes indexed (exact palette and transparency) when it has at
  most 256 colors; gamma, chromaticity, ICC and sRGB chunks stay, text
  and time chunks go. A baseline JPEG gets Huffman tables built for its
  own data, like `jpegtran -optimize`; EXIF, ICC and Adobe segments
  stay, comments, XMP and Photoshop resources go. Every result is decoded
  and compared with the original before use. Stress corpus: −24.7 MB of
  PNG over 363 files and −3.6 MB of JPEG over 90 files, none larger.
- New option `KeepRasterImages` (`-keep-raster-images`) leaves embedded
  images as written, for callers who value time over size.
- A path under a transform that shrinks it by ×0.4 or less keeps one
  decimal less per decade, for the same error once scaled. Small
  canvases keep every decimal, and so do referenced elements and the
  content of `defs`, `clipPath`, `mask`, `pattern`, `marker` and
  `symbol`, which other transforms may draw. Stress corpus: −3.7 MB.
- A dash pattern on a path that nothing strokes no longer buys extra
  decimals: 1._Sınıf_Çizgi_Çalışması_1 470 → 426 KB.
- Fixed: a group's transform pushed onto a child with an
  `animateTransform` vanished in browsers while the animation ran, since
  the animation replaces the child's own transform.
- 100-file corpus: 62.5 % → 59.3 % of input in total, per-file median
  54.2 % → 52.9 % (svgo: 65.6 %, 57.0 %); with both options 59.0 % and
  52.5 %. silk writes the smaller file for 50 of the 100 (51 with
  options).
- Cost: CLI time on the corpus 2.4 → 3.3 s and in-process 2.0 → 2.5 s,
  almost all of it in image recompression (Pedro_&_Inês: 0.28 s of
  0.34 s). `KeepRasterImages` skips it.

### v0.14.1: Page CSS keeps color and text properties (2026-12-03)

- Fixed: with `KeepUnusedCSS`, silk dropped `color` and text properties
  that nothing in the document reads, but that the CSS of a page
  inlining the SVG can read: `.icon{fill:currentColor}` then painted
  the icon in the page's text color, and `stroke-width:.1em` lost its
  `font-size`. With the option on, both now stay. Default output is
  unchanged.

### v0.14.0: Inline style cleanup (2026-12-03)

- Inline styles with quoted values (`font-family:'Liberation Sans'`) are
  now read: their other declarations become attributes, and the quoted
  ones stay in the style. Double quotes there become single quotes
  (outside `url()`), which costs no `&quot;` in the attribute.
- Inkscape's private style properties (`-inkscape-font-specification`,
  `-inkscape-stroke`) go: they only steer the editor.
- Text properties (`font-*`, `line-height`, `letter-spacing`,
  `text-align` and the like) go from paths and basic shapes that hold no
  text, as attributes or in the style. A `font-size` stays when the
  shape's own `em`, `ex` or `ch` lengths resolve against it.
- A `color` goes when nothing reads it: no `currentColor` on the element,
  below it or inherited from above, and no `<use>` or `<feImage>` that
  could import one.
- A style written with DTD entities (`style="&st5; &st6;"`, Illustrator)
  stays as written when the rewrite would be longer.
- 100-file corpus: 62.6 % → 62.5 % of input in total (−70 KB), per-file
  median 56.7 % → 54.2 % (svgo: 57.0 %); with both options 62.2 % and
  53.6 %. silk writes the smaller file for 46 of the 100 (47 with
  options). Stress corpus: −8.7 MB over 2,457 files.
- Cost: about +4 % time on the corpus, spent optimizing and merging the
  paths whose stroke properties the parsed styles now expose
  (1._Sınıf_Çizgi_Çalışması_1: 37 → 71 ms, −15.7 KB).

### v0.13.0: Fills close their own subpaths, named-id removal option (2026-12-03)

- A path that is only filled lets the fill close its subpaths. A last
  line back to the start becomes `z`, or goes when the next moveto is no
  longer without it, and a spare `z` goes. Strokable paths keep both,
  since a close changes their joins. 100-file corpus: −212 KB,
  FestTempus-Erstein now smaller than svgo's output. Stress corpus:
  −1.5 MB over 8,741 files.
- Composed transforms print without float noise:
  `translate(13.102216999999996)` becomes `translate(13.102217)`.
- New option `RemoveUnusedIDs` (`-remove-unused-ids`), off by default:
  also drops named ids that nothing in the document references, like
  svgo. It breaks links from other files (`sprite.svg#icon`). 100-file
  corpus: 62.5 % and median 56.2 % with it on; stress corpus −19.5 MB.
- 100-file corpus: 63.1 % → 62.6 % of input in total, per-file median
  57.0 % → 56.7 % (svgo: 57.0 %); with both options 62.4 % and 56.0 %.
  silk writes the smaller file for 42 of the 100 (43 with options).

### v0.12.1: Inherited miter limits in path merging (2026-12-03)

- Fixed: path merging read `stroke-miterlimit` only on the path itself,
  so a larger limit set on a group gave stroked paths a reach that was too
  short. silk now takes the largest limit on the ancestor chain, which
  also covers an invalid value that falls back to the parent's. Stress
  corpus: 11 files merge less and grow by 4.6 KB in total, all passing
  resvg and Chrome; the 100-file corpus does not change.

### v0.12.0: Inline styles read, cubics kept (2026-12-03)

- An inline `style` that only declares stroke properties, such as the
  `stroke-width` that outlined text keeps from its font, no longer marks a
  path as stroked. Only a painted stroke or a marker does. These paths now
  get the fill treatment and can merge. Stress corpus: 194 files change,
  −832 KB, and all 194 pass in resvg and Chrome.
- Removed: cubics that are exact quadratics no longer become `Q`/`T`.
  Chrome and resvg flatten a quadratic to about 1/8 pixel and a cubic
  about four times finer, so the swap moved glyph edges of outlined text.
  64 of the 84 resvg failures of v0.11.0 on the stress corpus now pass,
  with no new failure in resvg or Chrome. Cost: +0.43 % on the stress
  corpus.
- 100-file corpus: 63.1 % of input in total, unchanged; per-file median
  56.95 % → 57.0 %, the same as svgo; with both options 62.8 % and
  56.15 %. silk writes the smaller file for 40 of the 100 (42 with
  options). Time unchanged.

### v0.11.0: Path merging by convex hulls and under stylesheets (2026-12-03)

- Adjacent paths with the same attributes merged only when their boxes
  were disjoint; shapes nested in each other's boxes, like map regions or
  letters of outlined text, never did. The convex hulls of their subpaths
  now decide when the boxes overlap. Curves are bounded by their control
  points after two de Casteljau splits, arcs by tangent triangles of at
  most 45°.
- Merged shapes keep 100 grid units of clearance per side, about a pixel
  at a 512-pixel render, beyond the stroke reach. Closer shapes share edge
  pixels, which one element blends as a single coverage. This also applies
  to disjoint boxes, so four Winter-NAO-Index charts and the Scientists for
  Future logo pass the resvg gate again.
- A `<style>` sheet no longer blocks merging when no selector depends on
  siblings, attributes or state, and the rules that reach the paths set
  only fill, opacity or visibility properties.
- Merged paths are optimized in parallel.
- 100-file corpus: 63.3 % → 63.1 % of input in total, per-file median
  unchanged at 56.95 %; with both options 62.8 % and 56.05 %. silk now
  writes the smaller file for 41 of the 100 (43 with options).
  Pedro_&_Inês drops from 98.6 % to 97.1 %, under svgo's 97.2 %. Time:
  +5 % over the corpus, up to +60 % on a file with many merged paths.
  Stress corpus: output −0.235 % over 17,008 files against v0.10.0, five
  resvg failures fixed and no new one; no new Chrome failure on 300
  changed files.

### v0.10.0: Stroke-aware precision, an option to keep unused CSS (2026-12-02)

- Tiny segments under a thin stroke keep one decimal less: up to a width
  of 2000 rounding tolerances (1 unit at 3 decimals), scaled by a miter
  limit above 4, a tangent off by 5 % moves the joins less than the
  escalation guards against. Generated paths with strokes of width 0.5 to
  30 and segments down to 0.002 units render as before; at twice that
  width, two of them break.
- Tiny straight segments under round joins and round caps keep the base
  precision: such a segment strokes as a rectangle and two discs, whatever
  its direction. Curves keep the escalation, because renderers offset them
  along their normals.
- New option `KeepUnusedCSS` (`-keep-unused-css`), off by default: keeps
  the style rules that no element of the document matches, for an SVG
  inlined into an HTML page that sets those classes or ids.
- Fixed: the whitespace before a dead style rule goes with it, so
  `.c{fill:teal} .dead{fill:red}` becomes `.c{fill:teal}`.
- 100-file corpus: 63.4 % → 63.3 % of input in total, per-file median
  57.95 % → 56.95 %, under svgo's 57 %; with both options 63.0 % and
  56.05 %. Le_Fritkot_BW drops from 63.7 % to 57.6 %. Stress corpus:
  output −0.11 % over 17,008 files against v0.9.0, with the same resvg
  verdicts; Chrome and resvg give the same verdicts on 300 changed files.

### v0.9.0: Dead CSS rules go, two opt-in size options, closing points safe in Chrome (2026-12-02)

- Style rules go when every selector needs a class or an id that no
  element carries; a `<style>` left empty goes too, which lets the other
  passes run on the document. Scripts and animations turn this off. An SVG
  pasted inline into an HTML page could have relied on such a rule.
- New option `LooseRounding` (`-loose-rounding`), off by default: a
  coordinate may drop its last decimal within 0.9 unit of it, like svgo,
  for about twice the geometric error.
- New option `RemoveEditorOnly` (`-remove-editor-only`), off by default:
  Inkscape flowed text (`flowRoot`) and mesh gradients go. No browser
  draws them; Inkscape loses them on reopening.
- The controls of a curve that closes a subpath keep the path's own
  precision instead of 12 decimals.
- Fixed: Chrome sums relative path data in float32, so a subpath that
  closes exactly could stop an ulp off its start, and the stray closing
  segment drew a spike on thick strokes. The closing command now takes a
  form whose float32 end is the start, and a closing gap float32 cannot
  hold counts as closed.
- Removed: cubics on a common circle no longer become arcs. Chrome draws
  arcs as conics cut into quadratics within a quarter pixel, which moved
  edges visibly on an Olympic-rings logo; the conversion saved 0.02 % of
  bytes.
- `scripts/bench.sh` passes `SILK_FLAGS` to silk.
- 100-file corpus: 63.4 % of input in total (unchanged), per-file median
  57.95 %; with both options 63.1 % and 57.2 % (svgo: 65.6 % and 57 %).
  Stress corpus: output −0.1 % over 17,008 files against v0.8.0, four
  fewer resvg failures and no new one. Closing commands that go absolute
  cost about 0.1 % on maps and diagrams with many closed outlines.

### v0.8.0: Generated ids go, translates fold into paths, median within a point of svgo (2026-12-02)

- New option `RemoveGeneratedIDs`, on in `DefaultOptions()`: ids that an
  editor numbered (`path1234`, `g5678-3`, `XMLID_12_`) go when nothing in
  the document references them. Named ids stay, and so do ids on `symbol`
  and `view`. Scripts, animations and stylesheets that can match ids
  without a `#id` token (`[id…]`, `:target`, `@import`) turn it off. The
  CLI keeps them with `-keep-ids`; the zero value of `Options` keeps them
  too.
- A pure `translate` on a path moves into its coordinates when the offset
  sits on the precision grid, so the emitted geometry is unchanged. Paint
  servers, clipping, masking, filters, inline styles, referenced paths and
  dynamic documents keep the attribute.
- Dashed paths take extra decimals by the length of their longest
  subpath, since the dash pattern restarts at each one: none up to 10
  segments, one up to 100, two beyond as before.
- Fixed: a group no longer unwraps when its child computes a font value
  from it (`font-size="200%"`, `2em`, `bolder`, `wider`, `calc()`). Removing
  the group made the child inherit from further up; it showed on resvg's
  relative font-size tests once their ids went.
- 100-file corpus: 64.7 % → 63.4 % of input in total, per-file median
  60 % → 57.8 % (svgo: 65.6 % and 57 %). Stress corpus: output −1.4 %
  over 17,008 files, with the same pass and fail verdicts as v0.7.2.
- Cost: about 4 % more CLI time over the corpus, mostly on files with
  thousands of translated paths.

### v0.7.2: Half the memory, faster on small files, byte-identical output (2026-12-02)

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

### v0.7.1: Faster path emission, byte-identical output (2026-09-25)

- Performance only, output byte-identical on the reference corpus and on
  a 17,008-file stress corpus: each path argument is rounded once per
  command, and the winning encoding is written straight from that
  rounding instead of being rounded again to emit it and to track it.
  −6.9 % instructions; wall time −8.3 % on a 1.5 MiB path and −4.7 % on
  the 100-file corpus.
- The arc conversion code is split into small functions (no behaviour
  change), and its per-run buffer is reused.

### v0.7.0: Rendering guards from a full audit, hostile-input bounds, browser fidelity check (2026-09-25)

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

### v0.6.2: Faster number handling, byte-identical output (2026-09-25)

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

### v0.6.1: Fewer allocations, fidelity gate in CI, hardened tooling (2026-09-06)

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

### v0.6.0: UTF-16 input, differential render fuzzing, scale-aware precision (2026-08-12)

- New: UTF-16 documents (CorelDRAW exports, some Windows tools) transcode
  to UTF-8 on parse, with the prolog's encoding declaration rewritten to
  match. Several renderers refuse UTF-16 outright, so these files become
  both smaller (the transcoding alone halves them) and more portable.
- New: coordinate precision now follows the document's scale: a root
  viewBox spanning a few units (drawings exported in physical units) and
  subtrees under large cumulative transforms both get the extra decimals
  their amplification calls for.
- The corpus grew again, to 17,001 files (16 Wikimedia categories across
  8 authoring toolchains, plus the W3C and resvg suites), and a
  differential render fuzzer now generates adversarial documents and
  pixel-compares them after optimization. Eight fixes came out of it:
- Fixed: a family of rounding-residual corruptions: the consumer derives
  curve tangents, join angles, auto-oriented marker rotations and dash
  phase from vertices as emitted, and a vertex's rounding residual could
  dominate any of those when the direction-carrying vector was tiny.
  Every endpoint (buffered movetos included) now rounds finely enough for
  the residual to vanish against the next command's first vector.
- Fixed: paths carrying markers keep exact coordinates (no finite
  precision bounds an auto-oriented marker's rotation), and dashed paths
  keep two extra decimals (phase error accumulates along the stroke).
- Fixed: a negative stroke-dasharray value, even `-0`, invalidates the
  list and the stroke renders solid; normalizing the sign away would have
  turned the dashes on.
- Fixed: zero-length segments and degenerate control handles survive
  rounding intact on strokable paths; the elevated-quadratic demotion is
  restricted to provably unstroked geometry (renderers tessellate
  quadratics and cubics differently at large sizes).
- Benchmark on the 100-file corpus: 64.6 % of input in total (svgo:
  65.6 %), per-file median 60.0 % (svgo: 57.0 %), about a point of
  median paid for the marker, dash and transform-scale guarantees.

### v0.5.0: Sixteen rendering fixes from a 7,648-file stress campaign (2026-08-12)

- The test corpus grew from 100 to 7,648 files: 5,384 real-world SVGs from
  Wikimedia Commons plus the W3C SVG 1.1 and resvg test suites. Every
  fidelity failure was root-caused; silk now passes the pixel gate on
  99.4 % of the corpus with not a single strongly-differing file left
  (the remainder is sub-tolerance anti-aliasing drift).
- Fixed: direct children of `<switch>` are no longer unwrapped, removed or
  merged: only the first eligible child renders, so the child list is
  semantic. Illustrator's switch+foreignObject pattern lost up to 97 % of
  its pixels.
- Fixed: paths carrying markers no longer merge; marker-start/end render
  at the ends of the whole path, so joining deleted arrowheads at the seam.
- Fixed: nearly closed elliptical arcs (tiny chord, large-arc flag) now
  keep their exact chord; rounding rotated the whole figure by up to
  hundreds of times the tolerance. Generated arcs are validated against
  the renderer's centre reconstruction, closing the same instability for
  circles emitted as half-turn arc pairs.
- Fixed: `stroke-width` is never rounded (miter joins at needle-sharp
  corners amplify a width error without bound), and the kappa-tolerance
  arc conversion is restricted to provably unstroked geometry.
- Fixed: several style-rewriting precedence errors: an initial-value
  declaration shadowing a different-valued attribute or stylesheet rule is
  kept; `marker`/`font` longhands stay beside their CSS-only shorthand;
  non-lowercase property spellings are left untouched.
- Fixed: XML comments inside `<style>` are kept (some renderers discard
  the whole sheet when present, so removing them activated dead rules),
  non-ASCII ids referenced from stylesheets are no longer truncated, and
  unreferenced `<defs>` entries survive when a stylesheet exists: used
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

### v0.4.0: Arc and quadratic conversion, shape-to-path, corpus doubled (2026-07-03)

- New: runs of cubic curves tracing a common circle become endpoint arcs
  (with the radius snapped to the round number the drawing meant), and
  cubics that are elevated quadratics demote to `Q`/`T`, the biggest
  remaining svgo levers, implemented under the pixel-fidelity gate.
- New: `line`, sharp-cornered `rect`, `polyline` and `polygon` re-encode as
  paths when no stylesheet or script could address them by type; adjacent
  identical shapes then merge (a 941-line ruler drops from 97 % to 37 %).
- New: fill-only paths skip the tiny-segment precision escalation that
  protects stroke joins: a 2.3 MiB fill-heavy trace drops 14 points.
- Fixed: attribute number lists were minified with path-style separator
  elision, which CSS reads as one malformed token (`stroke-dasharray`
  silently disabled, dashed lines rendering solid).
- Fixed: `stroke-dasharray` values are no longer rounded: a period error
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

### v0.3.0: Namespace and xml:space cleanup, glyph outlines, close-vector encoding (2026-07-03)

- Fixed: the last point before a closepath was emitted with full float64
  precision when the closing vector was small (up to 20 decimals per
  number); it now takes the fewest decimals that still pin the closing
  direction. Line-art outputs shrink up to 5 %.
- New: whitespace between structural elements is removed under
  `xml:space="preserve"` too: the attribute only governs text content.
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
- Slightly faster on big files (~10 % on the 1.5 MiB scans), with less
  whitespace and shorter numbers to carry through the pipeline.

### v0.2.0: Styling passes, curve straightening, big speedups (2026-07-02)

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

### v0.1.0: Initial release (2026-07-02)

- Path-data optimizer: shortest encodings, drift-free rounding, automatic
  extra precision where rounding is visually amplified.
- Structural passes: cleanup, group collapsing, transform flattening,
  adjacent-path merging, all gated by a reference-safety graph.
- Pixel-fidelity test harness (resvg) and 50-file corpus gate.
- Guarantees: deterministic, idempotent, total; unparseable input reports an
  error instead of risking the document.
