package ctl

import (
	"fmt"
	"testing"
	"time"
)

func TestOutputBufferWrapAroundAndQuery(t *testing.T) {
	buf := NewOutputBuffer(5)
	if buf.CurrentSeq() != 0 {
		t.Fatalf("initial seq = %d, want 0", buf.CurrentSeq())
	}
	if got := buf.Query(OutputQuery{HasLast: true, Last: 10}); len(got) != 0 {
		t.Fatalf("empty query len = %d, want 0", len(got))
	}

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 8; i++ {
		e := buf.Append(KindLine, fmt.Sprintf("line %d", i), fmt.Sprintf("\x1b[32mline %d\x1b[0m", i), base.Add(time.Duration(i)*time.Second))
		if e.Seq != uint64(i) {
			t.Fatalf("append %d seq = %d, want %d", i, e.Seq, i)
		}
	}
	if buf.CurrentSeq() != 8 {
		t.Fatalf("CurrentSeq = %d, want 8", buf.CurrentSeq())
	}

	// Ring holds entries 4..8 after wrapping around.
	all := buf.Query(OutputQuery{})
	wantSeqs(t, "all", all, []uint64{4, 5, 6, 7, 8})

	// Last 3 returns 6, 7, 8.
	last3 := buf.Query(OutputQuery{HasLast: true, Last: 3})
	wantSeqs(t, "last=3", last3, []uint64{6, 7, 8})

	// Last 0 returns empty non-nil slice.
	last0 := buf.Query(OutputQuery{HasLast: true, Last: 0})
	if last0 == nil || len(last0) != 0 {
		t.Fatalf("last=0 = %#v, want empty non-nil slice", last0)
	}

	// Since 5 returns 6, 7, 8.
	since5 := buf.Query(OutputQuery{Since: 5})
	wantSeqs(t, "since=5", since5, []uint64{6, 7, 8})

	// Since 0 (explicit) returns all retained 4..8.
	since0 := buf.Query(OutputQuery{HasSince: true, Since: 0})
	wantSeqs(t, "since=0", since0, []uint64{4, 5, 6, 7, 8})

	// Since 2 (older than retained window) returns all retained 4..8.
	since2 := buf.Query(OutputQuery{Since: 2})
	wantSeqs(t, "since=2", since2, []uint64{4, 5, 6, 7, 8})

	// Since 8 (at head) returns empty.
	since8 := buf.Query(OutputQuery{Since: 8})
	wantSeqs(t, "since=8", since8, nil)

	// Since 4 combined with Last 2 returns 7, 8.
	both := buf.Query(OutputQuery{Since: 4, HasLast: true, Last: 2})
	wantSeqs(t, "since=4,last=2", both, []uint64{7, 8})
}

func TestOutputBufferSubscribeFanOutAndSlowEviction(t *testing.T) {
	buf := NewOutputBuffer(10)
	buf.setSubscriberBufferSize(2)
	now := time.Now()

	buf.Append(KindLine, "before", "before", now)

	backlog, fastID, fastCh := buf.Subscribe(OutputQuery{HasLast: true, Last: 10})
	wantSeqs(t, "fast backlog", backlog, []uint64{1})

	_, slowID, slowCh := buf.Subscribe(OutputQuery{HasLast: true, Last: 0})
	if buf.subscriberCount() != 2 {
		t.Fatalf("subscriberCount = %d, want 2", buf.subscriberCount())
	}

	// Append 3 entries while reading only from fastCh: slowCh has capacity 2 so
	// entry #4 (the 3rd post-subscribe append) evicts and closes slowCh without
	// blocking Append.
	for i := 0; i < 3; i++ {
		e := buf.Append(KindLine, fmt.Sprintf("live %d", i), fmt.Sprintf("live %d", i), now)
		got := <-fastCh
		if got.Seq != e.Seq {
			t.Fatalf("fastCh got seq %d, want %d", got.Seq, e.Seq)
		}
	}

	if buf.subscriberCount() != 1 {
		t.Fatalf("subscriberCount after slow eviction = %d, want 1", buf.subscriberCount())
	}

	// A slow reader gets its queued rows, then an overflow notice.
	wantSeqs(t, "slow", []Entry{<-slowCh, <-slowCh}, []uint64{2, 3})
	if e := <-slowCh; e.Kind != kindOverflow {
		t.Fatalf("expected overflow notice, got %+v", e)
	}
	if _, ok := <-slowCh; ok {
		t.Fatal("slow subscription remained open")
	}

	// Unsubscribing an already-evicted ID is a safe no-op.
	buf.Unsubscribe(slowID)

	// Fast subscriber is still alive and receives subsequent entries.
	buf.Append(KindPrompt, "> ", "> ", now)
	got := <-fastCh
	if got.Seq != 5 || got.Kind != KindPrompt {
		t.Fatalf("fastCh got %+v, want seq 5 prompt", got)
	}

	buf.Unsubscribe(fastID)
	if buf.subscriberCount() != 0 {
		t.Fatalf("subscriberCount after unsubscribe = %d, want 0", buf.subscriberCount())
	}
	if _, ok := <-fastCh; ok {
		t.Fatal("fastCh not closed after Unsubscribe")
	}
}

func TestOutputBufferCloseAll(t *testing.T) {
	buf := NewOutputBuffer(10)
	_, _, ch1 := buf.Subscribe(OutputQuery{})
	_, _, ch2 := buf.Subscribe(OutputQuery{})

	buf.CloseAll()
	if buf.subscriberCount() != 0 {
		t.Fatalf("subscriberCount after CloseAll = %d, want 0", buf.subscriberCount())
	}
	if _, ok := <-ch1; ok {
		t.Error("ch1 not closed")
	}
	if _, ok := <-ch2; ok {
		t.Error("ch2 not closed")
	}

	// Subscribing after CloseAll returns an already-closed channel.
	_, _, ch3 := buf.Subscribe(OutputQuery{})
	if _, ok := <-ch3; ok {
		t.Error("ch3 not closed when subscribing after CloseAll")
	}
}

func wantSeqs(t *testing.T, label string, entries []Entry, want []uint64) {
	t.Helper()
	if len(entries) != len(want) {
		t.Fatalf("%s: len = %d (%v), want %d (%v)", label, len(entries), entries, len(want), want)
	}
	for i, w := range want {
		if entries[i].Seq != w {
			t.Errorf("%s[%d].Seq = %d, want %d", label, i, entries[i].Seq, w)
		}
	}
}

func TestPartialOutsideHistory(t *testing.T) {
	b := NewOutputBuffer(2)
	now := time.Now()
	b.Append(KindLine, "first", "first", now)
	b.Append(KindPartial, "H", "H", now)
	b.Append(KindPartial, "HP>", "HP>", now)
	b.Append(KindLocal, "local", "local", now)
	if b.CurrentSeq() != 2 {
		t.Fatalf("cursor = %d", b.CurrentSeq())
	}
	rows := b.Query(OutputQuery{})
	wantSeqs(t, "history and partial", rows, []uint64{1, 2, 0})
	if rows[2].Kind != KindPartial || rows[2].Text != "HP>" {
		t.Fatalf("unexpected partial: %+v", rows[2])
	}
	wantSeqs(t, "since latest", b.Query(OutputQuery{HasSince: true, Since: 2}), []uint64{0})
	b.CommitPartial(now)
	b.CommitPartial(now)
	rows = b.Query(OutputQuery{})
	wantSeqs(t, "committed once", rows, []uint64{2, 3})
	if rows[1].Kind != KindPrompt || rows[1].Text != "HP>" {
		t.Fatalf("unexpected prompt: %+v", rows[1])
	}
}
