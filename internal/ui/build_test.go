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
	if err != nil || strings.Contains(string(data), "private build output") || !strings.Contains(string(data), "Building images") {
		t.Fatal("normal output should contain only build progress", err)
	}
}
