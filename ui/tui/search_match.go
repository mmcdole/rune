package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/text"
)

// searchMatch is one matching scrollback line. The result unit is the
// logical line, so an occurrence can span the output window's soft
// wraps: every occurrence in it is carried (and highlighted), and
// navigation steps lines.
type searchMatch struct {
	seq      uint64     // absolute line sequence number
	ranges   []colRange // occurrences as visible columns (output pane)
	byteRuns [][2]int   // occurrences as byte offsets into stripped (list render)
	stripped string     // ANSI-stripped line text
}

// col is the line column of the first occurrence, where the output
// window centers a jump.
func (m searchMatch) col() int {
	if len(m.ranges) == 0 {
		return 0
	}
	return m.ranges[0].start
}

// One scan reuses a single buffer for styled rows. Only matches keep a copy.
type rowMatcher struct {
	query   string
	ascii   bool
	scratch []byte
}

func substringMatcher(query string) *rowMatcher {
	ascii := isASCII(query)
	if ascii {
		query = strings.ToLower(query)
	}
	return &rowMatcher{query: query, ascii: ascii}
}

func (m *rowMatcher) ranges(row []byte) [][2]int {
	if m.query == "" {
		return nil
	}
	if m.ascii {
		return asciiFoldRanges(row, m.query)
	}
	return foldRanges(row, m.query)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// asciiFoldRanges finds non-overlapping occurrences of an
// already-lowercased ASCII query, case-insensitively on ASCII letters.
func asciiFoldRanges(s []byte, lowerQuery string) [][2]int {
	var ranges [][2]int
	n := len(lowerQuery)
	// Reject most positions before checking the rest of the query.
	first := lowerQuery[0]
	upper := first
	if 'a' <= first && first <= 'z' {
		upper -= 'a' - 'A'
	}
	for i := 0; i+n <= len(s); {
		if (s[i] == first || s[i] == upper) && asciiFoldPrefix(s[i+1:], lowerQuery[1:]) {
			ranges = append(ranges, [2]int{i, i + n})
			i += n
		} else {
			i++
		}
	}
	return ranges
}

func asciiFoldPrefix(s []byte, lowerQuery string) bool {
	for j := 0; j < len(lowerQuery); j++ {
		c := s[j]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerQuery[j] {
			return false
		}
	}
	return true
}

// foldRanges finds non-overlapping occurrences of query under Unicode
// simple case-folding, walking rune by rune.
func foldRanges(s []byte, query string) [][2]int {
	var ranges [][2]int
	for i := 0; i < len(s); {
		if n, ok := foldPrefix(s[i:], query); ok {
			ranges = append(ranges, [2]int{i, i + n})
			i += n
		} else {
			_, sz := utf8.DecodeRune(s[i:])
			i += sz
		}
	}
	return ranges
}

// foldPrefix reports whether s begins with query under simple case
// folding, returning the byte length of the matched prefix in s.
func foldPrefix(s []byte, query string) (int, bool) {
	i := 0
	for _, qr := range query {
		if i >= len(s) {
			return 0, false
		}
		sr, sz := utf8.DecodeRune(s[i:])
		if !foldEq(sr, qr) {
			return 0, false
		}
		i += sz
	}
	return i, true
}

// foldEq reports whether two runes are equal under Unicode simple
// case folding.
func foldEq(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

// scanOlder collects the nearest matches at-or-older-than throughSeq and
// returns them in chronological order. more reports a confirmed additional
// match beyond the returned page, not merely unscanned buffer rows.
func scanOlder(buf *scrollback, match *rowMatcher, throughSeq uint64, limit int) (matches []searchMatch, more bool) {
	for i := indexAtOrBefore(buf, throughSeq); i >= 0; i-- {
		m, ok := matchBufferRow(buf, i, match)
		if !ok {
			continue
		}
		if len(matches) == limit {
			more = true
			break
		}
		matches = append(matches, m)
	}
	// The scan walks backward for speed; the navigator renders the page in
	// the same oldest-to-newest order as the scrollback itself.
	slices.Reverse(matches)
	return matches, more
}

// scanNewer collects the nearest matches strictly newer than afterSeq,
// stopping at the frozen search-session tail.
func scanNewer(buf *scrollback, match *rowMatcher, afterSeq, throughSeq uint64, limit int) (matches []searchMatch, more bool) {
	end := indexAtOrBefore(buf, throughSeq)
	if end < 0 {
		return nil, false
	}
	start := indexAtOrBefore(buf, afterSeq) + 1
	for i := start; i <= end; i++ {
		m, ok := matchBufferRow(buf, i, match)
		if !ok {
			continue
		}
		if len(matches) == limit {
			return matches, true
		}
		matches = append(matches, m)
	}
	return matches, false
}

func matchBufferRow(buf *scrollback, index int, match *rowMatcher) (searchMatch, bool) {
	row := buf.at(index)
	styled := strings.IndexByte(row, 0x1b) >= 0
	var plain []byte
	if styled {
		match.scratch = text.AppendStrippedANSI(match.scratch[:0], row)
		plain = match.scratch
	} else {
		plain = []byte(row)
	}
	runs := match.ranges(plain)
	if len(runs) == 0 {
		return searchMatch{}, false
	}
	if styled {
		row = string(plain)
	}
	return searchMatch{
		seq: buf.seq(index), stripped: row,
		byteRuns: runs, ranges: matchColumns(row, runs),
	}, true
}

// matchColumns walks the original text once. A match inside a grapheme
// highlights the whole cell without shifting subsequent matches.
func matchColumns(line string, runs [][2]int) []colRange {
	cols := make([]colRange, len(runs))
	if isASCII(line) {
		for i, r := range runs {
			cols[i] = colRange{r[0], r[1]}
		}
		return cols
	}

	pos, col := 0, 0
	for i := 0; i < len(runs) && pos < len(line); {
		cluster, width := ansi.FirstGraphemeCluster(line[pos:], ansi.GraphemeWidth)
		next := pos + len(cluster)
		for i < len(runs) && runs[i][0] < next {
			if runs[i][0] >= pos {
				cols[i].start = col
			}
			if runs[i][1] > next {
				break
			}
			cols[i].end = col + width
			i++
		}
		pos, col = next, col+width
	}
	return cols
}

func indexAtOrBefore(buf *scrollback, seq uint64) int {
	if buf.len() == 0 || seq < buf.seq(0) {
		return -1
	}
	newest := buf.len() - 1
	if seq >= buf.seq(newest) {
		return newest
	}
	return int(seq - buf.seq(0))
}
