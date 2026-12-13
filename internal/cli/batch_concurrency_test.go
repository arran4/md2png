package cli

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arran4/md2png"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func TestBatchSerialConcurrentEquivalence(t *testing.T) {
	dir := t.TempDir()
	fonts := []struct {
		name string
		data []byte
	}{
		{"regular", goregular.TTF}, {"bold", gobold.TTF}, {"mono", gomono.TTF},
		{"italic", goitalic.TTF}, {"bolditalic", gobolditalic.TTF}, {"fallback", goregular.TTF},
	}
	for _, f := range fonts {
		mustWriteFile(t, filepath.Join(dir, f.name+".ttf"), f.data, 0600)
	}
	themePath := filepath.Join(dir, "brand.css")
	mustWriteFile(t, themePath, []byte("@theme brand extends dark;\ndocument { color: #aabbcc; background: #123456; }\n"), 0600)
	var inputs []string
	for i := 0; i < 12; i++ {
		docDir := filepath.Join(dir, fmt.Sprintf("doc%02d", i))
		if err := os.MkdirAll(docDir, 0700); err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 20, 12))
		for y := 0; y < 12; y++ {
			for x := 0; x < 20; x++ {
				img.Set(x, y, color.RGBA{uint8(10 + i*15), uint8(x * 10), uint8(y * 20), 255})
			}
		}
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, filepath.Join(docDir, "local.png"), data.Bytes(), 0600)
		source := fmt.Sprintf("# Document %d\n\n## Heading\n\nText **bold** *italic* ***both*** `mono` [URL](https://example.com/%d).\n\n![image](local.png){width=32}\n\nFootnote[^a].\n\n[^a]: Authored note.\n\n```go\n\tprintln(\"hello\")\n```\n\n| a | b |\n| - | - |\n| 1 | 2 |\n", i, i)
		name := filepath.Join(docDir, fmt.Sprintf("input%02d.md", i))
		mustWriteFile(t, name, []byte(source), 0600)
		inputs = append(inputs, name)
	}
	for _, mode := range []string{"defaults", "custom-fonts-theme"} {
		for _, format := range []string{"png", "jpeg", "gif"} {
			t.Run(mode+"/"+format, func(t *testing.T) {
				renderArgs := CommandRenderArgs{Width: ptr(440), Margin: ptr(0), Strict: ptr(true), FootnoteImages: ptr(true), CodeTabWidth: ptr(8)}
				if mode == "custom-fonts-theme" {
					renderArgs.Theme = ptr("invalid-but-overridden")
					renderArgs.ThemeFile = &themePath
					renderArgs.Pt = ptr(13.5)
					renderArgs.FontRegular = ptr(filepath.Join(dir, "regular.ttf"))
					renderArgs.FontBold = ptr(filepath.Join(dir, "bold.ttf"))
					renderArgs.FontMono = ptr(filepath.Join(dir, "mono.ttf"))
					renderArgs.FontItalic = ptr(filepath.Join(dir, "italic.ttf"))
					renderArgs.FontBoldItalic = ptr(filepath.Join(dir, "bolditalic.ttf"))
					renderArgs.FontFallback = ptr(filepath.Join(dir, "fallback.ttf"))
					renderArgs.FootnoteOrder = ptr("links-first")
					renderArgs.DisableHighlighting = ptr(true)
				}
				for _, concurrency := range []int{1, 4} {
					outDir := filepath.Join(t.TempDir(), "out")
					options := []any{renderArgs, OutDir(outDir), Concurrency(concurrency), Format(format)}
					for _, input := range inputs {
						options = append(options, input)
					}
					var stderr bytes.Buffer
					if err := RunBatch(io.Discard, &stderr, options...); err != nil {
						t.Fatalf("concurrency %d: %v\n%s", concurrency, err, &stderr)
					}
					for _, input := range inputs {
						// Fresh conversion per document is the pre-refactor behavior: compare
						// bytes with it, not just two runs of the new worker initialization.
						a := renderArgs
						a.BaseDir = filepath.Dir(input)
						opts, err := convertCommandRenderArgs(a)
						if err != nil {
							t.Fatal(err)
						}
						source, err := os.ReadFile(input)
						if err != nil {
							t.Fatal(err)
						}
						img, err := md2png.Render(source, opts)
						if err != nil {
							t.Fatal(err)
						}
						var expected bytes.Buffer
						if err := encodeImage(&expected, img, format); err != nil {
							t.Fatal(err)
						}
						ext := format
						if ext == "jpeg" {
							ext = "jpg"
						}
						output := filepath.Join(outDir, strings.TrimSuffix(filepath.Base(input), ".md")+"."+ext)
						actual, err := os.ReadFile(output)
						if err != nil {
							t.Fatal(err)
						}
						if !bytes.Equal(actual, expected.Bytes()) {
							t.Fatalf("%s: concurrency %d differs from independent render", input, concurrency)
						}
					}
				}
			})
		}
	}
}

