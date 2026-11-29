package tui

import (
	"image"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/mattn/go-runewidth"
)

// separator renders a horizontal line.
type separator struct {
	width       int
	char        string
	borderStyle lipgloss.Style
}

// newSeparator creates a separator with a fixed character and border style.
// Anything but a single-cell value falls back to the default rule.
func newSeparator(char string, borderStyle lipgloss.Style) *separator {
	if runewidth.StringWidth(char) != 1 {
		char = "─"
	}
	return &separator{char: char, borderStyle: borderStyle}
}

// View renders the separator at its allocated width.
func (s *separator) View() string {
	return s.borderStyle.Render(strings.Repeat(s.char, s.width))
}

// SetSize applies the allocated content size.
func (s *separator) SetSize(width, height int) {
	s.width = width
}

func (s *separator) MeasureHeight(width, limit int) int { return min(1, limit) }

func (s *separator) MinimumSize() image.Point { return image.Point{} }
