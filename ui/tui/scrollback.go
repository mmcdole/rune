package tui

// scrollback is a ring buffer of logical lines of terminal output.
// Lines are stored unwrapped; panes wrap them to their width on demand.
type scrollback struct {
	lines    []string
	head     int
	tail     int
	count    int
	capacity int
	appended uint64 // lines ever appended; assigns eviction-stable sequence numbers
}

// newScrollback creates a new ring buffer.
func newScrollback(capacity int) *scrollback {
	if capacity <= 0 {
		capacity = 100000
	}
	return &scrollback{
		lines:    make([]string, capacity),
		capacity: capacity,
	}
}

// append adds a line to the buffer.
func (sb *scrollback) append(line string) {
	sb.lines[sb.tail] = line
	sb.tail = (sb.tail + 1) % sb.capacity
	sb.appended++

	if sb.count < sb.capacity {
		sb.count++
	} else {
		sb.head = (sb.head + 1) % sb.capacity
	}
}

// len returns the number of retained lines.
func (sb *scrollback) len() int {
	return sb.count
}

// clear removes all buffered lines while keeping sequence numbers monotonic so
// stale search anchors can never refer to newly appended content.
func (sb *scrollback) clear() {
	clear(sb.lines)
	sb.head = 0
	sb.tail = 0
	sb.count = 0
}

// at retrieves a line by index (0 = oldest).
func (sb *scrollback) at(i int) string {
	if i < 0 || i >= sb.count {
		return ""
	}
	actualIndex := (sb.head + i) % sb.capacity
	return sb.lines[actualIndex]
}

// seq returns the absolute sequence number of the line at index i.
// Indices shift as the full ring evicts old lines; sequence numbers
// never do, so they can anchor positions across appends.
func (sb *scrollback) seq(i int) uint64 {
	return sb.appended - uint64(sb.count) + uint64(i)
}

// indexOf maps an absolute sequence number back to a current index;
// ok is false when that line has been evicted (or never existed).
func (sb *scrollback) indexOf(seq uint64) (int, bool) {
	oldest := sb.appended - uint64(sb.count)
	if seq < oldest || seq >= sb.appended {
		return 0, false
	}
	return int(seq - oldest), true
}
