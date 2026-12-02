// Command speedchart draws the README's per-file speed chart: it picks a few
// corpus files across the size range, times the silk and svgo CLIs on each
// with hyperfine, and writes speed-light.svg and speed-dark.svg, optimized
// by silk. scripts/bench.sh runs it when SILK_CHART is set.
//
// Usage: go run ./scripts/speedchart -silk BIN -svgo 'CMD' [-out DIR] CORPUS
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Gheop/silk"
)

// Files closest to these sizes are charted, plus the largest one. 6 KiB
// matches the small-file figure quoted in the README text.
var targetSizes = []int64{2 << 10, 6 << 10, 200 << 10, 1536 << 10}

type sample struct {
	path   string
	size   int64
	label  string
	silkMs float64
	svgoMs float64
}

func main() {
	silkBin := flag.String("silk", "", "silk CLI binary to time")
	svgoCmd := flag.String("svgo", "svgo", "svgo command, split on spaces (e.g. 'npx svgo')")
	outDir := flag.String("out", "docs", "directory for speed-light.svg and speed-dark.svg")
	runs := flag.Int("runs", 15, "hyperfine runs per command")
	flag.Parse()
	if *silkBin == "" || flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: speedchart -silk BIN [-svgo CMD] [-out DIR] [-runs N] CORPUS")
		os.Exit(2)
	}
	if err := run(*silkBin, strings.Fields(*svgoCmd), *outDir, *runs, flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, "speedchart:", err)
		os.Exit(1)
	}
}

func run(silkBin string, svgo []string, outDir string, runs int, corpus string) error {
	samples, err := pick(corpus)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "speedchart")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	for i := range samples {
		s := &samples[i]
		// A copy under a plain name keeps hyperfine's word splitting away
		// from spaces and shell characters in corpus file names.
		in := filepath.Join(tmp, fmt.Sprintf("in%d.svg", i))
		body, err := os.ReadFile(s.path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(in, body, 0o644); err != nil {
			return err
		}
		out := filepath.Join(tmp, fmt.Sprintf("out%d.svg", i))
		svgoArgs := append(append([]string{}, svgo...), "--quiet", "-i", in, "-o", out)
		report := filepath.Join(tmp, fmt.Sprintf("hf%d.json", i))
		fmt.Fprintf(os.Stderr, "timing %s (%s)\n", filepath.Base(s.path), s.label)
		hf := exec.Command("hyperfine", "-N", "--style", "none", "-w", "3", "-r", fmt.Sprint(runs),
			"--export-json", report, shellJoin([]string{silkBin, in}), shellJoin(svgoArgs))
		hf.Stderr = os.Stderr
		if err := hf.Run(); err != nil {
			return fmt.Errorf("hyperfine on %s: %w", s.path, err)
		}
		medians, err := readMedians(report)
		if err != nil {
			return err
		}
		s.silkMs, s.svgoMs = medians[0], medians[1]
	}

	svgoVersion := output(svgo[0], append(svgo[1:len(svgo):len(svgo)], "--version")...)
	if svgoVersion == "" {
		svgoVersion = "(version unknown)"
	}
	subtitle := fmt.Sprintf("Median of %d runs, lower is better. silk %s, svgo %s%s.",
		runs, silkVersion(), svgoVersion, nodeSuffix())
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	for _, t := range themes {
		doc, err := silk.Optimize([]byte(render(samples, t, subtitle)), silk.DefaultOptions())
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(outDir, "speed-"+t.name+".svg"), doc, 0o644); err != nil {
			return err
		}
	}
	fmt.Println(altText(samples))
	return nil
}

