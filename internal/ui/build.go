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

var buildEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)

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
	if !t.Interactive() || !term.IsTerminal(int(t.Output.Fd())) || os.Getenv("TERM") == "dumb" || os.Getenv("CI") != "" {
		t.Hint(label + "…")
		return t.finishBuild(label, log, run(log))
	}
	const clearLine = "\r\x1b[2K"
	const clearBuild = clearLine + "\x1b[1A" + clearLine
	done := make(chan error, 1)
	go func() { done <- run(log) }()
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	activity := "Waiting for Docker build output…"
	draw := func(index int) {
		width, _, err := term.GetSize(int(t.Output.Fd()))
		if err != nil || width < 1 {
			width = 80
		}
		if latest := buildActivity(log); latest != "" {
			activity = latest
		}
		prefix := clearBuild
		if index == 0 {
			prefix = clearLine
		}
		frame := frames[index%len(frames)]
		title := clip(string(frame)+" "+label+"…", width-1)
		detail := clipBuildActivity("  "+activity, width-1)
		fmt.Fprint(t.Output, prefix, t.Paint(title, Accent), "\n", clearLine, t.Paint(detail, Muted))
	}
	draw(0)
	index := 1
	for {
		select {
		case err := <-done:
			fmt.Fprint(t.Output, clearBuild)
			return t.finishBuild(label, log, err)
		case <-ticker.C:
			draw(index)
			index++
		}
	}
}

func (t *Terminal) finishBuild(label string, log *os.File, err error) error {
	if err != nil {
		return fmt.Errorf("%w. Build log: %s", err, log.Name())
	}
	log.Close()
	os.Remove(log.Name())
	t.Status(label + " complete")
	return nil
}

func buildActivity(log *os.File) string {
	info, err := log.Stat()
	if err != nil || info.Size() == 0 {
		return ""
	}
	count := min(info.Size(), 8192)
	tail := make([]byte, count)
	n, _ := log.ReadAt(tail, info.Size()-count)
	fields := bytes.FieldsFunc(tail[:n], func(r rune) bool { return r == '\r' || r == '\n' })
	for i := len(fields) - 1; i >= 0; i-- {
		line := buildEscape.ReplaceAllString(string(fields[i]), "")
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
				return ' '
			}
			return r
		}, line))
		if line != "" {
			return line
		}
	}
	return ""
}

func clipBuildActivity(line string, width int) string {
	if width <= 1 {
		return ""
	}
	columns, cutoff := 0, 0
	for i, r := range line {
		if columns <= width-2 {
			cutoff = i
		}
		// Allow for wide glyphs so build output cannot wrap the second row.
		columns++
		if r > unicode.MaxASCII {
			columns++
		}
		if columns > width {
			return line[:cutoff] + "…"
		}
	}
	return line
}
