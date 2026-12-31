package gregorian

import "time"

const (
	// DefaultMinYear is the default lower year bound for calendar year pickers (ADR-125).
	DefaultMinYear = 1900
	// DefaultMaxYear is the default upper year bound for calendar year pickers (ADR-125).
	DefaultMaxYear = 2100
	// DefaultYearSpan is the auto-extended span when a single explicit bound lies outside 1900..2100.
	DefaultYearSpan = 100
	// EntryScanLimit bounds the fallback search for a selectable entry day near a clamped boundary.
	EntryScanLimit = 400
)

// YearBounds is an inclusive [Min, Max] year range for calendar year selectors.
type YearBounds struct {
	Min int
	Max int
}

// Len returns the number of years in b, or 0 when inverted.
func (b YearBounds) Len() int {
	return max(0, b.Max-b.Min+1)
}

// ResolveYearBounds computes the ADR-125 default year picker window.
// Pass zero for unset minYear or maxYear. Unset sides default to 1900..2100,
// shift by 100 years to avoid inversion when the opposite explicit bound lies
// outside 1900..2100, and expand to include valid entries of includedYears.
// When both minYear and maxYear are explicit, [minYear, maxYear] is returned verbatim.
func ResolveYearBounds(minYear, maxYear int, includedYears ...int) YearBounds {
	if minYear > 0 && maxYear > 0 {
		return YearBounds{Min: minYear, Max: maxYear}
	}
	lo := DefaultMinYear
	if minYear > 0 {
		lo = minYear
	} else if maxYear > 0 && maxYear < DefaultMinYear {
		lo = max(1, maxYear-DefaultYearSpan)
	}
	hi := DefaultMaxYear
	if maxYear > 0 {
		hi = maxYear
	} else if minYear > 0 && minYear > DefaultMaxYear {
		hi = min(LastDateYear, minYear+DefaultYearSpan)
	}
	for _, y := range includedYears {
		if y <= 0 {
			continue
		}
		if minYear <= 0 && y < lo && (maxYear <= 0 || y <= maxYear) {
			lo = y
		}
		if maxYear <= 0 && y > hi && (minYear <= 0 || y >= minYear) {
			hi = y
		}
	}
	return YearBounds{Min: lo, Max: hi}
}

// FitsDay reports whether dayIndex lies within 0001-01-01..9999-12-31 and
// [minDay, maxDay]. Zero leaves minDay or maxDay open.
func FitsDay(dayIndex, minDay, maxDay int) bool {
	if dayIndex < FirstEpochDay || dayIndex > LastEpochDay {
		return false
	}
	if minDay != 0 && dayIndex < minDay {
		return false
	}
	return maxDay == 0 || dayIndex <= maxDay
}

// ClampDay clamps dayIndex into [minDay, maxDay]. Zero leaves a bound open.
func ClampDay(dayIndex, minDay, maxDay int) int {
	if dayIndex == 0 {
		return 0
	}
	if minDay != 0 && dayIndex < minDay {
		return minDay
	}
	if maxDay != 0 && dayIndex > maxDay {
		return maxDay
	}
	return dayIndex
}

// EntryDay selects the initial focusable day for requestedDay. When requestedDay
// is already in bounds it is returned unchanged; otherwise the nearest selectable
// day within EntryScanLimit steps of the clamped boundary is returned.
func EntryDay(requestedDay, minDay, maxDay int, unavailable func(dayIndex int) bool) int {
	boundary := ClampDay(requestedDay, minDay, maxDay)
	if boundary == requestedDay || unavailable == nil || !FitsDay(boundary, minDay, maxDay) {
		return boundary
	}
	step := 1
	if requestedDay > boundary {
		step = -1
	}
	day := boundary
	for range EntryScanLimit {
		if !FitsDay(day, minDay, maxDay) {
			break
		}
		if !unavailable(day) {
			return day
		}
		day += step
	}
	return boundary
}

// MonthStartDay returns the epoch day of the first day of the month containing dayIndex.
func MonthStartDay(dayIndex int) int {
	y, m, _, ok := DateFromEpochDays(dayIndex)
	if !ok {
		return 0
	}
	return EpochDays(int(y), m, 1)
}