// pick returns the corpus files closest to targetSizes and the largest file,
// smallest first.
func pick(corpus string) ([]sample, error) {
	var all []sample
	err := filepath.WalkDir(corpus, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".svg" {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		all = append(all, sample{path: p, size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, fmt.Errorf("no .svg file under %s", corpus)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].size != all[j].size {
			return all[i].size < all[j].size
		}
		return all[i].path < all[j].path
	})
	chosen := map[int]bool{len(all) - 1: true}
	for _, target := range targetSizes {
		best := -1
		for i, s := range all {
			if chosen[i] {
				continue
			}
			if best < 0 || abs(s.size-target) < abs(all[best].size-target) {
				best = i
			}
		}
		if best >= 0 {
			chosen[best] = true
		}
	}
	var picked []sample
	for i, s := range all {
		if chosen[i] {
			s.label = humanSize(s.size) + " file"
			picked = append(picked, s)
		}
	}
	return picked, nil
}

// readMedians reads the median wall time of each command, in milliseconds,
// from a hyperfine JSON export. hyperfine 1.x stores it at results[].median,
// 2.x at results[].summary.time_wall_clock.median.
func readMedians(path string) ([]float64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var report struct {
		Results []struct {
			Median  *float64 `json:"median"`
			Summary struct {
				TimeWallClock struct {
					Median *float64 `json:"median"`
				} `json:"time_wall_clock"`
			} `json:"summary"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var ms []float64
	for _, r := range report.Results {
		switch {
		case r.Median != nil:
			ms = append(ms, *r.Median*1e3)
		case r.Summary.TimeWallClock.Median != nil:
			ms = append(ms, *r.Summary.TimeWallClock.Median*1e3)
		default:
			return nil, fmt.Errorf("%s: no median in hyperfine export", path)
		}
	}
	if len(ms) != 2 {
		return nil, fmt.Errorf("%s: want 2 results, got %d", path, len(ms))
	}
	return ms, nil
}

type theme struct {
	name, ink, ink2, grid, silk, svgo string
}

// Series colors come from a palette checked for color-vision deficiency on
// both surfaces; text stays in the ink colors.
var themes = []theme{
	{"light", "#191919", "#666666", "#e6e6e6", "#257de0", "#f47230"},
	{"dark", "#efefef", "#9c9c9c", "#30363d", "#338ced", "#e76624"},
}

const (
	width     = 720
	left      = 150 // room for the row labels
	right     = 84  // room for the longest value label
	top       = 92
	barH      = 16
	barGap    = 4
	rowPad    = 22
	fontStack = `-apple-system,BlinkMacSystemFont,'Segoe UI',Helvetica,Arial,sans-serif`
	title     = "Time per file, CLI including process startup"
)

func render(samples []sample, t theme, subtitle string) string {
	band := 2*barH + barGap + rowPad
	plotH := band * len(samples)
	height := top + plotH + 44
	plotW := float64(width - left - right)
	maxMs := 0.0
	for _, s := range samples {
		maxMs = math.Max(maxMs, math.Max(s.silkMs, s.svgoMs))
	}
	step, xmax := ticks(maxMs)
	x := func(ms float64) float64 { return left + ms/xmax*plotW }

	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" font-family="%s" role="img" aria-labelledby="t d">`,
		width, height, width, height, fontStack)
	p(`<title id="t">%s</title>`, title)
	p(`<desc id="d">%s</desc>`, xmlEscape(altText(samples)))
	p(`<text x="10" y="28" font-size="17" font-weight="600" fill="%s">%s</text>`, t.ink, title)
	p(`<text x="10" y="50" font-size="13" fill="%s">%s</text>`, t.ink2, xmlEscape(subtitle))
	for i, key := range []struct{ name, color string }{{"silk", t.silk}, {"svgo", t.svgo}} {
		p(`<rect x="%d" y="64" width="12" height="12" rx="2" fill="%s"/>`, 10+i*80, key.color)
		p(`<text x="%d" y="75" font-size="13" fill="%s">%s</text>`, 28+i*80, t.ink2, key.name)
	}
	for tick := 0.0; tick <= xmax+step/2; tick += step {
		tx := x(tick)
		p(`<line x1="%.1f" y1="%d" x2="%.1f" y2="%d" stroke="%s" stroke-width="1"/>`, tx, top-6, tx, top+plotH, t.grid)
		p(`<text x="%.1f" y="%d" font-size="12" text-anchor="middle" fill="%s">%s</text>`, tx, top+plotH+18, t.ink2, thousands(tick))
	}
	p(`<text x="%.1f" y="%d" font-size="12" text-anchor="middle" fill="%s">milliseconds</text>`, left+plotW/2, top+plotH+38, t.ink2)
	for i, s := range samples {
		y0 := top + i*band + rowPad/2
		p(`<text x="%d" y="%d" font-size="13" text-anchor="end" fill="%s">%s</text>`, left-10, y0+barH+barGap/2+4, t.ink, s.label)
		for j, v := range []struct {
			ms    float64
			color string
		}{{s.silkMs, t.silk}, {s.svgoMs, t.svgo}} {
			yb := y0 + j*(barH+barGap)
			// A sub-pixel bar keeps a 3 px stub; its value label carries the number.
			w := math.Max(x(v.ms)-left, 3)
			r := math.Min(4, w/2)
			p(`<path d="M%d %dh%.1fa%g %g 0 0 1 %g %gv%ga%g %g 0 0 1 -%g %gh-%.1fz" fill="%s"/>`,
				left, yb, w-r, r, r, r, r, barH-2*r, r, r, r, r, w-r, v.color)
			p(`<text x="%.1f" y="%d" font-size="12" fill="%s">%s</text>`, left+w+6, yb+barH-4, t.ink, formatMs(v.ms))
		}
	}
	p(`<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="%s" stroke-width="1"/>`, left, top-6, left, top+plotH, t.ink2)
	p(`</svg>`)
	return b.String()
}

// ticks picks a round grid step giving at most four intervals up to maxMs.
func ticks(maxMs float64) (step, xmax float64) {
	for mag := 1.0; ; mag *= 10 {
		for _, m := range []float64{1, 2, 2.5, 4, 5} {
			step = m * mag
			if math.Ceil(maxMs/step) <= 4 {
				return step, math.Max(step, math.Ceil(maxMs/step)*step)
			}
		}
	}
}

func altText(samples []sample) string {
	parts := make([]string, len(samples))
	for i, s := range samples {
		parts[i] = fmt.Sprintf("%s: silk %s, svgo %s", s.label, formatMs(s.silkMs), formatMs(s.svgoMs))
	}
	return title + ". " + strings.Join(parts, "; ") + "."
}

func formatMs(ms float64) string {
	if ms < 100 {
		return fmt.Sprintf("%.1f ms", ms)
	}
	return thousands(math.Round(ms)) + " ms"
}

func thousands(v float64) string {
	s := fmt.Sprintf("%.0f", v)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func humanSize(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.0f KiB", float64(n)/(1<<10))
}

// silkVersion names the last tag, with +dev when silk's own Go code (not
// these scripts) differs from it in the working tree: commits that only
// touch docs or scripts leave the timed binary identical to the release.
func silkVersion() string {
	tag := output("git", "describe", "--tags", "--abbrev=0")
	if tag == "" {
		return "dev"
	}
	diff := exec.Command("git", "diff", "--quiet", tag, "--", "*.go", "go.mod", "go.sum", ":(exclude)scripts")
	if diff.Run() != nil {
		return tag + "+dev"
	}
	return tag
}

func nodeSuffix() string {
	v := strings.TrimPrefix(output("node", "--version"), "v")
	if v == "" {
		return ""
	}
	return " on Node " + strings.SplitN(v, ".", 2)[0]
}

func output(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// shellJoin quotes each word for hyperfine, which splits a command the way
// a POSIX shell would even under -N.
func shellJoin(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
