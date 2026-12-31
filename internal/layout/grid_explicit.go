// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/explicit_grid.rs.

package layout

import "math"

type autoRepeatStrategy uint8

const (
	autoRepeatMaxDoNotOverflow autoRepeatStrategy = iota
	autoRepeatMinDoOverflow
)

func satFloatToUint32(v float64) uint32 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= float64(math.MaxUint32) {
		return math.MaxUint32
	}
	return uint32(v)
}

func satAddUint32(a, b uint32) uint32 {
	if a > math.MaxUint32-b {
		return math.MaxUint32
	}
	return a + b
}

func trackDefiniteValue(fn TrackSizingFunction, parentSize optF64, effScale float64) float64 {
	maxSz := fn.Max.definiteValue(parentSize, effScale)
	minSz := fn.Min.definiteValue(parentSize, effScale)
	if maxSz.isSome() {
		return float64(maxSz.maybeMax(minSz))
	}
	return float64(minSz)
}

// computeExplicitGridSizeInAxis computes the number of auto repetitions and
// explicit tracks along axis.
func computeExplicitGridSizeInAxis(
	style *Style,
	autoFitContainerSize optF64,
	strategy autoRepeatStrategy,
	axis absoluteAxis,
	effScale float64,
) (uint16, uint16) {
	template := style.GridTemplateColumns
	if axis == absoluteAxisVertical {
		template = style.GridTemplateRows
	}
	if template.IsEmpty() {
		return 0, 0
	}

	it := template.iter()
	componentCount := 0
	var nonAutoRepeating uint32
	var autoRepetitionCount uint16
	allHaveFixed := true
	var autoRepeatInsertionPoint uint32
	var autoRepeatTrackOff, autoRepeatTrackCount int
	foundAutoRepeat := false

	for {
		isRepeat, single, rep, trackOff, trackCount, ok := it.next()
		if !ok {
			break
		}
		componentCount++
		if !isRepeat {
			if !single.hasFixedComponent() {
				allHaveFixed = false
			}
			nonAutoRepeating = satAddUint32(nonAutoRepeating, 1)
			if !foundAutoRepeat {
				autoRepeatInsertionPoint = satAddUint32(autoRepeatInsertionPoint, 1)
			}
			continue
		}

		if trackCount == 0 {
			return 0, 0
		}
		for j := 0; j < trackCount; j++ {
			if !it.trackAt(trackOff, j).hasFixedComponent() {
				allHaveFixed = false
			}
		}
		if rep.isAuto() {
			autoRepetitionCount++
			if !foundAutoRepeat {
				foundAutoRepeat = true
				autoRepeatTrackOff = trackOff
				autoRepeatTrackCount = trackCount
			}
		} else {
			add := uint32(rep.Count) * uint32(trackCount)
			nonAutoRepeating = satAddUint32(nonAutoRepeating, add)
			if !foundAutoRepeat {
				autoRepeatInsertionPoint = satAddUint32(autoRepeatInsertionPoint, add)
			}
		}
	}

	if componentCount == 0 {
		return 0, 0
	}
	if nonAutoRepeating > uint32(maxGridTracks) {
		nonAutoRepeating = uint32(maxGridTracks)
	}
	nonAutoTrackCount := uint16(nonAutoRepeating)

	if autoRepetitionCount != 0 && !(autoRepetitionCount == 1 && allHaveFixed) {
		return 0, 0
	}
	if autoRepetitionCount == 0 {
		return 0, nonAutoTrackCount
	}

	repTrackCount := uint16(min(autoRepeatTrackCount, math.MaxUint16))
	var remainingTracks uint32
	if uint32(maxGridTracks) > autoRepeatInsertionPoint {
		remainingTracks = uint32(maxGridTracks) - autoRepeatInsertionPoint
	}
	maxReps := (remainingTracks + uint32(repTrackCount) - 1) / uint32(repTrackCount)
	var numRepetitions uint32 = 1

	if autoFitContainerSize.isSome() && remainingTracks > 0 {
		innerSize := float64(autoFitContainerSize)
		parentSize := some(innerSize)

		var nonRepeatingUsed float64
		var perRepetitionUsed float64
		it2 := template.iter()
		for {
			isRepeat, single, rep, trackOff, trackCount, ok := it2.next()
			if !ok {
				break
			}
			if !isRepeat {
				nonRepeatingUsed += trackDefiniteValue(single, parentSize, effScale)
			} else if !rep.isAuto() {
				var sum float64
				for j := 0; j < trackCount; j++ {
					sum += trackDefiniteValue(it2.trackAt(trackOff, j), parentSize, effScale)
				}
				nonRepeatingUsed += sum * float64(rep.Count)
			} else {
				for j := 0; j < trackCount; j++ {
					perRepetitionUsed += trackDefiniteValue(it2.trackAt(trackOff, j), parentSize, effScale)
				}
			}
		}
		_ = autoRepeatTrackOff

		gapSize := style.Gap.getAbs(axis).resolveOrZero(parentSize, effScale)
		gapCount := uint32(nonAutoTrackCount) + uint32(repTrackCount)
		if gapCount > 0 {
			gapCount--
		}
		remaining := innerSize - nonRepeatingUsed
		firstRepUsed := perRepetitionUsed + float64(gapCount)*gapSize
		perRepGapSpace := float64(repTrackCount) * gapSize
		perRepTotalSpace := perRepetitionUsed + perRepGapSpace
		if firstRepUsed > remaining {
			numRepetitions = 1
		} else {
			numFit := (remaining - firstRepUsed) / perRepTotalSpace
			if strategy == autoRepeatMaxDoNotOverflow {
				numRepetitions = satAddUint32(satFloatToUint32(math.Floor(numFit)), 1)
			} else {
				numRepetitions = satAddUint32(satFloatToUint32(math.Ceil(numFit)), 1)
			}
			if numRepetitions > maxReps {
				numRepetitions = maxReps
			}
			if innerSize > 0 && isFinite64(innerSize) && perRepTotalSpace > 0 && isFinite64(perRepTotalSpace) {
				numRepetitions = refineAutoRepeatCount(
					strategy, numRepetitions, maxReps, innerSize,
					remaining, perRepetitionUsed, gapSize, nonAutoTrackCount, repTrackCount,
				)
			}
		}
		if numRepetitions > maxReps {
			numRepetitions = maxReps
		}
	}

	var clampedReps uint16
	if remainingTracks == 0 {
		clampedReps = 0
	} else {
		if numRepetitions < 1 {
			numRepetitions = 1
		} else if numRepetitions > maxReps {
			numRepetitions = maxReps
		}
		clampedReps = uint16(numRepetitions)
	}

	totalExplicit := min(uint32(nonAutoTrackCount)+uint32(repTrackCount)*uint32(clampedReps), uint32(maxGridTracks))
	return clampedReps, uint16(totalExplicit)
}