// MonthDiff returns the signed number of whole calendar months from fromDay to toDay.
func MonthDiff(fromDay, toDay int) int {
	fy, fm, _, okF := DateFromEpochDays(fromDay)
	ty, tm, _, okT := DateFromEpochDays(toDay)
	if !okF || !okT {
		return 0
	}
	return (int(ty)-int(fy))*12 + int(tm) - int(fm)
}

// ClampRangeViewMonth clamps viewMonthDay (first day of a month) so that
// visibleMonths fit within [0001-01, 9999-12] and [minDay, maxDay].
func ClampRangeViewMonth(viewMonthDay, minDay, maxDay, visibleMonths int) int {
	firstDay := FirstEpochDay
	if viewMonthDay == 0 {
		viewMonthDay = firstDay
	}
	view := MonthStartDay(viewMonthDay)
	if view == 0 {
		view = firstDay
	}
	months := max(1, visibleMonths)
	if maxDay != 0 {
		candidate := MonthStartDay(maxDay)
		if months > 1 {
			candidate = shiftMonthStart(candidate, -(months - 1))
		}
		if view > candidate {
			view = candidate
		}
	}
	if minDay != 0 {
		if minM := MonthStartDay(minDay); view < minM {
			view = minM
		}
	}
	if months > 1 {
		lastMaxStart := shiftMonthStart(EpochDays(LastDateYear, uint8(time.December), 1), -(months - 1))
		if view > lastMaxStart {
			view = lastMaxStart
		}
	}
	return view
}

func shiftMonthStart(monthDay, delta int) int {
	y, m, d, ok := DateFromEpochDays(monthDay)
	if !ok {
		return FirstEpochDay
	}
	ny, nm, nd, ok := AddMonths(y, m, d, delta)
	if !ok {
		return FirstEpochDay
	}
	return EpochDays(int(ny), nm, nd)
}

// ScanDirCache stores the furthest contiguous reach and first known blocking
// day in one direction from an anchor day (ADR-125 §3.3).
type ScanDirCache struct {
	Reached   int
	BlockedAt int
	Capped    bool
}

// ScanCache caches directional blocking boundaries for a single anchor day.
type ScanCache struct {
	Anchor    int
	OutputGen uint64
	MinDay    int
	MaxDay    int
	MaxSpan   int
	Forward   ScanDirCache
	Backward  ScanDirCache
}

// RangeRules configures ADR-125 range continuity checks and bounds.
// All day values are EpochDays indices (0 means unset / empty).
type RangeRules struct {
	MinDay             int
	MaxDay             int
	MinSpan            int
	MaxSpan            int
	AllowNonContiguous bool
	Unavailable        func(dayIndex int) bool
	UnavailableRange   func(startDay, endDay int) bool
}

// SortDays returns (lo, hi) with lo <= hi.
func SortDays(a, b int) (lo, hi int) {
	if a > b {
		return b, a
	}
	return a, b
}

func validDaySpan(startDay, endDay int) bool {
	return startDay != 0 && endDay != 0 && startDay <= endDay
}

// SpanAllowed reports whether the inclusive span [startDay, endDay] satisfies
// r.MinSpan and r.MaxSpan.
func (r RangeRules) SpanAllowed(startDay, endDay int) bool {
	if !validDaySpan(startDay, endDay) {
		return false
	}
	days := endDay - startDay + 1
	if r.MinSpan > 0 && days < r.MinSpan {
		return false
	}
	return r.MaxSpan <= 0 || days <= r.MaxSpan
}

// IsDayUnavailable checks single-day unavailability using Unavailable or
// falling back to a single-day UnavailableRange call.
func (r RangeRules) IsDayUnavailable(dayIndex int) bool {
	if r.Unavailable != nil {
		return r.Unavailable(dayIndex)
	}
	return r.UnavailableRange != nil && r.UnavailableRange(dayIndex, dayIndex)
}

// Selectable reports whether dayIndex is within bounds and available.
func (r RangeRules) Selectable(dayIndex int) bool {
	return FitsDay(dayIndex, r.MinDay, r.MaxDay) && !r.IsDayUnavailable(dayIndex)
}