func TestWorkerFontsIsolateMutableFaces(t *testing.T) {
	source, err := md2png.LoadFonts(md2png.FontConfig{})
	if err != nil {
		t.Fatal(err)
	}
	source.Fallbacks = []*md2png.FontAndFace{source.Regular}
	first, second := workerFonts(source), workerFonts(source)
	if first.Regular == source.Regular || first.Regular == second.Regular || first.Regular.SFNT != source.Regular.SFNT || first.Regular.Face != nil {
		t.Fatal("font sharing includes mutable state or loses parsed font")
	}
	if first.Fallbacks[0] == second.Fallbacks[0] || first.Regular.Fallbacks[0] != first.Fallbacks[0] {
		t.Fatal("fallback state is not worker-local")
	}
}

func TestBatchConcurrentDiagnostics(t *testing.T) {
	dir := t.TempDir()
	options := []any{OutDir(filepath.Join(dir, "out")), Concurrency(4), ContinueOnError(true), Strict(true)}
	for i := 0; i < 12; i++ {
		name := filepath.Join(dir, fmt.Sprintf("bad%02d.md", i))
		mustWriteFile(t, name, []byte("![missing](missing.png)"), 0600)
		options = append(options, name)
	}
	var stdout, stderr bytes.Buffer
	if err := RunBatch(&stdout, &stderr, options...); err == nil {
		t.Fatal("expected aggregate error")
	}
	if n := strings.Count(stderr.String(), "md2png ["); n != 12 {
		t.Fatalf("got %d diagnostic lines: %s", n, &stderr)
	}
	if !strings.Contains(stderr.String(), "12 of 12 files failed") {
		t.Fatal(stderr.String())
	}
}

func TestBatchValidationDryRunAndAbort(t *testing.T) {
	dir := t.TempDir()
	bad, good := filepath.Join(dir, "bad.md"), filepath.Join(dir, "good.md")
	mustWriteFile(t, bad, []byte("![missing](missing.png)"), 0600)
	mustWriteFile(t, good, []byte("# Good"), 0600)
	for _, option := range []any{Theme("unknown"), FontRegular("missing.ttf"), FootnoteOrder("invalid")} {
		outDir := filepath.Join(t.TempDir(), "out")
		var stdout, stderr bytes.Buffer
		if err := RunBatch(&stdout, &stderr, option, OutDir(outDir), good); err == nil || !strings.Contains(err.Error(), "option error") {
			t.Fatalf("upfront validation: %v", err)
		}
		if _, err := os.Stat(outDir); !os.IsNotExist(err) {
			t.Fatal("validation produced output")
		}
		if err := RunBatch(&stdout, &stderr, option, OutDir(outDir), DryRun(true), good); err != nil {
			t.Fatalf("dry-run now resolves render resources: %v", err)
		}
	}
	outDir := filepath.Join(dir, "abort")
	var stdout, stderr bytes.Buffer
	if err := RunBatch(&stdout, &stderr, OutDir(outDir), Concurrency(1), Strict(true), bad, good); err == nil {
		t.Fatal("expected first task failure")
	}
	if _, err := os.Stat(filepath.Join(outDir, "good.png")); !os.IsNotExist(err) {
		t.Fatal("serial batch continued after abort")
	}
}
