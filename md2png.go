package md2png

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/golang/freetype/truetype"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extensionAST "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gobolditalic"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Simple, dependency-light Markdown -> raster image renderer.
// Goals:
//  - Pure Go binary (no JS, no Python)
//  - Reasonable rendering: headings, paragraphs, lists, code blocks, hr, blockquotes
//  - Word wrap by width; adjustable width, margins, fonts, theme
//  - Export PNG, JPG, or GIF based on output extension
//
// Not a full HTML renderer; keep expectations practical.

var (
	ErrInvalidWidth          = errors.New("md2png: invalid width")
	ErrInvalidMargin         = errors.New("md2png: invalid margin")
	ErrInvalidFontSize       = errors.New("md2png: invalid font size")
	ErrInvalidMaxHeight      = errors.New("md2png: invalid max height")
	ErrNoDrawableWidth       = errors.New("md2png: margin leaves no useful drawable width")
	ErrImpossibleTableLayout = errors.New("md2png: table minimum width exceeds available canvas width")
	ErrResourceLimit         = errors.New("md2png: dimension exceeds resource limit")
	ErrPolicyDenied          = errors.New("md2png: image loading denied by policy")
	ErrSandboxViolation      = errors.New("md2png: path violates sandbox restrictions")
)

const (
	MaxAllowedWidth    = 32768
	MaxAllowedHeight   = 131072
	MaxTotalPixels     = 67108864 // 64 million pixels, e.g., 2048x32768
	MaxAllowedFontSize = 1024
)

var maxTotalPixels = int64(MaxTotalPixels) // Overridable for testing

// ---- Styles & theme ----

type SyntaxPalette struct {
	Keyword     color.Color
	String      color.Color
	Comment     color.Color
	Type        color.Color
	Number      color.Color
	Builtin     color.Color
	Punctuation color.Color
}

type Theme struct {
	BG          color.Color
	FG          color.Color
	Link        color.Color
	Warning     color.Color
	CodeBG      color.Color
	CodeFG      color.Color
	QuoteBar    color.Color
	HRule       color.Color
	TableHeader color.Color
	TableBorder color.Color
	Syntax      SyntaxPalette
}

var (
	// Light theme defaults
	lightTheme = Theme{
		BG:       color.RGBA{0xFF, 0xFF, 0xFF, 0xFF},
		FG:       color.RGBA{0x11, 0x11, 0x11, 0xFF},
		Link:     color.RGBA{0x06, 0x4F, 0xBD, 0xFF},
		Warning:  color.RGBA{0xD9, 0x51, 0x2C, 0xFF},
		CodeBG:   color.RGBA{0xF5, 0xF5, 0xF7, 0xFF},
		CodeFG:   color.RGBA{0x11, 0x11, 0x11, 0xFF},
		QuoteBar: color.RGBA{0xCC, 0xCC, 0xCC, 0xFF},
		HRule:    color.RGBA{0xDD, 0xDD, 0xDD, 0xFF},
		Syntax: SyntaxPalette{
			Keyword:     color.RGBA{0x00, 0x00, 0xFF, 0xFF},
			String:      color.RGBA{0xA3, 0x15, 0x15, 0xFF},
			Comment:     color.RGBA{0x00, 0x80, 0x00, 0xFF},
			Type:        color.RGBA{0x2B, 0x91, 0xAF, 0xFF},
			Number:      color.RGBA{0x09, 0x86, 0x58, 0xFF},
			Builtin:     color.RGBA{0x79, 0x5E, 0x26, 0xFF},
			Punctuation: color.RGBA{0x11, 0x11, 0x11, 0xFF},
		},
	}
	// Dark theme defaults
	darkTheme = Theme{
		BG:       color.RGBA{0x12, 0x12, 0x14, 0xFF},
		FG:       color.RGBA{0xEE, 0xEE, 0xF0, 0xFF},
		Link:     color.RGBA{0x58, 0xA6, 0xFF, 0xFF}, // High-contrast link for dark backgrounds
		Warning:  color.RGBA{0xF0, 0x88, 0x3E, 0xFF},
		CodeBG:   color.RGBA{0x1E, 0x1E, 0x22, 0xFF},
		CodeFG:   color.RGBA{0xEE, 0xEE, 0xF0, 0xFF},
		QuoteBar: color.RGBA{0x44, 0x44, 0x48, 0xFF},
		HRule:    color.RGBA{0x33, 0x33, 0x36, 0xFF},
		Syntax: SyntaxPalette{
			Keyword:     color.RGBA{0x56, 0x9C, 0xD6, 0xFF},
			String:      color.RGBA{0xCE, 0x91, 0x78, 0xFF},
			Comment:     color.RGBA{0x6A, 0x99, 0x55, 0xFF},
			Type:        color.RGBA{0x4E, 0xC9, 0xB0, 0xFF},
			Number:      color.RGBA{0xB5, 0xCE, 0xA8, 0xFF},
			Builtin:     color.RGBA{0xDC, 0xDC, 0xAA, 0xFF},
			Punctuation: color.RGBA{0xEE, 0xEE, 0xF0, 0xFF},
		},
	}
	linkColor    = color.RGBA{0x06, 0x4F, 0xBD, 0xFF}
)

// ---- Font loading ----

type FontAndFace struct {
	Font      *truetype.Font // Deprecated: legacy truetype font representation, preserved for backward compatibility
	SFNT      *sfnt.Font     // Modern OpenType/sfnt font representation
	Face      font.Face      // Active font face at baseSize
	baseSize  float64
	Fallbacks []*FontAndFace

	mu    sync.RWMutex
	faces map[int]font.Face
}

type Fonts struct {
	Regular    *FontAndFace
	Bold       *FontAndFace
	Mono       *FontAndFace
	Italic     *FontAndFace
	BoldItalic *FontAndFace
	Fallbacks  []*FontAndFace
}

type FontConfig struct {
	RegularPath    string
	BoldPath       string
	MonoPath       string
	ItalicPath     string
	BoldItalicPath string
	SizeBase       float64  // paragraph font size in pt
	FallbackPaths  []string // fallback TTF/OTF font paths for missing glyphs
}

func loadFontAndFace(fontBytes []byte, size float64) (*FontAndFace, error) {
	ot, err := opentype.Parse(fontBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse font: %w", err)
	}
	face, err := opentype.NewFace(ot, &opentype.FaceOptions{
		Size:    size,
		DPI:     96,
		Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create font face: %w", err)
	}

	// Legacy truetype parse for backwards compatibility
	tt, _ := truetype.Parse(fontBytes)

	return &FontAndFace{
		Font:     tt,
		SFNT:     ot,
		Face:     face,
		baseSize: size,
		faces:    make(map[int]font.Face),
	}, nil
}

func loadFonts(cfg FontConfig) (Fonts, error) {
	if cfg.SizeBase <= 0 || math.IsNaN(cfg.SizeBase) {
		cfg.SizeBase = 16
	}
	var f Fonts
	var err error

	loadStyle := func(path string, embedded []byte) (*FontAndFace, error) {
		if path != "" {
			b, e := os.ReadFile(path)
			if e != nil {
				return nil, e
			}
			return loadFontAndFace(b, cfg.SizeBase)
		}
		return loadFontAndFace(embedded, cfg.SizeBase)
	}

	if f.Regular, err = loadStyle(cfg.RegularPath, goregular.TTF); err != nil {
		return f, err
	}
	if f.Bold, err = loadStyle(cfg.BoldPath, gobold.TTF); err != nil {
		return f, err
	}
	if f.Mono, err = loadStyle(cfg.MonoPath, gomono.TTF); err != nil {
		return f, err
	}
	if f.Italic, err = loadStyle(cfg.ItalicPath, goitalic.TTF); err != nil {
		return f, err
	}
	if f.BoldItalic, err = loadStyle(cfg.BoldItalicPath, gobolditalic.TTF); err != nil {
		return f, err
	}

	var fallbacks []*FontAndFace
	for _, fbPath := range cfg.FallbackPaths {
		if fbPath == "" {
			continue
		}
		b, e := os.ReadFile(fbPath)
		if e != nil {
			return f, fmt.Errorf("failed to read fallback font %q: %w", fbPath, e)
		}
		fb, e := loadFontAndFace(b, cfg.SizeBase)
		if e != nil {
			return f, fmt.Errorf("failed to load fallback font %q: %w", fbPath, e)
		}
		fallbacks = append(fallbacks, fb)
	}
	f.Fallbacks = fallbacks

	attachFallbacks := func(target *FontAndFace) {
		if target != nil {
			target.Fallbacks = append(target.Fallbacks, fallbacks...)
		}
	}
	attachFallbacks(f.Regular)
	attachFallbacks(f.Bold)
	attachFallbacks(f.Mono)
	attachFallbacks(f.Italic)
	attachFallbacks(f.BoldItalic)

	return f, nil
}

func (ff *FontAndFace) HasGlyph(r rune) bool {
	if ff == nil {
		return false
	}
	if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
		return true
	}
	if ff.SFNT != nil {
		var b sfnt.Buffer
		idx, err := ff.SFNT.GlyphIndex(&b, r)
		if err == nil && idx != 0 {
			return true
		}
	} else if ff.Face != nil {
		_, ok := ff.Face.GlyphAdvance(r)
		if ok {
			return true
		}
	}
	return false
}

func (ff *FontAndFace) FindFaceForRune(r rune) *FontAndFace {
	if ff == nil {
		return nil
	}
	if ff.HasGlyph(r) {
		return ff
	}
	for _, fb := range ff.Fallbacks {
		if fb.HasGlyph(r) {
			return fb
		}
	}
	return ff
}

type textRun struct {
	fnt  *FontAndFace
	text string
}

func (ff *FontAndFace) segmentRuns(s string) []textRun {
	if ff == nil || len(s) == 0 {
		return nil
	}
	if len(ff.Fallbacks) == 0 {
		return []textRun{{fnt: ff, text: s}}
	}

	var runs []textRun
	var currentFnt *FontAndFace
	var currentRun []rune

	for _, r := range s {
		targetFnt := ff.FindFaceForRune(r)
		switch currentFnt {
		case nil:
			currentFnt = targetFnt
			currentRun = append(currentRun, r)
		case targetFnt:
			currentRun = append(currentRun, r)
		default:
			runs = append(runs, textRun{fnt: currentFnt, text: string(currentRun)})
			currentFnt = targetFnt
			currentRun = []rune{r}
		}
	}
	if len(currentRun) > 0 {
		runs = append(runs, textRun{fnt: currentFnt, text: string(currentRun)})
	}
	return runs
}

func (ff *FontAndFace) getFace(size float64) font.Face {
	if ff == nil {
		return nil
	}
	if size <= 0 || math.IsNaN(size) {
		size = ff.baseSize
	}
	if size <= 0 {
		size = 16
	}
	if math.Abs(size-ff.baseSize) < 0.001 && ff.Face != nil {
		return ff.Face
	}
	key := int(math.Round(size * 100))

	ff.mu.RLock()
	if ff.faces != nil {
		if f, ok := ff.faces[key]; ok {
			ff.mu.RUnlock()
			return f
		}
	}
	ff.mu.RUnlock()

	ff.mu.Lock()
	defer ff.mu.Unlock()
	if ff.faces == nil {
		ff.faces = make(map[int]font.Face)
	}
	if f, ok := ff.faces[key]; ok {
		return f
	}

	if ff.SFNT != nil {
		face, err := opentype.NewFace(ff.SFNT, &opentype.FaceOptions{
			Size:    size,
			DPI:     96,
			Hinting: font.HintingFull,
		})
		if err == nil {
			ff.faces[key] = face
			return face
		}
	}
	return ff.Face
}

// ---- Layout primitives ----

type canvas struct {
	dl      *DisplayList
	w, h    int
	maxH    int // Maximum permitted height
	margin  int
	cursorY int
	lineGap int // pixels between text lines
	th      Theme
	fonts   Fonts
	ptSize  float64
}

func newCanvas(width int, margin int, th Theme, fonts Fonts, ptSize float64, maxH int) *canvas {
	startH := 1024
	if maxH > 0 && startH > maxH {
		startH = maxH
	}

	dl := &DisplayList{
		Width:   width,
		Height:  startH,
		BGColor: th.BG,
	}

	return &canvas{
		dl:      dl,
		w:       width,
		h:       startH,
		maxH:    maxH,
		margin:  margin,
		cursorY: margin,
		lineGap: 4,
		th:      th,
		fonts:   fonts,
		ptSize:  ptSize,
	}
}

func (c *canvas) ensureHeightAbs(targetY int) {
	if c.maxH > 0 && targetY > c.maxH {
		panic(fmt.Errorf("md2png: maximum output height limit exceeded (%d > %d)", targetY, c.maxH))
	}

	if int64(c.w)*int64(targetY) > maxTotalPixels {
		maxPermitted := int(maxTotalPixels / int64(c.w))
		panic(fmt.Errorf("md2png: maximum output height limit exceeded (%d > %d, pixel budget)", targetY, maxPermitted))
	}
	if targetY > c.h {
		c.h = targetY
	}
}

func (c *canvas) fontStyleFor(fnt *FontAndFace) FontStyle {
	if fnt == nil {
		return FontStyleRegular
	}
	switch fnt {
	case c.fonts.Bold:
		return FontStyleBold
	case c.fonts.Italic:
		return FontStyleItalic
	case c.fonts.BoldItalic:
		return FontStyleBoldItalic
	case c.fonts.Mono:
		return FontStyleMono
	default:
		return FontStyleRegular
	}
}

func (c *canvas) drawString(fnt *FontAndFace, size float64, col color.Color, s string, x, baseline int) int {
	if fnt == nil || s == "" {
		return x
	}
	style := c.fontStyleFor(fnt)
	c.dl.AddText(s, fnt, style, size, col, image.Pt(x, baseline))
	adv := int(measureWidth(fnt, size, s))
	return x + adv
}

func getNodeText(n ast.Node, md []byte) string {
	switch n := n.(type) {
	case *ast.Text:
		return string(n.Segment.Value(md))
	case *ast.String:
		return string(n.Value)
	}

	var b []byte
	if n.Type() == ast.TypeBlock {
		lines := n.Lines()
		for i := 0; i < lines.Len(); i++ {
			line := lines.At(i)
			b = append(b, line.Value(md)...)
		}
	} else if n.Type() == ast.TypeInline {
		b = n.Text(md) //nolint:staticcheck
	}
	return string(b)
}

func measureWidth(fnt *FontAndFace, size float64, s string) float64 {
	if fnt == nil || s == "" {
		return 0
	}
	runs := fnt.segmentRuns(s)
	var total fixed.Int26_6
	for _, run := range runs {
		face := run.fnt.getFace(size)
		if face == nil {
			continue
		}
		var d font.Drawer
		d.Face = face
		total += d.MeasureString(run.text)
	}
	return float64(total.Round())
}

