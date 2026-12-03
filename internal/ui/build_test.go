package ui

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBuildOutputIsHiddenAndFailureKeepsPrivateLog(t *testing.T) {
	t.Setenv("SHIP_BUILD_OUTPUT", "")
	output, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	term := New(os.Stdin, output, true)
	write := func(w io.Writer, result error) error {
		if _, err := io.WriteString(w, "#9 [postgres 2/3] private build output\n"); err != nil {
			return err
		}
		return result
	}
	if err := term.BuildProgress("Building images", func(w io.Writer) error { return write(w, nil) }); err != nil {
		t.Fatal(err)
	}
	result := errors.New("Docker failed")
	err = term.BuildProgress("Building images", func(w io.Writer) error { return write(w, result) })
	if !errors.Is(err, result) {
		t.Fatalf("expected the build error, got %v", err)
	}
	_, path, ok := strings.Cut(err.Error(), "Build log: ")
	if !ok {
		t.Fatal("the failed build did not identify its log")
	}
	defer os.Remove(path)
	info, err := os.Stat(path)
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatal("failed build did not keep a private log", err)
	}
	data, err := os.ReadFile(output.Name())
	if err != nil || strings.Contains(string(data), "private build output") || !strings.Contains(string(data), "Building images complete") {
		t.Fatal("normal output should contain only build progress", err)
	}
}

func TestBuildActivityUsesLatestDockerOutput(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "build.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	for _, step := range []struct{ output, hint string }{
		{"#9 [postgres 2/3] RUN apt-get update\n", "#9 [postgres 2/3] RUN apt-get update"},
		{"#9 0.28 Downloading packages 10%\r#9 0.47 Downloading packages 40%", "#9 0.47 Downloading packages 40%"},
		{"\n\x1b[31m\x1b[1A\x1b]0;window title\x07\x1b[0m\n", "#9 0.47 Downloading packages 40%"},
		{"#9 1.12 \x1b[32mInstalled\x1b[0m\tpackages\x00\n", "#9 1.12 Installed packages"},
	} {
		if _, err := io.WriteString(log, step.output); err != nil {
			t.Fatal(err)
		}
		if got := buildActivity(log); got != step.hint {
			t.Errorf("build activity = %q, want %q", got, step.hint)
		}
	}
}

func TestClipBuildActivityLeavesRoomForWideOutput(t *testing.T) {
	if got := clipBuildActivity("  下载进度", 8); got != "  下载…" {
		t.Errorf("clipped build activity = %q", got)
	}
}
