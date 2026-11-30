package tui

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/mmcdole/rune/ui"
)

// axisTrack is the measured, main-axis input to allocateAxis. size comes from
// a normalized layout tree, so it is already valid and never the default
// kind. min is zero when omitted, max is zero when unbounded, and auto is the
// measured preferred size used only by ui.LayoutSizeAuto.
type axisTrack struct {
	size ui.LayoutSize
	min  int
	max  int
	auto int
}

// errLayoutTooSmall reports that an axis cannot honor its tracks' minima.
var errLayoutTooSmall = errors.New("layout extent is smaller than its minimum sizes")

// allocateAxis resolves measured tracks into child sizes for one container
// axis. Extent is the space available after container boundaries are accounted for.
// Uncapped fractional tracks consume all remaining cells. If there are no
// such tracks, unused cells are intentionally left at the end of the axis.
//
// Fixed, percentage, and auto sizes are preferred sizes. Fractional tracks
// divide the remainder. If preferred sizes overcommit the axis, tracks shrink
// toward min in this order: fractional, percentage, then fixed and auto.
// max caps every track. An impossible minimum returns errLayoutTooSmall.
func allocateAxis(extent int, tracks []axisTrack) ([]int, error) {
	if extent < 0 {
		return nil, fmt.Errorf("layout extent must not be negative")
	}

	if len(tracks) == 0 {
		return []int{}, nil
	}

	available := extent
	minimum := 0
	for _, track := range tracks {
		minimum += track.min
	}
	if minimum > available {
		return nil, fmt.Errorf("%w: tracks need at least %d cells, have %d",
			errLayoutTooSmall, minimum, extent)
	}

	sizes := make([]int, len(tracks))
	flexIndices := make([]int, 0, len(tracks))
	flexWeights := make([]int, 0, len(tracks))
	nonFlexTotal := 0
	for i, track := range tracks {
		var target int
		switch track.size.Kind {
		case ui.LayoutSizeCells:
			target = track.size.Value
		case ui.LayoutSizePercent:
			target = roundedPercent(available, track.size.Value)
		case ui.LayoutSizeAuto:
			target = track.auto
		case ui.LayoutSizeFraction:
			flexIndices = append(flexIndices, i)
			flexWeights = append(flexWeights, track.size.Value)
			continue
		}
		sizes[i] = clampTrack(target, track)
		nonFlexTotal += sizes[i]
	}

	if remainder := available - nonFlexTotal; remainder > 0 && len(flexIndices) > 0 {
		shares := proportional(remainder, flexWeights)
		for j, index := range flexIndices {
			sizes[index] = clampTrack(shares[j], tracks[index])
		}
	} else {
		for _, index := range flexIndices {
			sizes[index] = tracks[index].min
		}
	}

	total := sumInts(sizes)
	if total > available {
		over := total - available
		over = shrinkTracks(sizes, tracks, over, ui.LayoutSizeFraction)
		over = shrinkTracks(sizes, tracks, over, ui.LayoutSizePercent)
		over = shrinkTracks(sizes, tracks, over, ui.LayoutSizeCells, ui.LayoutSizeAuto)
		if over > 0 {
			return nil, fmt.Errorf("%w: tracks need %d cells, have %d",
				errLayoutTooSmall, available+over, extent)
		}
	}

	if remaining := available - sumInts(sizes); remaining > 0 {
		growFractions(sizes, tracks, remaining)
	}
	return sizes, nil
}

func roundedPercent(total, percent int) int {
	whole := (total / 100) * percent
	remainder := (total % 100) * percent
	return whole + (remainder+50)/100
}

func clampTrack(size int, track axisTrack) int {
	size = max(size, track.min)
	if track.max > 0 {
		size = min(size, track.max)
	}
	return size
}

// proportional divides total by positive weights using largest-remainder
// rounding. Equal remainders favor the earlier track.
func proportional(total int, weights []int) []int {
	shares := make([]int, len(weights))
	if total <= 0 || len(weights) == 0 {
		return shares
	}
	weightTotal := sumInts(weights)
	type residue struct {
		index int
		value int64
	}
	residues := make([]residue, len(weights))
	allocated := 0
	whole := total / weightTotal
	remainder := total % weightTotal
	for i, weight := range weights {
		product := int64(remainder) * int64(weight)
		shares[i] = whole*weight + int(product/int64(weightTotal))
		allocated += shares[i]
		residues[i] = residue{index: i, value: product % int64(weightTotal)}
	}
	slices.SortStableFunc(residues, func(a, b residue) int {
		return cmp.Compare(b.value, a.value)
	})
	for i := 0; i < total-allocated; i++ {
		shares[residues[i].index]++
	}
	return shares
}

func shrinkTracks(sizes []int, tracks []axisTrack, amount int, kinds ...ui.LayoutSizeKind) int {
	if amount <= 0 {
		return 0
	}
	indices := make([]int, 0, len(tracks))
	capacities := make([]int, 0, len(tracks))
	totalCapacity := 0
	for i, track := range tracks {
		if !slices.Contains(kinds, track.size.Kind) || sizes[i] <= track.min {
			continue
		}
		capacity := sizes[i] - track.min
		indices = append(indices, i)
		capacities = append(capacities, capacity)
		totalCapacity += capacity
	}
	if totalCapacity == 0 {
		return amount
	}
	take := min(amount, totalCapacity)
	reductions := proportional(take, capacities)
	for i, index := range indices {
		sizes[index] -= reductions[i]
	}
	return amount - take
}

func growFractions(sizes []int, tracks []axisTrack, amount int) {
	for amount > 0 {
		indices := make([]int, 0, len(tracks))
		weights := make([]int, 0, len(tracks))
		for i, track := range tracks {
			if track.size.Kind != ui.LayoutSizeFraction || (track.max > 0 && sizes[i] >= track.max) {
				continue
			}
			indices = append(indices, i)
			weights = append(weights, track.size.Value)
		}
		if len(indices) == 0 {
			return
		}

		grants := proportional(amount, weights)
		consumed := 0
		for i, index := range indices {
			grant := grants[i]
			if maxSize := tracks[index].max; maxSize > 0 {
				grant = min(grant, maxSize-sizes[index])
			}
			sizes[index] += grant
			consumed += grant
		}
		if consumed == 0 {
			return
		}
		amount -= consumed
	}
}

func sumInts(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}
