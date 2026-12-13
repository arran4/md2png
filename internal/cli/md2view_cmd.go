package cli

import (
	"github.com/arran4/md2png"

	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/exp/shiny/driver"
	"golang.org/x/exp/shiny/screen"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/mobile/event/key"
	"golang.org/x/mobile/event/lifecycle"
	"golang.org/x/mobile/event/mouse"
	"golang.org/x/mobile/event/paint"
	"golang.org/x/mobile/event/size"
	"image/draw"
)

// Md2view is a subcommand md2view that provides a GUI viewer for Markdown
//
// Flags:
//
//	in: (as: In) --in Input Markdown file (empty reads stdin)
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
//	tableFitWidth: (as: TableFitWidth) --table-fit-width Expand canvas width to fit tables
//	disableHighlighting: (as: DisableHighlighting) --disable-highlighting Disable syntax highlighting
//	codeTabWidth: (as: CodeTabWidth) --code-tab-width Tab width in code blocks (application default 4)
//	footnoteOrder: (as: FootnoteOrder) --footnote-order Ordering of authored vs link footnotes
//	opts: ... Input Markdown files and/or directories
func Md2view(options ...any) error {
	a, err := resolveCommandArgs(options...)
	if err != nil {
		return err
	}
	in, args := a.in, a.inputs
	var data []byte
	var baseDir string

	inPath := ""
	if in != nil {
		inPath = *in
	}

	if inPath == "" && len(args) > 0 {
		inPath = args[0]
	}

	if inPath == "" {
		stat, _ := os.Stdin.Stat()
		if (stat.Mode() & os.ModeCharDevice) == 0 {
			data, err = io.ReadAll(os.Stdin)
			if err == nil {
				baseDir, err = os.Getwd()
			}
		} else {
			return fmt.Errorf("no input file specified and no data piped to stdin")
		}
	} else {
		var f *os.File
		f, err = os.Open(inPath)
		if err != nil {
			return err
		}
		data, err = io.ReadAll(f)
		_ = f.Close()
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

	img, err := md2png.Render(data, opts)
	if err != nil {
		return err
	}

	driver.Main(func(s screen.Screen) {
		winWidth := img.Bounds().Dx()
		if winWidth <= 0 {
			winWidth = 800
		}
		winHeight := 800
		w, err := s.NewWindow(&screen.NewWindowOptions{
			Title:  "md2view",
			Width:  winWidth,
			Height: winHeight,
		})
		if err != nil {
			log.Fatalf("new window: %v", err)
		}
		defer w.Release()

		var b screen.Buffer
		defer func() {
			if b != nil {
				b.Release()
			}
		}()

		vp := NewViewport(img.Bounds().Size(), image.Point{X: winWidth, Y: winHeight})

		reloader := NewReloader(
			inPath,
			data,
			img,
			func(updatedData []byte) (image.Image, error) {
				return md2png.Render(updatedData, opts)
			},
			func(newImg image.Image) {
				vp.SetImageSize(newImg.Bounds().Size())
				w.Send(paint.Event{})
			},
		)
		reloader.Start()
		defer reloader.Stop()

		var sz size.Event

		for {
			e := w.NextEvent()
			switch e := e.(type) {
			case lifecycle.Event:
				if e.To == lifecycle.StageDead {
					return
				}
			case size.Event:
				sz = e
				if b != nil {
					b.Release()
				}
				b, err = s.NewBuffer(sz.Size())
				if err != nil {
					log.Fatal(err)
				}
				vp.SetWindowSize(sz.Size())
				w.Send(paint.Event{})
			case paint.Event:
				if sz.Bounds().Empty() || b == nil {
					continue
				}

				// Fill background
				draw.Draw(b.RGBA(), b.RGBA().Bounds(), image.NewUniform(opts.Theme.BG), image.Point{}, draw.Src)

				currentImg := reloader.LastGoodImage()
				if currentImg != nil {
					dr := vp.DestRect()
					xdraw.ApproxBiLinear.Scale(b.RGBA(), dr, currentImg, currentImg.Bounds(), draw.Src, nil)
				}

				w.Upload(image.Point{}, b, b.Bounds())
				w.Publish()
			case mouse.Event:
				if e.Direction == mouse.DirStep {
					center := image.Point{X: int(e.X), Y: int(e.Y)}
					if e.Modifiers&key.ModControl != 0 {
						switch e.Button {
						case mouse.ButtonWheelUp:
							vp.ZoomAt(1.15, center)
							w.Send(paint.Event{})
						case mouse.ButtonWheelDown:
							vp.ZoomAt(1.0/1.15, center)
							w.Send(paint.Event{})
						}
					} else {
						switch e.Button {
						case mouse.ButtonWheelUp:
							vp.Pan(image.Point{Y: 40})
							w.Send(paint.Event{})
						case mouse.ButtonWheelDown:
							vp.Pan(image.Point{Y: -40})
							w.Send(paint.Event{})
						}
					}
				}
			case key.Event:
				if e.Direction == key.DirPress {
					center := image.Point{X: sz.WidthPx / 2, Y: sz.HeightPx / 2}
					switch e.Code {
					case key.CodeEscape, key.CodeQ:
						return
					case key.CodeDownArrow:
						vp.Pan(image.Point{Y: -40})
						w.Send(paint.Event{})
					case key.CodeUpArrow:
						vp.Pan(image.Point{Y: 40})
						w.Send(paint.Event{})
					case key.CodeLeftArrow:
						vp.Pan(image.Point{X: 40})
						w.Send(paint.Event{})
					case key.CodeRightArrow:
						vp.Pan(image.Point{X: -40})
						w.Send(paint.Event{})
					case key.CodeEqualSign: // '+'
						vp.ZoomAt(1.15, center)
						w.Send(paint.Event{})
					case key.CodeHyphenMinus: // '-'
						vp.ZoomAt(1.0/1.15, center)
						w.Send(paint.Event{})
					case key.Code0, key.CodeKeypad0: // reset zoom to 100%
						vp.Reset()
						w.Send(paint.Event{})
					case key.CodeW: // fit width
						vp.FitWidthMode()
						w.Send(paint.Event{})
					case key.CodeF: // fit window
						vp.FitWindowMode()
						w.Send(paint.Event{})
					case key.CodeC: // recenter
						vp.Recenter()
						w.Send(paint.Event{})
					case key.CodeT, key.CodeHome: // scroll to top
						vp.ScrollToTop()
						w.Send(paint.Event{})
					case key.CodeR: // manual reload
						_, _ = reloader.ReloadNow()
						w.Send(paint.Event{})
					}
				}
			case error:
				log.Print(e)
			}
		}
	})
	return nil
}
