package tui

import (
	"errors"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/mmcdole/rune/ui"
)

func TestAllocateAxis(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		extent int
		tracks []axisTrack
		want   []int
	}{
		{
			name:   "equal fractions split an odd remainder toward the first child",
			extent: 9,
			tracks: []axisTrack{{size: ui.Fraction(1)}, {size: ui.Fraction(1)}},
			want:   []int{5, 4},
		},
		{
			name:   "weighted fractions use largest remainder rounding",
			extent: 101,
			tracks: []axisTrack{{size: ui.Fraction(7)}, {size: ui.Fraction(3)}},
			want:   []int{71, 30},
		},
		{
			name:   "fixed is removed before fractions",
			extent: 99,
			tracks: []axisTrack{{size: ui.Cells(40)}, {size: ui.Fraction(1)}},
			want:   []int{40, 59},
		},
		{
			name:   "percentage uses available extent",
			extent: 100,
			tracks: []axisTrack{{size: ui.Percent(50)}, {size: ui.Percent(50)}},
			want:   []int{50, 50},
		},
		{
			name:   "fraction gets remainder after fixed and percentage",
			extent: 100,
			tracks: []axisTrack{{size: ui.Percent(30)}, {size: ui.Cells(20)}, {size: ui.Fraction(1)}},
			want:   []int{30, 20, 50},
		},
		{
			name:   "auto uses measured preference",
			extent: 20,
			tracks: []axisTrack{{size: ui.Fraction(1)}, {size: ui.AutoSize(), auto: 3, max: 5}},
			want:   []int{17, 3},
		},
		{
			name:   "fraction maximum redistributes remainder",
			extent: 100,
			tracks: []axisTrack{{size: ui.Fraction(1), max: 30}, {size: ui.Fraction(1)}},
			want:   []int{30, 70},
		},
		{
			name:   "all capped fractions leave a trailing tail",
			extent: 100,
			tracks: []axisTrack{{size: ui.Fraction(1), max: 30}, {size: ui.Fraction(1), max: 40}},
			want:   []int{30, 40},
		},
		{
			name:   "fixed-only underfill leaves a trailing tail",
			extent: 50,
			tracks: []axisTrack{{size: ui.Cells(20)}, {size: ui.Cells(10)}},
			want:   []int{20, 10},
		},
		{
			name:   "fraction minimum repins and redistributes",
			extent: 20,
			tracks: []axisTrack{{size: ui.Fraction(1), min: 15}, {size: ui.Fraction(1)}},
			want:   []int{15, 5},
		},
		{
			name:   "overcommit shrinks fractions before percentage and fixed",
			extent: 100,
			tracks: []axisTrack{
				{size: ui.Percent(50)}, {size: ui.Cells(20)},
				{size: ui.Fraction(1), min: 30}, {size: ui.Fraction(1)},
			},
			want: []int{50, 20, 30, 0},
		},
		{
			name:   "overcommit shrinks percentage before fixed",
			extent: 100,
			tracks: []axisTrack{{size: ui.Percent(70), min: 60}, {size: ui.Cells(50)}},
			want:   []int{60, 40},
		},
		{
			name:   "percentage rounding cannot overrun one cell",
			extent: 1,
			tracks: []axisTrack{{size: ui.Percent(50)}, {size: ui.Percent(50)}, {size: ui.Percent(50)}},
			want:   []int{0, 0, 1},
		},
		{
			name:   "capped fixed and auto shrink together after fraction and percentage minima",
			extent: 9,
			tracks: []axisTrack{
				{size: ui.Cells(4), max: 4}, {size: ui.AutoSize(), auto: 10, max: 4},
				{size: ui.Fraction(1), min: 2}, {size: ui.Percent(10), min: 2},
			},
			want: []int{2, 3, 2, 2},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := allocateAxis(test.extent, test.tracks)
			if err != nil {
				t.Fatalf("allocateAxis(): %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("allocateAxis() = %v, want %v", got, test.want)
			}
			if sumInts(got) > test.extent {
				t.Fatalf("allocation %v exceeds extent %d", got, test.extent)
			}
		})
	}
}

