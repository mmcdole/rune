package ctl

import "time"

// OutputBuffer is a bounded in-memory ring buffer of session output entries
// with monotonic sequence numbers and non-blocking subscriber fan-out.
//
// OutputBuffer is not concurrency-safe on its own; Session owns it on its
// single event-loop goroutine and serializes IPC access through internalEvents.
type OutputBuffer struct {
	entries    []Entry
	head       int // index of oldest entry when count == len(entries), else 0
	count      int
	seq        uint64
	subBufSize int
	nextSubID  uint64
	subs       map[uint64]chan Entry
	closed     bool
}

// NewOutputBuffer creates a ring buffer holding up to capacity entries.
// Non-positive capacity falls back to DefaultBufferCapacity.
func NewOutputBuffer(capacity int) *OutputBuffer {
	if capacity <= 0 {
		capacity = DefaultBufferCapacity
	}
	return &OutputBuffer{
		entries:    make([]Entry, capacity),
		subBufSize: DefaultSubscriberBuffer,
		subs:       make(map[uint64]chan Entry),
	}
}

// SetSubscriberBufferSize sets the channel buffer size used for subsequent
// Subscribe calls. Non-positive values restore DefaultSubscriberBuffer.
func (b *OutputBuffer) SetSubscriberBufferSize(size int) {
	if size <= 0 {
		size = DefaultSubscriberBuffer
	}
	b.subBufSize = size
}

// CurrentSeq returns the most recently assigned sequence number, or 0 if no
// entries have been recorded yet.
func (b *OutputBuffer) CurrentSeq() uint64 {
	return b.seq
}

// SubscriberCount returns the number of currently active follow subscribers.
func (b *OutputBuffer) SubscriberCount() int {
	return len(b.subs)
}

// Append records a new entry, assigns the next monotonic sequence number, and
// fans it out non-blockingly to all active subscribers. A subscriber whose
// channel is full is evicted and its channel is closed so slow consumers never
// block the producer.
func (b *OutputBuffer) Append(kind, text, raw string, ts time.Time) Entry {
	b.seq++
	entry := Entry{
		Seq:  b.seq,
		TS:   ts.UTC(),
		Kind: kind,
		Text: text,
		Raw:  raw,
	}

	capN := len(b.entries)
	if b.count < capN {
		b.entries[(b.head+b.count)%capN] = entry
		b.count++
	} else {
		b.entries[b.head] = entry
		b.head = (b.head + 1) % capN
	}

	for id, ch := range b.subs {
		select {
		case ch <- entry:
		default:
			close(ch)
			delete(b.subs, id)
		}
	}

	return entry
}

// Query returns buffered entries matching q in chronological order (oldest
// first). The returned slice is always non-nil and independent of the ring's
// backing array.
func (b *OutputBuffer) Query(q OutputQuery) []Entry {
	if b.count == 0 || (q.HasLast && q.Last <= 0) {
		return []Entry{}
	}

	capN := len(b.entries)
	start := 0
	if q.Since > 0 {
		// Entries are strictly increasing in Seq; advance past Seq <= q.Since.
		for start < b.count {
			e := b.entries[(b.head+start)%capN]
			if e.Seq > q.Since {
				break
			}
			start++
		}
	}

	matched := b.count - start
	if matched <= 0 {
		return []Entry{}
	}

	if q.HasLast && matched > q.Last {
		start += matched - q.Last
		matched = q.Last
	}

	out := make([]Entry, matched)
	for i := 0; i < matched; i++ {
		out[i] = b.entries[(b.head+start+i)%capN]
	}
	return out
}

// Subscribe atomically snapshots matching backlog entries and registers a live
// subscriber channel that receives every entry appended after this call.
func (b *OutputBuffer) Subscribe(q OutputQuery) ([]Entry, uint64, <-chan Entry) {
	backlog := b.Query(q)
	ch := make(chan Entry, b.subBufSize)
	if b.closed {
		close(ch)
		return backlog, 0, ch
	}
	b.nextSubID++
	id := b.nextSubID
	b.subs[id] = ch
	return backlog, id, ch
}

// Unsubscribe removes subscriber id and closes its channel if still active.
func (b *OutputBuffer) Unsubscribe(id uint64) {
	if ch, ok := b.subs[id]; ok {
		delete(b.subs, id)
		close(ch)
	}
}

// CloseAll marks the buffer closed and closes every active subscriber channel.
func (b *OutputBuffer) CloseAll() {
	b.closed = true
	for id, ch := range b.subs {
		delete(b.subs, id)
		close(ch)
	}
}