func refineAutoRepeatCount(
	strategy autoRepeatStrategy,
	reps, maxReps uint32,
	innerSize, remaining, perRepetitionUsed, gapSize float64,
	nonAutoTrackCount, repTrackCount uint16,
) uint32 {
	repUsedFor := func(r uint32) float64 {
		tracks := uint64(nonAutoTrackCount) + uint64(r)*uint64(repTrackCount)
		var gaps uint64
		if tracks > 0 {
			gaps = tracks - 1
		}
		return float64(r)*perRepetitionUsed + float64(gaps)*gapSize
	}
	perRepTotal := perRepetitionUsed + float64(repTrackCount)*gapSize
	tolFor := func(r uint32) float64 {
		tracks := max(uint64(1), uint64(nonAutoTrackCount)+uint64(r)*uint64(repTrackCount))
		return min(float64(tracks)*4e-15*innerSize, 0.25*perRepTotal)
	}
	if strategy == autoRepeatMaxDoNotOverflow {
		if reps < maxReps && repUsedFor(reps+1) <= remaining+tolFor(reps+1) {
			return reps + 1
		}
		if reps > 1 && repUsedFor(reps) > remaining+tolFor(reps) {
			return reps - 1
		}
		return reps
	}
	if reps > 1 && repUsedFor(reps-1) >= remaining-tolFor(reps-1) {
		return reps - 1
	}
	if reps < maxReps && repUsedFor(reps) < remaining-tolFor(reps) {
		return reps + 1
	}
	return reps
}

