package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/arran4/md2png"
)

// Batch is a subcommand `md2png batch` that batch renders Markdown files or directories to images
//
// Flags:
//
//	outDir: (as: OutDir) --out-dir -o Output directory for rendered images (application default dist)
//	concurrency: (as: Concurrency) --concurrency -c Maximum number of concurrent renders (application default 4)
//	format: (as: Format) --format Output format: png, jpeg, or gif (application default png)
//	continueOnError: (as: ContinueOnError) --continue-on-error Continue batch rendering even if individual files fail
//	dryRun: (as: DryRun) --dry-run List planned input and output mappings without rendering
//	width: (from parent; as: Width) Output image width in pixels (0 for default)
//	margin: (from parent; as: Margin) Margin in pixels (0 for default)
//	pt: (from parent; as: Pt) Base font size in points (paragraph) (0 for default)
//	theme: (from parent; as: Theme) Theme: light|dark (application default light)
//	fontRegular: (from parent; as: FontRegular) Path to TTF for regular text (optional font: Go Regular)
//	fontBold: (from parent; as: FontBold) Path to TTF for bold text (optional font: Go Bold)
//	fontMono: (from parent; as: FontMono) Path to TTF for mono/code (optional font: Go Mono)
//	fontItalic: (from parent; as: FontItalic) Path to TTF for italic text (optional font: Go Italic)
//	fontBoldItalic: (from parent; as: FontBoldItalic) Path to TTF for bold italic text (optional font: Go Bold Italic)
//	fontFallback: (from parent; as: FontFallback) Comma separated paths to fallback TTF/OTF fonts
//	footnoteLinks: (from parent; as: FootnoteLinks) Add footnotes for link destinations (application default true)
//	footnoteImages: (from parent; as: FootnoteImages) Add footnotes for image destinations (application default false)
//	maxHeight: (from parent; as: MaxHeight) Maximum output height in pixels (0 for default)
//	strict: (from parent; as: Strict) Enable strict rendering (fail on warnings)
//	tableFitWidth: (from parent; as: TableFitWidth) Expand canvas width to fit tables
//	disableHighlighting: (from parent; as: DisableHighlighting) Disable syntax highlighting
//	codeTabWidth: (from parent; as: CodeTabWidth) Tab width in code blocks (application default 4)
//	opts: ... Input Markdown files and/or directories
func Batch(opts ...any) error {
	return RunBatch(os.Stdout, os.Stderr, opts...)
}

// BatchTask represents a single Markdown file render task.
type BatchTask struct {
	InputPath  string
	OutputPath string
	BaseDir    string
}

// RunBatch executes the batch rendering with injected stdout and stderr writers.
func RunBatch(stdout, stderr io.Writer, options ...any) error {
	a, err := resolveCommandArgs(options...)
	if err != nil {
		return err
	}
	outDir, concurrency, format := a.outDir, a.concurrency, a.format
	continueOnError, dryRun, inputs := a.continueOnError, a.dryRun, a.inputs
	if len(inputs) == 0 {
		return errors.New("md2png batch: at least one input file or directory is required")
	}

	targetDir := "dist"
	if outDir != nil && *outDir != "" {
		targetDir = *outDir
	}

	resolvedFormat := "png"
	if format != nil && *format != "" {
		norm := strings.ToLower(strings.TrimPrefix(*format, "."))
		switch norm {
		case "png", "jpg", "jpeg", "gif":
			if norm == "jpg" {
				norm = "jpeg"
			}
			resolvedFormat = norm
		default:
			return fmt.Errorf("md2png batch: unsupported format %q (expected png, jpeg, or gif)", *format)
		}
	}

	ext := "." + resolvedFormat
	if resolvedFormat == "jpeg" {
		ext = ".jpg"
	}

	tasks, err := discoverBatchTasks(inputs, targetDir, ext)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		return errors.New("md2png batch: no Markdown files found in specified inputs")
	}

	isDryRun := dryRun != nil && *dryRun
	if isDryRun {
		for _, task := range tasks {
			if _, err := fmt.Fprintf(stdout, "%s -> %s\n", task.InputPath, task.OutputPath); err != nil {
				return fmt.Errorf("md2png batch: write dry-run output: %w", err)
			}
		}
		return nil
	}

	// Validate render options once upfront before starting workers
	resolved, err := convertCommandRenderArgs(a.CommandRenderArgs)
	if err != nil {
		return fmt.Errorf("md2png batch: option error: %w", err)
	}

	numWorkers := 4
	if concurrency != nil && *concurrency > 0 {
		numWorkers = *concurrency
	}
	if numWorkers > 32 {
		numWorkers = 32
	}
	if numWorkers > len(tasks) {
		numWorkers = len(tasks)
	}

	shouldContinue := continueOnError != nil && *continueOnError

	taskCh := make(chan BatchTask, len(tasks))
	for _, t := range tasks {
		taskCh <- t
	}
	close(taskCh)

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var taskErrors []string
	var abort bool

	// Diagnostic writers supplied by callers (for example bytes.Buffer) need
	// serialization even though each worker has independent rendering state.
	workerStderr := stderr
	if stderr != nil {
		workerStderr = &synchronizedWriter{Writer: stderr}
	}

	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			workerOpts := resolved
			workerOpts.Fonts = workerFonts(resolved.Fonts)
			for task := range taskCh {
				errMu.Lock()
				if abort && !shouldContinue {
					errMu.Unlock()
					return
				}
				errMu.Unlock()

				taskErr := renderBatchTask(task, workerOpts, resolvedFormat, workerStderr)
				if taskErr != nil {
					errMu.Lock()
					taskErrors = append(taskErrors, fmt.Sprintf("%s: %v", task.InputPath, taskErr))
					if !shouldContinue {
						abort = true
					}
					errMu.Unlock()
				}
			}
		}()
	}

	wg.Wait()

	if len(taskErrors) > 0 {
		if _, err := fmt.Fprintf(stderr, "md2png batch: %d of %d files failed\n", len(taskErrors), len(tasks)); err != nil {
			return fmt.Errorf("md2png batch: write failure report: %w", err)
		}
		for _, e := range taskErrors {
			if _, err := fmt.Fprintf(stderr, "  - %s\n", e); err != nil {
				return fmt.Errorf("md2png batch: write failure detail: %w", err)
			}
		}
		return fmt.Errorf("md2png batch: %d render failure(s)", len(taskErrors))
	}

	return nil
}

