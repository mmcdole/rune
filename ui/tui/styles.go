package tui

import (
	"charm.land/lipgloss/v2"
)

// styleSet holds the lipgloss styles the widgets render with. Server
// output and bar/status text arrive pre-styled from Lua (rune.style);
// text, borders, and labels drawn by the TUI are styled here.
type styleSet struct {
	// Input
	inputText     lipgloss.Style
	inputCursor   lipgloss.Style
	inputSelected lipgloss.Style // whole-line keep-input selection

	// Picker overlay
	overlaySelected      lipgloss.Style
	overlayNormal        lipgloss.Style
	overlayMatch         lipgloss.Style
	overlayMatchSelected lipgloss.Style // Match highlighting on selected row

	// Panes
	paneHeader lipgloss.Style
	paneBorder lipgloss.Style
	liveDot    lipgloss.Style

	// Misc
	muted   lipgloss.Style
	warning lipgloss.Style
}

// defaultStyles returns the default style configuration.
func defaultStyles() styleSet {
	return styleSet{
		// Input
		inputText: lipgloss.NewStyle(),
		inputCursor: lipgloss.NewStyle().
			Background(lipgloss.Color("255")).
			Foreground(lipgloss.Color("0")),
		inputSelected: lipgloss.NewStyle().Reverse(true),

		// Picker overlay (slash picker, fuzzy search)
		overlaySelected: lipgloss.NewStyle().
			Background(lipgloss.Color("62")).
			Foreground(lipgloss.Color("230")),
		overlayNormal: lipgloss.NewStyle().
			Foreground(lipgloss.Color("252")),
		overlayMatch: lipgloss.NewStyle().
			Foreground(lipgloss.Color("212")). // Magenta for matched chars
			Bold(true),
		overlayMatchSelected: lipgloss.NewStyle().
			Foreground(lipgloss.Color("212")). // Magenta for matched chars
			Background(lipgloss.Color("62")).  // Same background as overlaySelected
			Bold(true),

		// Panes
		paneHeader: lipgloss.NewStyle().
			Foreground(lipgloss.Color("230")).
			Background(lipgloss.Color("62")),
		paneBorder: lipgloss.NewStyle().
			Foreground(lipgloss.Color("240")),

		liveDot: lipgloss.NewStyle().Foreground(lipgloss.Color("2")),

		// Misc
		muted: lipgloss.NewStyle().
			Foreground(lipgloss.Color("240")),
		warning: lipgloss.NewStyle().
			Foreground(lipgloss.Color("220")),
	}
}
