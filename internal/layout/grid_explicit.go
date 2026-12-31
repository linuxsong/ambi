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
	if !isFinite64(nextSum) {
		return nextSum, 0
	}
	if math.Abs(sum) >= math.Abs(x) {
		comp += (sum - nextSum) + x
	} else {
		comp += (x - nextSum) + sum
	}
	return nextSum, comp
}

func gridNeumaierAddProd(sum, comp, a, b float64) (float64, float64) {
	p := a * b
	if !isFinite64(p) {
		return gridNeumaierAdd(sum, comp, p)
	}
	err := math.FMA(a, b, -p)
	sum, comp = gridNeumaierAdd(sum, comp, p)
	return gridNeumaierAdd(sum, comp, err)
}

func gridTwoSum(a, b float64) (float64, float64) {
	s := a + b
	if !isFinite64(s) {
		return s, 0
	}
	v := s - a
	return s, (a - (s - v)) + (b - v)
}

func resolvedParts(l, lc, p, pc, innerSize float64) float64 {
	pp := p + pc
	if pp == 0 {
		return l + lc
	}
	pTerm := (innerSize * pp) / 100
	if !isFinite64(pTerm) && isFinite64(innerSize) && isFinite64(pp) {
		pTerm = (innerSize / 100) * pp
	}
	return (l + lc) + pTerm
}

func gridExpandAdd(e *[8]float64, n int, x float64) int {
	if x == 0 {
		return n
	}
	q := x
	out := 0
	for i := range n {
		s, err := gridTwoSum(q, e[i])
		if err != 0 {
			e[out] = err
			out++
		}
		q = s
	}
	if q != 0 {
		e[out] = q
		out++
	}
	return out
}

