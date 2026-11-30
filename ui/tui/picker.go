package tui

import (
	"unicode/utf8"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// picker is a fuzzy-filtering selector for PickerItems.
type picker struct {
	items      []ui.PickerItem
	filtered   []ui.PickerItem
	matches    []fuzzyMatch
	query      string
	matchDesc  bool
	selected   int
	scrollOff  int
	maxVisible int
	header     string
	styles     styleSet
}

// newPicker creates a new picker.
func newPicker(maxVisible int, styles styleSet) *picker {
	if maxVisible <= 0 {
		maxVisible = 10
	}
	return &picker{
		maxVisible: maxVisible,
		styles:     styles,
	}
}

func (p *picker) setItems(items []ui.PickerItem, matchDesc bool) {
	p.items = items
	p.matchDesc = matchDesc
	p.reset()
}

func (p *picker) setHeader(header string) {
	p.header = header
}

// filterValue returns the string an item is fuzzy-matched against.
func (p *picker) filterValue(item ui.PickerItem) string {
	if p.matchDesc && item.Description != "" {
		return item.Text + " " + item.Description
	}
	return item.Text
}

// typeText appends text to the query and refilters.
func (p *picker) typeText(s string) {
	p.filter(p.query + s)
}

// backspace deletes the last rune of the query and refilters.
func (p *picker) backspace() {
	if p.query == "" {
		return
	}
	_, sz := utf8.DecodeLastRuneInString(p.query)
	p.filter(p.query[:len(p.query)-sz])
}

// filter updates the filtered list based on query.
func (p *picker) filter(query string) {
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
		searchStrings[i] = p.filterValue(item)
	}

	rawMatches := fuzzyFilter(query, searchStrings)

	p.filtered = make([]ui.PickerItem, len(rawMatches))
	p.matches = rawMatches
	for i, match := range rawMatches {
		p.filtered[i] = p.items[match.index]
	}

	if p.selected >= len(p.filtered) {
		p.selected = max(0, len(p.filtered)-1)
	}
	p.scrollOff = 0
	p.adjustScroll()
}

// selectUp moves selection up with wraparound.
func (p *picker) selectUp() {
	if len(p.filtered) == 0 {
		return
	}
	p.selected--
	if p.selected < 0 {
		p.selected = len(p.filtered) - 1
	}
	p.adjustScroll()
}

// selectDown moves selection down with wraparound.
func (p *picker) selectDown() {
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
	p.scrollOff = visibleStart(p.scrollOff, p.selected, p.maxVisible, len(p.filtered))
}

func (p *picker) reset() {
	p.query = ""
	p.filtered = p.items
	p.matches = nil
	p.selected = 0
	p.scrollOff = 0
}

// selectedItem returns the currently selected item.
func (p *picker) selectedItem() (ui.PickerItem, bool) {
	if len(p.filtered) == 0 || p.selected < 0 || p.selected >= len(p.filtered) {
		return ui.PickerItem{}, false
	}
	return p.filtered[p.selected], true
}

// resultHeight excludes the query and decoration owned by the input widget.
func (p *picker) resultHeight() int {
	return max(1, min(len(p.filtered), p.maxVisible))
}

func (p *picker) resultRows(width, height int) []string {
	if height <= 0 {
		return nil
	}
	rows := make([]string, height)
	if len(p.filtered) == 0 {
		rows[0] = clipRow(p.styles.muted.Render("  No matches"), width)
		return rows
	}
	visible := min(height, len(p.filtered))
	start := visibleStart(p.scrollOff, p.selected, visible, len(p.filtered))
	for n := 0; n < visible; n++ {
		index := start + n
		var positions []int
		if index < len(p.matches) {
			positions = p.matches[index].positions
		}
		rows[n] = p.renderItem(p.filtered[index], width, index == p.selected, positions)
	}
	return rows
}

func (p *picker) queryLine(width int) string {
	field, _ := queryField(p.styles.muted, text.VisualizeTerminalControls(p.header, false), p.query, width)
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
			row.write(string(r), p.matchDesc && matchSet[descOffset+idx])
		}
	}
	return row.render(width)
}
