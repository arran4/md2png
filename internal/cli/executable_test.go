package cli

import (
	"bytes"
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestExecutableScenarios(t *testing.T) {
	binaries := map[string]string{}
	for _, program := range []string{"md2png", "md2view"} {
		binary := filepath.Join(t.TempDir(), program)
		cmd := exec.Command("go", "build", "-o", binary, "./cmd/"+program)
		cmd.Dir = "../.."
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", program, err, out)
		}
		binaries[program] = binary
	}
	archive, err := os.ReadFile("testdata/commands.txtar")
	if err != nil {
		t.Fatal(err)
	}
	markers := regexp.MustCompile(`(?m)^-- ([a-z-]+\.json) --\n`).FindAllSubmatchIndex(archive, -1)
	if len(markers) == 0 {
		t.Fatal("no executable scenarios")
	}
	for i, marker := range markers {
		end := len(archive)
		if i+1 < len(markers) {
			end = markers[i+1][0]
		}
		var scenario struct {
			Program             string
			Args                []string
			Fail                bool
			Contains, Excludes  []string
			File                string
			Width               int
			Opaque, Transparent bool
		}
		if err := json.Unmarshal(archive[marker[1]:end], &scenario); err != nil {
			t.Fatal(err)
		}
		t.Run(string(archive[marker[2]:marker[3]]), func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"doc.md", "--help"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("# Hello\n\n[link](https://example.com)\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			program := scenario.Program
			if program == "" {
				program = "md2png"
			}
			cmd := exec.Command(binaries[program], scenario.Args...)
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader("# Hello\n\n[link](https://example.com)\n")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if (err != nil) != scenario.Fail {
				t.Fatalf("exit: %v\nstdout: %s\nstderr: %s", err, &stdout, &stderr)
			}
			output := stdout.String() + stderr.String()
			for _, want := range scenario.Contains {
				if !strings.Contains(output, want) {
					t.Errorf("missing %q in %s", want, output)
				}
			}
			for _, unwanted := range scenario.Excludes {
				if strings.Contains(output, unwanted) {
					t.Errorf("unexpected %q in %s", unwanted, output)
				}
			}
			// Help must not contain the historical leaked defaults, regardless of alignment.
			if strings.Contains(output, "Usage:") {
				for _, line := range strings.Split(output, "\n") {
					if (strings.Contains(line, "--theme-file") || strings.Contains(line, "--footnote-order")) && strings.Contains(line, "(default:") {
						t.Errorf("leaked help default: %s", line)
					}
				}
			}
			if scenario.Width != 0 {
				data := stdout.Bytes()
				if scenario.File != "" {
					data, err = os.ReadFile(filepath.Join(dir, scenario.File))
					if err != nil {
						t.Fatal(err)
					}
				}
				cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				if cfg.Width != scenario.Width {
					t.Errorf("width = %d, want %d", cfg.Width, scenario.Width)
				}
				if scenario.Opaque || scenario.Transparent {
					img, err := png.Decode(bytes.NewReader(data))
					if err != nil {
						t.Fatal(err)
					}
					_, _, _, alpha := img.At(0, 0).RGBA()
					if scenario.Opaque && alpha != 65535 || scenario.Transparent && alpha != 0 {
						t.Errorf("background alpha = %d", alpha)
					}
				}
			}
		})
	}
}
