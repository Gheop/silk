// Command silk optimizes an SVG document from a file or stdin and writes the
// result to stdout.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Gheop/silk"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("silk", flag.ContinueOnError)
	fs.SetOutput(stderr)
	precision := fs.Int("precision", 3, "decimal places kept for coordinates; 0 keeps exact values")
	transformPrecision := fs.Int("transform-precision", 0, "decimal places for transform translations; 0 keeps exact values")
	singlePass := fs.Bool("single-pass", false, "allow at most 4 rounds to reach a stable output instead of 8")
	keepIDs := fs.Bool("keep-ids", false, "keep editor-generated ids (path1234, g5678) that nothing in the document references")
	unusedIDs := fs.Bool("remove-unused-ids", false, "also delete named ids that nothing in the document references (breaks links from other files, like sprite.svg#icon)")
	editorOnly := fs.Bool("remove-editor-only", false, "delete content only Inkscape draws (flowRoot text, mesh gradients); browsers render none of it")
	keepCSS := fs.Bool("keep-unused-css", false, "keep style rules that need a class or id no element carries, and color and text properties, for the CSS of an HTML page embedding the SVG")
	keepImages := fs.Bool("keep-raster-images", false, "leave embedded PNG and JPEG data as written: faster on image-heavy files, larger output")
	looseRounding := fs.Bool("loose-rounding", false, "let coordinates drop a decimal when the error stays under 0.9 unit of it, like svgo (about twice the error)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}

	var in []byte
	var err error
	switch fs.NArg() {
	case 0:
		in, err = io.ReadAll(stdin)
	case 1:
		in, err = os.ReadFile(fs.Arg(0))
	default:
		fmt.Fprintln(stderr, "usage: silk [flags] [file.svg]")
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "silk:", err)
		return 1
	}

	out, err := silk.Optimize(in, silk.Options{
		Precision:          *precision,
		TransformPrecision: *transformPrecision,
		Multipass:          !*singlePass,
		RemoveGeneratedIDs: !*keepIDs,
		RemoveUnusedIDs:    *unusedIDs,
		LooseRounding:      *looseRounding,
		RemoveEditorOnly:   *editorOnly,
		KeepUnusedCSS:      *keepCSS,
		KeepRasterImages:   *keepImages,
	})
	if err != nil {
		fmt.Fprintln(stderr, "silk:", err)
		return 1
	}
	// A short or failed write (closed pipe, full disk) must not exit 0: the
	// consumer would treat a truncated document as a valid SVG.
	if _, err := stdout.Write(out); err != nil {
		fmt.Fprintln(stderr, "silk: write:", err)
		return 1
	}
	return 0
}
