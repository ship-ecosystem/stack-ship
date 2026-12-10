// Package ui implements the interactive and plain Ship Stack terminal layouts.
package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"golang.org/x/term"
)

var (
	Back   = errors.New("go back")
	Cancel = errors.New("setup cancelled")
)

type Terminal struct {
	Input, Output *os.File
	reader        *bufio.Reader
	raw, color    bool
	plain         bool
	step, total   int
}

type Option struct {
	Key, Label, Detail string
}

func New(input, output *os.File, plain bool) *Terminal {
	terminal := term.IsTerminal(int(output.Fd())) && os.Getenv("TERM") != "dumb"
	_, noColor := os.LookupEnv("NO_COLOR")
	return &Terminal{
		Input: input, Output: output, reader: bufio.NewReader(input), plain: plain,
		color: !noColor && (terminal || os.Getenv("FORCE_COLOR") == "1"),
	}
}

func (t *Terminal) Interactive() bool {
	return term.IsTerminal(int(t.Input.Fd()))
}

func (t *Terminal) FullScreen() bool {
	return !t.plain && t.Interactive() && term.IsTerminal(int(t.Output.Fd())) && os.Getenv("TERM") != "dumb"
}

func (t *Terminal) Session(run func() error) error {
	if !t.FullScreen() {
		return run()
	}
	fd := int(t.Input.Fd())
	previous, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("open interactive terminal: %w", err)
	}
	t.raw = true
	fmt.Fprint(t.Output, "\x1b[?1049h\x1b[?25l")
	defer func() {
		fmt.Fprint(t.Output, "\x1b[?25h\x1b[?1049l")
		term.Restore(fd, previous)
		t.raw = false
	}()
	return run()
}

func (t *Terminal) Banner(title, detail string) {
	fmt.Fprintln(t.Output, t.Paint("▰", Accent)+" "+t.Paint(title, Accent))
	if detail != "" {
		t.Hint(detail)
	}
}

func (t *Terminal) Hint(text string) {
	fmt.Fprintln(t.Output, "  "+t.Paint(text, Muted))
}

func (t *Terminal) Subheading(text string) {
	fmt.Fprintln(t.Output, "\n  "+t.Paint(text, Accent))
}

func (t *Terminal) Section(text string) {
	fmt.Fprintln(t.Output, "\n"+t.Paint(text, Heading))
}

func (t *Terminal) Status(text string) {
	fmt.Fprintln(t.Output, t.Paint("✓", Success)+" "+text)
}

func (t *Terminal) Error(text string) {
	fmt.Fprintln(t.Output, t.Paint("×", Danger)+" "+text)
}

func (t *Terminal) Table(headers []string, rows [][]string) {
	t.StyledTable(headers, rows, nil)
}

func (t *Terminal) StyledTable(headers []string, rows [][]string, style func(int, string) Tone) {
	widths := make([]int, len(headers))
	for i, header := range headers {
		widths[i] = max(1, lipgloss.Width(header))
	}
	for _, row := range rows {
		for i, value := range row {
			widths[i] = max(widths[i], lipgloss.Width(value))
		}
	}
	if width, _, err := term.GetSize(int(t.Output.Fd())); err == nil && width > 0 {
		for sum(widths)+2*len(widths) > width {
			largest := 0
			for i, column := range widths {
				if column > widths[largest] {
					largest = i
				}
			}
			if widths[largest] <= 4 {
				break
			}
			widths[largest]--
		}
	}
	render := func(row []string, tone Tone) {
		lines := make([][]string, len(row))
		height := 0
		for i, value := range row {
			lines[i] = strings.Split(lipgloss.NewStyle().Width(widths[i]).Render(value), "\n")
			height = max(height, len(lines[i]))
		}
		for n := 0; n < height; n++ {
			fmt.Fprint(t.Output, "  ")
			for i, column := range lines {
				text := ""
				if n < len(column) {
					text = strings.TrimRight(column[n], " ")
				}
				color := tone
				if color == Normal && style != nil {
					color = style(i, row[i])
				}
				if color == Normal && i == 0 {
					color = Key
				}
				fmt.Fprint(t.Output, t.Paint(text, color))
				if i < len(lines)-1 {
					fmt.Fprint(t.Output, strings.Repeat(" ", max(0, widths[i]-lipgloss.Width(text))+2))
				}
			}
			fmt.Fprintln(t.Output)
		}
	}
	render(headers, Heading)
	fmt.Fprintln(t.Output, "  "+t.Paint(strings.Repeat("─", sum(widths)+2*(len(widths)-1)), Muted))
	for _, row := range rows {
		render(row, Normal)
	}
}

func sum(numbers []int) int {
	total := 0
	for _, number := range numbers {
		total += number
	}
	return total
}

