package ui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"
)

var buildStep = regexp.MustCompile(`^#[0-9]+ (\[[^\]]+\]|[a-z][a-z ]{3,40})`)

func (t *Terminal) BuildProgress(label string, run func(io.Writer) error) error {
	if os.Getenv("SHIP_BUILD_OUTPUT") == "full" {
		t.Hint(label)
		return run(t.Output)
	}
	log, err := os.CreateTemp("", "ship-stack-build-*.log")
	if err != nil {
		return fmt.Errorf("create a private build log: %w", err)
	}
	defer log.Close()
	if !term.IsTerminal(int(t.Output.Fd())) || os.Getenv("TERM") == "dumb" || os.Getenv("CI") != "" {
		t.Hint(label + "…")
		return t.finishBuild(log, run(log))
	}
	done := make(chan error, 1)
	go func() { done <- run(log) }()
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	draw := func(frame rune) {
		width, _, err := term.GetSize(int(t.Output.Fd()))
		if err != nil || width < 1 {
			width = 80
		}
		status := label
		if stage := buildStage(log); stage != "" {
			status += "  ·  " + stage
		}
		fmt.Fprint(t.Output, "\r\x1b[2K", t.Paint(string(frame), "1;96"), " ", clip(status, width-3))
	}
	draw(frames[0])
	index := 1
	for {
		select {
		case err := <-done:
			fmt.Fprint(t.Output, "\r\x1b[2K")
			if err == nil {
				t.Status(label + " complete")
			}
			return t.finishBuild(log, err)
		case <-ticker.C:
			draw(frames[index%len(frames)])
			index++
		}
	}
}

func (t *Terminal) finishBuild(log *os.File, err error) error {
	if err != nil {
		return fmt.Errorf("%w. Build log: %s", err, log.Name())
	}
	log.Close()
	os.Remove(log.Name())
	return nil
}

func buildStage(log *os.File) string {
	info, err := log.Stat()
	if err != nil || info.Size() == 0 {
		return ""
	}
	count := min(info.Size(), 8192)
	tail := make([]byte, count)
	n, _ := log.ReadAt(tail, info.Size()-count)
	fields := bytes.FieldsFunc(tail[:n], func(r rune) bool { return r == '\r' || r == '\n' })
	for i := len(fields) - 1; i >= 0; i-- {
		line := strings.TrimSpace(ansi.ReplaceAllString(string(fields[i]), ""))
		if match := buildStep.FindStringSubmatch(line); len(match) > 1 {
			return strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return ' '
				}
				return r
			}, match[1])
		}
	}
	return ""
}