func (c *canvas) addVSpace(px int) {
	c.ensureHeightAbs(c.cursorY + px)
	c.cursorY += px
}

func (c *canvas) drawHRule() {
	y := c.cursorY + 4
	c.ensureHeightAbs(y + 2)
	rect := image.Rect(c.margin, y, c.w-c.margin, y+2)
	c.dl.AddRect(rect, c.th.HRule)
	c.cursorY = y + 10
}

func (c *canvas) drawBlockquoteBar(topY, height int) {
	x0 := c.margin
	c.ensureHeightAbs(topY + height)
	rect := image.Rect(x0, topY, x0+4, topY+height)
	c.dl.AddRect(rect, c.th.QuoteBar)
}

type codeSpan struct {
	Text  string
	Color color.Color
}

func syntaxColorFor(tokType chroma.TokenType, palette SyntaxPalette, fallback color.Color) color.Color {
	var c color.Color
	if tokType == chroma.NameBuiltin || tokType == chroma.NameBuiltinPseudo {
		c = palette.Builtin
	} else {
		switch tokType.Category() {
		case chroma.Name:
			c = palette.Type
		case chroma.Number:
			c = palette.Number
		case chroma.Operator, chroma.Punctuation:
			c = palette.Punctuation
		case chroma.Keyword:
			c = palette.Keyword
		case chroma.String:
			c = palette.String
		case chroma.Comment:
			c = palette.Comment
		}
	}

	if c == nil {
		return fallback
	}
	if _, _, _, a := c.RGBA(); a == 0 {
		return fallback
	}
	return c
}

func (r *renderer) plainCodeSpans(text string, th Theme) [][]codeSpan {
	var lines [][]codeSpan
	parts := strings.Split(text, "\n")
	for _, part := range parts {
		if part == "" {
			lines = append(lines, []codeSpan{})
		} else {
			lines = append(lines, []codeSpan{{Text: part, Color: th.FG}})
		}
	}
	if len(lines) == 0 {
		lines = append(lines, []codeSpan{})
	}
	return lines
}

func (r *renderer) tokenizeCodeBlock(text, lang string, th Theme, disableHighlight bool) [][]codeSpan {
	var lines [][]codeSpan
	if disableHighlight || lang == "" {
		lines = r.plainCodeSpans(text, th)
	} else {
		lexer := lexers.Get(lang)
		if lexer == nil {
			lines = r.plainCodeSpans(text, th)
		} else {
			lexer = chroma.Coalesce(lexer)
			iterator, err := lexer.Tokenise(nil, text)
			if err != nil {
				lines = r.plainCodeSpans(text, th)
			} else {
				var currentLine []codeSpan
				for _, t := range iterator.Tokens() {
					col := syntaxColorFor(t.Type, th.Syntax, th.FG)
					parts := strings.Split(t.Value, "\n")
					for i, part := range parts {
						if i > 0 {
							lines = append(lines, currentLine)
							currentLine = nil
						}
						if part != "" {
							currentLine = append(currentLine, codeSpan{Text: part, Color: col})
						}
					}
				}
				// Add the final line unconditionally to match strings.Split("\n") behavior.
				lines = append(lines, currentLine)
			}
		}
	}
	return normalizeCodeSpans(lines, r.opts.CodeTabWidth)
}

func normalizeCodeSpans(lines [][]codeSpan, tabWidth int) [][]codeSpan {
	if tabWidth <= 0 {
		tabWidth = 4
	}

	var newLines [][]codeSpan
	for _, line := range lines {
		var newLine []codeSpan
		col := 0
		for _, span := range line {
			var b strings.Builder
			lastWritten := 0
			for i, w := 0, 0; i < len(span.Text); i += w {
				r, width := utf8.DecodeRuneInString(span.Text[i:])
				w = width

				switch r {
				case '\t':
					b.WriteString(span.Text[lastWritten:i])
					spaces := tabWidth - (col % tabWidth)
					b.WriteString(strings.Repeat(" ", spaces))
					col += spaces
					lastWritten = i + w
				case '\r', '\n', '\f', '\v', '\u2028', '\u2029', '\u0085':
					b.WriteString(span.Text[lastWritten:i])
					// Discard or normalize control whitespace to space.
					lastWritten = i + w
				default:
					col++
				}
			}
			b.WriteString(span.Text[lastWritten:])
			if b.Len() > 0 {
				newLine = append(newLine, codeSpan{Text: b.String(), Color: span.Color})
			}
		}
		newLines = append(newLines, newLine)
	}
	return newLines
}

func wrapCodeSpans(ff *FontAndFace, size float64, spans [][]codeSpan, maxWidth float64) [][]codeSpan {
	if maxWidth <= 0 {
		return spans
	}
	var result [][]codeSpan
	for _, line := range spans {
		var currentLine []codeSpan
		currentWidth := 0.0

		flush := func() {
			if len(currentLine) > 0 {
				result = append(result, currentLine)
				currentLine = nil
				currentWidth = 0.0
			}
		}

		for _, span := range line {
			if span.Text == "" {
				continue
			}

			tokens := splitTextPreserveSpaces(span.Text)
			for _, token := range tokens {
				if token == "" {
					continue
				}
				tokenWidth := measureWidth(ff, size, token)
				if currentWidth+tokenWidth <= maxWidth {
					currentLine = append(currentLine, codeSpan{Text: token, Color: span.Color})
					currentWidth += tokenWidth
					continue
				}

				for _, r := range token {
					charStr := string(r)
					charW := measureWidth(ff, size, charStr)

					if currentWidth > 0 && currentWidth+charW > maxWidth {
						flush()
					}

					if len(currentLine) > 0 && currentLine[len(currentLine)-1].Color == span.Color {
						currentLine[len(currentLine)-1].Text += charStr
					} else {
						currentLine = append(currentLine, codeSpan{Text: charStr, Color: span.Color})
					}
					currentWidth += charW
				}
			}
		}
		if len(currentLine) > 0 {
			result = append(result, currentLine)
		} else if len(line) == 0 {
			result = append(result, []codeSpan{})
		}
	}
	if len(result) == 0 {
		return [][]codeSpan{{}}
	}
	return result
}

func (c *canvas) drawCodeBlock(spans [][]codeSpan, left, right int, size float64) {
	pad := 10
	top := c.cursorY
	mono := c.fonts.Mono
	lines := wrapCodeSpans(mono, size, spans, float64(right-left-2*pad))
	lineHeight := int(size * 1.4)
	height := len(lines)*lineHeight + 2*pad + 6

	c.ensureHeightAbs(top + height + 6)

	// bg
	rect := image.Rect(left, top, right, top+height)
	c.dl.AddRect(rect, c.th.CodeBG)

	// draw text
	y := top + pad + int(size)
	for _, ln := range lines {
		x := float64(left + pad)
		for _, span := range ln {
			if span.Text == "" {
				continue
			}
			newX := c.drawString(mono, size, span.Color, span.Text, int(x), y)
			x = float64(newX)
		}
		y += lineHeight
	}
	c.cursorY = top + height + 6
}

func scaleImage(img image.Image, targetWidth, targetHeight int) image.Image {
	if img == nil || targetWidth <= 0 || targetHeight <= 0 {
		return img
	}
	bounds := img.Bounds()
	if bounds.Dx() == targetWidth && bounds.Dy() == targetHeight {
		return img
	}
	dst := image.NewRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, bounds, xdraw.Over, nil)
	return dst
}

func scaleImageToWidth(img image.Image, maxWidth int) image.Image {
	if img == nil {
		return nil
	}
	if maxWidth <= 0 {
		return img
	}
	bounds := img.Bounds()
	if bounds.Dx() <= maxWidth {
		return img
	}
	scale := float64(maxWidth) / float64(bounds.Dx())
	height := int(float64(bounds.Dy()) * scale)
	if height <= 0 {
		height = 1
	}
	return scaleImage(img, maxWidth, height)
}

// imageDimensionRequest keeps source geometry, authored size presence and
// rendering limits together. Presence is independent of the requested value.
type imageDimensionRequest struct {
	OriginalWidth, OriginalHeight   int
	RequestedWidth, RequestedHeight int
	HasWidth, HasHeight             bool
	AllowUpscale                    bool
	AvailableWidth                  int
	Policy                          ImagePolicy
}

func computeImageDimensions(request imageDimensionRequest) (int, int) {
	if request.OriginalWidth <= 0 || request.OriginalHeight <= 0 {
		return request.OriginalWidth, request.OriginalHeight
	}

	targetW := request.OriginalWidth
	targetH := request.OriginalHeight

	if request.HasWidth && request.HasHeight {
		targetW = request.RequestedWidth
		targetH = request.RequestedHeight
	} else if request.HasWidth {
		targetW = request.RequestedWidth
		targetH = int(math.Round(float64(request.OriginalHeight) * float64(targetW) / float64(request.OriginalWidth)))
		if targetH < 1 {
			targetH = 1
		}
	} else if request.HasHeight {
		targetH = request.RequestedHeight
		targetW = int(math.Round(float64(request.OriginalWidth) * float64(targetH) / float64(request.OriginalHeight)))
		if targetW < 1 {
			targetW = 1
		}
	}

	// Never upscale by default unless explicitly requested:
	if !request.AllowUpscale {
		if !request.HasWidth && !request.HasHeight {
			if targetW > request.OriginalWidth {
				targetW = request.OriginalWidth
			}
			if targetH > request.OriginalHeight {
				targetH = request.OriginalHeight
			}
		}
	}

	// Clamp to available content width:
	if request.AvailableWidth > 0 && targetW > request.AvailableWidth {
		scale := float64(request.AvailableWidth) / float64(targetW)
		targetW = request.AvailableWidth
		targetH = int(math.Round(float64(targetH) * scale))
		if targetH < 1 {
			targetH = 1
		}
	}

	// Clamp to ImagePolicy limits:
	if request.Policy.MaxImageWidth > 0 && targetW > request.Policy.MaxImageWidth {
		scale := float64(request.Policy.MaxImageWidth) / float64(targetW)
		targetW = request.Policy.MaxImageWidth
		targetH = int(math.Round(float64(targetH) * scale))
		if targetH < 1 {
			targetH = 1
		}
	}
	if request.Policy.MaxImageHeight > 0 && targetH > request.Policy.MaxImageHeight {
		scale := float64(request.Policy.MaxImageHeight) / float64(targetH)
		targetH = request.Policy.MaxImageHeight
		targetW = int(math.Round(float64(targetW) * scale))
		if targetW < 1 {
			targetW = 1
		}
	}
	if request.Policy.MaxImagePixels > 0 && targetW > 0 && targetH > 0 {
		maxPix := int64(request.Policy.MaxImagePixels)
		if int64(targetW)*int64(targetH) > maxPix {
			scale := math.Sqrt(float64(maxPix) / float64(int64(targetW)*int64(targetH)))
			targetW = int(float64(targetW) * scale)
			targetH = int(float64(targetH) * scale)
			if targetW < 1 {
				targetW = 1
			}
			if targetH < 1 {
				targetH = 1
			}
		}
	}

	return targetW, targetH
}

type imageAttributeTransformer struct{}

var imageKVRegex = regexp.MustCompile(`([a-zA-Z0-9_.-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\s}]+)))?`)

func isImageAttrKey(k string) bool {
	switch k {
	case "width", "w", "height", "h", "align", "upscale", "allow-upscale", "left", "center", "right":
		return true
	}
	if strings.HasPrefix(k, ".") {
		cls := strings.TrimPrefix(k, ".")
		switch cls {
		case "left", "center", "right", "align-left", "align-center", "align-right":
			return true
		}
	}
	return false
}

func (t *imageAttributeTransformer) Transform(node *ast.Document, reader text.Reader, pc parser.Context) {
	source := reader.Source()
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		img, ok := n.(*ast.Image)
		if !ok {
			return ast.WalkContinue, nil
		}

		next := img.NextSibling()
		if next == nil {
			return ast.WalkContinue, nil
		}
		firstText, ok := next.(*ast.Text)
		if !ok {
			return ast.WalkContinue, nil
		}

		firstVal := string(firstText.Segment.Value(source))
		trimmedFirst := strings.TrimLeft(firstVal, " \t")
		if !strings.HasPrefix(trimmedFirst, "{") {
			return ast.WalkContinue, nil
		}

		// Gather text across consecutive Text nodes until '}'
		var combined strings.Builder
		var textNodes []*ast.Text
		cur := next
		foundEnd := false
		for cur != nil {
			tn, ok := cur.(*ast.Text)
			if !ok {
				break
			}
			textNodes = append(textNodes, tn)
			v := string(tn.Segment.Value(source))
			combined.WriteString(v)
			if strings.Contains(v, "}") {
				foundEnd = true
				break
			}
			cur = cur.NextSibling()
		}

		if !foundEnd {
			return ast.WalkContinue, nil
		}

		fullStr := combined.String()
		openIdx := strings.Index(fullStr, "{")
		closeIdx := strings.Index(fullStr, "}")
		if openIdx >= closeIdx {
			return ast.WalkContinue, nil
		}

		rawAttrs := fullStr[openIdx+1 : closeIdx]
		tailStr := fullStr[closeIdx+1:]

		matches := imageKVRegex.FindAllStringSubmatch(rawAttrs, -1)
		hasKnownAttr := false
		for _, m := range matches {
			k := strings.ToLower(m[1])
			if isImageAttrKey(k) {
				hasKnownAttr = true
				break
			}
		}
		if !hasKnownAttr {
			return ast.WalkContinue, nil
		}

		for _, m := range matches {
			key := strings.ToLower(m[1])
			val := m[2]
			if val == "" {
				val = m[3]
			}
			if val == "" {
				val = m[4]
			}
			if val == "" {
				if key == "center" || key == "left" || key == "right" {
					img.SetAttributeString("align", key)
					continue
				}
				if strings.HasPrefix(key, ".") {
					cls := strings.TrimPrefix(key, ".")
					if cls == "center" || cls == "left" || cls == "right" {
						img.SetAttributeString("align", cls)
					} else if strings.HasPrefix(cls, "align-") {
						img.SetAttributeString("align", strings.TrimPrefix(cls, "align-"))
					}
					continue
				}
			}
			img.SetAttributeString(key, val)
		}

		parent := firstText.Parent()
		for i := 0; i < len(textNodes)-1; i++ {
			parent.RemoveChild(parent, textNodes[i])
		}
		lastNode := textNodes[len(textNodes)-1]
		if strings.TrimSpace(tailStr) == "" {
			parent.RemoveChild(parent, lastNode)
		} else {
			lastNode.Segment = text.NewSegment(lastNode.Segment.Stop-len(tailStr), lastNode.Segment.Stop)
		}

		return ast.WalkContinue, nil
	})
}

// ---- Markdown -> draw ----

