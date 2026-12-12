package tui

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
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

// fuzzyMatch represents a scored fuzzy match result.
type fuzzyMatch struct {
	index     int   // Original index in input slice
	score     int   // Match quality (higher = better)
	positions []int // Matched character positions (for highlighting)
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

func (p *picker) reset() {
	p.query = ""
	p.filtered = p.items
	p.matches = nil
	p.selected = 0
	p.scrollOff = 0
}

// selectValue selects the filtered item whose value is v, if any.
func (p *picker) selectValue(v string) {
	for idx, item := range p.filtered {
		if item.Value == v {
			p.selected = idx
			p.adjustScroll()
			return
		}
	}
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

// --- Helpers and fuzzy matching ---

// filterValue returns the string an item is fuzzy-matched against.
func (p *picker) filterValue(item ui.PickerItem) string {
	if p.matchDesc && item.Description != "" {
		return item.Text + " " + item.Description
	}
	return item.Text
}

func (p *picker) adjustScroll() {
	p.scrollOff = visibleStart(p.scrollOff, p.selected, p.maxVisible, len(p.filtered))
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

// fuzzyFilter filters and ranks items by fuzzy match quality against pattern.
// Returns matches sorted by score (best first).
//
// Pattern is split on spaces - each term must match (AND logic), but order doesn't matter.
// This matches fzf behavior: "test this" matches "this is a test".
func fuzzyFilter(pattern string, items []string) []fuzzyMatch {
	// Split pattern into terms (fzf-style: space separates AND terms)
	terms := strings.Fields(pattern)

	var matches []fuzzyMatch
	for i, item := range items {
		score, positions := fuzzyScoreMulti(terms, item)
		if score > 0 {
			matches = append(matches, fuzzyMatch{
				index:     i,
				score:     score,
				positions: positions,
			})
		}
	}

	// Sort by score descending, then by original index for stability
	slices.SortStableFunc(matches, func(a, b fuzzyMatch) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		return cmp.Compare(a.index, b.index)
	})

	return matches
}

// fuzzyScoreMulti scores text against multiple terms (AND logic).
// All terms must match for a positive score.
func fuzzyScoreMulti(terms []string, text string) (int, []int) {
	if len(terms) == 0 {
		return 0, nil
	}

	// Single term - use regular scoring
	if len(terms) == 1 {
		return fuzzyScore(terms[0], text)
	}

	// Multiple terms - all must match
	totalScore := 0
	var allPositions []int
	positionSet := make(map[int]bool) // Avoid duplicate positions

	for _, term := range terms {
		score, positions := fuzzyScore(term, text)
		if score == 0 {
			return 0, nil // Term didn't match - fail
		}
		totalScore += score
		for _, p := range positions {
			if !positionSet[p] {
				positionSet[p] = true
				allPositions = append(allPositions, p)
			}
		}
	}

	// Sort positions for consistent highlighting
	slices.Sort(allPositions)

	return totalScore, allPositions
}

// fuzzyScore computes a fuzzy match score for pattern against text.
// Returns (score, positions). Score of 0 means no match.
// Higher scores indicate better matches.
//
// Uses fzf-style algorithm: forward scan to verify match exists,
// then backward scan to find the tightest cluster of matches.
func fuzzyScore(pattern, text string) (int, []int) {
	if pattern == "" || text == "" {
		return 0, nil
	}

	patternLower := strings.ToLower(pattern)
	textLower := strings.ToLower(text)
	textRunes := []rune(text)
	textLowerRunes := []rune(textLower)
	patternRunes := []rune(patternLower)

	// Phase 1: Forward scan - verify all pattern chars exist in order
	// Find the LAST position where full pattern can match
	pIdx := 0
	endIdx := -1
	for i := 0; i < len(textLowerRunes) && pIdx < len(patternRunes); i++ {
		if textLowerRunes[i] == patternRunes[pIdx] {
			endIdx = i
			pIdx++
		}
	}

	// Pattern didn't fully match
	if pIdx < len(patternRunes) {
		return 0, nil
	}

	// Phase 2: Backward scan - find tightest match ending at endIdx
	// This finds the shortest substring containing all pattern chars
	positions := make([]int, len(patternRunes))
	pIdx = len(patternRunes) - 1
	for i := endIdx; i >= 0 && pIdx >= 0; i-- {
		if textLowerRunes[i] == patternRunes[pIdx] {
			positions[pIdx] = i
			pIdx--
		}
	}

	// Phase 3: Score the match
	score := 0
	firstPos := positions[0]

	// Big bonus for match starting early in the string
	// This heavily favors command name matches over description matches
	score += max(0, 50-firstPos*3)

	for i, pos := range positions {
		// Boundary bonuses
		if pos == 0 {
			score += 16 // Start of string
		} else {
			prevChar := textRunes[pos-1]
			if prevChar == ' ' || prevChar == '/' || prevChar == '_' || prevChar == '-' || prevChar == '.' {
				score += 8 // Word boundary
			} else if unicode.IsLower(prevChar) && unicode.IsUpper(textRunes[pos]) {
				score += 7 // CamelCase boundary
			}
		}

		// Consecutive match bonus
		if i > 0 && positions[i] == positions[i-1]+1 {
			score += 8
		}

		// Gap penalty
		if i > 0 && positions[i] > positions[i-1]+1 {
			gap := positions[i] - positions[i-1] - 1
			score -= 3 + gap // Gap start + extension
		}
	}

	// Ensure minimum score of 1 for valid matches
	if score <= 0 {
		score = 1
	}

	return score, positions
}