// ExceedsUnboundedScanCap reports whether an inclusive span exceeds the
// 400-year (146,097-day) ADR-125 hard cap when only single-day Unavailable
// validation is configured without MaxSpan or UnavailableRange.
func (r RangeRules) ExceedsUnboundedScanCap(startDay, endDay int) bool {
	if r.AllowNonContiguous || r.MaxSpan > 0 || r.Unavailable == nil || r.UnavailableRange != nil {
		return false
	}
	if !validDaySpan(startDay, endDay) {
		return false
	}
	return endDay-startDay+1 > CycleDays
}

// AllowsRange reports whether the inclusive span [startDay, endDay] is valid
// under bounds, span limits, and continuity constraints.
func (r RangeRules) AllowsRange(startDay, endDay int) bool {
	if !r.SpanAllowed(startDay, endDay) {
		return false
	}
	if !r.Selectable(startDay) || !r.Selectable(endDay) {
		return false
	}
	if r.AllowNonContiguous {
		return true
	}
	if r.UnavailableRange != nil {
		return !r.UnavailableRange(startDay, endDay)
	}
	if r.Unavailable == nil {
		return true
	}
	if r.ExceedsUnboundedScanCap(startDay, endDay) {
		return false
	}
	for day := startDay + 1; day < endDay; day++ {
		if r.Unavailable(day) {
			return false
		}
	}
	return true
}

func (r RangeRules) cacheMatches(cache ScanCache, anchor int, outputGen uint64) bool {
	return !r.AllowNonContiguous &&
		r.UnavailableRange == nil &&
		r.Unavailable != nil &&
		cache.Anchor == anchor &&
		cache.OutputGen == outputGen &&
		cache.MinDay == r.MinDay &&
		cache.MaxDay == r.MaxDay &&
		cache.MaxSpan == r.MaxSpan
}