func initializeGridTracks(
	tracks []gridTrack,
	counts trackCounts,
	style *Style,
	axis absoluteAxis,
	autoRepetitionCount uint16,
	trackHasItems func(int) bool,
) []gridTrack {
	template := style.GridTemplateColumns
	autoTracks := style.GridAutoColumns
	gap := style.Gap.Width
	if axis == absoluteAxisVertical {
		template = style.GridTemplateRows
		autoTracks = style.GridAutoRows
		gap = style.Gap.Height
	}

	needed := counts.len()*2 + 1
	if cap(tracks) < needed {
		tracks = make([]gridTrack, 0, needed)
	} else {
		tracks = tracks[:0]
	}
	tracks = append(tracks, newGridGutter(gap))

	autoTrackCount := autoTracks.len()

	// Negative implicit tracks.
	if counts.negativeImplicit > 0 {
		if autoTrackCount == 0 {
			for i := 0; i < int(counts.negativeImplicit); i++ {
				tracks = append(tracks, newGridTrack(MinTrackAutoFunc(), MaxTrackAutoFunc()), newGridGutter(gap))
			}
		} else {
			offset := autoTrackCount - (int(counts.negativeImplicit) % autoTrackCount)
			for i := 0; i < int(counts.negativeImplicit); i++ {
				fn := autoTracks.at((offset + i) % autoTrackCount)
				tracks = append(tracks, newGridTrack(fn.Min, fn.Max), newGridGutter(gap))
			}
		}
	}

	currentTrackIndex := int(counts.negativeImplicit)
	explicitTrackLimit := int(counts.negativeImplicit) + int(counts.explicit)

	if counts.explicit > 0 && !template.IsEmpty() {
		it := template.iter()
		for {
			isRepeat, single, rep, trackOff, trackCount, ok := it.next()
			if !ok {
				break
			}
			if !isRepeat {
				if currentTrackIndex < explicitTrackLimit {
					tracks = append(tracks, newGridTrack(single.Min, single.Max), newGridGutter(gap))
					currentTrackIndex++
				}
				continue
			}

			if rep.Kind == GridRepeatCount {
				repeatedCount := min(trackCount*int(rep.Count), explicitTrackLimit-currentTrackIndex)
				for i := 0; i < repeatedCount; i++ {
					fn := it.trackAt(trackOff, i%trackCount)
					tracks = append(tracks, newGridTrack(fn.Min, fn.Max), newGridGutter(gap))
					currentTrackIndex++
				}
				continue
			}

			autoRepeatedCount := min(trackCount*int(autoRepetitionCount), explicitTrackLimit-currentTrackIndex)
			for i := 0; i < autoRepeatedCount; i++ {
				fn := it.trackAt(trackOff, i%trackCount)
				tr := newGridTrack(fn.Min, fn.Max)
				gutter := newGridGutter(gap)
				if rep.Kind == GridRepeatAutoFit && !trackHasItems(currentTrackIndex) {
					tr.collapse()
					gutter.collapse()
				}
				tracks = append(tracks, tr, gutter)
				currentTrackIndex++
			}
			isLast := currentTrackIndex == counts.len()
			if rep.Kind == GridRepeatAutoFit && isLast {
				for i := len(tracks) - 1; i >= 0; i-- {
					if tracks[i].kind == gridTrackKindTrack && !tracks[i].isCollapsed {
						break
					}
					tracks[i].collapse()
				}
			}
		}
	}

	gridAreaTracks := (counts.negativeImplicit + counts.explicit) - uint16(currentTrackIndex)
	posImplicitTotal := counts.positiveImplicit + gridAreaTracks
	if autoTrackCount == 0 {
		for i := 0; i < int(posImplicitTotal); i++ {
			tracks = append(tracks, newGridTrack(MinTrackAutoFunc(), MaxTrackAutoFunc()), newGridGutter(gap))
		}
	} else {
		for i := 0; i < int(posImplicitTotal); i++ {
			fn := autoTracks.at(i % autoTrackCount)
			tracks = append(tracks, newGridTrack(fn.Min, fn.Max), newGridGutter(gap))
		}
	}

	tracks[0].collapse()
	tracks[len(tracks)-1].collapse()
	return tracks
}
