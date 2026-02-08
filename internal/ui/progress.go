package ui

import (
	"fmt"
	"strings"

	"github.com/rivo/tview"
)

// ProgressBar is a reusable progress bar component built with tview.TextView.
// Progress is based on file count (files completed / total non-directory files).
type ProgressBar struct {
	view  *tview.TextView
	total int
	count int
	label string
}

// NewProgressBar creates a new progress bar widget.
func NewProgressBar() *ProgressBar {
	tv := tview.NewTextView().
		SetDynamicColors(true).
		SetTextAlign(tview.AlignLeft)
	tv.SetBorder(false)

	return &ProgressBar{
		view: tv,
	}
}

// GetView returns the underlying tview.TextView for layout purposes.
func (p *ProgressBar) GetView() *tview.TextView {
	return p.view
}

// SetTotal sets the total number of files for progress calculation.
func (p *ProgressBar) SetTotal(total int) {
	p.total = total
	p.count = 0
	p.label = ""
	p.render()
}

// Update sets the current progress count and label text.
func (p *ProgressBar) Update(count int, label string) {
	p.count = count
	p.label = label
	p.render()
}

// render redraws the progress bar text.
func (p *ProgressBar) render() {
	if p.total <= 0 {
		p.view.SetText("")
		return
	}

	barWidth := 30
	filled := 0
	if p.total > 0 {
		filled = (p.count * barWidth) / p.total
	}
	if filled > barWidth {
		filled = barWidth
	}

	bar := strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
	text := fmt.Sprintf("[green]%s[white] %d/%d", bar, p.count, p.total)
	if p.label != "" {
		text += fmt.Sprintf("\n%s", p.label)
	}

	p.view.SetText(text)
}

// Reset clears the progress bar.
func (p *ProgressBar) Reset() {
	p.total = 0
	p.count = 0
	p.label = ""
	p.view.SetText("")
}
