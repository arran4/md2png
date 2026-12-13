package cli

import (
	"bytes"
	"errors"
	"github.com/arran4/md2png"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func TestResolveFormat(t *testing.T) {
	tests := []struct {
		name       string
		outPath    string
		formatFlag *string
		wantFormat string
		wantErr    bool
	}{
		{"stdout no format", "-", nil, "", true},
		{"stdout with format", "-", ptr("png"), "png", false},
		{"stdout unsupported format", "-", ptr("webp"), "", true},
		{"file no format", "out.png", nil, "png", false},
		{"file unsupported extension", "out.webp", nil, "", true},
		{"file with format agree", "out.png", ptr("png"), "png", false},
		{"file with format disagree", "out.png", ptr("jpeg"), "", true},
		{"file with jpg mapped to jpeg", "out.jpg", nil, "jpeg", false},
		{"file with jpg format jpeg flag", "out.jpg", ptr("jpeg"), "jpeg", false},
		{"file with jpg alias", "out.jpg", ptr("jpg"), "jpeg", false},
		{"format matching is case insensitive", "out.PNG", ptr("PNG"), "png", false},
		{"file with svg extension", "out.svg", nil, "svg", false},
		{"file with svg flag", "out.svg", ptr("svg"), "svg", false},
		{"stdout with svg", "-", ptr("svg"), "svg", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveFormat(tc.outPath, tc.formatFlag)
			if (err != nil) != tc.wantErr {
				t.Errorf("resolveFormat() error = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.wantFormat {
				t.Errorf("resolveFormat() = %v, want %v", got, tc.wantFormat)
			}
		})
	}
}

func mustWriteFile(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatalf("failed to write %s: %v", path, err)
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("failed to open %s: %v", path, err)
	}
	return f
}

func mustDecodePNG(t *testing.T, r io.Reader) image.Image {
	t.Helper()
	img, err := png.Decode(r)
	if err != nil {
		t.Fatalf("failed to decode PNG: %v", err)
	}
	return img
}

func mustDecodeJPEG(t *testing.T, r io.Reader) image.Image {
	t.Helper()
	img, err := jpeg.Decode(r)
	if err != nil {
		t.Fatalf("failed to decode JPEG: %v", err)
	}
	return img
}

func mustDecodeGIF(t *testing.T, r io.Reader) *gif.GIF {
	t.Helper()
	g, err := gif.DecodeAll(r)
	if err != nil {
		t.Fatalf("failed to decode GIF: %v", err)
	}
	return g
}

func TestMd2png_Integration(t *testing.T) {
	tempDir := t.TempDir()

	inPath := filepath.Join(tempDir, "in.md")
	mustWriteFile(t, inPath, []byte("# Hello World"), 0o644)

	tests := []struct {
		name       string
		outName    string
		formatFlag *string
		wantErr    bool
		check      func(t *testing.T, outPath string)
	}{
		{
			name:    "png output",
			outName: "out.png",
			wantErr: false,
			check: func(t *testing.T, outPath string) {
				f := mustOpen(t, outPath)
				defer func() { _ = f.Close() }()
				_ = mustDecodePNG(t, f)
			},
		},
		{
			name:    "jpeg output",
			outName: "out.jpg",
			wantErr: false,
			check: func(t *testing.T, outPath string) {
				f := mustOpen(t, outPath)
				defer func() { _ = f.Close() }()
				_ = mustDecodeJPEG(t, f)
			},
		},
		{
			name:    "gif output",
			outName: "out.gif",
			wantErr: false,
			check: func(t *testing.T, outPath string) {
				f := mustOpen(t, outPath)
				defer func() { _ = f.Close() }()

				// Issue #64 requires explicit test to verify GIF output is single-frame
				g := mustDecodeGIF(t, f)
				if len(g.Image) != 1 {
					t.Errorf("expected exactly 1 frame in GIF, got %d", len(g.Image))
				}
			},
		},
		{
			name:    "svg output",
			outName: "out.svg",
			wantErr: false,
			check: func(t *testing.T, outPath string) {
				data, err := os.ReadFile(outPath)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(string(data), "<?xml") || !strings.Contains(string(data), "<svg") {
					t.Errorf("expected valid SVG header and tag in output, got: %s", string(data[:100]))
				}
			},
		},
		{
			name:       "format flag disagree",
			outName:    "out.png",
			formatFlag: ptr("jpeg"),
			wantErr:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outPath := filepath.Join(tempDir, tc.outName)
			formatValue := ""
			if tc.formatFlag != nil {
				formatValue = *tc.formatFlag
			}
			err := Md2png(In(inPath), Out(outPath), Format(formatValue))
			if (err != nil) != tc.wantErr {
				t.Errorf("Md2png() error = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && tc.check != nil {
				tc.check(t, outPath)
			}
		})
	}
}

func captureStdout(t *testing.T, fn func() error) ([]byte, error) {
	t.Helper()
	outBytes, _, err := captureStdoutStderr(t, fn)
	return outBytes, err
}

