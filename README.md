# md2png – Markdown to Image (Go CLI & Library)

`md2png` renders Markdown into PNG, JPG, or GIF files using only Go. It ships as a CLI and as a library so you can call it from your own code. No Node, headless browsers, or helper scripts.

---

## What it does

- Parses Markdown with `goldmark` and draws the result straight to an image buffer.
- Handles headings (H1–H5), paragraphs, ordered and unordered lists, bold text, code blocks, block quotes, tables, and horizontal rules.
- Dark and light themes, adjustable width, margin, and point size.
- Optional custom fonts: `--font`, `--fontbold`, `--fontmono`.
- Output format follows the `--out` extension (`.png`, `.jpg`, `.gif`, `.svg`).

---

## Install

Clone and build:

```bash
git clone https://github.com/arran4/md2png.git
cd md2png
go build ./cmd/md2png
go build ./cmd/md2view
```

Dependencies are pure Go packages:

```bash
go get github.com/yuin/goldmark@v1.7.4 \
       github.com/golang/freetype@v0.0.0-20170609003504-e2365dfdc4a0 \
       golang.org/x/image@latest
```

Requires Go 1.22 or newer.

---

## CLI usage

```bash
./md2png --in README.md --out out.png
```

### Flags

| Flag | Description | Default |
|------|-------------|---------|
| `--in` | Markdown input file, or stdin when empty | — |
| `--out` | Output file (`.png`, `.jpg`, `.gif`, `.svg`) | `out.png` |
| `--width` | Image width in pixels | 1024 |
| `--margin` | Margin in pixels | 48 |
| `--pt` | Base font size (points) | 16 |
| `--theme` | `light` or `dark` | `light` |
| `--theme-file` | Path to a custom CSS-lite theme file (takes precedence over `--theme`) | — |
| `--font` | Regular font TTF path | built-in Go Regular |
| `--fontbold` | Bold font TTF path | built-in Go Bold |
| `--fontmono` | Monospace font TTF path | built-in Go Mono |
| `--footnote-links` | Emit link targets as numbered footnotes | `true` |
| `--footnote-images` | Emit image targets as numbered footnotes | `false` |
| `--footnote-order` | Footnote ordering when authored and link notes coexist: `authored-first`, `links-first` | `authored-first` |
| `--max-height` | Maximum output height in pixels (0 for default) | 32768 |
| `--table-fit-width` | Expand canvas width to fit tables | `false` |
| `--strict` | Fail when rendering emits a warning diagnostic | `false` |
| `--disable-highlighting` | Disable syntax highlighting for fenced code blocks | `false` |
| `--code-tab-width` | Tab width in code blocks | `4` |

### Examples

Render Markdown from disk:

```bash
./md2png --in example.md --out example.png
```

Render directly to scalable vector SVG:

```bash
./md2png --in example.md --out example.svg
```

> [!NOTE]
> **SVG Text and Font Portability Limitations**: Text runs in SVG output are rendered as scalable `<text>` elements styled with standard system font stacks (`-apple-system`, `Segoe UI`, `Roboto`, `Consolas`, monospace). Because different client environments and SVG viewers compute system font metrics with slight variations compared to local embedded TTF/OTF fonts, text positioning and wrapping are approximate. Custom fonts specified via `--font` are not embedded as SVG webfonts.

Dark theme, wider frame, larger type:

```bash
./md2png --in blogpost.md --out post.png --theme dark --width 1400 --pt 18
```

Produce a GIF (palette handled for you):

```bash
./md2png --in document.md --out document.gif
```

Use your own fonts:

```bash
./md2png --in notes.md --out notes.jpg \
  --font /usr/share/fonts/TTF/DejaVuSans.ttf \
  --fontmono /usr/share/fonts/TTF/DejaVuSansMono.ttf
```

From stdin:

```bash
echo "# Hello\nThis came from stdin!" | ./md2png --out hello.png
```

---

Batch rendering accepts files or directories, with flags before or after filenames:

```bash
./md2png --width 1200 batch docs/ --format png --concurrency 4 --out-dir dist
```