func discoverBatchTasks(inputs []string, outDir string, ext string) ([]BatchTask, error) {
	var tasks []BatchTask
	seenOutputs := make(map[string]string) // outputPath -> inputPath

	for _, input := range inputs {
		info, err := os.Stat(input)
		if err != nil {
			return nil, fmt.Errorf("md2png batch: cannot access %s: %w", input, err)
		}

		if !info.IsDir() {
			absIn, err := filepath.Abs(input)
			if err != nil {
				return nil, err
			}
			baseName := filepath.Base(input)
			nameWithoutExt := strings.TrimSuffix(baseName, filepath.Ext(baseName))
			outPath := filepath.Join(outDir, nameWithoutExt+ext)
			cleanOut := filepath.Clean(outPath)

			if orig, exists := seenOutputs[cleanOut]; exists {
				return nil, fmt.Errorf("md2png batch: output collision for %s (from %s and %s)", cleanOut, orig, input)
			}
			seenOutputs[cleanOut] = input

			tasks = append(tasks, BatchTask{
				InputPath:  input,
				OutputPath: cleanOut,
				BaseDir:    filepath.Dir(absIn),
			})
			continue
		}

		// Directory input: recursively walk
		absInputDir, err := filepath.Abs(input)
		if err != nil {
			return nil, err
		}

		err = filepath.Walk(input, func(path string, f os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if f.IsDir() {
				return nil
			}
			lower := strings.ToLower(f.Name())
			if !strings.HasSuffix(lower, ".md") && !strings.HasSuffix(lower, ".markdown") {
				return nil
			}

			absPath, err := filepath.Abs(path)
			if err != nil {
				return err
			}

			rel, err := filepath.Rel(absInputDir, absPath)
			if err != nil {
				return err
			}

			relWithoutExt := strings.TrimSuffix(rel, filepath.Ext(rel))
			outPath := filepath.Join(outDir, relWithoutExt+ext)
			cleanOut := filepath.Clean(outPath)

			if orig, exists := seenOutputs[cleanOut]; exists {
				return fmt.Errorf("md2png batch: output collision for %s (from %s and %s)", cleanOut, orig, path)
			}
			seenOutputs[cleanOut] = path

			tasks = append(tasks, BatchTask{
				InputPath:  path,
				OutputPath: cleanOut,
				BaseDir:    filepath.Dir(absPath),
			})
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("md2png batch: failed walking %s: %w", input, err)
		}
	}

	return tasks, nil
}

func renderBatchTask(task BatchTask, baseOpts md2png.RenderOptions, format string, stderr io.Writer) error {
	data, err := os.ReadFile(task.InputPath)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(task.OutputPath), 0o755); err != nil {
		return fmt.Errorf("failed to create directory for %s: %w", task.OutputPath, err)
	}

	opts := baseOpts
	opts.BaseDir = task.BaseDir

	res, err := md2png.RenderWithDiagnostics(data, opts)
	if len(res.Diagnostics) > 0 && stderr != nil {
		for _, diag := range res.Diagnostics {
			if _, err := fmt.Fprintf(stderr, "md2png [%s]: %s\n", task.InputPath, diag.String()); err != nil {
				return fmt.Errorf("md2png batch: write diagnostics: %w", err)
			}
		}
	}
	if err != nil {
		return err
	}

	return encodeToFile(task.OutputPath, res.Image, format)
}

// workerFonts shares only immutable parsed fonts. opentype.Face is mutable;
// even the mutex around FontAndFace's face map does not protect face use.
// Fresh FontAndFace values start with empty caches, and the renderer lazily
// creates faces from SFNT at each requested size. CLI fonts always have SFNT.
func workerFonts(source md2png.Fonts) md2png.Fonts {
	fallbacks := make([]*md2png.FontAndFace, len(source.Fallbacks))
	for i, f := range source.Fallbacks {
		fallbacks[i] = &md2png.FontAndFace{Font: f.Font, SFNT: f.SFNT}
	}
	clone := func(f *md2png.FontAndFace) *md2png.FontAndFace {
		return &md2png.FontAndFace{Font: f.Font, SFNT: f.SFNT, Fallbacks: fallbacks}
	}
	return md2png.Fonts{
		Regular: clone(source.Regular), Bold: clone(source.Bold),
		Mono: clone(source.Mono), Italic: clone(source.Italic),
		BoldItalic: clone(source.BoldItalic), Fallbacks: fallbacks,
	}
}

type synchronizedWriter struct {
	io.Writer
	mu sync.Mutex
}

func (w *synchronizedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Writer.Write(p)
}
