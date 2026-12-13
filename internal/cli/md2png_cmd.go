package cli

import (
	"fmt"
	"github.com/arran4/md2png"

	"io"
	"os"
	"path/filepath"
)

// Md2png is a subcommand md2png that renders Markdown to an image
//
// Flags:
//
//	in: (as: In) --in Input Markdown file (empty reads stdin)
//	out: (as: Out) --out Output image file (.png, .jpg, .gif, or .svg) (application default out.png)
//	width: (as: Width) --width Output image width in pixels (0 for default)
//	margin: (as: Margin) --margin Margin in pixels (0 for default)
//	pt: (as: Pt) --pt Base font size in points (paragraph) (0 for default)
//	theme: (as: Theme) --theme Theme: light|dark (application default light)
//	themeFile: (as: ThemeFile) --theme-file Path to CSS theme file
//	transparent: (as: Transparent) --transparent Explicit transparent page background
//	fontRegular: (as: FontRegular) --font Path to TTF for regular text (optional font: Go Regular)
//	fontBold: (as: FontBold) --fontbold Path to TTF for bold text (optional font: Go Bold)
//	fontMono: (as: FontMono) --fontmono Path to TTF for mono/code (optional font: Go Mono)
//	fontItalic: (as: FontItalic) --fontitalic Path to TTF for italic text (optional font: Go Italic)
//	fontBoldItalic: (as: FontBoldItalic) --fontbolditalic Path to TTF for bold italic text (optional font: Go Bold Italic)
//	fontFallback: (as: FontFallback) --font-fallback Comma separated paths to fallback TTF/OTF fonts
//	footnoteLinks: (as: FootnoteLinks) --footnote-links Add footnotes for link destinations (application default true)
//	footnoteImages: (as: FootnoteImages) --footnote-images Add footnotes for image destinations (application default false)
//	maxHeight: (as: MaxHeight) --max-height Maximum output height in pixels (0 for default)
//	format: (as: Format) --format Output format: png, jpeg, gif, or svg
//	strict: (as: Strict) --strict Enable strict rendering (fail on warnings)
//	tableFitWidth: (as: TableFitWidth) --table-fit-width Expand canvas width to fit tables
//	disableHighlighting: (as: DisableHighlighting) --disable-highlighting Disable syntax highlighting
//	codeTabWidth: (as: CodeTabWidth) --code-tab-width Tab width in code blocks (application default 4)
//	footnoteOrder: (as: FootnoteOrder) --footnote-order Ordering of authored vs link footnotes
//	opts: Rendering options
func Md2png(opts ...any) error {
	return RunMd2png(os.Stdin, os.Stdout, os.Stderr, opts...)
}

// RunMd2png executes the md2png CLI command with explicit I/O streams.
func RunMd2png(stdin io.Reader, stdout, stderr io.Writer, options ...any) error {
	a, err := resolveCommandArgs(options...)
	if err != nil {
		return err
	}
	if len(a.inputs) != 0 {
		return fmt.Errorf("md2png: unexpected positional arguments: %v", a.inputs)
	}
	in, out, format := a.in, a.out, a.format
	var data []byte
	var baseDir string

	inPath := ""
	if in != nil {
		inPath = *in
	}
	outPath := "out.png"
	if out != nil {
		outPath = *out
	}

	resolvedFormat, err := resolveFormat(outPath, format)
	if err != nil {
		return err
	}

	if inPath == "" {
		data, err = io.ReadAll(stdin)
		if err == nil {
			baseDir, err = os.Getwd()
		}
	} else {
		var f *os.File
		f, err = os.Open(inPath)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		data, err = io.ReadAll(f)
		if err == nil {
			baseDir, err = filepath.Abs(filepath.Dir(inPath))
		}
	}
	if err != nil {
		return err
	}

	a.BaseDir = baseDir
	opts, err := convertCommandRenderArgs(a.CommandRenderArgs)
	if err != nil {
		return err
	}

	if resolvedFormat == "svg" {
		svgBytes, err := md2png.RenderSVG(data, opts)
		if err != nil {
			return err
		}
		if outPath == "-" {
			_, err = stdout.Write(svgBytes)
			return err
		}
		return writeBytesToFile(outPath, svgBytes)
	}

	res, err := md2png.RenderWithDiagnostics(data, opts)

	if len(res.Diagnostics) > 0 {
		for _, diag := range res.Diagnostics {
			_, _ = fmt.Fprintf(stderr, "md2png: %s\n", diag.String())
		}
	}

	if err != nil {
		return err
	}

	img := res.Image

	if outPath == "-" {
		return encodeImage(stdout, img, resolvedFormat)
	}

	return encodeToFile(outPath, img, resolvedFormat)
}