func BenchmarkAllocateAxis(b *testing.B) {
	for _, count := range []int{2, 8, 32} {
		for _, workload := range []struct {
			name string
			pair [2]axisTrack
		}{
			{"unconstrained", [2]axisTrack{{size: ui.Cells(10)}, {size: ui.Fraction(1)}}},
			// Raising every other fraction above its equal share forces fraction shrink.
			{"shrink_fraction", [2]axisTrack{{size: ui.Fraction(1), min: 25}, {size: ui.Fraction(1)}}},
			{"shrink_percent", [2]axisTrack{{size: ui.Percent(80)}, {size: ui.Percent(80)}}},
			// No earlier kind can absorb the excess; both fixed and auto must shrink.
			{"shrink_fixed_auto", [2]axisTrack{{size: ui.Cells(30)}, {size: ui.AutoSize(), auto: 30, max: 25}}},
		} {
			b.Run(workload.name+"/tracks="+strconv.Itoa(count), func(b *testing.B) {
				tracks := make([]axisTrack, count)
				for i := range tracks {
					tracks[i] = workload.pair[i%2]
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := allocateAxis(20*count, tracks); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func TestAllocateAxisReportsImpossibleMinimums(t *testing.T) {
	t.Parallel()

	_, err := allocateAxis(9, []axisTrack{{min: 5}, {min: 5}})
	if !errors.Is(err, errLayoutTooSmall) {
		t.Fatalf("allocateAxis() error = %v, want errLayoutTooSmall", err)
	}
}

func TestAllocateAxisRejectsNegativeExtent(t *testing.T) {
	t.Parallel()

	_, err := allocateAxis(-1, []axisTrack{{size: ui.Fraction(1)}})
	if err == nil || !strings.Contains(err.Error(), "extent must not be negative") {
		t.Fatalf("allocateAxis() error = %v, want negative extent", err)
	}
}

func TestAllocateAxisIgnoresAutoMeasurementOnOtherSizeKinds(t *testing.T) {
	t.Parallel()

	got, err := allocateAxis(10, []axisTrack{
		{size: ui.Cells(4), auto: -1},
		{size: ui.Fraction(1), auto: ui.MaxLayoutCells + 1},
	})
	if err != nil {
		t.Fatalf("allocateAxis() rejected irrelevant auto measurements: %v", err)
	}
	if want := []int{4, 6}; !reflect.DeepEqual(got, want) {
		t.Fatalf("allocateAxis() = %v, want %v", got, want)
	}
}

func TestAllocateAxisDeterministicProperties(t *testing.T) {
	t.Parallel()

	random := rand.New(rand.NewSource(7))
	for iteration := 0; iteration < 2000; iteration++ {
		extent := random.Intn(201)
		tracks := make([]axisTrack, 1+random.Intn(6))
		hasUncappedFraction := false
		for i := range tracks {
			track := axisTrack{min: random.Intn(11), auto: random.Intn(31)}
			if random.Intn(3) == 0 {
				track.max = track.min + 1 + random.Intn(31)
			}
			switch random.Intn(5) {
			case 0:
				track.size = ui.Fraction(1)
				hasUncappedFraction = hasUncappedFraction || track.max == 0
			case 1:
				track.size = ui.Cells(1 + random.Intn(100))
			case 2:
				track.size = ui.Fraction(1 + random.Intn(10))
				hasUncappedFraction = hasUncappedFraction || track.max == 0
			case 3:
				track.size = ui.Percent(1 + random.Intn(100))
			case 4:
				track.size = ui.AutoSize()
			}
			tracks[i] = track
		}

		got, err := allocateAxis(extent, tracks)
		if err != nil {
			if !errors.Is(err, errLayoutTooSmall) {
				t.Fatalf("iteration %d: allocateAxis(%d, %#v): %v", iteration, extent, tracks, err)
			}
			continue
		}
		again, err := allocateAxis(extent, tracks)
		if err != nil || !reflect.DeepEqual(got, again) {
			t.Fatalf("iteration %d: allocation is not deterministic: %v/%v then %v/%v", iteration, got, err, again, err)
		}
		if len(got) != len(tracks) {
			t.Fatalf("iteration %d: got %d sizes for %d tracks", iteration, len(got), len(tracks))
		}
		for i, size := range got {
			if size < tracks[i].min || (tracks[i].max > 0 && size > tracks[i].max) {
				t.Fatalf("iteration %d track %d: size %d violates [%d,%d]", iteration, i, size, tracks[i].min, tracks[i].max)
			}
		}
		used := sumInts(got)
		if used > extent {
			t.Fatalf("iteration %d: allocation uses %d cells in extent %d", iteration, used, extent)
		}
		if hasUncappedFraction && used != extent {
			t.Fatalf("iteration %d: uncapped fraction left %d of %d cells unused: %v", iteration, extent-used, extent, got)
		}
	}
}
