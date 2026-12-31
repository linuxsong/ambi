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

func trackDefiniteParts(fn TrackSizingFunction, parentSize optF64, effScale float64) (lenPhys, pct float64) {
	maxSz := fn.Max.definiteValue(parentSize, effScale)
	minSz := fn.Min.definiteValue(parentSize, effScale)
	if maxSz.isSome() && (minSz.isNone() || float64(maxSz) > float64(minSz)) {
		if fn.Max.Kind == MaxTrackLength {
			return float64(fn.Max.Value) * effScale, 0
		}
		return 0, float64(fn.Max.Value)
	}
	if minSz.isSome() {
		if fn.Min.Kind == MinTrackLength {
			return float64(fn.Min.Value) * effScale, 0
		}
		return 0, float64(fn.Min.Value)
	}
	return 0, 0
}

func dimDefiniteParts(d Dimension, effScale float64) (lenPhys, pct float64) {
	switch d.Kind {
	case DimLength:
		return float64(d.Value) * effScale, 0
	case DimPercent:
		return 0, float64(d.Value)
	default:
		return 0, 0
	}
}

func gridNeumaierAdd(sum, comp, x float64) (float64, float64) {
	nextSum := sum + x
	if math.Abs(sum) >= math.Abs(x) {
		comp += (sum - nextSum) + x
	} else {
		comp += (x - nextSum) + sum
	}
	return nextSum, comp
}