func cmpF64Ordered(a, b float64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func prodSignF64(x, y float64) int {
	if x == 0 || y == 0 {
		return 0
	}
	if (x < 0) != (y < 0) {
		return -1
	}
	return 1
}

func cmpScaledSterbenz(a, bHi, bLo, c, cLo, d float64) int {
	ab := a * bHi
	cd := c * d
	if 0.5*math.Abs(ab) > math.Abs(cd) || 0.5*math.Abs(cd) > math.Abs(ab) {
		return cmpF64Ordered(ab, cd)
	}
	e1 := math.FMA(a, bHi, -ab)
	pLo1 := a * bLo
	eLo1 := math.FMA(a, bLo, -pLo1)
	e2 := math.FMA(c, d, -cd)
	pLo2 := cLo * d
	eLo2 := math.FMA(cLo, d, -pLo2)

	var exp [8]float64
	n := 0
	n = gridExpandAdd(&exp, n, ab-cd)
	n = gridExpandAdd(&exp, n, e1)
	n = gridExpandAdd(&exp, n, pLo1)
	n = gridExpandAdd(&exp, n, eLo1)
	n = gridExpandAdd(&exp, n, -e2)
	n = gridExpandAdd(&exp, n, -pLo2)
	n = gridExpandAdd(&exp, n, -eLo2)
	if n == 0 {
		return 0
	}
	return cmpF64Ordered(exp[n-1], 0)
}

// cmpExactProd compares a*(bHi+bLo) against (c+cLo)*d for finite inputs whose
// compensated sums (bHi+bLo) and (c+cLo) are finite, without intermediate
// overflow, underflow, or rounding error.
func cmpExactProd(a, bHi, bLo, c, cLo, d float64) int {
	bHi, bLo = gridTwoSum(bHi, bLo)
	c, cLo = gridTwoSum(c, cLo)
	ls := prodSignF64(a, bHi)
	rs := prodSignF64(c, d)
	if ls != rs {
		return cmpF64Ordered(float64(ls), float64(rs))
	}
	if ls == 0 {
		return 0
	}
	ab := a * bHi
	cd := c * d
	noSubnormal := isFinite64(ab) && isFinite64(cd) && math.Abs(ab) >= 0x1p-900 && math.Abs(cd) >= 0x1p-900 &&
		(bLo == 0 || math.Abs(a*bLo) >= 0x1p-900) && (cLo == 0 || math.Abs(cLo*d) >= 0x1p-900)
	if noSubnormal {
		return cmpScaledSterbenz(a, bHi, bLo, c, cLo, d)
	}
	ma, ea := math.Frexp(a)
	mb, eb := math.Frexp(bHi)
	mc, ec := math.Frexp(c)
	md, ed := math.Frexp(d)
	bLoScaled := math.Ldexp(bLo, -eb)
	cLoScaled := math.Ldexp(cLo, -ec)
	bTiny := bLo != 0 && math.Abs(bLoScaled) < 0x1p-900
	cTiny := cLo != 0 && math.Abs(cLoScaled) < 0x1p-900
	bStrip := bTiny || (cTiny && bLo != 0 && math.Abs(bLoScaled) < 0x1p-450)
	cStrip := cTiny || (bTiny && cLo != 0 && math.Abs(cLoScaled) < 0x1p-450)
	if bStrip {
		bLoScaled = 0
	}
	if cStrip {
		cLoScaled = 0
	}
	e1 := ea + eb
	e2 := ec + ed
	var hi int
	switch {
	case e1 >= e2+3:
		hi = ls
	case e2 >= e1+3:
		hi = -ls
	case e1 >= e2:
		hi = cmpScaledSterbenz(math.Ldexp(ma, e1-e2), mb, bLoScaled, mc, cLoScaled, md)
	default:
		hi = cmpScaledSterbenz(ma, mb, bLoScaled, mc, cLoScaled, math.Ldexp(md, e2-e1))
	}
	if hi != 0 || (!bStrip && !cStrip) {
		return hi
	}
	var remB, remC float64
	if bStrip {
		remB = bLo
	}
	if cStrip {
		remC = cLo
	}
	return cmpExactProd(a, remB, 0, remC, 0, d)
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

func (m explicitGridAutoFitMetrics) comparePureLength(repL, repLC float64) (int, bool) {
	totalL, totalLC := gridNeumaierAdd(m.nonRepL, m.nonRepLC, repL)
	totalL, totalLC = gridNeumaierAdd(totalL, totalLC, repLC)
	totL := totalL + totalLC
	if math.IsNaN(totL) {
		return 0, false
	}
	if !isFinite64(m.innerSize) {
		if math.IsInf(m.innerSize, 1) && !math.IsInf(totL, 1) {
			return -1, true
		}
		if math.IsInf(m.innerSize, -1) && !math.IsInf(totL, -1) {
			return 1, true
		}
		return 0, false
	}
	if !isFinite64(totL) {
		if totL > 0 {
			return 1, true
		}
		return -1, true
	}
	diff, diffC := gridNeumaierAdd(m.innerSize, 0, -m.nonRepL)
	diff, diffC = gridNeumaierAdd(diff, diffC, -m.nonRepLC)
	diff, diffC = gridNeumaierAdd(diff, diffC, -repL)
	diff, diffC = gridNeumaierAdd(diff, diffC, -repLC)
	rem := diff + diffC
	if math.IsNaN(rem) {
		return 0, false
	}
	return cmpF64Ordered(0, rem), true
}

func (m explicitGridAutoFitMetrics) compareMixed(totalL, totalLC, remPSum, remPComp float64) (int, bool) {
	totL := totalL + totalLC
	remP := remPSum + remPComp
	if math.IsNaN(totL) || math.IsNaN(remP) {
		return 0, false
	}
	if math.IsInf(m.innerSize, 1) {
		if remP == 0 {
			return cmpF64Ordered(totL, 0), true
		}
		if remP > 0 && !math.IsInf(totL, 1) {
			return -1, true
		}
		if remP < 0 && !math.IsInf(totL, -1) {
			return 1, true
		}
		return 0, false
	}
	if math.IsInf(m.innerSize, -1) {
		if remP == 0 {
			return cmpF64Ordered(totL, 0), true
		}
		if remP > 0 && !math.IsInf(totL, -1) {
			return 1, true
		}
		if remP < 0 && !math.IsInf(totL, 1) {
			return -1, true
		}
		return 0, false
	}
	if !isFinite64(totL) || !isFinite64(remP) {
		if isFinite64(totL) && m.innerSize != 0 {
			if (remP > 0) == (m.innerSize > 0) {
				return -1, true
			}
			return 1, true
		}
		if !isFinite64(totL) && isFinite64(remP) {
			if totL > 0 {
				return 1, true
			}
			return -1, true
		}
		if m.innerSize != 0 && (totL > 0) != ((remP > 0) == (m.innerSize > 0)) {
			if totL > 0 {
				return 1, true
			}
			return -1, true
		}
		return 0, false
	}
	return cmpExactProd(100, totalL, totalLC, remPSum, remPComp, m.innerSize), true
}

func (m explicitGridAutoFitMetrics) compareToContainer(r uint32) (int, bool) {
	if math.IsNaN(m.innerSize) {
		return 0, false
	}
	tracks := uint64(m.nonAutoTrackCount) + uint64(r)*uint64(m.repTrackCount)
	var gaps uint64
	if tracks > 0 {
		gaps = tracks - 1
	}
	repL, repLC := gridNeumaierAddProd(0, 0, float64(r), m.perRepL)
	repL, repLC = gridNeumaierAddProd(repL, repLC, float64(r), m.perRepLC)
	repL, repLC = gridNeumaierAddProd(repL, repLC, float64(gaps), m.gapL)

	totalP, totalPC := gridNeumaierAddProd(m.nonRepP, m.nonRepPC, float64(r), m.perRepP)
	totalP, totalPC = gridNeumaierAddProd(totalP, totalPC, float64(r), m.perRepPC)
	totalP, totalPC = gridNeumaierAddProd(totalP, totalPC, float64(gaps), m.gapP)
	if math.IsNaN(repL) || math.IsNaN(repLC) || math.IsNaN(totalP) || math.IsNaN(totalPC) {
		return 0, false
	}
	exactP := totalP + totalPC
	if math.IsNaN(exactP) {
		return 0, false
	}

	if exactP == 0 {
		return m.comparePureLength(repL, repLC)
	}

	remPSum, remPComp := gridNeumaierAdd(100, 0, -totalP)
	remPSum, remPComp = gridNeumaierAdd(remPSum, remPComp, -totalPC)
	remP := remPSum + remPComp
	if math.IsNaN(remP) {
		return 0, false
	}

	if m.nonRepL == 0 && m.nonRepLC == 0 && repL == 0 && repLC == 0 {
		// Pure percentage tracks and gaps: negate sign when innerSize < 0.
		if m.innerSize == 0 {
			return 0, true
		}
		if m.innerSize < 0 {
			return cmpF64Ordered(remP, 0), true
		}
		return cmpF64Ordered(0, remP), true
	}

	totalL, totalLC := gridNeumaierAdd(m.nonRepL, m.nonRepLC, repL)
	totalL, totalLC = gridNeumaierAdd(totalL, totalLC, repLC)
	return m.compareMixed(totalL, totalLC, remPSum, remPComp)
}

func (m explicitGridAutoFitMetrics) fits(r uint32) bool {
	c, ok := m.compareToContainer(r)
	return ok && c <= 0
}

func (m explicitGridAutoFitMetrics) reachesOrOverflows(r uint32) bool {
	c, ok := m.compareToContainer(r)
	return !ok || c >= 0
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
			metrics.nonRepL, metrics.nonRepLC = gridNeumaierAddProd(metrics.nonRepL, metrics.nonRepLC, sumL, c)
			metrics.nonRepL, metrics.nonRepLC = gridNeumaierAddProd(metrics.nonRepL, metrics.nonRepLC, sumLC, c)
			metrics.nonRepP, metrics.nonRepPC = gridNeumaierAddProd(metrics.nonRepP, metrics.nonRepPC, sumP, c)
			metrics.nonRepP, metrics.nonRepPC = gridNeumaierAddProd(metrics.nonRepP, metrics.nonRepPC, sumPC, c)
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

	gapCount := uint32(nonAutoTrackCount) + uint32(repTrackCount)
	if gapCount > 0 {
		gapCount--
	}

	if !isFinite64(innerSize) {
		stepP := (metrics.perRepP + metrics.perRepPC) + float64(repTrackCount)*gapP
		if stepP > 0 {
			firstRepP := (metrics.perRepP + metrics.perRepPC) + float64(gapCount)*gapP
			remP := 100 - (metrics.nonRepP + metrics.nonRepPC) - firstRepP
			est := min(initialAutoRepeatEstimate(strategy, remP/stepP), maxReps)
			return refineAutoRepeatCount(strategy, est, maxReps, metrics)
		}
		if strategy == autoRepeatMaxDoNotOverflow && metrics.fits(maxReps) {
			return maxReps
		}
		return refineAutoRepeatCount(strategy, 1, maxReps, metrics)
	}

	nonRepeatingUsed := resolvedParts(metrics.nonRepL, metrics.nonRepLC, metrics.nonRepP, metrics.nonRepPC, innerSize)
	perRepetitionUsed := resolvedParts(metrics.perRepL, metrics.perRepLC, metrics.perRepP, metrics.perRepPC, innerSize)
	gapSize := resolvedParts(gapL, 0, gapP, 0, innerSize)
	remaining := innerSize - nonRepeatingUsed
	firstRepUsed := perRepetitionUsed + float64(gapCount)*gapSize
	perRepTotalSpace := perRepetitionUsed + float64(repTrackCount)*gapSize

	numRepetitions := min(initialAutoRepeatEstimate(strategy, (remaining-firstRepUsed)/perRepTotalSpace), maxReps)
	if innerSize > 0 {
		if perRepTotalSpace > 0 && isFinite64(perRepTotalSpace) {
			numRepetitions = refineAutoRepeatCount(strategy, numRepetitions, maxReps, metrics)
		} else {
			hasPosStep := (metrics.perRepL+metrics.perRepLC)+float64(repTrackCount)*gapL > 0 ||
				(metrics.perRepP+metrics.perRepPC)+float64(repTrackCount)*gapP > 0
			if hasPosStep {
				numRepetitions = refineAutoRepeatCount(strategy, 1, maxReps, metrics)
			}
		}
	}
	return min(numRepetitions, maxReps)
}

func initialAutoRepeatEstimate(strategy autoRepeatStrategy, numFit float64) uint32 {
	if strategy == autoRepeatMaxDoNotOverflow {
		return satAddUint32(satFloatToUint32(math.Floor(numFit)), 1)
	}
	return satAddUint32(satFloatToUint32(math.Ceil(numFit)), 1)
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