type renderer struct {
	c              *canvas
	baseSize       float64
	linkFootnotes  bool
	imageFootnotes bool
	footnoteOrder  FootnoteOrder
	footnoteIndex  map[string]int
	footnotes      []string
	authoredCount  int
	footnotesDrawn bool
	authoredDrawn  bool
	baseDir        string
	imageCache     map[string]image.Image
	cacheKeys      []string
	imageResolvers map[string]imageResolver
	httpClient     *http.Client
	imagePolicy    ImagePolicy
	diagPolicy     DiagnosticPolicy
	diagnostics    []Diagnostic
	renderErr      error
	htmlState      htmlExtractionState
	imageMemo      map[string]*memoizedImage
	isPreflight    bool
	opts           RenderOptions
}

type memoizedImage struct {
	img image.Image
	err error
}

type imageResolver func(dest string) (cacheKey string, loader func() (image.Image, error), err error)

const (
	listIndentStep  = 32
	listMarkerWidth = 28
	listMarkerGap   = 8
)

type textToken struct {
	text           string
	font           *FontAndFace
	size           float64
	color          color.Color
	underline      bool
	strikethrough  bool
	isTaskCheckBox bool
	isChecked      bool
	newline        bool
	image          image.Image
	imgAlign       string
	center         bool
}

func (r *renderer) resolveImageDimensionsAndAlignment(imgNode *ast.Image, img image.Image) (int, int, string) {
	bounds := img.Bounds()
	origW := bounds.Dx()
	origH := bounds.Dy()

	attrs := make(map[string]string)
	if imgNode != nil {
		for _, attr := range imgNode.Attributes() {
			attrs[strings.ToLower(string(attr.Name))] = fmt.Sprint(attr.Value)
		}
	}

	align := ""
	if a, ok := attrs["align"]; ok {
		align = strings.ToLower(strings.TrimSpace(a))
	}
	for _, k := range []string{"left", "center", "right"} {
		if _, ok := attrs[k]; ok {
			align = k
		}
	}

	allowUpscale := false
	if u, ok := attrs["upscale"]; ok {
		allowUpscale = (u == "true" || u == "1" || u == "")
	}
	if u, ok := attrs["allow-upscale"]; ok {
		allowUpscale = (u == "true" || u == "1" || u == "")
	}

	parseDim := func(keys ...string) (int, bool) {
		for _, k := range keys {
			val, ok := attrs[k]
			if !ok {
				continue
			}
			val = strings.TrimSpace(strings.ToLower(val))
			if strings.HasSuffix(val, "%") {
				pctStr := strings.TrimSuffix(val, "%")
				if pct, err := strconv.ParseFloat(pctStr, 64); err == nil && pct > 0 {
					availW := r.c.w - 2*r.c.margin
					if availW <= 0 {
						availW = r.c.w
					}
					dim := int(math.Round(float64(availW) * pct / 100.0))
					return dim, true
				}
			}
			val = strings.TrimSuffix(val, "px")
			if d, err := strconv.Atoi(val); err == nil && d > 0 {
				return d, true
			}
		}
		return 0, false
	}

	reqW, hasW := parseDim("width", "w")
	reqH, hasH := parseDim("height", "h")

	availContentW := r.c.w - 2*r.c.margin
	if availContentW <= 0 {
		availContentW = r.c.w
	}

	targetW, targetH := computeImageDimensions(imageDimensionRequest{
		OriginalWidth: origW, OriginalHeight: origH,
		RequestedWidth: reqW, RequestedHeight: reqH,
		HasWidth: hasW, HasHeight: hasH,
		AllowUpscale:   allowUpscale,
		AvailableWidth: availContentW,
		Policy:         r.imagePolicy,
	})
	return targetW, targetH, align
}

func (r *renderer) ensureFootnote(raw string) int {
	if strings.TrimSpace(raw) == "" {
		return 0
	}
	if r.footnoteIndex == nil {
		r.footnoteIndex = make(map[string]int)
	}
	if idx, ok := r.footnoteIndex[raw]; ok {
		return idx
	}
	var idx int
	if r.footnoteOrder == FootnoteOrderLinksFirst {
		idx = len(r.footnotes) + 1
	} else {
		idx = r.authoredCount + len(r.footnotes) + 1
	}
	r.footnoteIndex[raw] = idx
	r.footnotes = append(r.footnotes, raw)
	return idx
}

func (r *renderer) appendFootnoteMarker(out *[]textToken, size float64, index int) {
	if out == nil || index <= 0 {
		return
	}
	markerSize := size * 0.75
	if markerSize <= 0 {
		markerSize = r.baseSize * 0.75
	}
	if markerSize <= 0 {
		markerSize = r.baseSize
	}
	*out = append(*out, textToken{
		text:  fmt.Sprintf("[%d]", index),
		font:  r.c.fonts.Regular,
		size:  markerSize,
		color: r.c.th.FG,
	})
}

func (r *renderer) checkDimensions(width, height int) error {
	if r.imagePolicy.MaxImageWidth > 0 && width > r.imagePolicy.MaxImageWidth {
		return fmt.Errorf("%w: image width %d exceeds maximum allowed width %d", ErrResourceLimit, width, r.imagePolicy.MaxImageWidth)
	}
	if r.imagePolicy.MaxImageHeight > 0 && height > r.imagePolicy.MaxImageHeight {
		return fmt.Errorf("%w: image height %d exceeds maximum allowed height %d", ErrResourceLimit, height, r.imagePolicy.MaxImageHeight)
	}
	if r.imagePolicy.MaxImagePixels > 0 {
		if width > 0 && height > 0 {
			maxPixels := int64(r.imagePolicy.MaxImagePixels)
			w := int64(width)
			h := int64(height)
			if w > maxPixels/h || (w*h) > maxPixels {
				return fmt.Errorf("%w: image pixels (%dx%d) exceeds maximum allowed pixels %d", ErrResourceLimit, width, height, r.imagePolicy.MaxImagePixels)
			}
		}
	}
	return nil
}

func (r *renderer) ensureImageResolvers() {
	if r.httpClient == nil {
		if r.imagePolicy.HTTPClient != nil {
			clientCopy := *r.imagePolicy.HTTPClient
			origCheckRedirect := clientCopy.CheckRedirect
			clientCopy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
					return fmt.Errorf("%w: disallowed redirect scheme %q", ErrPolicyDenied, req.URL.Scheme)
				}
				if origCheckRedirect != nil {
					if err := origCheckRedirect(req, via); err != nil {
						if errors.Is(err, http.ErrUseLastResponse) {
							return http.ErrUseLastResponse
						}
						return fmt.Errorf("%w: redirect rejected: %w", ErrPolicyDenied, err)
					}
				}
				if len(via) >= 10 {
					return fmt.Errorf("%w: stopped after 10 redirects", ErrPolicyDenied)
				}
				return nil
			}
			r.httpClient = &clientCopy
		} else {
			r.httpClient = &http.Client{
				Timeout: 15 * time.Second,
				CheckRedirect: func(req *http.Request, via []*http.Request) error {
					if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
						return fmt.Errorf("%w: disallowed redirect scheme %q", ErrPolicyDenied, req.URL.Scheme)
					}
					if len(via) >= 10 {
						return fmt.Errorf("%w: stopped after 10 redirects", ErrPolicyDenied)
					}
					return nil
				},
			}
		}
	}
	if r.imageResolvers != nil {
		return
	}
	r.imageResolvers = map[string]imageResolver{
		"":      r.resolveLocalImage,
		"file":  r.resolveLocalImage,
		"http":  r.resolveRemoteImage,
		"https": r.resolveRemoteImage,
	}
}

func (r *renderer) loadImage(dest string) (image.Image, error) {
	if strings.TrimSpace(dest) == "" {
		return nil, errors.New("md2png: empty image destination")
	}
	r.ensureImageResolvers()
	dest = strings.TrimSpace(dest)
	scheme := ""
	if idx := strings.Index(dest, ":"); idx != -1 {
		candidate := strings.ToLower(dest[:idx])
		if len(candidate) == 1 && unicode.IsLetter(rune(candidate[0])) {
			// Windows drive letter like C:\ or C:/
			scheme = ""
		} else {
			valid := true
			for i, ch := range candidate {
				if i == 0 {
					if !unicode.IsLetter(ch) {
						valid = false
						break
					}
				} else {
					if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && ch != '+' && ch != '-' && ch != '.' {
						valid = false
						break
					}
				}
			}
			if valid {
				scheme = candidate
			}
		}
	}
	resolver, ok := r.imageResolvers[scheme]
	if !ok {
		if scheme != "" {
			return nil, fmt.Errorf("%w: unsupported image scheme: %s", ErrPolicyDenied, scheme)
		}
		return nil, fmt.Errorf("md2png: unsupported image destination: %s", dest)
	}
	cacheKey, loader, err := resolver(dest)
	if err != nil {
		return nil, err
	}
	if cacheKey == "" {
		cacheKey = dest
	}
	if r.imageMemo != nil {
		if memo, ok := r.imageMemo[cacheKey]; ok {
			return memo.img, memo.err
		}
	}

	if r.imageCache != nil {
		if img, ok := r.imageCache[cacheKey]; ok {
			return img, nil
		}
	}

	if loader == nil {
		return nil, fmt.Errorf("md2png: resolver for %q returned nil loader", dest)
	}
	img, err := loader()
	if r.imageMemo != nil && r.isPreflight {
		r.imageMemo[cacheKey] = &memoizedImage{img: img, err: err}
	}
	if err != nil {
		return nil, err
	}

	maxItems := r.imagePolicy.MaxCacheItems
	if maxItems > 0 {
		if r.imageCache == nil {
			r.imageCache = make(map[string]image.Image)
		}
		if _, ok := r.imageCache[cacheKey]; !ok {
			for len(r.imageCache) >= maxItems && len(r.cacheKeys) > 0 {
				oldest := r.cacheKeys[0]
				r.cacheKeys = r.cacheKeys[1:]
				delete(r.imageCache, oldest)
			}
			r.imageCache[cacheKey] = img
			r.cacheKeys = append(r.cacheKeys, cacheKey)
		} else {
			r.imageCache[cacheKey] = img
		}
	}
	return img, nil
}