Rendering flags such as `--width`, `--theme`, and `--font` are inherited by
`batch`. Put batch's `--format` after `batch`; root-only flags such as `--in`
and `--out` are rejected on the batch route. Repeated scalar flags use the last
value. Use `--` to treat all following tokens as filenames, including names
starting with `-`. The root renderer takes its input through `--in` or stdin
and rejects positional arguments. The viewer also accepts a positional filename.

## md2view usage

`md2view` is a GUI viewer for Markdown. It supports the same flags as `md2png` for theming, fonts, width, and margins, but renders the Markdown in a zoomable, pannable desktop window instead of saving it to an image.

```bash
./md2view README.md
```

### Controls

- **Pan/Scroll:** Left Click and Drag, Arrow Keys, or PageUp/PageDown.
- **Zoom In/Out:** Mouse Wheel Up/Down, or `+` / `-` keys.
- **Quit:** `ESC` or `Q`.

---

## Library usage

```go
package main

import (
        "image/png"
        "os"

        "github.com/arran4/md2png"
)

func main() {
        img, err := md2png.Render([]byte("# Hello\nRendered inside Go!"), md2png.RenderOptions{})
        if err != nil {
                panic(err)
        }

        f, err := os.Create("hello.png")
        if err != nil {
                panic(err)
        }
        defer f.Close()

        if err := png.Encode(f, img); err != nil {
                panic(err)
        }
}
```

`RenderOptions` exposes the same knobs as the CLI. Set custom dimensions, limits (`MaxHeight`), swap themes, toggle link or image footnotes, or pass a font set created with `md2png.LoadFonts`.

## Table Fit Width

By default, `md2png` rigidly wraps and clips content into the specified `--width`. If a Markdown table requires more horizontal space than what's available (including margins), it produces a `table_layout_impossible` diagnostic, substituting a best-effort warning message in non-strict mode, or failing fully if `--strict` is enabled.

Enabling `--table-fit-width` (or setting `RenderOptions.TableFitWidth = true` via the API) prevents this by dynamically widening the image to accommodate the table's *minimum feasible width*.

- `--width` sets the *minimum* starting output canvas width.
- If tables are present, the canvas width will scale outward to contain the widest minimum-width table across the document.
- This process relies on *minimum feasible width* rather than *natural* width. Breakable content (long text separated by spaces, or naturally wrappable columns) will still break, meaning the table doesn't unnecessarily expand the canvas unless it is structurally impossible to render at the requested width.
- The final widened result still includes configured margins on both sides.
- `MaxAllowedWidth` ensures canvases do not exceed 32768 pixels wide, mitigating denial of service against unbounded scaling. Errors such as `ErrResourceLimit` are emitted if scaling breaches this bound or `MaxTotalPixels`.

### Example
```bash
# If the table inside example.md needs 1200px width, output width will be 1200 instead of 1024
./md2png --in example.md --out example.png --width 1024 --table-fit-width
```

### Syntax Highlighting

