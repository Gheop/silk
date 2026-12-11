# Review instructions

silk promises four things (README, "Guarantees"): visually lossless,
deterministic, idempotent, total. Review every change against them first.

## What Important means here

Important is reserved for a change that can:

- alter rendering in Chrome, librsvg or resvg for some input, even one the
  committed corpus does not contain;
- break determinism (map iteration order, time, randomness, goroutine
  scheduling reaching the output) or idempotence
  (`Optimize(Optimize(x)) != Optimize(x)`);
- panic, loop without bound, or grow memory or time without a cap on
  malformed or hostile input;
- return output that is neither the optimized document nor the original
  bytes with an error;
- break the public API (`silk.Optimize`, `Options`, CLI flags) without a
  changelog entry saying so.

Naming, style and refactoring suggestions are Nit at most. Report at most
five Nits per review.

## Do not report

- What CI already enforces: `gofmt`, `go vet`, test failures, data races,
  the allocation budget.
- Files under `testdata/` that are malformed, huge or odd on purpose: they
  are fixtures.
- Size regressions of a few bytes that a correctness guard costs. A guard
  that keeps rendering safe wins over size.

## Always check

- A new rewrite or pass checks what can observe the node it changes: a
  `<style>` sheet or a selector (by type, class, id or attribute), a
  `<script>`, SMIL animation, `url(#…)`, `href`, `aria-*`, markers,
  `clipPath`, `mask`, `filter`, `<symbol>`. When it cannot prove the node
  unobserved, it must leave it as written.
- A rendering fix comes with a regression test: a unit test next to the
  pass, and a minimal file in `testdata/semantic/` when resvg alone cannot
  show the bug (browser or librsvg behaviour).
- Numeric changes keep the rounding error tracked against the emitted
  point, never against the source point, and stay finite (no `NaN`,
  no `Inf` in output).
- New loops over the document stay linear, or are bounded, in the number
  of nodes, attributes and path commands. Recursion is bounded by depth.
- No new dependency without a stated reason: the library is pure Go, one
  direct dependency, no cgo.
- A user-visible change adds an entry to the `## Changelog` section of
  `README.md` (`Fixed:`, `Changed:`, `Testing:` lines) in the release that
  ships it.
- GitHub Actions stay pinned to a major version that runs on Node 24, and
  GitLab images to a digest.

## Evidence

A claim that a change alters rendering names the input that shows it, or
cites `file:line` in silk and the SVG rule involved. A claim about
browser or librsvg behaviour without a reproduction is a question, not a
finding.
