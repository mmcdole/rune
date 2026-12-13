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
		host.HistoryAdd(cmd)
	}
	want := []input.Submission{input.Command("a"), input.Command("b"), input.Command("c"), input.Command("d")}
	if got := host.HistoryEntries(); !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v", got, want)
	}

	s.history = nil
	for i := range historyLimit + 5 {
		host.HistoryAdd(fmt.Sprintf("cmd-%d", i))
	}
	got := host.HistoryEntries()
	if len(got) != historyLimit {
		t.Fatalf("trimmed history len = %d, want %d", len(got), historyLimit)
	}
	if got[0] != input.Command("cmd-5") || got[len(got)-1] != input.Command(fmt.Sprintf("cmd-%d", historyLimit+4)) {
		t.Fatalf("trimmed history bounds = [%v .. %v]", got[0], got[len(got)-1])
	}
}

func TestHistorySnapshotSurvivesTrim(t *testing.T) {
	s, _, _ := newTestSession(t)
	host := luaHost{s}
	// Leave room for the first append to trim without reallocating.
	s.history = make([]input.Submission, 0, historyLimit+1)
	s.addHistorySubmission(input.Verbatim("original"))
	for i := 1; i < historyLimit; i++ {
		host.HistoryAdd(fmt.Sprintf("cmd-%d", i))
	}
	snapshot := host.HistoryEntries()
	want := slices.Clone(snapshot)
	host.HistoryAdd("first trim")
	afterTrim := host.HistoryEntries()
	host.HistoryAdd("second trim")
	if !slices.Equal(snapshot, want) {
		t.Fatal("trimming changed a retained history snapshot")
	}
	if afterTrim[0] != want[1] || afterTrim[historyLimit-1] != input.Command("first trim") {
		t.Fatal("later append changed the first trimmed snapshot")
	}
	if got := host.HistoryEntries(); got[0] != want[2] || got[historyLimit-1] != input.Command("second trim") {
		t.Fatal("live history failed to advance")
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
	got := host.HistoryEntries()
	if len(got) != len(want) {
		t.Fatalf("structured history = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("structured history[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}