func (r *renderer) resolveLocalImage(dest string) (string, func() (image.Image, error), error) {
	if !r.imagePolicy.AllowLocal {
		return "", nil, fmt.Errorf("%w: local image loading is disabled", ErrPolicyDenied)
	}

	path := strings.TrimSpace(dest)
	isFileURL := false
	if strings.HasPrefix(strings.ToLower(path), "file:") {
		isFileURL = true
		path = path[5:]
		if strings.HasPrefix(path, "//localhost/") {
			path = path[11:]
		} else if strings.HasPrefix(path, "//localhost") {
			path = path[11:]
		} else if strings.HasPrefix(path, "//") {
			path = path[2:]
		}
	}

	if unescaped, err := url.PathUnescape(path); err == nil {
		path = unescaped
	}

	baseDir := strings.TrimSpace(r.baseDir)
	if baseDir == "" {
		if wd, err := os.Getwd(); err == nil {
			baseDir = wd
		}
	}
	if !filepath.IsAbs(baseDir) {
		if abs, err := filepath.Abs(baseDir); err == nil {
			baseDir = abs
		}
	}
	baseDir = filepath.Clean(baseDir)

	if r.imagePolicy.SandboxLocal {
		// Reject absolute paths
		if filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, "\\") ||
			(len(path) >= 2 && unicode.IsLetter(rune(path[0])) && path[1] == ':') {
			return "", nil, fmt.Errorf("%w: absolute paths are not permitted in sandboxed mode", ErrSandboxViolation)
		}

		// Reject file:// bypasses that specify absolute paths
		if isFileURL && (strings.HasPrefix(path, "/") || strings.HasPrefix(path, "\\") || filepath.IsAbs(path)) {
			return "", nil, fmt.Errorf("%w: file:// absolute access is not permitted in sandboxed mode", ErrSandboxViolation)
		}

		// Lexical clean check for traversal
		cleanedRel := filepath.Clean(path)
		if cleanedRel == ".." || strings.HasPrefix(cleanedRel, ".."+string(filepath.Separator)) || strings.HasPrefix(cleanedRel, "../") {
			return "", nil, fmt.Errorf("%w: path traversal outside sandbox is not permitted", ErrSandboxViolation)
		}

		targetPath := filepath.Join(baseDir, cleanedRel)
		rel, err := filepath.Rel(baseDir, targetPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", nil, fmt.Errorf("%w: path escapes base directory", ErrSandboxViolation)
		}

		// Symlink canonicalization check
		canonicalBase := baseDir
		if evalBase, err := filepath.EvalSymlinks(baseDir); err == nil {
			canonicalBase = filepath.Clean(evalBase)
		}

		// Check if target or any existing ancestor escapes via symlink
		if _, err := os.Lstat(targetPath); err == nil {
			if canonicalTarget, err := filepath.EvalSymlinks(targetPath); err == nil {
				relTarget, err := filepath.Rel(canonicalBase, canonicalTarget)
				if err != nil || relTarget == ".." || strings.HasPrefix(relTarget, ".."+string(filepath.Separator)) {
					return "", nil, fmt.Errorf("%w: symlink target %q escapes base directory", ErrSandboxViolation, canonicalTarget)
				}
			}
		} else {
			// Find deepest existing ancestor to check for symlink escapes in parent dirs
			curr := targetPath
			for {
				parent := filepath.Dir(curr)
				if parent == curr || parent == "." {
					break
				}
				if _, statErr := os.Lstat(parent); statErr == nil {
					if evalParent, evalErr := filepath.EvalSymlinks(parent); evalErr == nil {
						relParent, relErr := filepath.Rel(canonicalBase, evalParent)
						if relErr != nil || relParent == ".." || strings.HasPrefix(relParent, ".."+string(filepath.Separator)) {
							return "", nil, fmt.Errorf("%w: symlink parent directory escapes base directory", ErrSandboxViolation)
						}
					}
					break
				}
				curr = parent
			}
		}

		loader := func() (image.Image, error) {
			f, err := os.Open(targetPath)
			if err != nil {
				return nil, err
			}
			defer func() { _ = f.Close() }()

			cfg, _, err := image.DecodeConfig(f)
			if err != nil {
				return nil, err
			}
			if err := r.checkDimensions(cfg.Width, cfg.Height); err != nil {
				return nil, err
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
			img, _, err := image.Decode(f)
			if err != nil {
				return nil, err
			}
			return img, nil
		}
		return targetPath, loader, nil
	}

	// Non-sandboxed (trusted) mode:
	cleaned := path
	if !filepath.IsAbs(cleaned) {
		if baseDir != "" {
			cleaned = filepath.Join(baseDir, cleaned)
		}
	}
	cleaned = filepath.Clean(cleaned)
	if !filepath.IsAbs(cleaned) {
		if abs, err := filepath.Abs(cleaned); err == nil {
			cleaned = abs
		}
	}

	loader := func() (image.Image, error) {
		f, err := os.Open(cleaned)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()

		cfg, _, err := image.DecodeConfig(f)
		if err != nil {
			return nil, err
		}
		if err := r.checkDimensions(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		img, _, err := image.Decode(f)
		if err != nil {
			return nil, err
		}
		return img, nil
	}
	return cleaned, loader, nil
}

func (r *renderer) resolveRemoteImage(dest string) (string, func() (image.Image, error), error) {
	if !r.imagePolicy.AllowRemote {
		return "", nil, fmt.Errorf("%w: remote image loading is disabled", ErrPolicyDenied)
	}
	url := strings.TrimSpace(dest)
	loader := func() (image.Image, error) {
		client := r.httpClient
		if client == nil {
			client = http.DefaultClient
		}
		ctx := r.imagePolicy.Context
		if ctx == nil {
			ctx = context.Background()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("md2png: fetching image %s: %s", url, resp.Status)
		}

		if r.imagePolicy.MaxRemoteBytes > 0 && resp.ContentLength > r.imagePolicy.MaxRemoteBytes {
			return nil, fmt.Errorf("%w: remote image content length %d exceeds limit of %d bytes", ErrResourceLimit, resp.ContentLength, r.imagePolicy.MaxRemoteBytes)
		}

		var bodyReader io.Reader = resp.Body
		if r.imagePolicy.MaxRemoteBytes > 0 {
			bodyReader = io.LimitReader(resp.Body, r.imagePolicy.MaxRemoteBytes+1)
		}

		data, err := io.ReadAll(bodyReader)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if r.imagePolicy.MaxRemoteBytes > 0 && int64(len(data)) > r.imagePolicy.MaxRemoteBytes {
			return nil, fmt.Errorf("%w: remote image size exceeds limit of %d bytes", ErrResourceLimit, r.imagePolicy.MaxRemoteBytes)
		}

		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		if err := r.checkDimensions(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return img, nil
	}
	return url, loader, nil
}

type inlineStyle struct {
	font          *FontAndFace
	size          float64
	color         color.Color
	isBold        bool
	isItalic      bool
	strikethrough bool
	underline     bool
}

func (r *renderer) resolveStyledFont(st inlineStyle) *FontAndFace {
	if st.font == r.c.fonts.Mono {
		return st.font
	}
	isBold := st.isBold || (st.font != nil && st.font == r.c.fonts.Bold)
	isItalic := st.isItalic || (st.font != nil && st.font == r.c.fonts.Italic)

	if isBold && isItalic {
		if r.c.fonts.BoldItalic != nil {
			return r.c.fonts.BoldItalic
		}
		if r.c.fonts.Bold != nil {
			return r.c.fonts.Bold
		}
		if r.c.fonts.Italic != nil {
			return r.c.fonts.Italic
		}
	} else if isBold {
		if r.c.fonts.Bold != nil {
			return r.c.fonts.Bold
		}
	} else if isItalic {
		if r.c.fonts.Italic != nil {
			return r.c.fonts.Italic
		}
	}
	if st.font != nil {
		return st.font
	}
	return r.c.fonts.Regular
}

func (r *renderer) collectInlineTokens(node ast.Node, md []byte, font *FontAndFace, size float64, color color.Color, out *[]textToken) {
	st := inlineStyle{
		font:  font,
		size:  size,
		color: color,
	}
	r.collectInlineTokensStyled(node, md, st, out)
}

func (r *renderer) collectInlineTokensStyled(node ast.Node, md []byte, st inlineStyle, out *[]textToken) {
	if r.renderErr != nil {
		return
	}
	if st.font == nil {
		st.font = r.c.fonts.Regular
	}


	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		if r.htmlState.suppressedTag != "" || r.htmlState.inComment {
			if _, ok := child.(*ast.RawHTML); !ok {
				continue
			}
		}
		switch c := child.(type) {
		case *ast.Text:
			// Goldmark represents inline script/style bodies as Text nodes between
			// separate opening and closing RawHTML nodes.
			text := string(c.Segment.Value(md))
			if text != "" {
				effFont := r.resolveStyledFont(st)
				parts := strings.Split(text, "\n")
				for i, part := range parts {
					if part != "" {
						*out = append(*out, textToken{
							text:          part,
							font:          effFont,
							size:          st.size,
							color:         st.color,
							underline:     st.underline,
							strikethrough: st.strikethrough,
						})
					}
					if i < len(parts)-1 {
						*out = append(*out, textToken{newline: true})
					}
				}
			}
			if c.SoftLineBreak() || c.HardLineBreak() {
				*out = append(*out, textToken{newline: true})
			}
		case *ast.String:
			text := string(c.Value)
			if text != "" {
				effFont := r.resolveStyledFont(st)
				*out = append(*out, textToken{
					text:          text,
					font:          effFont,
					size:          st.size,
					color:         st.color,
					underline:     st.underline,
					strikethrough: st.strikethrough,
				})
			}
		case *ast.Link:
			dest := string(c.Destination)
			linkStyle := st
			linkStyle.color = r.c.th.Link
			linkStyle.underline = true
			before := len(*out)
			r.collectInlineTokensStyled(c, md, linkStyle, out)
			for i := before; i < len(*out); i++ {
				(*out)[i].color = r.c.th.Link
				(*out)[i].underline = true
			}
			if r.linkFootnotes {
				idx := r.ensureFootnote(dest)
				r.appendFootnoteMarker(out, st.size, idx)
			}
		case *ast.AutoLink:
			label := string(c.Label(md))
			if label == "" {
				label = string(c.URL(md))
			}
			if label != "" {
				effFont := r.resolveStyledFont(st)
				*out = append(*out, textToken{
					text:          label,
					font:          effFont,
					size:          st.size,
					color:         r.c.th.Link,
					underline:     true,
					strikethrough: st.strikethrough,
				})
			}
			if r.linkFootnotes {
				idx := r.ensureFootnote(string(c.URL(md)))
				r.appendFootnoteMarker(out, st.size, idx)
			}
		case *ast.Image:
			rawDest := strings.TrimSpace(string(c.Destination))
			alt := strings.TrimSpace(getNodeText(c, md))
			if alt == "" {
				alt = strings.TrimSpace(string(c.Title))
			}
			if img, err := r.loadImage(rawDest); err == nil {
				targetW, targetH, imgAlign := r.resolveImageDimensionsAndAlignment(c, img)
				scaledImg := scaleImage(img, targetW, targetH)
				*out = append(*out, textToken{
					image:    scaledImg,
					imgAlign: imgAlign,
					center:   imgAlign == "center" || imgAlign == "",
				})
			} else {
				diag := Diagnostic{
					Code:        DiagImageLoadFailed,
					Severity:    SeverityWarning,
					NodeType:    "Image",
					Destination: rawDest,
					// Goldmark's Image node has no reliable source segment. -1 means
					// unavailable; zero remains a valid source byte offset.
					Offset:  -1,
					Message: fmt.Sprintf("Failed to load image: %v", err),
					Error:   err,
				}

				if r.diagPolicy.FailOnImageError ||
					errors.Is(err, context.DeadlineExceeded) ||
					errors.Is(err, context.Canceled) {

					diag.Severity = SeverityError
					r.addDiagnostic(diag)
					if r.renderErr == nil {
						r.renderErr = err
					}
					return
				}

				r.addDiagnostic(diag)
				fallback := alt
				fallbackColor := r.c.th.FG
				if fallback == "" {
					fallback = rawDest
					fallbackColor = r.c.th.Warning
				}
				if fallback != "" {
					*out = append(*out, textToken{
						text:          fallback,
						font:          r.resolveStyledFont(st),
						size:          st.size,
						color:         fallbackColor,
						strikethrough: st.strikethrough,
					})
				}
			}
			if r.imageFootnotes {
				idx := r.ensureFootnote(rawDest)
				r.appendFootnoteMarker(out, st.size, idx)
			}
		case *ast.Paragraph:
			r.collectInlineTokensStyled(c, md, st, out)
			if child.NextSibling() != nil {
				*out = append(*out, textToken{newline: true})
			}
		case *ast.Emphasis:
			nextStyle := st
			if c.Level == 1 {
				nextStyle.isItalic = true
			} else if c.Level == 2 {
				nextStyle.isBold = true
			} else if c.Level >= 3 {
				nextStyle.isBold = true
				nextStyle.isItalic = true
			}
			r.collectInlineTokensStyled(c, md, nextStyle, out)
		case *extensionAST.Strikethrough:
			nextStyle := st
			nextStyle.strikethrough = true
			r.collectInlineTokensStyled(c, md, nextStyle, out)
		case *extensionAST.TaskCheckBox:
			*out = append(*out, textToken{
				isTaskCheckBox: true,
				isChecked:      c.IsChecked,
				size:           st.size,
				color:          st.color,
			})
		case *ast.CodeSpan:
			mono := r.c.fonts.Mono
			if mono == nil {
				mono = st.font
			}
			txt := getNodeText(c, md)
			if txt != "" {
				*out = append(*out, textToken{
					text:          txt,
					font:          mono,
					size:          st.size * 0.95,
					color:         st.color,
					strikethrough: st.strikethrough,
					underline:     st.underline,
				})
			}
		case *extensionAST.FootnoteLink:
			idx := c.Index
			if r.footnoteOrder == FootnoteOrderLinksFirst {
				idx = len(r.footnotes) + c.Index
			}
			r.appendFootnoteMarker(out, st.size, idx)
		case *extensionAST.FootnoteBacklink:
			// Backlinks are omitted in static raster output.
		case *ast.RawHTML:
			offset := 0
			if c.Segments.Len() > 0 {
				offset = c.Segments.At(0).Start
			}
			diag := Diagnostic{
				Code:     DiagRawHTML,
				Severity: SeverityWarning,
				NodeType: "RawHTML",
				Offset:   offset,
				Message:  "Raw HTML is intentionally stripped/degraded: RawHTML",
			}
			if r.diagPolicy.FailOnRawHTML {
				diag.Severity = SeverityError
				r.addDiagnostic(diag)
				if r.renderErr == nil {
					r.renderErr = fmt.Errorf("md2png: %s", diag.Message)
				}
				return
			}
			r.addDiagnostic(diag)

			htmlContent := ""
			segments := c.Segments
			for i := 0; i < segments.Len(); i++ {
				seg := segments.At(i)
				htmlContent += string(seg.Value(md))
			}
			parts := extractHTMLText([]byte(htmlContent), &r.htmlState)
			for _, part := range parts {
				if part == "\n" {
					*out = append(*out, textToken{newline: true})
				} else if part != "" {
					*out = append(*out, textToken{
						text:          part,
						font:          r.resolveStyledFont(st),
						size:          st.size,
						color:         st.color,
						strikethrough: st.strikethrough,
					})
				}
			}
		default:
			if child.HasChildren() {
				r.collectInlineTokensStyled(child, md, st, out)
			}
		}
	}
}

type styledWord struct {
	text           string
	font           *FontAndFace
	size           float64
	color          color.Color
	underline      bool
	strikethrough  bool
	isTaskCheckBox bool
	isChecked      bool
}

func splitTextPreserveSpaces(s string) []string {
	if s == "" {
		return nil
	}
	var parts []string
	var current strings.Builder
	lastType := 0 // 0 unknown, 1 space, 2 non-space
	for _, r := range s {
		typ := 2
		if unicode.IsSpace(r) {
			typ = 1
		}
		if lastType == 0 {
			current.WriteRune(r)
			lastType = typ
			continue
		}
		if typ == lastType {
			current.WriteRune(r)
			continue
		}
		parts = append(parts, current.String())
		current.Reset()
		current.WriteRune(r)
		lastType = typ
	}
	if current.Len() > 0 {
		parts = append(parts, current.String())
	}
	return parts
}

func (r *renderer) markerPositions(level int) (markerLeft, markerRight, contentLeft int) {
	markerLeft = r.c.margin + level*listIndentStep
	markerRight = markerLeft + listMarkerWidth
	contentLeft = markerRight + listMarkerGap
	return
}

func (r *renderer) drawListMarker(marker string, baseline int, markerLeft, markerRight int) {
	font := r.c.fonts.Regular
	if font == nil {
		return
	}
	r.c.ensureHeightAbs(baseline + int(r.baseSize))
	width := measureWidth(font, r.baseSize, marker)
	x := markerRight - int(width)
	if x < markerLeft {
		x = markerLeft
	}
	_ = r.c.drawString(font, r.baseSize, r.c.th.FG, marker, x, baseline)
}

type lineMetric struct {
	baseline int
	height   int
}

func (c *canvas) drawTaskCheckBox(x, y, size int, checked bool, fg color.Color) {
	if size < 8 {
		size = 8
	}
	c.ensureHeightAbs(y + size)

	c.dl.AddRect(image.Rect(x, y, x+size, y+1), fg)
	c.dl.AddRect(image.Rect(x, y+size-1, x+size, y+size), fg)
	c.dl.AddRect(image.Rect(x, y+1, x+1, y+size-1), fg)
	c.dl.AddRect(image.Rect(x+size-1, y+1, x+size, y+size-1), fg)

	if checked {
		kx0, ky0 := x+3, y+size/2
		kx1, ky1 := x+size*2/5, y+size-3
		kx2, ky2 := x+size-3, y+3

		c.dl.AddLine(image.Pt(kx0, ky0), image.Pt(kx1, ky1), fg, 1)
		c.dl.AddLine(image.Pt(kx0, ky0-1), image.Pt(kx1, ky1-1), fg, 1)
		c.dl.AddLine(image.Pt(kx1, ky1), image.Pt(kx2, ky2), fg, 1)
		c.dl.AddLine(image.Pt(kx1, ky1-1), image.Pt(kx2, ky2-1), fg, 1)
	}
}

func (c *canvas) drawTokens(tokens []textToken, left, right int, align extensionAST.Alignment) []lineMetric {
	if len(tokens) == 0 {
		return nil
	}
	maxWidth := float64(right - left)
	var line []styledWord
	var lineWidth float64
	var lineMaxSize float64
	var metrics []lineMetric

	flush := func(force bool) {
		if len(line) == 0 {
			if force {
				heightSize := lineMaxSize
				if heightSize == 0 {
					heightSize = c.ptSize
				}
				height := int(heightSize * 1.4)
				if height == 0 {
					height = int(c.ptSize * 1.4)
				}
				c.cursorY += height
			}
			return
		}
		baselineSize := lineMaxSize
		if baselineSize == 0 {
			baselineSize = c.ptSize
		}
		baseline := c.cursorY + int(baselineSize)
		lineHeight := int(baselineSize * 1.4)
		if lineHeight <= 0 {
			lineHeight = int(c.ptSize * 1.4)
		}
		c.ensureHeightAbs(baseline + lineHeight)

		x := left
		lineWidthForAlign := 0
		trailingSpaces := 0
		for i := len(line) - 1; i >= 0; i-- {
			if !line[i].isTaskCheckBox && strings.TrimSpace(line[i].text) == "" {
				trailingSpaces++
			} else {
				break
			}
		}
		line = line[:len(line)-trailingSpaces]
		for _, w := range line {
			if w.isTaskCheckBox {
				boxSize := int(math.Round(w.size * 0.75))
				gap := int(math.Round(w.size * 0.35))
				lineWidthForAlign += boxSize + gap
				continue
			}
			lineWidthForAlign += int(math.Ceil(measureWidth(w.font, w.size, w.text)))
		}
		if align == extensionAST.AlignCenter && lineWidthForAlign < (right-left) {
			x = left + (right-left-lineWidthForAlign)/2
		} else if align == extensionAST.AlignRight && lineWidthForAlign < (right-left) {
			x = right - lineWidthForAlign
		}
		for i := 0; i < len(line); i++ {
			w := line[i]
			if w.isTaskCheckBox {
				boxSize := int(math.Round(w.size * 0.75))
				gap := int(math.Round(w.size * 0.35))
				boxTop := baseline - int(w.size*0.72)
				c.drawTaskCheckBox(x, boxTop, boxSize, w.isChecked, w.color)
				x += boxSize + gap
				continue
			}
			if w.font == nil {
				w.font = c.fonts.Regular
			}

			// Coalesce contiguous words on this line with identical styling.
			combinedText := w.text
			for i+1 < len(line) {
				next := line[i+1]
				if !next.isTaskCheckBox &&
					next.font == w.font &&
					next.size == w.size &&
					next.color == w.color &&
					next.underline == w.underline &&
					next.strikethrough == w.strikethrough {
					combinedText += next.text
					i++
				} else {
					break
				}
			}

			newX := c.drawString(w.font, w.size, w.color, combinedText, x, baseline)
			width := newX - x
			if w.underline && width > 0 {
				underlineY := baseline + int(w.size*0.12)
				if underlineY <= baseline {
					underlineY = baseline + 1
				}
				rect := image.Rect(x, underlineY, x+width, underlineY+1)
				c.dl.AddRect(rect, w.color)
			}
			if w.strikethrough && width > 0 {
				strikeY := baseline - int(w.size*0.28)
				thickness := int(math.Max(1, math.Round(w.size*0.06)))
				rect := image.Rect(x, strikeY, x+width, strikeY+thickness)
				c.dl.AddRect(rect, w.color)
			}
			x = newX
		}

		metrics = append(metrics, lineMetric{baseline: baseline, height: lineHeight})
		c.cursorY += lineHeight
		line = line[:0]
		lineWidth = 0
		lineMaxSize = 0
	}

	for _, tok := range tokens {
		if tok.newline {
			flush(true)
			continue
		}
		if tok.image != nil {
			flush(false)
			maxWidthInt := int(maxWidth)
			img := tok.image
			if b := img.Bounds(); maxWidthInt > 0 && b.Dx() > maxWidthInt {
				img = scaleImageToWidth(img, maxWidthInt)
			}
			bounds := img.Bounds()
			startY := c.cursorY
			drawWidth := bounds.Dx()
			drawHeight := bounds.Dy()
			effectiveAlign := tok.imgAlign
			if effectiveAlign == "" {
				if align == extensionAST.AlignCenter || tok.center {
					effectiveAlign = "center"
				} else if align == extensionAST.AlignRight {
					effectiveAlign = "right"
				} else if align == extensionAST.AlignLeft {
					effectiveAlign = "left"
				} else {
					effectiveAlign = "center"
				}
			}

			x := left
			switch effectiveAlign {
			case "left":
				x = left
			case "right":
				if maxWidthInt > drawWidth {
					x = left + maxWidthInt - drawWidth
				}
			case "center":
				if maxWidthInt > drawWidth {
					x = left + (maxWidthInt-drawWidth)/2
				}
			}

			c.ensureHeightAbs(startY + drawHeight + int(c.ptSize*0.6))

			rect := image.Rect(x, startY, x+drawWidth, startY+drawHeight)
			c.dl.AddImage(img, rect)
			baseline := startY + int(c.ptSize)
			if baseline > rect.Max.Y {
				baseline = rect.Max.Y
			}
			if baseline <= startY {
				baseline = startY + drawHeight
			}
			metrics = append(metrics, lineMetric{baseline: baseline, height: drawHeight})
			c.cursorY += drawHeight
			c.cursorY += int(c.ptSize * 0.6)
			continue
		}
		if tok.isTaskCheckBox {
			boxSize := int(math.Round(tok.size * 0.75))
			gap := int(math.Round(tok.size * 0.35))
			totalW := float64(boxSize + gap)
			if lineWidth+totalW > maxWidth && len(line) > 0 {
				flush(false)
			}
			line = append(line, styledWord{
				isTaskCheckBox: true,
				isChecked:      tok.isChecked,
				size:           tok.size,
				color:          tok.color,
			})
			if tok.size > lineMaxSize {
				lineMaxSize = tok.size
			}
			lineWidth += totalW
			continue
		}
		font := tok.font
		if font == nil {
			font = c.fonts.Regular
		}
		segments := splitTextPreserveSpaces(tok.text)
		for _, seg := range segments {
			if seg == "" {
				continue
			}
			isSpace := unicode.IsSpace([]rune(seg)[0])
			segWidth := measureWidth(font, tok.size, seg)
			if isSpace {
				if len(line) == 0 {
					continue
				}
				line = append(line, styledWord{
					text:          seg,
					font:          font,
					size:          tok.size,
					color:         tok.color,
					underline:     tok.underline,
					strikethrough: tok.strikethrough,
				})
				lineWidth += segWidth
				continue
			}
			if lineWidth+segWidth > maxWidth {
				if len(line) > 0 {
					flush(false)
				}
				if segWidth > maxWidth {

					currentWord := ""
					currentWidth := 0.0
					for _, r := range seg {
						charStr := string(r)
						charWidth := math.Ceil(measureWidth(font, tok.size, charStr))
						if currentWidth+charWidth > maxWidth && len(currentWord) > 0 {
							line = append(line, styledWord{
								text:          currentWord,
								font:          font,
								size:          tok.size,
								color:         tok.color,
								underline:     tok.underline,
								strikethrough: tok.strikethrough,
							})
							if tok.size > lineMaxSize {
								lineMaxSize = tok.size
							}
							flush(false)
							currentWord = charStr
							currentWidth = charWidth
						} else {
							currentWord += charStr
							currentWidth += charWidth
						}
					}
					if currentWord != "" {
						line = append(line, styledWord{
							text:          currentWord,
							font:          font,
							size:          tok.size,
							color:         tok.color,
							underline:     tok.underline,
							strikethrough: tok.strikethrough,
						})
						if tok.size > lineMaxSize {
							lineMaxSize = tok.size
						}
						lineWidth += currentWidth
					}
					continue
				}
			}
			line = append(line, styledWord{
				text:          seg,
				font:          font,
				size:          tok.size,
				color:         tok.color,
				underline:     tok.underline,
				strikethrough: tok.strikethrough,
			})
			if tok.size > lineMaxSize {
				lineMaxSize = tok.size
			}
			lineWidth += segWidth
		}
	}
	flush(false)
	return metrics
}

func (r *renderer) renderList(list *ast.List, md []byte, level int) {
	markerLeft, markerRight, contentLeft := r.markerPositions(level)
	itemSpacing := int(r.baseSize * 0.6)
	start := list.Start
	if !list.IsOrdered() || start == 0 {
		start = 1
	}
	index := 0
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		li, ok := item.(*ast.ListItem)
		if !ok {
			continue
		}
		marker := "•"
		if list.IsOrdered() {
			marker = fmt.Sprintf("%d%c", start+index, list.Marker)
		}
		r.renderListItem(li, md, level, marker, markerLeft, markerRight, contentLeft)
		if item.NextSibling() != nil {
			r.c.addVSpace(itemSpacing)
		}
		index++
	}
	r.c.addVSpace(int(r.baseSize * 0.7))
}