func (t *Terminal) View(title, detail string, lines []string, footer string) {
	width, height := t.size()
	padding := "  "
	rule := t.Paint(strings.Repeat("─", max(width-4, 1)), Muted)
	fmt.Fprint(t.Output, "\x1b[H\x1b[2J", padding, t.wizardHeader(width-4))
	fmt.Fprint(t.Output, "\r\n", padding, rule, "\r\n\r\n", padding, t.Paint(clip(title, width-4), Heading), "\r\n",
		padding, t.Paint(clip(detail, width-4), Muted), "\r\n\r\n")
	for _, line := range lines[:min(len(lines), max(height-8, 1))] {
		fmt.Fprint(t.Output, padding, clip(line, width-4), "\r\n")
	}
	if height > 8 {
		fmt.Fprintf(t.Output, "\x1b[%d;1H%s%s", height-1, padding, rule)
	}
	if lipgloss.Width(footer) > width-4 {
		footer = "Enter  ·  Ctrl+U Back  ·  Ctrl+C Cancel"
	}
	fmt.Fprintf(t.Output, "\x1b[%d;1H%s%s", height, padding, t.Paint(clip(footer, width-4), Muted))
}

func (t *Terminal) size() (width, height int) {
	width, height, _ = term.GetSize(int(t.Output.Fd()))
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	return width, height
}

func (t *Terminal) Page() (width, count int) {
	width, height := t.size()
	return width, max(height-8, 1)
}

func (t *Terminal) line() (string, error) {
	line, err := t.reader.ReadString('\n')
	if errors.Is(err, io.EOF) {
		if len(line) == 0 {
			return "", Cancel
		}
		err = nil
	}
	value := strings.TrimSpace(line)
	switch value {
	case ":back":
		return "", Back
	case ":cancel":
		return "", Cancel
	}
	return value, err
}

const (
	up = -1 - iota
	down
	left
	right
	enter
	erase
	del
	back
	cancel
)

func (t *Terminal) key() rune {
	key, _, err := t.reader.ReadRune()
	if err != nil {
		return cancel
	}
	switch key {
	case '\r', '\n':
		return enter
	case '\x15':
		return back
	case '\x03', '\x04':
		return cancel
	case '\x7f', '\x08':
		return erase
	case '\x1b':
		prefix, _, err := t.reader.ReadRune()
		if err != nil || (prefix != '[' && prefix != 'O') {
			return 0
		}
		last, _, err := t.reader.ReadRune()
		if err != nil {
			return 0
		}
		switch last {
		case 'A':
			return up
		case 'B':
			return down
		case 'C':
			return right
		case 'D':
			return left
		case '3':
			last, _, _ := t.reader.ReadRune()
			if last == '~' {
				return del
			}
		}
		return 0
	}
	return key
}

func (t *Terminal) Text(title, detail, value string, valid func(string) error) (string, error) {
	if !t.raw {
		return t.plainText(title, detail, value, valid)
	}
	text := []rune(value)
	cursor := len(text)
	var problem string
	for {
		width, _ := t.Page()
		start := max(cursor-max(width-7, 1), 0)
		end := min(len(text), start+max(width-6, 1))
		line := t.Paint("› ", Accent) + string(text[start:cursor]) + t.Paint("▏", Accent) + string(text[cursor:end])
		t.View(title, detail, []string{line, t.Paint(clip(problem, width-5), Warning)},
			"Enter Confirm  ·  ←/→ Edit  ·  Ctrl+U Back  ·  Ctrl+C Cancel")
		switch key := t.key(); key {
		case enter:
			result := strings.TrimSpace(string(text))
			if valid != nil {
				if err := valid(result); err != nil {
					problem = err.Error()
					continue
				}
			}
			return result, nil
		case left:
			cursor = max(cursor-1, 0)
		case right:
			cursor = min(cursor+1, len(text))
		case erase:
			if cursor > 0 {
				text = append(text[:cursor-1], text[cursor:]...)
				cursor--
			}
		case del:
			if cursor < len(text) {
				text = append(text[:cursor], text[cursor+1:]...)
			}
		case back:
			return "", Back
		case cancel:
			return "", Cancel
		default:
			if unicode.IsPrint(key) && len(text) < 2048 {
				text = append(text, 0)
				copy(text[cursor+1:], text[cursor:])
				text[cursor] = key
				cursor++
			}
		}
	}
}

func (t *Terminal) plainText(title, detail, initial string, valid func(string) error) (string, error) {
	t.Section(title)
	if detail != "" {
		fmt.Fprintln(t.Output, "  "+detail)
	}
	for {
		fmt.Fprintf(t.Output, "  [%s] > ", initial)
		value, err := t.line()
		if err != nil {
			return "", err
		}
		if value == "" {
			value = initial
		} else if value == ":clear" {
			value = ""
		}
		if valid == nil {
			return value, nil
		}
		if err := valid(value); err == nil {
			return value, nil
		} else {
			fmt.Fprintln(t.Output, "  "+err.Error())
		}
	}
}

func (t *Terminal) Select(title, detail string, options []Option, active string) (string, error) {
	result, err := t.choose(title, detail, options, map[string]bool{active: true}, false)
	if err != nil {
		return "", err
	}
	return result[0], nil
}

func (t *Terminal) Many(title, detail string, options []Option, active map[string]bool) ([]string, error) {
	return t.choose(title, detail, options, active, true)
}