func cmpF64Pair(a, b float64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

type explicitGridAutoFitMetrics struct {
	innerSize         float64
	nonRepL, nonRepLC float64
	nonRepP, nonRepPC float64
	perRepL, perRepLC float64
	perRepP, perRepPC float64
	gapL, gapP        float64
	nonAutoTrackCount uint16
	repTrackCount     uint16
}

func (m explicitGridAutoFitMetrics) compareToContainer(r uint32) int {
	tracks := uint64(m.nonAutoTrackCount) + uint64(r)*uint64(m.repTrackCount)
	var gaps uint64
	if tracks > 0 {
		gaps = tracks - 1
	}
	repL, repLC := gridNeumaierAdd(float64(r)*m.perRepL, 0, float64(r)*m.perRepLC)
	repL, repLC = gridNeumaierAdd(repL, repLC, float64(gaps)*m.gapL)

	totalP, totalPC := gridNeumaierAdd(m.nonRepP, m.nonRepPC, float64(r)*m.perRepP)
	totalP, totalPC = gridNeumaierAdd(totalP, totalPC, float64(r)*m.perRepPC)
	totalP, totalPC = gridNeumaierAdd(totalP, totalPC, float64(gaps)*m.gapP)
	exactP := totalP + totalPC

	if exactP == 0 {
		// Pure length tracks and gaps: subtract nonRepL from innerSize first so large tracks cancel cleanly.
		diff, diffC := gridNeumaierAdd(m.innerSize, 0, -m.nonRepL)
		diff, diffC = gridNeumaierAdd(diff, diffC, -m.nonRepLC)
		diff, diffC = gridNeumaierAdd(diff, diffC, -repL)
		diff, diffC = gridNeumaierAdd(diff, diffC, -repLC)
		return cmpF64Pair(0, diff+diffC)
	}

	remPSum, remPComp := gridNeumaierAdd(100, 0, -totalP)
	remPSum, remPComp = gridNeumaierAdd(remPSum, remPComp, -totalPC)
	remP := remPSum + remPComp

	if m.nonRepL == 0 && m.nonRepLC == 0 && repL == 0 && repLC == 0 {
		// Pure percentage tracks and gaps: comparison against 100% is scale- and size-invariant.
		return cmpF64Pair(0, remP)
	}

	totalL, totalLC := gridNeumaierAdd(m.nonRepL, m.nonRepLC, repL)
	totalL, totalLC = gridNeumaierAdd(totalL, totalLC, repLC)
	totL := totalL + totalLC

	if math.Abs(totL) < 1e305 && math.Abs(remP)*math.Abs(m.innerSize) < 1e305 {
		return cmpF64Pair(100*totL, remP*m.innerSize)
	}
	return cmpF64Pair(totL, (remP/100)*m.innerSize)
}

func (m explicitGridAutoFitMetrics) fits(r uint32) bool {
	return m.compareToContainer(r) <= 0
}

func (m explicitGridAutoFitMetrics) reachesOrOverflows(r uint32) bool {
	return m.compareToContainer(r) >= 0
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
		numRepetitions = computeAutoRepeatRepetitions(
			template, style, strategy, axis, effScale,
			float64(autoFitContainerSize), nonAutoTrackCount, repTrackCount, maxReps,
		)
	}
	_ = autoRepeatTrackOff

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

func computeAutoRepeatRepetitions(
	template GridTemplateTrackList,
	style *Style,
	strategy autoRepeatStrategy,
	axis absoluteAxis,
	effScale, innerSize float64,
	nonAutoTrackCount, repTrackCount uint16,
	maxReps uint32,
) uint32 {
	parentSize := some(innerSize)
	gapDim := style.Gap.getAbs(axis)
	gapL, gapP := dimDefiniteParts(gapDim, effScale)
	metrics := explicitGridAutoFitMetrics{
		innerSize:         innerSize,
		gapL:              gapL,
		gapP:              gapP,
		nonAutoTrackCount: nonAutoTrackCount,
		repTrackCount:     repTrackCount,
	}

	it := template.iter()
	for {
		isRepeat, single, rep, trackOff, trackCount, ok := it.next()
		if !ok {
			break
		}
		if !isRepeat {
			lp, pp := trackDefiniteParts(single, parentSize, effScale)
			metrics.nonRepL, metrics.nonRepLC = gridNeumaierAdd(metrics.nonRepL, metrics.nonRepLC, lp)
			metrics.nonRepP, metrics.nonRepPC = gridNeumaierAdd(metrics.nonRepP, metrics.nonRepPC, pp)
			continue
		}
		if !rep.isAuto() {
			var sumL, sumLC, sumP, sumPC float64
			for j := range trackCount {
				lp, pp := trackDefiniteParts(it.trackAt(trackOff, j), parentSize, effScale)
				sumL, sumLC = gridNeumaierAdd(sumL, sumLC, lp)
				sumP, sumPC = gridNeumaierAdd(sumP, sumPC, pp)
			}
			c := float64(rep.Count)
			metrics.nonRepL, metrics.nonRepLC = gridNeumaierAdd(metrics.nonRepL, metrics.nonRepLC, sumL*c)
			metrics.nonRepL, metrics.nonRepLC = gridNeumaierAdd(metrics.nonRepL, metrics.nonRepLC, sumLC*c)
			metrics.nonRepP, metrics.nonRepPC = gridNeumaierAdd(metrics.nonRepP, metrics.nonRepPC, sumP*c)
			metrics.nonRepP, metrics.nonRepPC = gridNeumaierAdd(metrics.nonRepP, metrics.nonRepPC, sumPC*c)
			continue
		}
		for j := range trackCount {
			lp, pp := trackDefiniteParts(it.trackAt(trackOff, j), parentSize, effScale)
			metrics.perRepL, metrics.perRepLC = gridNeumaierAdd(metrics.perRepL, metrics.perRepLC, lp)
			metrics.perRepP, metrics.perRepPC = gridNeumaierAdd(metrics.perRepP, metrics.perRepPC, pp)
		}
	}

	if !metrics.fits(1) {
		return 1
	}

	nonRepeatingUsed := (metrics.nonRepL + metrics.nonRepLC) + (innerSize*(metrics.nonRepP+metrics.nonRepPC))/100
	perRepetitionUsed := (metrics.perRepL + metrics.perRepLC) + (innerSize*(metrics.perRepP+metrics.perRepPC))/100
	gapSize := gapDim.resolveOrZero(parentSize, effScale)
	gapCount := uint32(nonAutoTrackCount) + uint32(repTrackCount)
	if gapCount > 0 {
		gapCount--
	}
	remaining := innerSize - nonRepeatingUsed
	firstRepUsed := perRepetitionUsed + float64(gapCount)*gapSize
	perRepTotalSpace := perRepetitionUsed + float64(repTrackCount)*gapSize

	numFit := (remaining - firstRepUsed) / perRepTotalSpace
	var numRepetitions uint32
	if strategy == autoRepeatMaxDoNotOverflow {
		numRepetitions = satAddUint32(satFloatToUint32(math.Floor(numFit)), 1)
	} else {
		numRepetitions = satAddUint32(satFloatToUint32(math.Ceil(numFit)), 1)
	}
	if numRepetitions > maxReps {
		numRepetitions = maxReps
	}
	if innerSize > 0 && isFinite64(innerSize) && perRepTotalSpace > 0 && isFinite64(perRepTotalSpace) {
		numRepetitions = refineAutoRepeatCount(strategy, numRepetitions, maxReps, metrics)
	}
	return min(numRepetitions, maxReps)
}

func refineAutoRepeatCount(
	strategy autoRepeatStrategy,
	reps, maxReps uint32,
	metrics explicitGridAutoFitMetrics,
) uint32 {
	if strategy == autoRepeatMaxDoNotOverflow {
		for reps < maxReps && metrics.fits(reps+1) {
			reps++
		}
		for reps > 1 && !metrics.fits(reps) {
			reps--
		}
		return reps
	}
	for reps > 1 && metrics.reachesOrOverflows(reps-1) {
		reps--
	}
	for reps < maxReps && !metrics.reachesOrOverflows(reps) {
		reps++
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