func TestMd2png_StdoutFormats(t *testing.T) {
	tempDir := t.TempDir()
	inPath := filepath.Join(tempDir, "in.md")
	if err := os.WriteFile(inPath, []byte("# Hello World"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		format    string
		signature []byte
	}{
		{"png", []byte("\x89PNG\r\n\x1a\n")},
		{"jpeg", []byte("\xff\xd8\xff")},
		{"gif", []byte("GIF8")},
	}

	for _, tc := range tests {
		t.Run(tc.format, func(t *testing.T) {
			outArg := "-"
			output, err := captureStdout(t, func() error {
				return Md2png(In(inPath), Out(outArg), Format(tc.format))
			})
			if err != nil {
				t.Fatalf("Md2png() error = %v", err)
			}
			if !bytes.HasPrefix(output, tc.signature) {
				t.Fatalf("stdout does not start with expected %s signature", tc.format)
			}
		})
	}
}

func TestMd2png_PreserveDestination(t *testing.T) {
	tempDir := t.TempDir()

	inPath := filepath.Join(tempDir, "in.md")
	if err := os.WriteFile(inPath, []byte("# Hello World"), 0o644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(tempDir, "out.png")
	if err := os.WriteFile(outPath, []byte("original content"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := Md2png(In(inPath), Out(outPath), Format("jpeg"))
	if err == nil {
		t.Fatal("expected error but got nil")
	}

	content, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "original content" {
		t.Errorf("expected original content, got %s", content)
	}

	files, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("expected 2 files in temp dir, got %d", len(files))
	}
}

func TestEncodeToFileFailurePreservesDestination(t *testing.T) {
	tempDir := t.TempDir()
	outPath := filepath.Join(tempDir, "out.png")
	if err := os.WriteFile(outPath, []byte("original content"), 0o640); err != nil {
		t.Fatal(err)
	}

	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	forcedErr := errors.New("forced encode failure")
	err := encodeToFileWithEncoder(outPath, img, "png", func(w io.Writer, _ image.Image, _ string) error {
		if _, err := w.Write([]byte("partial output")); err != nil {
			return err
		}
		return forcedErr
	})
	if !errors.Is(err, forcedErr) {
		t.Fatalf("expected forced encode failure, got %v", err)
	}

	content, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "original content" {
		t.Fatalf("destination was modified after failed encode: %q", content)
	}

	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "md2png-tmp-") {
			t.Fatalf("temporary file was not cleaned up: %s", entry.Name())
		}
	}
}

func TestEncodeToFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not portable to Windows")
	}

	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	tempDir := t.TempDir()

	t.Run("new output", func(t *testing.T) {
		outPath := filepath.Join(tempDir, "new.png")
		if err := encodeToFile(outPath, img, "png"); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o644 {
			t.Fatalf("new output mode = %04o, want 0644", got)
		}
	})

	t.Run("replacement preserves mode", func(t *testing.T) {
		outPath := filepath.Join(tempDir, "existing.png")
		if err := os.WriteFile(outPath, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(outPath, 0o640); err != nil {
			t.Fatal(err)
		}
		if err := encodeToFile(outPath, img, "png"); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(outPath)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o640 {
			t.Fatalf("replacement mode = %04o, want 0640", got)
		}
	})
}

func TestRunMd2png_InjectedStreams(t *testing.T) {
	stdin := strings.NewReader("# Injected Stdin test\n")
	var stdout, stderr bytes.Buffer
	outArg := "-"
	err := RunMd2png(stdin, &stdout, &stderr, Out(outArg), Format("png"))
	if err != nil {
		t.Fatalf("RunMd2png() error = %v", err)
	}
	if !bytes.HasPrefix(stdout.Bytes(), []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("expected PNG signature in stdout")
	}
	if stderr.Len() != 0 {
		t.Errorf("expected empty stderr, got %q", stderr.String())
	}
}

func TestMd2png_StdinToStdout(t *testing.T) {
	oldStdin := os.Stdin
	rStdin, wStdin, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = rStdin
	defer func() {
		os.Stdin = oldStdin
		_ = rStdin.Close()
	}()

	if _, err := wStdin.Write([]byte("# Stdin test\n")); err != nil {
		t.Fatal(err)
	}
	if err := wStdin.Close(); err != nil {
		t.Fatal(err)
	}

	outArg := "-"
	output, err := captureStdout(t, func() error {
		return Md2png(Out(outArg), Format("png"))
	})
	if err != nil {
		t.Fatalf("Md2png() error = %v", err)
	}
	if !bytes.HasPrefix(output, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("expected PNG signature in stdout")
	}
}

func TestMd2pngStrict(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "out.png")
	inPath := filepath.Join(t.TempDir(), "in.md")
	mustWriteFile(t, inPath, []byte("![missing](missing.png)"), 0o644)

	err := Md2png(In(inPath), Out(outPath), Strict(true))
	if err == nil {
		t.Fatal("Expected error with strict mode, got nil")
	}
	if !strings.Contains(err.Error(), "no such file or directory") && !strings.Contains(err.Error(), "Failed to load") {
		t.Fatalf("Unexpected error: %v", err)
	}
}