func (r *renderer) renderListItem(li *ast.ListItem, md []byte, level int, marker string, markerLeft, markerRight, contentLeft int) {
	hasTaskBox := false
	if first := li.FirstChild(); first != nil {
		for c := first.FirstChild(); c != nil; c = c.NextSibling() {
			if _, ok := c.(*extensionAST.TaskCheckBox); ok {
				hasTaskBox = true
				break
			}
		}
	}
	if hasTaskBox && marker == "•" {
		marker = ""
	}

	startY := r.c.cursorY
	markerDrawn := false
	blockSpacing := int(r.baseSize * 0.5)

	ensureMarker := func(baseline int) {
		if markerDrawn {
			return
		}
		r.drawListMarker(marker, baseline, markerLeft, markerRight)
		markerDrawn = true
	}

	inlineBlock := func(node ast.Node) {
		if r.renderErr != nil {
			return
		}
		var tokens []textToken
		r.collectInlineTokens(node, md, r.c.fonts.Regular, r.baseSize, r.c.th.FG, &tokens)
		if r.renderErr != nil {
			return
		}
		if len(tokens) == 0 {
			text := strings.TrimRight(getNodeText(node, md), "\n")
			if text == "" {
				return
			}
			tokens = []textToken{{text: text, font: r.c.fonts.Regular, size: r.baseSize, color: r.c.th.FG}}
		}
		metrics := r.c.drawTokens(tokens, contentLeft, r.c.w-r.c.margin, extensionAST.AlignLeft)
		if len(metrics) > 0 {
			ensureMarker(metrics[0].baseline)
		} else {
			ensureMarker(startY + int(r.baseSize))
		}
		if node.NextSibling() != nil {
			r.c.addVSpace(blockSpacing)
		}
	}

	for child := li.FirstChild(); child != nil; child = child.NextSibling() {
		if r.renderErr != nil {
			return
		}
		switch c := child.(type) {
		case *ast.Paragraph:
			inlineBlock(c)
		case *ast.TextBlock:
			inlineBlock(c)
		case *ast.List:
			ensureMarker(startY + int(r.baseSize))
			r.c.addVSpace(int(r.baseSize * 0.3))
			r.renderList(c, md, level+1)
		case *ast.CodeBlock:
			ensureMarker(startY + int(r.baseSize))
			text := strings.TrimRight(getNodeText(c, md), "\n")
			r.c.addVSpace(int(r.baseSize * 0.2))
			spans := r.tokenizeCodeBlock(text, "", r.c.th, r.opts.DisableHighlighting)
			r.c.drawCodeBlock(spans, contentLeft, r.c.w-r.c.margin, r.baseSize*0.95)
			if child.NextSibling() != nil {
				r.c.addVSpace(blockSpacing)
			}
		case *ast.FencedCodeBlock:
			ensureMarker(startY + int(r.baseSize))
			text := strings.TrimRight(getNodeText(c, md), "\n")
			lang := string(child.(*ast.FencedCodeBlock).Language(md))
			r.c.addVSpace(int(r.baseSize * 0.2))
			spans := r.tokenizeCodeBlock(text, lang, r.c.th, r.opts.DisableHighlighting)
			r.c.drawCodeBlock(spans, contentLeft, r.c.w-r.c.margin, r.baseSize*0.95)
			if child.NextSibling() != nil {
				r.c.addVSpace(blockSpacing)
			}
		case *ast.Blockquote:
			ensureMarker(startY + int(r.baseSize))
			quoteStart := r.c.cursorY
			var tokens []textToken
			r.collectInlineTokens(c, md, r.c.fonts.Regular, r.baseSize, r.c.th.FG, &tokens)
			if r.renderErr != nil {
				return
			}
			if len(tokens) > 0 {
				r.c.addVSpace(2)
				_ = r.c.drawTokens(tokens, contentLeft+10, r.c.w-r.c.margin, extensionAST.AlignLeft)
				r.c.addVSpace(6)
				r.c.drawBlockquoteBar(quoteStart+2, r.c.cursorY-quoteStart-2)
			}
			if child.NextSibling() != nil {
				r.c.addVSpace(blockSpacing)
			}
		default:
			// Ignore unsupported inline nodes; block handlers cover known types.
		}
	}

	if !markerDrawn {
		ensureMarker(startY + int(r.baseSize))
	}
}

type tableCell struct {
	tokens []textToken
	align  extensionAST.Alignment
}

func (r *renderer) collectTableRow(row *extensionAST.TableRow, md []byte, isHeader bool) []tableCell {
	if r.renderErr != nil {
		return nil
	}
	var cells []tableCell
	for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
		if r.renderErr != nil {
			return nil
		}
		if tc, ok := cell.(*extensionAST.TableCell); ok {
			var tokens []textToken
			font := r.c.fonts.Regular
			if isHeader && r.c.fonts.Bold != nil {
				font = r.c.fonts.Bold
			}
			r.collectInlineTokens(tc, md, font, r.baseSize, r.c.th.FG, &tokens)
			if r.renderErr != nil {
				return nil
			}
			cells = append(cells, tableCell{tokens: tokens, align: tc.Alignment})
		}
	}
	return cells
}

func measureCellBounds(c *canvas, tokens []textToken) (int, int) {
	if len(tokens) == 0 {
		return 0, 0
	}
	minWidth := 0
	maxWidth := 0
	currentLineWidth := 0

	flushLine := func() {
		if currentLineWidth > maxWidth {
			maxWidth = currentLineWidth
		}
		currentLineWidth = 0
	}

	for _, tok := range tokens {
		if tok.newline {
			flushLine()
			continue
		}
		if tok.image != nil {
			flushLine()
			bounds := tok.image.Bounds()
			w := bounds.Dx()
			if 1 > minWidth {
				minWidth = 1
			}
			if w > maxWidth {
				maxWidth = w
			}
			continue
		}
		font := tok.font
		if font == nil {
			font = c.fonts.Regular
		}
		segments := splitTextPreserveSpaces(tok.text)
		for _, seg := range segments {
			if seg == "" {
				continue
			}
			segWidth := int(math.Ceil(measureWidth(font, tok.size, seg)))
			currentLineWidth += segWidth
			for _, r := range seg {
				charWidth := int(math.Ceil(measureWidth(font, tok.size, string(r))))
				if charWidth > minWidth {
					minWidth = charWidth
				}
			}
		}
	}
	flushLine()

	return minWidth, maxWidth
}

type tableLayout struct {
	rows          [][]tableCell
	colCount      int
	colMinWidths  []int
	colMaxWidths  []int
	totalMinWidth int
	totalMaxWidth int
	border        int
	cellPadding   int
}

