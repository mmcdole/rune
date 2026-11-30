package session

import (
	"fmt"
	"slices"
	"testing"

	"github.com/mmcdole/rune/input"
)

func TestHistoryDedupAndTrim(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}

	for _, cmd := range []string{"a", "a", "b", "", "c", "d"} {
		host.AddToHistory(cmd)
	}
	want := []input.Submission{input.Command("a"), input.Command("b"), input.Command("c"), input.Command("d")}
	if got := host.GetHistoryEntries(); !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v", got, want)
	}

	s.historyEntries = nil
	for i := range historyLimit + 5 {
		host.AddToHistory(fmt.Sprintf("cmd-%d", i))
	}
	got := host.GetHistoryEntries()
	if len(got) != historyLimit {
		t.Fatalf("trimmed history len = %d, want %d", len(got), historyLimit)
	}
	if got[0] != input.Command("cmd-5") || got[len(got)-1] != input.Command(fmt.Sprintf("cmd-%d", historyLimit+4)) {
		t.Fatalf("trimmed history bounds = [%v .. %v]", got[0], got[len(got)-1])
	}
}

func TestHistoryPreservesModeAndDedupesWholeSubmission(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}

	for _, entry := range []input.Submission{
		input.Command("same"),
		input.Command("same"), // exact adjacent duplicate
		input.Verbatim("same"),
		input.Verbatim("same"), // exact adjacent duplicate
		input.Command("next"),
	} {
		s.addHistorySubmission(entry)
	}

	want := []input.Submission{
		input.Command("same"),
		input.Verbatim("same"),
		input.Command("next"),
	}
	got := host.GetHistoryEntries()
	if len(got) != len(want) {
		t.Fatalf("structured history = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("structured history[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// Callers receive a copy, not Session's canonical backing slice.
	got[0] = input.Command("mutated")
	if host.GetHistoryEntries()[0].Text != "same" {
		t.Fatal("GetHistoryEntries exposed mutable Session storage")
	}
}