func TestMd2pngCLIStdoutStderr(t *testing.T) {
	tempDir := t.TempDir()
	inPath := filepath.Join(tempDir, "in.md")
	mustWriteFile(t, inPath, []byte("Hello <br>"), 0o644)

	outPath := "-"
	outBytes, errBytes, err := captureStdoutStderr(t, func() error {
		return Md2png(In(inPath), Out(outPath), Format("png"), Strict(false))
	})
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if _, _, err := image.Decode(bytes.NewReader(outBytes)); err != nil {
		t.Fatalf("stdout did not contain a decodable image: %v", err)
	}

	if !strings.Contains(string(errBytes), "md2png: [Warning] raw_html:") {
		t.Errorf("Expected diagnostic warning on stderr, got: %q", string(errBytes))
	}
	if strings.Contains(string(outBytes), "md2png: [Warning]") {
		t.Errorf("Expected stdout to remain uncontaminated by diagnostic text")
	}

	// Strict failure produces no stdout image but retains a diagnostic on stderr.
	outBytesStrict, errBytesStrict, errStrict := captureStdoutStderr(t, func() error {
		return Md2png(In(inPath), Out(outPath), Format("png"), Strict(true))
	})
	if errStrict == nil {
		t.Fatalf("Expected error in strict mode")
	}

	if len(outBytesStrict) != 0 {
		t.Errorf("Expected strict failure to not write any output to stdout")
	}
	if !strings.Contains(string(errBytesStrict), "md2png: [Error] raw_html:") {
		t.Errorf("Expected diagnostic error on stderr during strict failure, got: %q", string(errBytesStrict))
	}
}

// captureStdoutStderr drains both pipes concurrently so either stream can grow
// without blocking the render goroutine. It also restores process globals and
// closes every descriptor before returning on success or failure.
func captureStdoutStderr(t *testing.T, fn func() error) ([]byte, []byte, error) {
	t.Helper()
	oldStdout, oldStderr := os.Stdout, os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		_ = rOut.Close()
		_ = wOut.Close()
		t.Fatal(err)
	}
	defer func() {
		os.Stdout, os.Stderr = oldStdout, oldStderr
		_ = rOut.Close()
		_ = rErr.Close()
		_ = wOut.Close()
		_ = wErr.Close()
	}()
	os.Stdout, os.Stderr = wOut, wErr

	type stream struct {
		data []byte
		err  error
	}
	outDone := make(chan stream, 1)
	errDone := make(chan stream, 1)
	go func() { data, err := io.ReadAll(rOut); outDone <- stream{data, err} }()
	go func() { data, err := io.ReadAll(rErr); errDone <- stream{data, err} }()
	renderDone := make(chan error, 1)
	go func() {
		err := fn()
		_ = wOut.Close()
		_ = wErr.Close()
		renderDone <- err
	}()

	renderErr := <-renderDone
	out, stderr := <-outDone, <-errDone
	if out.err != nil {
		t.Fatalf("read captured stdout: %v", out.err)
	}
	if stderr.err != nil {
		t.Fatalf("read captured stderr: %v", stderr.err)
	}
	return out.data, stderr.data, renderErr
}

func TestMd2pngTableFitWidthCommand(t *testing.T) {
	tempDir := t.TempDir()
	inPath := filepath.Join(tempDir, "input.md")
	outPath := filepath.Join(tempDir, "output.png")

	md := []byte(`
| C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 | C9 | C10 |
| -- | -- | -- | -- | -- | -- | -- | -- | -- | --- |
| 1  | 2  | 3  | 4  | 5  | 6  | 7  | 8  | 9  | 10  |
`)

	mustWriteFile(t, inPath, md, 0o644)

	format := "png"
	width := 200
	margin := 10
	tableFit := true

	err := Md2png(In(inPath), Out(outPath), Width(width), Margin(margin), Format(format), TableFitWidth(tableFit))
	if err != nil {
		t.Fatalf("Md2png command failed: %v", err)
	}

	cmdFile := mustOpen(t, outPath)
	defer func() { _ = cmdFile.Close() }()
	cmdImg := mustDecodePNG(t, cmdFile)
	cmdWidth := cmdImg.Bounds().Dx()

	opts := md2png.RenderOptions{Width: 200, Margin: 10, TableFitWidth: true}
	res, err := md2png.RenderWithDiagnostics(md, opts)
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	libWidth := res.Image.Bounds().Dx()

	if cmdWidth != libWidth {
		t.Fatalf("CLI output width %d did not match library render width %d", cmdWidth, libWidth)
	}
}

func TestRunMd2pngSVGInjectedWriter(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := RunMd2png(strings.NewReader("# Injected SVG"), &stdout, &stderr, Out("-"), Format("svg")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "<svg") || !strings.Contains(stdout.String(), "Injected SVG") {
		t.Fatalf("missing SVG in injected writer: %s", &stdout)
	}
	writeErr := errors.New("writer failed")
	if err := RunMd2png(strings.NewReader("# SVG"), failingWriter{writeErr}, &stderr, Out("-"), Format("svg")); !errors.Is(err, writeErr) {
		t.Fatalf("writer error = %v", err)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }
