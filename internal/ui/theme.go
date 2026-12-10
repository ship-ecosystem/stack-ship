package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type Tone uint8

const (
	Normal Tone = iota
	Accent
	Heading
	Muted
	Success
	Warning
	Danger
	Selected
	Key
)

var palette = [...]lipgloss.Style{
	Normal:   lipgloss.NewStyle(),
	Accent:   lipgloss.NewStyle().Foreground(lipgloss.Color("44")).Bold(true),
	Heading:  lipgloss.NewStyle().Foreground(lipgloss.Color("141")).Bold(true),
	Muted:    lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
	Success:  lipgloss.NewStyle().Foreground(lipgloss.Color("42")).Bold(true),
	Warning:  lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true),
	Danger:   lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true),
	Selected: lipgloss.NewStyle().Foreground(lipgloss.Color("231")).Background(lipgloss.Color("24")).Bold(true),
	Key:      lipgloss.NewStyle().Foreground(lipgloss.Color("44")),
}

func (t *Terminal) Paint(text string, tone Tone) string {
	if !t.color || tone == Normal || text == "" {
		return text
	}
	return palette[tone].Render(text)
}

func (t *Terminal) Welcome(title, detail string) {
	width, _ := t.size()
	if !t.color || width < 36 {
		t.Banner(title, detail)
		return
	}
	mark := t.Paint("▰", Accent)
	content := lipgloss.JoinHorizontal(lipgloss.Center, mark+"   ",
		lipgloss.JoinVertical(lipgloss.Left, t.Paint(clip(title, width-12), Accent), t.Paint(clip(detail, width-12), Muted)))
	panel := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("44")).Padding(0, 2)
	fmt.Fprintln(t.Output, panel.Render(content))
}

func (t *Terminal) Progress(step, total int) {
	t.step, t.total = step, total
}

func (t *Terminal) wizardHeader(width int) string {
	brand := t.Paint(" "+clip("▰ Ship Stack", width-2)+" ", Selected)
	if t.total == 0 || width < 32 {
		return brand
	}
	label := fmt.Sprintf("Setup %d/%d", t.step, t.total)
	barWidth := min(width-lipgloss.Width(brand)-len(label)-4, 14)
	if barWidth < 4 {
		return brand + "  " + t.Paint(label, Muted)
	}
	filled := max(1, t.step*barWidth/t.total)
	bar := t.Paint(strings.Repeat("━", filled), Accent) + t.Paint(strings.Repeat("─", barWidth-filled), Muted)
	return brand + "  " + bar + "  " + t.Paint(label, Muted)
}

func clip(text string, width int) string {
	return ansi.Truncate(text, max(1, width), "…")
}
