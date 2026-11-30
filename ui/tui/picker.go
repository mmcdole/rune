package tui

import (
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// pickerConfig holds picker configuration.
type pickerConfig struct {
	MaxVisible int
	Header     string
	EmptyText  string
}

// picker is a fuzzy-filtering selector for PickerItems.
type picker struct {
	items     []ui.PickerItem
	filtered  []ui.PickerItem
	matches   []fuzzyMatch
	query     string
	selected  int
	scrollOff int
	config    pickerConfig
	styles    styleSet
}

// newPicker creates a new picker.
func newPicker(config pickerConfig, styles styleSet) *picker {
	if config.MaxVisible == 0 {
		config.MaxVisible = 10
	}
	if config.EmptyText == "" {
		config.EmptyText = "No matches"
	}
	return &picker{
		config: config,
		styles: styles,
	}
}

// SetItems sets the items to filter.
func (p *picker) SetItems(items []ui.PickerItem) {
	p.items = items
	p.Reset()
}

// SetHeader updates the header text.
func (p *picker) SetHeader(header string) {
	p.config.Header = header
}

// Query returns the current filter query.
func (p *picker) Query() string {
	return p.query
}

// filterValue returns the string an item is fuzzy-matched against.
func filterValue(item ui.PickerItem) string {
	if item.MatchDesc && item.Description != "" {
		return item.Text + " " + item.Description
	}
	return item.Text
}

// Filter updates the filtered list based on query.
func (p *picker) Filter(query string) {
	p.query = query

	if query == "" {
		p.filtered = p.items
		p.matches = nil
		p.selected = 0
		p.scrollOff = 0
		p.adjustScroll()
		return
	}

	searchStrings := make([]string, len(p.items))
	for i, item := range p.items {
		searchStrings[i] = filterValue(item)
	}

	rawMatches := fuzzyFilter(query, searchStrings)

	p.filtered = make([]ui.PickerItem, len(rawMatches))
	p.matches = rawMatches
	for i, match := range rawMatches {
		p.filtered[i] = p.items[match.Index]
	}

	if p.selected >= len(p.filtered) {
		p.selected = max(0, len(p.filtered)-1)
	}
	p.scrollOff = 0
	p.adjustScroll()
}

// SelectUp moves selection up with wraparound.
func (p *picker) SelectUp() {
	if len(p.filtered) == 0 {
		return
	}
	p.selected--
	if p.selected < 0 {
		p.selected = len(p.filtered) - 1
	}
	p.adjustScroll()
}

// SelectDown moves selection down with wraparound.
func (p *picker) SelectDown() {
	if len(p.filtered) == 0 {
		return
	}
	p.selected++
	if p.selected >= len(p.filtered) {
		p.selected = 0
	}
	p.adjustScroll()
}

func (p *picker) adjustScroll() {
	if p.selected < p.scrollOff {
		p.scrollOff = p.selected
	} else if p.selected >= p.scrollOff+p.config.MaxVisible {
		p.scrollOff = p.selected - p.config.MaxVisible + 1
	}
}

// Reset clears the picker state.
func (p *picker) Reset() {
	p.query = ""
	p.filtered = p.items
	p.matches = nil
	p.selected = 0
	p.scrollOff = 0
}

// Selected returns the currently selected item.
func (p *picker) Selected() (ui.PickerItem, bool) {
	if len(p.filtered) == 0 || p.selected < 0 || p.selected >= len(p.filtered) {
		return ui.PickerItem{}, false
	}
	return p.filtered[p.selected], true
}

// resultHeight excludes the query and decoration owned by the input widget.
func (p *picker) resultHeight() int {
	return max(1, min(len(p.filtered), p.config.MaxVisible))
}

func (p *picker) resultRows(width, height int) []string {
	if height <= 0 {
		return nil
	}
	rows := make([]string, height)
	if len(p.filtered) == 0 {
		rows[0] = clipRow(p.styles.Muted.Render("  "+text.VisualizeTerminalControls(p.config.EmptyText, false)), width)
		return rows
	}
	visible := min(height, len(p.filtered))
	start := visibleStart(p.scrollOff, p.selected, visible, len(p.filtered))
	for n := 0; n < visible; n++ {
		index := start + n
		var positions []int
		if index < len(p.matches) {
			positions = p.matches[index].Positions
		}
		rows[n] = p.renderItem(p.filtered[index], width, index == p.selected, positions)
	}
	return rows
}

func (p *picker) queryLine(width int) string {
	field, _ := queryField(p.styles.Muted, text.VisualizeTerminalControls(p.config.Header, false), p.query, width)
	return field
}

func (p *picker) renderItem(item ui.PickerItem, width int, selected bool, matches []int) string {
	prefix := "  "
	if selected {
		prefix = "> "
	}

	// Match positions from the fuzzy scorer are rune indices into
	// filterValue (text, or "text description"); index by rune, not
	// byte, or highlights misalign on multi-byte input.
	matchSet := make(map[int]bool, len(matches))
	for _, pos := range matches {
		matchSet[pos] = true
	}

	row := overlayRow{styles: p.styles, selected: selected}
	row.write(prefix, false)
	textRunes := []rune(text.VisualizeTerminalControls(item.Text, false))
	for idx, r := range textRunes {
		row.write(string(r), matchSet[idx])
	}
	if desc := text.VisualizeTerminalControls(item.Description, false); desc != "" {
		row.write(" - ", false)
		descOffset := len(textRunes) + 1
		for idx, r := range []rune(desc) {
			row.write(string(r), item.MatchDesc && matchSet[descOffset+idx])
		}
	}
	return row.String(width)
}