func (r *renderer) calculateTableLayout(tbl *extensionAST.Table, md []byte) *tableLayout {
	if r.renderErr != nil {
		return nil
	}
	var rows [][]tableCell
	for node := tbl.FirstChild(); node != nil; node = node.NextSibling() {
		if r.renderErr != nil {
			return nil
		}
		switch n := node.(type) {
		case *extensionAST.TableHeader:
			var cells []tableCell
			for cell := n.FirstChild(); cell != nil; cell = cell.NextSibling() {
				if r.renderErr != nil {
					return nil
				}
				if tc, ok := cell.(*extensionAST.TableCell); ok {
					var tokens []textToken
					font := r.c.fonts.Regular
					if r.c.fonts.Bold != nil {
						font = r.c.fonts.Bold
					}
					r.collectInlineTokens(tc, md, font, r.baseSize, r.c.th.FG, &tokens)
					if r.renderErr != nil {
						return nil
					}
					cells = append(cells, tableCell{tokens: tokens, align: tc.Alignment})
				}
			}
			rows = append(rows, cells)
		case *extensionAST.TableRow:
			rows = append(rows, r.collectTableRow(n, md, false))
		}
	}
	if len(rows) == 0 {
		return nil
	}
	colCount := 0
	for _, row := range rows {
		if len(row) > colCount {
			colCount = len(row)
		}
	}
	if colCount == 0 {
		return nil
	}

	border := 1
	cellPadding := int(r.baseSize * 0.6)
	if cellPadding < 8 {
		cellPadding = 8
	}

	colMinWidths := make([]int, colCount)
	colMaxWidths := make([]int, colCount)
	for col := 0; col < colCount; col++ {
		minW := 20
		maxW := 0
		for _, row := range rows {
			if col < len(row) {
				cMin, cMax := measureCellBounds(r.c, row[col].tokens)
				if cMin > minW {
					minW = cMin
				}
				if cMax > maxW {
					maxW = cMax
				}
			}
		}
		colMinWidths[col] = minW + 2*cellPadding
		colMaxWidths[col] = maxW + 2*cellPadding
		if colMaxWidths[col] < colMinWidths[col] {
			colMaxWidths[col] = colMinWidths[col]
		}
	}

	totalMinWidth := border * (colCount + 1)
	totalMaxWidth := border * (colCount + 1)
	for col := 0; col < colCount; col++ {
		totalMinWidth += colMinWidths[col]
		totalMaxWidth += colMaxWidths[col]
	}

	return &tableLayout{
		rows:          rows,
		colCount:      colCount,
		colMinWidths:  colMinWidths,
		colMaxWidths:  colMaxWidths,
		totalMinWidth: totalMinWidth,
		totalMaxWidth: totalMaxWidth,
		border:        border,
		cellPadding:   cellPadding,
	}
}

func (r *renderer) measureTableMinWidth(tbl *extensionAST.Table, md []byte) int {
	layout := r.calculateTableLayout(tbl, md)
	if layout == nil {
		return 0
	}
	return layout.totalMinWidth + (2 * r.c.margin)
}

func (r *renderer) renderTable(tbl *extensionAST.Table, md []byte) {
	if r.renderErr != nil {
		return
	}
	layout := r.calculateTableLayout(tbl, md)
	if layout == nil {
		return
	}

	colCount := layout.colCount
	totalMinWidth := layout.totalMinWidth
	totalMaxWidth := layout.totalMaxWidth
	colMinWidths := layout.colMinWidths
	colMaxWidths := layout.colMaxWidths
	border := layout.border
	cellPadding := layout.cellPadding
	rows := layout.rows

	availableWidth := r.c.w - 2*r.c.margin

	colWidths := make([]int, colCount)

	if totalMinWidth > availableWidth {
		diag := Diagnostic{
			Code:     DiagnosticCode("table_layout_impossible"),
			Severity: SeverityWarning,
			NodeType: "Table",
			Offset:   -1,
			Message:  "table minimum width exceeds available canvas width",
		}
		if r.diagPolicy.FailOnUnsupported {
			diag.Severity = SeverityError
			r.addDiagnostic(diag)
			r.renderErr = ErrImpossibleTableLayout
			return
		}
		r.addDiagnostic(diag)

		// Fallback for impossible layout:
		// We omit the table entirely because it cannot fit within the available canvas width without silent clipping.
		r.c.cursorY += int(r.baseSize)
		fallbackText := "[Table omitted: insufficient width]"
		// Ensure fallback text itself doesn't overflow a tiny canvas by measuring first.
		if int(math.Ceil(measureWidth(r.c.fonts.Regular, r.baseSize, fallbackText))) <= availableWidth {
			r.c.drawTokens([]textToken{{text: fallbackText, font: r.c.fonts.Regular, size: r.baseSize, color: r.c.th.FG}}, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
		}
		return
	}

	if totalMaxWidth <= availableWidth {
		for col := 0; col < colCount; col++ {
			colWidths[col] = colMaxWidths[col]
		}
	} else {
		extraSpace := availableWidth - totalMinWidth
		totalMaxDiff := totalMaxWidth - totalMinWidth
		for col := 0; col < colCount; col++ {
			diff := colMaxWidths[col] - colMinWidths[col]
			added := 0
			if totalMaxDiff > 0 {
				added = (diff * extraSpace) / totalMaxDiff
			}
			colWidths[col] = colMinWidths[col] + added
		}
	}

	tableWidth := border * (colCount + 1)
	for col := 0; col < colCount; col++ {
		tableWidth += colWidths[col]
	}

	tableLeft := r.c.margin
	tableRight := tableLeft + tableWidth

	borderColor := r.c.th.HRule
	r.c.addVSpace(int(r.baseSize * 0.3))
	tableTop := r.c.cursorY
	r.c.dl.AddRect(image.Rect(tableLeft, tableTop, tableRight, tableTop+border), borderColor)
	y := tableTop + border

	for _, row := range rows {
		rowTop := y
		maxCellHeight := 0
		for col := 0; col < colCount; col++ {
			cellLeft := tableLeft + border
			for c := 0; c < col; c++ {
				cellLeft += colWidths[c] + border
			}
			cellRight := cellLeft + colWidths[col]
			contentLeft := cellLeft + cellPadding
			contentRight := cellRight - cellPadding
			if contentRight <= contentLeft {
				contentRight = cellRight - 2
			}
			start := rowTop + cellPadding
			r.c.cursorY = start
			var tokens []textToken
			align := extensionAST.AlignLeft
			if col < len(row) {
				tokens = row[col].tokens
				align = row[col].align
			}
			metrics := r.c.drawTokens(tokens, contentLeft, contentRight, align)
			height := r.c.cursorY - start
			if len(metrics) == 0 && len(tokens) == 0 {
				height = int(r.baseSize * 1.1)
			}
			if height > maxCellHeight {
				maxCellHeight = height
			}
			r.c.cursorY = start
		}
		if maxCellHeight < int(r.baseSize*1.1) {
			maxCellHeight = int(r.baseSize * 1.1)
		}
		rowBottom := rowTop + maxCellHeight + 2*cellPadding
		r.c.ensureHeightAbs(rowBottom + border)
		r.c.dl.AddRect(image.Rect(tableLeft, rowBottom, tableRight, rowBottom+border), borderColor)
		y = rowBottom + border
	}

	tableBottom := y - border
	r.c.ensureHeightAbs(tableBottom + border)
	x := tableLeft
	for col := 0; col <= colCount; col++ {
		r.c.dl.AddRect(image.Rect(x, tableTop, x+border, tableBottom+border), borderColor)
		if col < colCount {
			x += colWidths[col] + border
		}
	}
	r.c.cursorY = tableBottom + int(r.baseSize*0.7)
}

func (r *renderer) addDiagnostic(d Diagnostic) {
	if d.Severity != SeverityError {
		if r.diagPolicy.IgnoreCodes != nil && r.diagPolicy.IgnoreCodes[d.Code] {
			return
		}
	}
	r.diagnostics = append(r.diagnostics, d)
}

// htmlExtractionState carries stripping state across Goldmark AST nodes. In
// particular, inline <script>body</script> is represented as RawHTML, Text,
// RawHTML rather than one complete string.
type htmlExtractionState struct {
	suppressedTag string
	inComment     bool
}

func (r *renderer) safeExtractHTMLText(input []byte) []string {
	state := htmlExtractionState{}
	return extractHTMLText(input, &state)
}

func extractHTMLText(input []byte, state *htmlExtractionState) []string {
	var result []string
	var current strings.Builder

	i := 0
	str := string(input)

	for i < len(str) {
		if state.inComment {
			end := strings.Index(str[i:], "-->")
			if end < 0 {
				break
			}
			state.inComment = false
			i += end + len("-->")
			continue
		}
		if state.suppressedTag != "" {
			start := strings.IndexByte(str[i:], '<')
			if start < 0 {
				break
			}
			i += start
			name, closing, end, ok := htmlTagAt(str, i)
			if ok {
				if closing && name == state.suppressedTag {
					state.suppressedTag = ""
				}
				i = end
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(str[i:], "<!--") {
			state.inComment = true
			i += len("<!--")
			continue
		}
		if str[i] == '<' {
			name, closing, end, ok := htmlTagAt(str, i)
			if ok {
				if !closing && (name == "script" || name == "style") {
					state.suppressedTag = name
				} else if !closing && name == "br" {
					if current.Len() > 0 {
						result = append(result, html.UnescapeString(current.String()))
						current.Reset()
					}
					result = append(result, "\n")
				}
				i = end
				continue
			}
		}
		current.WriteByte(str[i])
		i++
	}

	if current.Len() > 0 {
		result = append(result, html.UnescapeString(current.String()))
	}

	return result
}

// htmlTagAt recognises only the minimal tag syntax required by the stripping
// policy. It is deliberately not an HTML parser.
func htmlTagAt(s string, start int) (name string, closing bool, end int, ok bool) {
	if start >= len(s) || s[start] != '<' {
		return "", false, start, false
	}
	end = strings.IndexByte(s[start:], '>')
	if end < 0 {
		return "", false, start, false
	}
	end += start + 1
	i := start + 1
	if i < len(s) && s[i] == '/' {
		closing = true
		i++
	}
	for i < end && unicode.IsSpace(rune(s[i])) {
		i++
	}
	begin := i
	for i < end && (unicode.IsLetter(rune(s[i])) || unicode.IsDigit(rune(s[i]))) {
		i++
	}
	if begin == i {
		return "", false, start, false
	}
	return strings.ToLower(s[begin:i]), closing, end, true
}

func (r *renderer) renderUnsupported(node ast.Node) {
	offset := -1
	if node.Lines().Len() > 0 {
		offset = node.Lines().At(0).Start
	}

	d := Diagnostic{
		Code:     DiagUnsupportedNode,
		Severity: SeverityWarning,
		NodeType: node.Kind().String(),
		Offset:   offset,
		Message:  fmt.Sprintf("Unsupported node type: %s", node.Kind().String()),
	}

	if r.diagPolicy.FailOnUnsupported {
		d.Severity = SeverityError
		r.addDiagnostic(d)
		if r.renderErr == nil {
			r.renderErr = fmt.Errorf("md2png: %s", d.Message)
		}
		return
	}

	r.addDiagnostic(d)
	// We no longer embed the warning visually.
}

func (r *renderer) scanLinkFootnotes(doc ast.Node, md []byte) {
	if !r.linkFootnotes && !r.imageFootnotes {
		return
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if _, ok := n.(*extensionAST.FootnoteList); ok {
			return ast.WalkSkipChildren, nil
		}
		switch c := n.(type) {
		case *ast.Link:
			if r.linkFootnotes {
				r.ensureFootnote(string(c.Destination))
			}
		case *ast.AutoLink:
			if r.linkFootnotes {
				dest := string(c.Label(md))
				if dest == "" {
					dest = string(c.URL(md))
				}
				r.ensureFootnote(dest)
			}
		case *ast.Image:
			if r.imageFootnotes {
				dest := strings.TrimSpace(string(c.Destination))
				r.ensureFootnote(dest)
			}
		}
		return ast.WalkContinue, nil
	})
}

func (r *renderer) drawFootnotes() {
	if len(r.footnotes) == 0 {
		return
	}
	r.c.addVSpace(int(r.baseSize * 0.4))
	noteSize := r.baseSize * 0.85
	if noteSize <= 0 {
		noteSize = r.baseSize
	}
	for i, note := range r.footnotes {
		idx := i + 1
		if r.footnoteOrder == FootnoteOrderAuthoredFirst {
			idx = r.authoredCount + i + 1
		}
		label := fmt.Sprintf("[%d] %s", idx, note)
		tokens := []textToken{{text: label, font: r.c.fonts.Regular, size: noteSize, color: r.c.th.FG}}
		_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
	}
	r.footnotesDrawn = true
}

func (r *renderer) renderFootnoteList(list *extensionAST.FootnoteList, md []byte) {
	if list == nil || list.Count == 0 {
		return
	}
	r.c.addVSpace(int(r.baseSize * 0.8))
	r.c.drawHRule()
	r.c.addVSpace(int(r.baseSize * 0.4))
	noteSize := r.baseSize * 0.85
	if noteSize <= 0 {
		noteSize = r.baseSize
	}

	for child := list.FirstChild(); child != nil; child = child.NextSibling() {
		if r.renderErr != nil {
			return
		}
		fn, ok := child.(*extensionAST.Footnote)
		if !ok {
			continue
		}
		r.renderFootnoteItem(fn, md, noteSize)
	}
	r.authoredDrawn = true
}

func (r *renderer) renderFootnoteListWithoutHRule(list *extensionAST.FootnoteList, md []byte) {
	if list == nil || list.Count == 0 {
		return
	}
	r.c.addVSpace(int(r.baseSize * 0.4))
	noteSize := r.baseSize * 0.85
	if noteSize <= 0 {
		noteSize = r.baseSize
	}

	for child := list.FirstChild(); child != nil; child = child.NextSibling() {
		if r.renderErr != nil {
			return
		}
		fn, ok := child.(*extensionAST.Footnote)
		if !ok {
			continue
		}
		r.renderFootnoteItem(fn, md, noteSize)
	}
	r.authoredDrawn = true
}

func (r *renderer) renderFootnoteItem(fn *extensionAST.Footnote, md []byte, noteSize float64) {
	idx := fn.Index
	if r.footnoteOrder == FootnoteOrderLinksFirst {
		idx = len(r.footnotes) + fn.Index
	}
	prefix := fmt.Sprintf("[%d] ", idx)
	isFirstBlock := true
	indent := int(r.baseSize * 1.5)

	for child := fn.FirstChild(); child != nil; child = child.NextSibling() {
		if r.renderErr != nil {
			return
		}
		switch c := child.(type) {
		case *extensionAST.FootnoteBacklink:
			continue
		case *ast.Paragraph, *ast.TextBlock:
			var tokens []textToken
			if isFirstBlock {
				tokens = append(tokens, textToken{
					text:  prefix,
					font:  r.c.fonts.Regular,
					size:  noteSize,
					color: r.c.th.FG,
				})
				isFirstBlock = false
				r.collectInlineTokens(c, md, r.c.fonts.Regular, noteSize, r.c.th.FG, &tokens)
				if len(tokens) > 0 {
					_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
					r.c.addVSpace(int(noteSize * 0.4))
				}
			} else {
				r.collectInlineTokens(c, md, r.c.fonts.Regular, noteSize, r.c.th.FG, &tokens)
				if len(tokens) > 0 {
					_ = r.c.drawTokens(tokens, r.c.margin+indent, r.c.w-r.c.margin, extensionAST.AlignLeft)
					r.c.addVSpace(int(noteSize * 0.4))
				}
			}
		case *ast.List:
			if isFirstBlock {
				tokens := []textToken{{
					text:  prefix,
					font:  r.c.fonts.Regular,
					size:  noteSize,
					color: r.c.th.FG,
				}}
				_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
				isFirstBlock = false
			}
			r.renderList(c, md, 1)
		case *ast.CodeBlock:
			text := strings.TrimRight(getNodeText(c, md), "\n")
			spans := r.tokenizeCodeBlock(text, "", r.c.th, r.opts.DisableHighlighting)
			r.c.drawCodeBlock(spans, r.c.margin+indent, r.c.w-r.c.margin, noteSize*0.95)
			r.c.addVSpace(int(noteSize * 0.4))
		case *ast.FencedCodeBlock:
			text := strings.TrimRight(getNodeText(c, md), "\n")
			lang := string(c.Language(md))
			spans := r.tokenizeCodeBlock(text, lang, r.c.th, r.opts.DisableHighlighting)
			r.c.drawCodeBlock(spans, r.c.margin+indent, r.c.w-r.c.margin, noteSize*0.95)
			r.c.addVSpace(int(noteSize * 0.4))
		default:
			var tokens []textToken
			if isFirstBlock {
				tokens = append(tokens, textToken{
					text:  prefix,
					font:  r.c.fonts.Regular,
					size:  noteSize,
					color: r.c.th.FG,
				})
				isFirstBlock = false
				r.collectInlineTokens(c, md, r.c.fonts.Regular, noteSize, r.c.th.FG, &tokens)
				if len(tokens) > 0 {
					_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
					r.c.addVSpace(int(noteSize * 0.4))
				}
			} else {
				r.collectInlineTokens(c, md, r.c.fonts.Regular, noteSize, r.c.th.FG, &tokens)
				if len(tokens) > 0 {
					_ = r.c.drawTokens(tokens, r.c.margin+indent, r.c.w-r.c.margin, extensionAST.AlignLeft)
					r.c.addVSpace(int(noteSize * 0.4))
				}
			}
		}
	}

	if isFirstBlock {
		tokens := []textToken{{
			text:  prefix,
			font:  r.c.fonts.Regular,
			size:  noteSize,
			color: r.c.th.FG,
		}}
		_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
		r.c.addVSpace(int(noteSize * 0.4))
	}
}

func (r *renderer) measureTableFitWidth(md []byte, doc ast.Node) (int, error) {
	maxWidth := r.c.w
	oldState := r.htmlState
	oldMemo := r.imageMemo

	oldIsPreflight := r.isPreflight
	r.isPreflight = true

	r.imageMemo = make(map[string]*memoizedImage)

	oldDiagPolicy := r.diagPolicy
	r.diagPolicy = DiagnosticPolicy{}

	oldFootnotes := r.footnotes
	r.footnotes = nil
	oldFootnoteIdx := r.footnoteIndex
	r.footnoteIndex = make(map[string]int)

	oldDiags := r.diagnostics
	r.diagnostics = nil
	r.renderErr = nil

	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if r.renderErr != nil {
			return ast.WalkStop, r.renderErr
		}
		if !entering {
			return ast.WalkContinue, nil
		}
		if tbl, ok := n.(*extensionAST.Table); ok {
			// Ensure we don't accidentally load suppressed images during preflight.
			if r.htmlState.suppressedTag == "" && !r.htmlState.inComment {
				w := r.measureTableMinWidth(tbl, md)
				if w > maxWidth {
					maxWidth = w
				}
			}
		} else if htmlBlock, ok := n.(*ast.HTMLBlock); ok {
			htmlContent := ""
			lines := htmlBlock.Lines()
			for i := 0; i < lines.Len(); i++ {
				seg := lines.At(i)
				htmlContent += string(seg.Value(md))
			}
			_ = extractHTMLText([]byte(htmlContent), &r.htmlState)
		} else if rawHTML, ok := n.(*ast.RawHTML); ok {
			// To respect #126 we also need to keep track of script/style blocks correctly
			htmlContent := ""
			segments := rawHTML.Segments
			for i := 0; i < segments.Len(); i++ {
				seg := segments.At(i)
				htmlContent += string(seg.Value(md))
			}
			_ = extractHTMLText([]byte(htmlContent), &r.htmlState)
		}
		return ast.WalkContinue, nil
	})

	r.htmlState = oldState
	r.diagPolicy = oldDiagPolicy
	r.footnotes = oldFootnotes
	r.footnoteIndex = oldFootnoteIdx
	r.diagnostics = oldDiags
	r.renderErr = nil
	r.isPreflight = oldIsPreflight

	for k, v := range r.imageMemo {
		oldMemo[k] = v
	}
	r.imageMemo = oldMemo
	return maxWidth, err
}