func (t *Terminal) choose(title, detail string, options []Option, selected map[string]bool, many bool) ([]string, error) {
	position := 0
	for i, option := range options {
		if selected[option.Key] {
			position = i
			break
		}
	}
	if !t.raw {
		return t.plainChoose(title, detail, options, selected, position, many)
	}
	hint := "↑/↓ Select  ·  Enter Confirm"
	if many {
		hint = "↑/↓ Move  ·  Space Toggle  ·  Enter Confirm"
	}
	for {
		width, count := t.Page()
		start := position / count * count
		end := min(start+count, len(options))
		lines := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			option := options[i]
			label := option.Label
			if many {
				mark := "☐"
				if selected[option.Key] {
					mark = "☑"
				}
				label = mark + " " + label
			}
			label = clip(label, width-8)
			description := ""
			if option.Detail != "" && width > 45 {
				remaining := width - 11 - lipgloss.Width(label)
				if remaining > 3 {
					description = "  " + t.Paint(clip(option.Detail, remaining), Muted)
				}
			}
			if i == position {
				lines = append(lines, t.Paint("› ", Accent)+t.Paint(" "+label+" ", Selected)+description)
			} else {
				lines = append(lines, "   "+label+" "+description)
			}
		}
		t.View(title, detail, lines, hint+"  ·  Ctrl+U Back  ·  Ctrl+C Cancel")
		switch t.key() {
		case up:
			position = (position + len(options) - 1) % len(options)
		case down:
			position = (position + 1) % len(options)
		case ' ':
			if many {
				key := options[position].Key
				selected[key] = !selected[key]
			}
		case enter:
			if many {
				return selectedKeys(options, selected), nil
			}
			return []string{options[position].Key}, nil
		case back:
			return nil, Back
		case cancel:
			return nil, Cancel
		}
	}
}

func selectedKeys(options []Option, selected map[string]bool) []string {
	result := []string{}
	for _, option := range options {
		if selected[option.Key] {
			result = append(result, option.Key)
		}
	}
	return result
}

func (t *Terminal) plainChoose(title, detail string, options []Option, selected map[string]bool, position int, many bool) ([]string, error) {
	t.Section(title)
	if detail != "" {
		fmt.Fprintln(t.Output, "  "+detail)
	}
	rows := make([][]string, 0, len(options))
	for i, option := range options {
		label := option.Label
		if selected[option.Key] {
			label += " *"
		}
		rows = append(rows, []string{strconv.Itoa(i + 1), label, option.Detail})
	}
	t.Table([]string{"#", "Choice", "Details"}, rows)
	for {
		if many {
			fmt.Fprint(t.Output, "  Comma-separated numbers, Enter to keep, or 0 for none > ")
		} else {
			fmt.Fprintf(t.Output, "  [%d] > ", position+1)
		}
		value, err := t.line()
		if err != nil {
			return nil, err
		}
		if value == "" {
			if many {
				return selectedKeys(options, selected), nil
			}
			return []string{options[position].Key}, nil
		}
		if many && value == "0" {
			return []string{}, nil
		}
		choices := strings.Split(value, ",")
		valid := many || len(choices) == 1
		picked := map[string]bool{}
		for _, choice := range choices {
			i, err := strconv.Atoi(strings.TrimSpace(choice))
			if err != nil || i < 1 || i > len(options) {
				valid = false
				break
			}
			picked[options[i-1].Key] = true
		}
		if valid {
			return selectedKeys(options, picked), nil
		}
		fmt.Fprintln(t.Output, "  Choose a number shown in the table.")
	}
}

func (t *Terminal) Review(lines []string) error {
	if !t.raw {
		t.Section("Review configuration")
		for _, line := range lines {
			fmt.Fprintln(t.Output, "  "+line)
		}
		pick, err := t.Select("Save this stack?", "", []Option{{Key: "write", Label: "Write files"}, {Key: "cancel", Label: "Cancel"}}, "write")
		if err == nil && pick == "cancel" {
			return Cancel
		}
		return err
	}
	offset := 0
	for {
		width, count := t.Page()
		offset = min(offset, max(len(lines)-count, 0))
		end := min(offset+count, len(lines))
		page := make([]string, 0, end-offset)
		for _, line := range lines[offset:end] {
			trimmed := clip(line, width-4)
			if strings.HasPrefix(line, "  ") || line == "" {
				page = append(page, trimmed)
			} else {
				page = append(page, t.Paint(trimmed, Accent))
			}
		}
		t.View("Review configuration", fmt.Sprintf("%d–%d of %d lines", offset+1, end, len(lines)), page,
			"↑/↓ Scroll  ·  Enter Write files  ·  Ctrl+U Back  ·  Ctrl+C Cancel")
		switch t.key() {
		case up:
			offset = max(0, offset-1)
		case down:
			offset = min(offset+1, max(len(lines)-count, 0))
		case enter:
			return nil
		case back:
			return Back
		case cancel:
			return Cancel
		}
	}
}