By default, recognized fenced code blocks (e.g. ```go) are syntax-highlighted securely using the pure-Go [Chroma](https://github.com/alecthomas/chroma) lexer.

- Highlighting is enabled by default for recognized languages. You do not need to enable it via a specific zero-value. Leaving the `RenderOptions{}` default leaves it fully enabled natively.
- Pass `--disable-highlighting` in either CLI tools (or set `RenderOptions.DisableHighlighting` to `true`) to toggle highlighting off. All code blocks will render natively as plain text.
- Unknown-language fenced blocks naturally fall back to ordinary monospace without syntax coloring.
- Fenced blocks *without* a specified language fallback entirely to ordinary monospace.
- Indented code blocks remain plain ordinary monospace format unconditionally as well.

### Structured Diagnostics and Safe Raw-HTML Policy

When rendering documents with unresolvable resources or unsupported AST nodes, md2png adopts a "best-effort" approach by default. It degrades non-fatally and avoids rendering raw HTML markup to output text blocks (preventing injection of scripts or un-styled DOM structures).

To programmatically access these rendering anomalies, `md2png` provides the `RenderWithDiagnostics` endpoint.

```go
res, err := md2png.RenderWithDiagnostics(md, md2png.RenderOptions{})
if err != nil {
	panic(err)
}

// Inspect diagnostic logging gracefully instead of scanning images for errors
for _, diag := range res.Diagnostics {
	fmt.Println(diag.String()) // "md2png: [Warning] image_load_failed: Failed to load image..."
}

img := res.Image
```

Raw HTML tags are rigorously stripped. Any `DiagRawHTML` entries generated indicate stripped elements. `<br>` translates natively to empty text/vertical gaps while script/styles are ignored entirely without triggering network evaluations.

The CLI writes diagnostics to stderr, keeping image bytes on stdout clean when `--out -` is used. By default rendering is best-effort: it returns an image plus warning diagnostics for degraded content. `--strict` treats raw HTML, unsupported nodes, and image failures as errors. `RenderWithDiagnostics` always retains diagnostics in its `RenderResult`, including when strict mode returns an error.

Diagnostic `Code` values are stable machine-readable categories. `Offset` is a zero-based byte offset into the Markdown source when Goldmark exposes one; `-1` means unavailable. In particular, image nodes do not provide a reliable source segment, so image-load diagnostics use `-1`; byte offset `0` is a valid known location.

The `unsupported_nodes.png` golden image intentionally changed with this policy: warning text is now reported as a diagnostic instead of being painted into the rendered image.

### Security and Image Loading Policy

Rendering Markdown documents containing image tags (`![alt](url)`) can initiate filesystem access (for local paths or `file://` URLs) and network requests (for `http://` or `https://` URLs).

#### Trusted CLI vs. Untrusted Input

- **Default / CLI behavior (`DefaultCLIImagePolicy()`)**:
  When using the CLI tools (`md2png`, `md2view`) or leaving `RenderOptions.ImagePolicy` as `nil`, `md2png` uses `DefaultCLIImagePolicy()`. This mode assumes trusted input and permits loading local images from the filesystem and remote images over HTTP/HTTPS, bounded by sensible safety limits (50 MB response limit, 8192×8192 px max dimensions, 1000 cache items). Missing images in trusted mode non-fatally fall back to alt text.

- **Untrusted Markdown (`StrictImagePolicy()`)**:
  When rendering Markdown from untrusted sources, configure a strict policy to prevent unauthorized filesystem disclosure and SSRF attacks:

  ```go
  policy := md2png.StrictImagePolicy()
  opts := md2png.RenderOptions{
      ImagePolicy: &policy,
  }
  img, err := md2png.Render(untrustedData, opts)
  ```

  `StrictImagePolicy()` disables local file access (`AllowLocal: false`), sandboxes local paths to `RenderOptions.BaseDir` (`SandboxLocal: true`), disables network requests (`AllowRemote: false`), limits images to 4096×4096 px and 5 MB, and bounds cache capacity to 100 items.

  By default, `StrictImagePolicy()` and other image constraints (like `ErrPolicyDenied` or `ErrSandboxViolation`) degrade non-fatally to drawing fallback text alongside a structured warning diagnostic. If you want image load failures to halt rendering immediately, you must combine it with `DiagnosticPolicy`:

  ```go
  opts := md2png.RenderOptions{
      ImagePolicy: &policy,
      DiagnosticPolicy: &md2png.DiagnosticPolicy{
          FailOnImageError: true,
      },
  }
  ```

#### Policy Controls

You can customize `md2png.ImagePolicy` with fine-grained controls:

| Control | Description |
|---|---|
| `AllowLocal` | Enables/disables reading local image files (`file://` or relative paths). |
| `SandboxLocal` | When `true`, restricts local access strictly to `RenderOptions.BaseDir`, rejecting `..` traversal escapes, absolute filesystem paths, symlink escapes, and `file://` bypasses. |
| `AllowRemote` | Enables/disables fetching remote images over HTTP and HTTPS. |
| `MaxRemoteBytes` | Maximum permitted response size in bytes for remote images (0 for unlimited). Oversized responses fail deterministically before loading into memory. |
| `MaxImageWidth` | Maximum image width in pixels. Evaluated via `image.DecodeConfig` before full decompression. |
| `MaxImageHeight` | Maximum image height in pixels. Evaluated before full decompression. |
| `MaxImagePixels` | Maximum total pixels (width × height) to protect against decompression bombs. |
| `MaxCacheItems` | Maximum number of decoded images retained in the renderer cache (evicted using FIFO). |
| `Context` | A `context.Context` for request cancellation and timeouts (`errors.Is(err, context.Canceled)` or `errors.Is(err, context.DeadlineExceeded)`). |
| `HTTPClient` | A caller-supplied `*http.Client` to control custom transports, proxy resolvers, or redirect policies without mutation. Redirects to non-HTTP(S) schemes are rejected. |

---

## Custom CSS-Lite Themes

`md2png` supports custom theme files using a lightweight, CSS-inspired format (`v1` grammar). You can supply a custom theme file via the `--theme-file <path>` CLI flag or programmatic APIs (`md2png.LoadThemeFile`, `md2png.ParseTheme`). When `--theme-file` is specified, it takes precedence over `--theme`.

### Example Theme File (`mytheme.theme`)

```css
/* Optional format version and inheritance */
@version 1;
@theme forest extends dark;

document {
  color: #edf7f1;
  background: #0f1c15;
}

link {
  color: #4ade80;
}

code-block {
  background: #19342a;
  color: #d1f0e2;
}

blockquote {
  border-color: #2e5945;
}

hr {
  border-color: #244234;
}

table {
  border-color: #244234;
  header-background: #19342a;
}

warning {
  color: #ff9966;
}

syntax {
  keyword: #4ade80;
  string: #86efac;
  comment: #4b7a60;
  number: #a7f3d0;
}
```

### Theme Syntax & Structure

- **Directives**:
  - `@version <N>;`: Optional explicit format version (`@version 1;`). If omitted, defaults to version 1. Unsupported version numbers fail with a clear validation error.
  - `@theme <name> [extends <light|dark>];`: Names the theme and optionally inherits defaults from built-in `light` (default) or `dark`. Elements and properties not overridden retain their inherited base values.
- **Semantic Selectors & Properties**:
  - `document` (or `body`, `root`): `color` (text foreground), `background` (canvas background).
  - `link` (or `a`): `color`.
  - `code-block` (or `code`, `pre`): `background`, `color`.
  - `blockquote` (or `quote`): `border-color` (vertical quote bar).
  - `hr` (or `rule`, `thematic-break`): `color` / `border-color`.
  - `table`: `border-color`, `header-background`.
  - `warning` (or `error`): `color`.
  - `syntax` (or `syntax-highlighting`): `keyword`, `string`, `comment`, `type`, `number`, `builtin`, `punctuation`.
- **Supported Color Formats**:
  - Hex: `#rgb`, `#rgba`, `#rrggbb`, `#rrggbbaa`.
  - RGB / RGBA: `rgb(r, g, b)`, `rgba(r, g, b, a)`, and modern CSS space/slash syntax `rgb(65 200 145 / 90%)`.
  - HSL / HSLA: `hsl(h, s%, l%)`, `hsla(h, s%, l%, a)`.
  - Keywords: `transparent`, `white`, `black`, `red`, `blue`, `green`, etc.
- **Error Handling**:
  - Syntax errors, unknown directives, unrecognized element selectors, invalid property names, and malformed colors report clear file, line, and column positions.
- **Compatibility & Versioning Policy**:
  - The format follows the documented v1 grammar. Future additive properties will remain backward-compatible; any breaking format change will require incrementing `@version`.

---

## Output

Light theme:

![Light example](examples/light-example.png)

Dark theme:

![Dark example](examples/dark-example.png)

---

## How it works

1. Parse Markdown with [`yuin/goldmark`](https://github.com/yuin/goldmark).
2. Walk the AST and draw elements onto an RGBA image with [`freetype`](https://pkg.go.dev/github.com/golang/freetype).
3. Wrap text, handle indentation, block quotes, code blocks, and tables.
4. Encode the result as PNG, JPEG, or GIF based on the `--out` extension.

Everything happens in memory; there is no HTML renderer or external process.

---

## Roadmap

- [x] Tables
- [x] Inline images
- [x] Syntax highlighting
- [x] SVG output
- [x] Configurable themes via CSS-lite theme files

---

## License

`md2png` is available under the [MIT License](LICENSE).