// renderDocument contains the shared AST traversal. Keeping it separate from
// parsing lets tests verify diagnostics for real traversal nodes.
func (r *renderer) renderDocument(md []byte, doc ast.Node) error {
	if err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if r.renderErr != nil {
			return ast.WalkStop, r.renderErr
		}
		if !entering {
			return ast.WalkContinue, nil
		}
		switch nd := n.(type) {
		case *ast.Heading:
			lvl := nd.Level
			var size float64
			switch lvl { // simple scale
			case 1:
				size = r.baseSize * 1.9
			case 2:
				size = r.baseSize * 1.6
			case 3:
				size = r.baseSize * 1.4
			case 4:
				size = r.baseSize * 1.25
			default:
				size = r.baseSize * 1.15
			}
			var tokens []textToken
			r.collectInlineTokens(n, md, r.c.fonts.Regular, size, r.c.th.FG, &tokens)
			if r.renderErr != nil {
				return ast.WalkStop, r.renderErr
			}
			r.c.addVSpace(int(r.baseSize * 0.75))
			_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
			r.c.addVSpace(int(r.baseSize * 0.5))
			return ast.WalkSkipChildren, nil
		case *ast.Paragraph:
			var tokens []textToken
			r.collectInlineTokens(n, md, r.c.fonts.Regular, r.baseSize, r.c.th.FG, &tokens)
			if r.renderErr != nil {
				return ast.WalkStop, r.renderErr
			}
			if len(tokens) > 0 {
				_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
				r.c.addVSpace(int(r.baseSize * 0.9))
			}
			return ast.WalkSkipChildren, nil
		case *ast.List:
			r.renderList(nd, md, 0)
			if r.renderErr != nil {
				return ast.WalkStop, r.renderErr
			}
			return ast.WalkSkipChildren, nil
		case *extensionAST.Table:
			r.renderTable(nd, md)
			if r.renderErr != nil {
				return ast.WalkStop, r.renderErr
			}
			return ast.WalkSkipChildren, nil
		case *ast.FencedCodeBlock:
			text := strings.TrimRight(getNodeText(n, md), "\n")
			lang := string(n.(*ast.FencedCodeBlock).Language(md))
			r.c.addVSpace(4)
			spans := r.tokenizeCodeBlock(text, lang, r.c.th, r.opts.DisableHighlighting)
			r.c.drawCodeBlock(spans, r.c.margin, r.c.w-r.c.margin, r.baseSize*0.95)
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock:
			text := strings.TrimRight(getNodeText(n, md), "\n")
			r.c.addVSpace(4)
			spans := r.tokenizeCodeBlock(text, "", r.c.th, r.opts.DisableHighlighting)
			r.c.drawCodeBlock(spans, r.c.margin, r.c.w-r.c.margin, r.baseSize*0.95)
			return ast.WalkSkipChildren, nil
		case *ast.Blockquote:
			startY := r.c.cursorY
			var tokens []textToken
			r.collectInlineTokens(n, md, r.c.fonts.Regular, r.baseSize*1.0, r.c.th.FG, &tokens)
			if r.renderErr != nil {
				return ast.WalkStop, r.renderErr
			}
			if len(tokens) > 0 {
				r.c.addVSpace(2)
				_ = r.c.drawTokens(tokens, r.c.margin+10, r.c.w-r.c.margin, extensionAST.AlignLeft)
				r.c.addVSpace(6)
				r.c.drawBlockquoteBar(startY+2, r.c.cursorY-startY-2)
			}
			return ast.WalkSkipChildren, nil
		case *ast.ThematicBreak:
			r.c.drawHRule()
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			// Handled by parents (Paragraph/List/Heading)
			return ast.WalkContinue, nil
		case *ast.RawHTML, *ast.HTMLBlock:
			offset := 0
			if htmlBlock, ok := nd.(*ast.HTMLBlock); ok && htmlBlock.Lines().Len() > 0 {
				offset = htmlBlock.Lines().At(0).Start
			} else if rawHTML, ok := nd.(*ast.RawHTML); ok && rawHTML.Segments.Len() > 0 {
				offset = rawHTML.Segments.At(0).Start
			}
			diag := Diagnostic{
				Code:     DiagRawHTML,
				Severity: SeverityWarning,
				NodeType: nd.Kind().String(),
				Offset:   offset,
				Message:  fmt.Sprintf("Raw HTML is intentionally stripped/degraded: %s", nd.Kind().String()),
			}
			if r.diagPolicy.FailOnRawHTML {
				diag.Severity = SeverityError
				r.addDiagnostic(diag)
				if r.renderErr == nil {
					r.renderErr = fmt.Errorf("md2png: %s", diag.Message)
				}
				return ast.WalkStop, r.renderErr
			}
			r.addDiagnostic(diag)

			// We skip children of RawHTML/HTMLBlock because we're rendering it manually or skipping it
			htmlContent := ""
			if htmlBlock, ok := nd.(*ast.HTMLBlock); ok {
				lines := htmlBlock.Lines()
				for i := 0; i < lines.Len(); i++ {
					seg := lines.At(i)
					htmlContent += string(seg.Value(md))
				}
			} else if rawHTML, ok := nd.(*ast.RawHTML); ok {
				segments := rawHTML.Segments
				for i := 0; i < segments.Len(); i++ {
					seg := segments.At(i)
					htmlContent += string(seg.Value(md))
				}
			}

			parts := extractHTMLText([]byte(htmlContent), &r.htmlState)
			var tokens []textToken

			for _, part := range parts {
				if part == "\n" {
					if len(tokens) > 0 {
						_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
						tokens = nil
						r.c.addVSpace(int(r.baseSize * 0.9))
					}
				} else if part != "" {
					tokens = append(tokens, textToken{text: part, font: r.c.fonts.Regular, size: r.baseSize, color: r.c.th.FG})
				}
			}

			if len(tokens) > 0 {
				if nd.Type() == ast.TypeBlock {
					_ = r.c.drawTokens(tokens, r.c.margin, r.c.w-r.c.margin, extensionAST.AlignLeft)
					r.c.addVSpace(int(r.baseSize * 0.9))
				}
			}

			return ast.WalkSkipChildren, nil
		case *extensionAST.FootnoteList:
			if r.footnoteOrder == FootnoteOrderLinksFirst {
				if !r.footnotesDrawn && len(r.footnotes) > 0 {
					r.c.addVSpace(int(r.baseSize * 0.8))
					r.c.drawHRule()
					r.drawFootnotes()
					r.renderFootnoteListWithoutHRule(nd, md)
				} else {
					r.renderFootnoteList(nd, md)
				}
			} else {
				r.renderFootnoteList(nd, md)
			}
			return ast.WalkSkipChildren, nil
		default:
			switch nd.(type) {
			case *ast.Document, *ast.ListItem:
				return ast.WalkContinue, nil
			case *extensionAST.TableHeader, *extensionAST.TableRow, *extensionAST.TableCell, *extensionAST.FootnoteList, *extensionAST.Footnote:
				return ast.WalkContinue, nil
			}
			r.renderUnsupported(nd)
			return ast.WalkSkipChildren, nil
		}
	}); err != nil {
		return err
	}
	if r.renderErr != nil {
		return r.renderErr
	}
	if !r.footnotesDrawn && len(r.footnotes) > 0 {
		r.drawFootnotes()
	}
	return nil
}

// ---- Library entry points ----

// LightTheme and DarkTheme expose the built-in themes for convenience.
var (
	LightTheme = lightTheme
	DarkTheme  = darkTheme
)

// ThemeByName returns a built-in theme by name ("light" or "dark").
func isThemeDark(c color.Color) bool {
	if c == nil {
		return false
	}
	r, g, b, _ := c.RGBA()
	lum := (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(b)) / 65535.0
	return lum < 0.5
}

func ThemeByName(name string) (Theme, error) {
	switch strings.ToLower(name) {
	case "light", "":
		return lightTheme, nil
	case "dark":
		return darkTheme, nil
	default:
		return Theme{}, errors.New("unknown theme: " + name)
	}
}

// LoadFonts returns a Fonts set using the provided FontConfig. When no
// custom paths are supplied it falls back to Go's bundled fonts.
func LoadFonts(cfg FontConfig) (Fonts, error) {
	return loadFonts(cfg)
}

// ImagePolicy defines rules for fetching and decoding images when rendering Markdown.
type ImagePolicy struct {
	// Local images
	AllowLocal   bool
	SandboxLocal bool // If true, restricts to BaseDir, rejects absolute/..

	// Remote images
	AllowRemote    bool
	MaxRemoteBytes int64 // 0 means no limit

	// Request handling
	HTTPClient *http.Client
	Context    context.Context

	// Dimension limits
	MaxImageWidth  int
	MaxImageHeight int
	MaxImagePixels int

	MaxCacheItems int
}

// StrictImagePolicy returns a conservative ImagePolicy suitable for rendering untrusted Markdown.
func StrictImagePolicy() ImagePolicy {
	return ImagePolicy{
		AllowLocal:     false,
		SandboxLocal:   true,
		AllowRemote:    false,
		MaxRemoteBytes: 5 * 1024 * 1024,
		MaxImageWidth:  4096,
		MaxImageHeight: 4096,
		MaxImagePixels: 4096 * 4096,
		MaxCacheItems:  100,
	}
}

