package ctl

import "time"

// kindOverflow ends a slow subscription. It never enters transcript history.
const kindOverflow = "overflow"

// OutputBuffer is a bounded in-memory ring buffer of session output entries
// with monotonic sequence numbers and non-blocking subscriber fan-out.
//
// OutputBuffer is not concurrency-safe on its own; Session owns it on its
// single event-loop goroutine and serializes IPC access through internalEvents.
type OutputBuffer struct {
	entries    []Entry
	partial    Entry // latest unfinished server line, outside the ring
	head       int   // index of oldest entry when count == len(entries), else 0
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

// setSubscriberBufferSize sets the channel buffer size used for subsequent
// Subscribe calls. Non-positive values restore DefaultSubscriberBuffer.
func (b *OutputBuffer) setSubscriberBufferSize(size int) {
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

// subscriberCount returns the number of currently active follow subscribers.
func (b *OutputBuffer) subscriberCount() int {
	return len(b.subs)
}

// Append records a transcript row or replaces the unfinished server line.
// Only transcript rows advance the cursor. A subscriber whose
// channel is full is evicted and its channel is closed so slow consumers never
// block the producer.
func (b *OutputBuffer) Append(kind, text, raw string, ts time.Time) Entry {
	if kind == KindPartial {
		return b.setPartial(text, raw, ts)
	}
	if kind == KindLine || kind == KindPrompt {
		b.setPartial("", "", ts)
	}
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

	b.publish(entry)
	return entry
}

func (b *OutputBuffer) setPartial(text, raw string, ts time.Time) Entry {
	if b.partial.Raw == raw && b.partial.Text == text {
		return b.partial
	}
	entry := Entry{Kind: KindPartial, Text: text, Raw: raw, TS: ts.UTC()}
	b.partial = entry
	b.publish(entry)
	return entry
}

// CommitPartial finishes an unconfirmed prompt on send or disconnect.
func (b *OutputBuffer) CommitPartial(ts time.Time) {
	if b.partial.Raw != "" {
		b.Append(KindPrompt, b.partial.Text, b.partial.Raw, ts)
	}
}

func (b *OutputBuffer) publish(entry Entry) {
	for id, ch := range b.subs {
		// Only the event loop sends. Reserve the last slot for the overflow notice.
		if len(ch) == cap(ch)-1 {
			ch <- Entry{Kind: kindOverflow}
			b.Unsubscribe(id)
			continue
		}
		ch <- entry
	}
}

// Query applies last and since to history only. A new reader always gets
// the current partial, even when requesting no backlog.
func (b *OutputBuffer) Query(q OutputQuery) []Entry {
	out := b.history(q)
	if b.partial.Raw != "" {
		out = append(out, b.partial)
	}
	return out
}

func (b *OutputBuffer) history(q OutputQuery) []Entry {
	if b.count == 0 || (q.HasLast && q.Last <= 0) {
		return []Entry{}
	}

	capN := len(b.entries)
	start := 0
	oldestSeq := b.seq - uint64(b.count) + 1
	if q.Since >= oldestSeq {
		delta := q.Since - oldestSeq + 1
		if delta >= uint64(b.count) {
			return []Entry{}
		}
		start = int(delta)
	}

	matched := b.count - start

	if q.HasLast && matched > q.Last {
		start += matched - q.Last
		matched = q.Last
	}

	out := make([]Entry, matched, matched+1) // Leave room for the current partial.
	for i := 0; i < matched; i++ {
		out[i] = b.entries[(b.head+start+i)%capN]
	}
	return out
}

// Subscribe atomically snapshots matching backlog entries and registers a live
// subscriber channel for subsequent transcript rows and partial updates.
// A full queue ends the stream with an overflow notice after the queued rows.
func (b *OutputBuffer) Subscribe(q OutputQuery) ([]Entry, uint64, <-chan Entry) {
	backlog := b.Query(q)
	ch := make(chan Entry, b.subBufSize+1)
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