// BisectUnavailableRange locates the furthest contiguous day from anchor toward
// clamped (which must be in bounds and share the same direction) without
// triggering UnavailableRange. Across 0001-01-01..9999-12-31 it makes 1
// full-span check plus at most 22 bisection probes (<= 23 calls total).
func (r RangeRules) BisectUnavailableRange(anchor, clamped int) (limit int, blocked bool) {
	step := 1
	if clamped < anchor {
		step = -1
	}
	dist := (clamped - anchor) * step
	if r.MaxSpan > 0 && dist > r.MaxSpan-1 {
		searchDist := r.MaxSpan - 1
		if searchDist <= 0 {
			return clamped, false
		}
		lo, hi := SortDays(anchor, anchor+step*searchDist)
		if !r.UnavailableRange(lo, hi) {
			return clamped, false
		}
		dist = searchDist
	} else {
		lo, hi := SortDays(anchor, clamped)
		if !r.UnavailableRange(lo, hi) {
			return clamped, false
		}
	}
	lo, hi := 1, dist
	for lo < hi {
		mid := lo + (hi-lo)/2
		pLo, pHi := SortDays(anchor, anchor+step*mid)
		if r.UnavailableRange(pLo, pHi) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return anchor + step*(lo-1), true
}

// ContiguousRange resolves the furthest reachable day from anchor toward target
// without consulting or updating a boundary cache.
func (r RangeRules) ContiguousRange(anchor, target int) (limit int, blocked bool) {
	limit, blocked, _ = r.ContiguousRangeWithCache(anchor, target, ScanCache{}, 0, false)
	return limit, blocked
}

// ContiguousRangeWithCache resolves the furthest reachable day from anchor
// toward target while reusing and updating same-anchor directional boundaries.
func (r RangeRules) ContiguousRangeWithCache(
	anchor, target int,
	cache ScanCache,
	outputGen uint64,
	useCache bool,
) (limit int, blocked bool, nextCache ScanCache) {
	if anchor == 0 || target == 0 {
		return anchor, false, ScanCache{}
	}
	if !r.Selectable(anchor) {
		return anchor, true, ScanCache{}
	}
	if anchor == target {
		if !r.AllowNonContiguous && r.UnavailableRange != nil && r.UnavailableRange(anchor, anchor) {
			return anchor, true, ScanCache{}
		}
		return anchor, false, r.keepCache(cache, anchor, outputGen, useCache)
	}
	if r.AllowNonContiguous {
		if !r.Selectable(target) {
			return target, true, ScanCache{}
		}
		return target, false, ScanCache{}
	}
	clamped := ClampDay(target, r.MinDay, r.MaxDay)
	clampedOut := clamped != target
	if clamped == anchor {
		return anchor, clampedOut, r.keepCache(cache, anchor, outputGen, useCache)
	}
	if r.UnavailableRange != nil {
		lim, blk := r.BisectUnavailableRange(anchor, clamped)
		return lim, blk || clampedOut, ScanCache{}
	}
	if r.Unavailable == nil {
		return clamped, clampedOut, ScanCache{}
	}
	if !useCache {
		lim, blk, _ := r.scanContiguousDir(anchor, clamped, clampedOut, ScanDirCache{})
		return lim, blk, ScanCache{}
	}
	return r.scanContiguousCached(anchor, clamped, clampedOut, cache, outputGen)
}

func (r RangeRules) keepCache(cache ScanCache, anchor int, outputGen uint64, useCache bool) ScanCache {
	if useCache && r.cacheMatches(cache, anchor, outputGen) {
		return cache
	}
	return ScanCache{}
}

func (r RangeRules) scanContiguousCached(
	anchor, clamped int,
	clampedOut bool,
	cache ScanCache,
	outputGen uint64,
) (int, bool, ScanCache) {
	if !r.cacheMatches(cache, anchor, outputGen) {
		cache = ScanCache{
			Anchor:    anchor,
			OutputGen: outputGen,
			MinDay:    r.MinDay,
			MaxDay:    r.MaxDay,
			MaxSpan:   r.MaxSpan,
		}
	}
	step := 1
	dir := &cache.Forward
	if clamped < anchor {
		step = -1
		dir = &cache.Backward
	}
	clampedDist := (clamped - anchor) * step
	if dir.BlockedAt != 0 {
		if !r.Selectable(dir.BlockedAt) {
			if clampedDist >= (dir.BlockedAt-anchor)*step {
				return dir.Reached, true, cache
			}
			return clamped, clampedOut, cache
		}
		*dir = ScanDirCache{}
	}
	if lim, blk, hit := r.reuseReached(anchor, clamped, clampedDist, clampedOut, step, *dir); hit {
		return lim, blk, cache
	}
	lim, blk, nextDir := r.scanContiguousDir(anchor, clamped, clampedOut, *dir)
	*dir = nextDir
	return lim, blk, cache
}

func (r RangeRules) reuseReached(
	anchor, clamped, clampedDist int,
	clampedOut bool,
	step int,
	dir ScanDirCache,
) (limit int, blocked, hit bool) {
	if dir.Reached == 0 {
		return 0, false, false
	}
	reachedDist := (dir.Reached - anchor) * step
	if clampedDist <= reachedDist {
		return clamped, clampedOut, true
	}
	if dir.Capped {
		return dir.Reached, true, true
	}
	if r.MaxSpan > 0 && reachedDist >= r.MaxSpan-1 {
		return clamped, clampedOut, true
	}
	return 0, false, false
}

func (r RangeRules) scanContiguousDir(
	anchor, clamped int,
	clampedOut bool,
	dir ScanDirCache,
) (int, bool, ScanDirCache) {
	step := 1
	if clamped < anchor {
		step = -1
	}
	clampedDist := (clamped - anchor) * step
	maxSteps := clampedDist
	hasCycleCap := false
	if r.MaxSpan > 0 {
		maxSteps = min(clampedDist, r.MaxSpan-1)
	} else if clampedDist > CycleDays-1 {
		maxSteps = CycleDays - 1
		hasCycleCap = true
	}
	prev := anchor
	startStep := 1
	if dir.Reached != 0 {
		prev = dir.Reached
		startStep = (dir.Reached-anchor)*step + 1
	}
	day := prev + step
	for s := startStep; s <= maxSteps; s++ {
		if day < FirstEpochDay || day > LastEpochDay || !r.Selectable(day) {
			dir.Reached = prev
			dir.BlockedAt = day
			dir.Capped = false
			return prev, true, dir
		}
		prev = day
		day += step
	}
	dir.Reached = prev
	dir.BlockedAt = 0
	dir.Capped = hasCycleCap
	if hasCycleCap {
		return prev, true, dir
	}
	return clamped, clampedOut, dir
}