// DefaultCLIImagePolicy returns a policy intended for normal trusted CLI usage.
func DefaultCLIImagePolicy() ImagePolicy {
	return ImagePolicy{
		AllowLocal:     true,
		SandboxLocal:   false,
		AllowRemote:    true,
		MaxRemoteBytes: 50 * 1024 * 1024,
		MaxImageWidth:  8192,
		MaxImageHeight: 8192,
		MaxImagePixels: 8192 * 8192,
		MaxCacheItems:  1000,
	}
}

// RenderOptions configures the Markdown to image rendering process.
// Zero values (or empty structs) will automatically populate with sensible defaults,
// including a 1024px width, 48px margin, 16pt font, and a 32768px height limit.
type RenderOptions struct {
	Width               int               // Overall image width in pixels. Default is 1024, max is 32768.
	Margin              int               // Border margin in pixels. Default is 48.
	ZeroMargin          bool              // If true, intentionally use a 0 margin instead of the default.
	BaseFontSize        float64           // Base font size in points. Default is 16, max is 1024.
	Theme               Theme             // Color theme. Defaults to light theme.
	Fonts               Fonts             // Font configuration. Defaults to bundled Go fonts.
	FontRegular         string            // Path to TTF for regular text
	FontBold            string            // Path to TTF for bold text
	FontMono            string            // Path to TTF for mono/code
	FontItalic          string            // Path to TTF for italic text (optional; default Go Italic)
	FontBoldItalic      string            // Path to TTF for bold italic text (optional; default Go Bold Italic)
	FontFallbacks       []string          // Paths to fallback TTF/OTF fonts for missing glyphs
	LinkFootnotes       *bool             // Add footnotes for links. Defaults to true.
	ImageFootnotes      *bool             // Add footnotes for images. Defaults to false.
	BaseDir             string            // Base directory for resolving local image paths.
	MaxHeight           int               // Maximum permitted output height (default 32768) to prevent OOM.
	TableFitWidth       bool              // Expand canvas width to fit tables
	ImagePolicy         *ImagePolicy      // Policy for loading images. If nil, DefaultCLIImagePolicy is used.
	DiagnosticPolicy    *DiagnosticPolicy // Policy for diagnostic behavior. If nil, defaults to best-effort.
	DisableHighlighting   bool              // Disable syntax highlighting
	CodeTabWidth          int               // Tab width in code blocks. Default is 4.
	TransparentBackground bool              // Explicitly use a transparent background (overrides Theme.BG)
	FootnoteOrder       FootnoteOrder     // Ordering of authored vs generated footnotes (default: FootnoteOrderAuthoredFirst).
}

// FootnoteOrder specifies the ordering between author-written Markdown footnotes
// and generated URL/image destination footnotes.
type FootnoteOrder int

const (
	// FootnoteOrderAuthoredFirst renders author-written Markdown footnotes first,
	// followed by generated URL/image destination footnotes (default).
	FootnoteOrderAuthoredFirst FootnoteOrder = iota
	// FootnoteOrderLinksFirst renders generated URL/image destination footnotes first,
	// followed by author-written Markdown footnotes.
	FootnoteOrderLinksFirst
)

// DiagnosticSeverity indicates the severity of a rendering issue.
type DiagnosticSeverity int

const (
	// SeverityWarning indicates a degraded or best-effort output.
	SeverityWarning DiagnosticSeverity = iota
	// SeverityError indicates a fatal rendering error.
	SeverityError
)

func (s DiagnosticSeverity) String() string {
	switch s {
	case SeverityWarning:
		return "Warning"
	case SeverityError:
		return "Error"
	default:
		return "Unknown"
	}
}

// DiagnosticCode provides a stable machine-readable identifier for rendering issues.
type DiagnosticCode string

const (
	// DiagUnsupportedNode is reported when an AST node is not supported by the renderer.
	DiagUnsupportedNode DiagnosticCode = "unsupported_node"
	// DiagImageLoadFailed is reported when an image fails to load or violates policy.
	DiagImageLoadFailed DiagnosticCode = "image_load_failed"
	// DiagRawHTML is reported when raw HTML is encountered and its visual fidelity is degraded.
	DiagRawHTML DiagnosticCode = "raw_html"
)

// Diagnostic provides stable information about degraded rendering output.
type Diagnostic struct {
	Code        DiagnosticCode
	Severity    DiagnosticSeverity
	NodeType    string // Name of the AST node kind (if applicable)
	Destination string // Target URI/path (if applicable, e.g. for image)
	Message     string // Human-readable detail
	Error       error  // Underlying cause, if applicable
	// Offset is a zero-based source byte offset when available. It is -1 when
	// the Goldmark node does not expose a reliable location; zero is valid.
	Offset int
}

func (d Diagnostic) String() string {
	msg := fmt.Sprintf("[%s] %s: %s", d.Severity.String(), d.Code, d.Message)
	if d.NodeType != "" {
		msg += fmt.Sprintf(" (node: %s)", d.NodeType)
	}
	if d.Destination != "" {
		msg += fmt.Sprintf(" (dest: %s)", d.Destination)
	}
	if d.Offset >= 0 {
		msg += fmt.Sprintf(" at offset %d", d.Offset)
	}
	return msg
}

// DiagnosticPolicy controls how the renderer responds to degraded output conditions.
type DiagnosticPolicy struct {
	FailOnUnsupported bool                    // Treat unsupported nodes as fatal errors
	FailOnImageError  bool                    // Treat image load failures as fatal errors
	FailOnRawHTML     bool                    // Treat raw HTML as a fatal error
	IgnoreCodes       map[DiagnosticCode]bool // Set of codes to suppress entirely
}

// RenderResult contains the rendered image and any diagnostics produced during rendering.
type RenderResult struct {
	Image       *image.RGBA
	Diagnostics []Diagnostic
}

func normalizeRenderOptions(opts *RenderOptions) error {
	if opts.Width < 0 {
		return ErrInvalidWidth
	}
	if opts.Width == 0 {
		opts.Width = 1024
	}
	if opts.Width > MaxAllowedWidth {
		return ErrResourceLimit
	}

	if opts.Margin < 0 {
		return ErrInvalidMargin
	}
	if opts.Margin == 0 && !opts.ZeroMargin {
		opts.Margin = 48
	}

	if opts.Margin >= (opts.Width+1)/2 {
		return ErrNoDrawableWidth
	}

	if opts.BaseFontSize < 0 || math.IsNaN(opts.BaseFontSize) {
		return ErrInvalidFontSize
	}
	if opts.BaseFontSize == 0 {
		opts.BaseFontSize = 16
	}
	if opts.BaseFontSize > MaxAllowedFontSize {
		return ErrResourceLimit
	}

	if (opts.Theme == Theme{}) {
		opts.Theme = lightTheme
	}
	if opts.TransparentBackground {
		opts.Theme.BG = color.RGBA{0, 0, 0, 0}
	}
	if opts.Theme.Link == nil {
		if isThemeDark(opts.Theme.BG) {
			opts.Theme.Link = darkTheme.Link
		} else {
			opts.Theme.Link = lightTheme.Link
		}
	}
	if opts.Theme.Warning == nil {
		if isThemeDark(opts.Theme.BG) {
			opts.Theme.Warning = darkTheme.Warning
		} else {
			opts.Theme.Warning = lightTheme.Warning
		}
	}
	if opts.MaxHeight < 0 {
		return ErrInvalidMaxHeight
	}
	if opts.MaxHeight == 0 {
		opts.MaxHeight = 32768
	}
	if opts.MaxHeight > MaxAllowedHeight {
		return ErrResourceLimit
	}

	// Fill in missing fonts using the bundled defaults.
	if opts.Fonts.Regular == nil || opts.Fonts.Bold == nil || opts.Fonts.Mono == nil || opts.Fonts.Italic == nil || opts.Fonts.BoldItalic == nil {
		fallback, err := LoadFonts(FontConfig{SizeBase: opts.BaseFontSize})
		if err != nil {
			return err
		}
		if opts.Fonts.Regular == nil {
			opts.Fonts.Regular = fallback.Regular
		}
		if opts.Fonts.Bold == nil {
			opts.Fonts.Bold = fallback.Bold
		}
		if opts.Fonts.Mono == nil {
			opts.Fonts.Mono = fallback.Mono
		}
		if opts.Fonts.Italic == nil {
			opts.Fonts.Italic = fallback.Italic
		}
		if opts.Fonts.BoldItalic == nil {
			opts.Fonts.BoldItalic = fallback.BoldItalic
		}
	}

	if opts.Fonts.Regular == nil || opts.Fonts.Bold == nil || opts.Fonts.Mono == nil || opts.Fonts.Italic == nil || opts.Fonts.BoldItalic == nil {
		return errors.New("md2png: incomplete font configuration")
	}

	if len(opts.FontFallbacks) > 0 {
		var fallbacks []*FontAndFace
		for _, fbPath := range opts.FontFallbacks {
			if fbPath == "" {
				continue
			}
			b, err := os.ReadFile(fbPath)
			if err != nil {
				return fmt.Errorf("failed to read fallback font %q: %w", fbPath, err)
			}
			fb, err := loadFontAndFace(b, opts.BaseFontSize)
			if err != nil {
				return fmt.Errorf("failed to load fallback font %q: %w", fbPath, err)
			}
			fallbacks = append(fallbacks, fb)
		}
		attachFallbacks := func(target *FontAndFace) {
			if target != nil {
				target.Fallbacks = append(target.Fallbacks, fallbacks...)
			}
		}
		attachFallbacks(opts.Fonts.Regular)
		attachFallbacks(opts.Fonts.Bold)
		attachFallbacks(opts.Fonts.Mono)
		attachFallbacks(opts.Fonts.Italic)
		attachFallbacks(opts.Fonts.BoldItalic)
	}

	if opts.LinkFootnotes == nil {
		t := true
		opts.LinkFootnotes = &t
	}
	if opts.ImageFootnotes == nil {
		f := false
		opts.ImageFootnotes = &f
	}

	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir == "" {
		if wd, err := os.Getwd(); err == nil {
			baseDir = wd
		}
	} else if !filepath.IsAbs(baseDir) {
		if abs, err := filepath.Abs(baseDir); err == nil {
			baseDir = abs
		}
	}
	opts.BaseDir = baseDir

	if opts.ImagePolicy == nil {
		policy := DefaultCLIImagePolicy()
		opts.ImagePolicy = &policy
	}
	if opts.DiagnosticPolicy == nil {
		diagPolicy := DiagnosticPolicy{}
		opts.DiagnosticPolicy = &diagPolicy
	}

	if opts.FootnoteOrder != FootnoteOrderAuthoredFirst && opts.FootnoteOrder != FootnoteOrderLinksFirst {
		return errors.New("md2png: invalid FootnoteOrder option")
	}

	return nil
}

// LayoutResult contains the intermediate DisplayList and diagnostics from layout.
type LayoutResult struct {
	DisplayList *DisplayList
	Diagnostics []Diagnostic
}

// LayoutDocument converts Markdown into a DisplayList without allocating a raster image.
func LayoutDocument(data []byte, opts RenderOptions) (res LayoutResult, resErr error) {
	defer func() {
		if r := recover(); r != nil {
			if err, ok := r.(error); ok && strings.HasPrefix(err.Error(), "md2png: maximum output height limit exceeded") {
				resErr = err
			} else {
				panic(r)
			}
		}
	}()

	if err := normalizeRenderOptions(&opts); err != nil {
		return LayoutResult{}, err
	}

	c := newCanvas(opts.Width, opts.Margin, opts.Theme, opts.Fonts, opts.BaseFontSize, opts.MaxHeight)

	r := &renderer{
		c:              c,
		baseSize:       opts.BaseFontSize,
		linkFootnotes:  *opts.LinkFootnotes,
		imageFootnotes: *opts.ImageFootnotes,
		baseDir:        opts.BaseDir,
		imagePolicy:    *opts.ImagePolicy,
		diagPolicy:     *opts.DiagnosticPolicy,
		opts:           opts,
	}
	r.ensureImageResolvers()

	mdParser := goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.Footnote),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithASTTransformers(
				util.Prioritized(&imageAttributeTransformer{}, 100),
			),
		),
	)
	doc := mdParser.Parser().Parse(text.NewReader(data))

	r.footnoteOrder = opts.FootnoteOrder

	for child := doc.FirstChild(); child != nil; child = child.NextSibling() {
		if fnList, ok := child.(*extensionAST.FootnoteList); ok {
			r.authoredCount += fnList.Count
		}
	}

	if r.footnoteOrder == FootnoteOrderLinksFirst {
		r.scanLinkFootnotes(doc, data)
	}

	if opts.TableFitWidth {
		r.imageMemo = make(map[string]*memoizedImage)
		fitWidth, err := r.measureTableFitWidth(data, doc)
		if err != nil {
			return LayoutResult{Diagnostics: r.diagnostics}, err
		}
		if fitWidth > opts.Width {
			if fitWidth > MaxAllowedWidth {
				return LayoutResult{Diagnostics: r.diagnostics}, ErrResourceLimit
			}
			opts.Width = fitWidth
			// recreate canvas for new width
			r.c = newCanvas(opts.Width, opts.Margin, opts.Theme, opts.Fonts, opts.BaseFontSize, opts.MaxHeight)
		}
	}

	if err := r.renderDocument(data, doc); err != nil {
		return LayoutResult{Diagnostics: r.diagnostics}, err
	}

	used := r.c.cursorY + opts.Margin
	if used < opts.Margin+50 {
		used = opts.Margin + 50
	}

	r.c.ensureHeightAbs(used)
	r.c.dl.Height = used
	r.c.dl.Width = opts.Width

	return LayoutResult{
		DisplayList: r.c.dl,
		Diagnostics: r.diagnostics,
	}, nil
}

// RenderWithDiagnostics converts the provided Markdown document into a raster image using the
// supplied options, returning both the result image and structured diagnostics.
func RenderWithDiagnostics(data []byte, opts RenderOptions) (RenderResult, error) {
	layoutRes, err := LayoutDocument(data, opts)
	if err != nil {
		return RenderResult{Diagnostics: layoutRes.Diagnostics}, err
	}
	painter := &RasterPainter{}
	img, err := painter.Paint(layoutRes.DisplayList)
	if err != nil {
		return RenderResult{Diagnostics: layoutRes.Diagnostics}, err
	}
	rgba, _ := img.(*image.RGBA)
	return RenderResult{Image: rgba, Diagnostics: layoutRes.Diagnostics}, nil
}

// Render converts the provided Markdown document into a raster image using the
// supplied options. Zero values enable sensible defaults (1024px width,
// 48px margin, 16pt base font, light theme, 32768px max height, bundled fonts).
// Dimensions that are negative, excessively large (width > 32768, font > 1024),
// or result in no useful drawable area (width <= 2*margin) will return sentinel errors.
func Render(data []byte, opts RenderOptions) (*image.RGBA, error) {
	res, err := RenderWithDiagnostics(data, opts)
	return res.Image, err
}
