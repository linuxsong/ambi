package ui

import (
	"fmt"

	"github.com/linuxsong/ambi/internal/layout"
)

// GridAutoFlow controls how auto-placed grid items fill rows or columns and
// whether sparse or dense packing is used.
type GridAutoFlow uint8

const (
	// GridAutoFlowRow fills rows in turn, adding implicit rows as needed (the default).
	GridAutoFlowRow GridAutoFlow = iota
	// GridAutoFlowColumn fills columns in turn, adding implicit columns as needed.
	GridAutoFlowColumn
	// GridAutoFlowRowDense fills rows and backfills earlier empty cells.
	// Backfilling can change visual order relative to keyboard and screen-reader source order.
	GridAutoFlowRowDense
	// GridAutoFlowColumnDense fills columns and backfills earlier empty cells.
	// Backfilling can change visual order relative to keyboard and screen-reader source order.
	GridAutoFlowColumnDense
)

const (
	gridPlacementInvalid int16 = -1
	gridTrackInlineCap         = 8
)

type gridTrackKind uint8

const (
	gridTrackAuto gridTrackKind = iota
	gridTrackMinContent
	gridTrackMaxContent
	gridTrackFixed
	gridTrackPercent
	gridTrackFraction
	gridTrackFitContent
	gridTrackMinMax
	gridTrackRepeatCount
	gridTrackRepeatAutoFill
	gridTrackRepeatAutoFit
	gridTrackInvalid
)

// GridTrack describes the sizing of a grid column or row track.
// The zero value is [TrackAuto]. GridTrack values are comparable.
type GridTrack struct {
	kind   gridTrackKind
	min    layout.MinTrackSizingFunction
	max    layout.MaxTrackSizingFunction
	count  uint16
	tracks layout.GridTrackSizingList
}

var (
	// TrackAuto sizes a grid track automatically to fit its content (CSS auto).
	TrackAuto = GridTrack{kind: gridTrackAuto}
	// TrackMinContent sizes a grid track to the minimum size that fits without overflow (CSS min-content).
	TrackMinContent = GridTrack{
		kind: gridTrackMinContent,
		min:  layout.MinTrackMinContentFunc(),
		max:  layout.MaxTrackMinContentFunc(),
	}
	// TrackMaxContent sizes a grid track to the ideal size of its content without wrapping (CSS max-content).
	TrackMaxContent = GridTrack{
		kind: gridTrackMaxContent,
		min:  layout.MinTrackMaxContentFunc(),
		max:  layout.MaxTrackMaxContentFunc(),
	}
)

func invalidGridTrack(msg string) GridTrack {
	return GridTrack{
		kind:   gridTrackInvalid,
		tracks: layout.InvalidGridAutoTracks(msg),
	}
}

func (t GridTrack) errMsg() string {
	if t.kind != gridTrackInvalid {
		return ""
	}
	return t.tracks.Error()
}

func (t GridTrack) isRepeat() bool {
	return t.kind == gridTrackRepeatCount || t.kind == gridTrackRepeatAutoFill || t.kind == gridTrackRepeatAutoFit
}

func (t GridTrack) sizingFunc() layout.TrackSizingFunction {
	return layout.TrackSizingFunction{Min: t.min, Max: t.max}
}

func normalizeZero(v float32) float32 {
	if v == 0 {
		return 0
	}
	return v
}

// TrackFixed returns a fixed-size grid track in logical pixels.
// Negative, NaN, or infinite values report a frame build error.
func TrackFixed(px float32) GridTrack {
	if !finite(px) || px < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackFixed(%v): length must be finite and >= 0", px))
	}
	px = normalizeZero(px)
	return GridTrack{
		kind: gridTrackFixed,
		min:  layout.MinTrackLengthFunc(px),
		max:  layout.MaxTrackLengthFunc(px),
	}
}

// TrackPercent returns a percentage-sized grid track (0..100, like WidthPercent).
// Negative, NaN, or infinite values report a frame build error.
func TrackPercent(p float32) GridTrack {
	if !finite(p) || p < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackPercent(%v): percentage must be finite and >= 0", p))
	}
	frac := normalizeZero(p / 100)
	return GridTrack{
		kind: gridTrackPercent,
		min:  layout.MinTrackPercentFunc(frac),
		max:  layout.MaxTrackPercentFunc(frac),
	}
}

// TrackFraction returns a flexible grid track (CSS fr, equivalent to minmax(auto, f)).
// Its minimum size is automatic so it does not shrink below its content; use
// GridColumnCount or TrackMinMax(TrackFixed(0), TrackFraction(f)) for equal tracks
// independent of content size. Negative, NaN, or infinite values report a frame build error.
func TrackFraction(f float32) GridTrack {
	if !finite(f) || f < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackFraction(%v): fraction must be finite and >= 0", f))
	}
	f = normalizeZero(f)
	return GridTrack{
		kind: gridTrackFraction,
		min:  layout.MinTrackAutoFunc(),
		max:  layout.MaxTrackFlexFunc(f),
	}
}

// TrackFitContent returns a grid track clamped to at most px logical pixels (CSS fit-content(px)).
// Negative, NaN, or infinite values report a frame build error.
func TrackFitContent(px float32) GridTrack {
	if !finite(px) || px < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackFitContent(%v): limit must be finite and >= 0", px))
	}
	px = normalizeZero(px)
	return GridTrack{
		kind: gridTrackFitContent,
		min:  layout.MinTrackAutoFunc(),
		max:  layout.MaxTrackFitContentLengthFunc(px),
	}
}

// TrackMinMax returns a grid track with minimum and maximum sizing bounds (CSS minmax(min, max)).
// min accepts TrackAuto, TrackMinContent, TrackMaxContent, TrackFixed, or TrackPercent.
// max additionally accepts TrackFraction. Nested TrackMinMax, TrackFitContent, TrackRepeat*,
// invalid bounds, or same-unit bounds with min > max report a frame build error.
func TrackMinMax(min, max GridTrack) GridTrack {
	if min.kind == gridTrackInvalid {
		return invalidGridTrack("TrackMinMax min: " + min.errMsg())
	}
	if max.kind == gridTrackInvalid {
		return invalidGridTrack("TrackMinMax max: " + max.errMsg())
	}

	var minFn layout.MinTrackSizingFunction
	switch min.kind {
	case gridTrackAuto:
		minFn = layout.MinTrackAutoFunc()
	case gridTrackMinContent:
		minFn = layout.MinTrackMinContentFunc()
	case gridTrackMaxContent:
		minFn = layout.MinTrackMaxContentFunc()
	case gridTrackFixed, gridTrackPercent:
		minFn = min.min
	case gridTrackFraction:
		return invalidGridTrack("TrackMinMax: min cannot be TrackFraction")
	case gridTrackFitContent:
		return invalidGridTrack("TrackMinMax: min cannot be TrackFitContent")
	case gridTrackMinMax:
		return invalidGridTrack("TrackMinMax: nested TrackMinMax is not allowed")
	case gridTrackRepeatCount, gridTrackRepeatAutoFill, gridTrackRepeatAutoFit:
		return invalidGridTrack("TrackMinMax: min cannot be a TrackRepeat")
	default:
		return invalidGridTrack(fmt.Sprintf("TrackMinMax: invalid min track kind %d", min.kind))
	}

	var maxFn layout.MaxTrackSizingFunction
	switch max.kind {
	case gridTrackAuto:
		maxFn = layout.MaxTrackAutoFunc()
	case gridTrackMinContent:
		maxFn = layout.MaxTrackMinContentFunc()
	case gridTrackMaxContent:
		maxFn = layout.MaxTrackMaxContentFunc()
	case gridTrackFixed, gridTrackPercent, gridTrackFraction:
		maxFn = max.max
	case gridTrackFitContent:
		return invalidGridTrack("TrackMinMax: max cannot be TrackFitContent")
	case gridTrackMinMax:
		return invalidGridTrack("TrackMinMax: nested TrackMinMax is not allowed")
	case gridTrackRepeatCount, gridTrackRepeatAutoFill, gridTrackRepeatAutoFit:
		return invalidGridTrack("TrackMinMax: max cannot be a TrackRepeat")
	default:
		return invalidGridTrack(fmt.Sprintf("TrackMinMax: invalid max track kind %d", max.kind))
	}

	if min.kind == gridTrackFixed && max.kind == gridTrackFixed && minFn.Value > maxFn.Value {
		return invalidGridTrack(fmt.Sprintf("TrackMinMax: fixed min (%v) exceeds max (%v)", minFn.Value, maxFn.Value))
	}
	if min.kind == gridTrackPercent && max.kind == gridTrackPercent && minFn.Value > maxFn.Value {
		return invalidGridTrack(fmt.Sprintf("TrackMinMax: percent min (%v%%) exceeds max (%v%%)", minFn.Value*100, maxFn.Value*100))
	}

	return GridTrack{
		kind: gridTrackMinMax,
		min:  minFn,
		max:  maxFn,
	}
}

// TrackRepeat repeats tracks a fixed number of times (CSS repeat(count, tracks...)).
// count must be at least 1, tracks must be non-empty without nested repeats, and the
// expanded track count must not exceed 10000; violations report a frame build error.
func TrackRepeat(count int, tracks ...GridTrack) GridTrack {
	if count <= 0 {
		return invalidGridTrack(fmt.Sprintf("TrackRepeat(%d): count must be >= 1", count))
	}
	if len(tracks) == 0 {
		return invalidGridTrack("TrackRepeat: must contain at least one track")
	}
	if count > layout.MaxGridTracks || len(tracks) > layout.MaxGridTracks || int64(count)*int64(len(tracks)) > int64(layout.MaxGridTracks) {
		return invalidGridTrack(fmt.Sprintf("TrackRepeat: expanded track count exceeds maximum (%d)", layout.MaxGridTracks))
	}
	list, errMsg := encodeRepeatTracks("TrackRepeat", tracks, false)
	if errMsg != "" {
		return invalidGridTrack(errMsg)
	}
	return GridTrack{
		kind:   gridTrackRepeatCount,
		count:  uint16(count),
		tracks: list,
	}
}

// TrackRepeatAutoFill repeats tracks to fill the container along the axis (CSS repeat(auto-fill, ...)).
// Empty tracks, nested repeats, or tracks without a fixed or percentage size component
// report a frame build error.
func TrackRepeatAutoFill(tracks ...GridTrack) GridTrack {
	return makeAutoRepeatTrack(gridTrackRepeatAutoFill, "TrackRepeatAutoFill", tracks)
}

// TrackRepeatAutoFit repeats tracks to fit the container and collapses empty tracks (CSS repeat(auto-fit, ...)).
// Empty tracks, nested repeats, or tracks without a fixed or percentage size component
// report a frame build error.
func TrackRepeatAutoFit(tracks ...GridTrack) GridTrack {
	return makeAutoRepeatTrack(gridTrackRepeatAutoFit, "TrackRepeatAutoFit", tracks)
}

func makeAutoRepeatTrack(kind gridTrackKind, name string, tracks []GridTrack) GridTrack {
	if len(tracks) == 0 {
		return invalidGridTrack(name + ": must contain at least one track")
	}
	if len(tracks) > layout.MaxGridTracks {
		return invalidGridTrack(fmt.Sprintf("%s: track count exceeds maximum (%d)", name, layout.MaxGridTracks))
	}
	list, errMsg := encodeRepeatTracks(name, tracks, true)
	if errMsg != "" {
		return invalidGridTrack(errMsg)
	}
	return GridTrack{
		kind:   kind,
		tracks: list,
	}
}

func trackSizingHasFixedComponent(fn layout.TrackSizingFunction) bool {
	minFixed := fn.Min.Kind == layout.MinTrackLength || fn.Min.Kind == layout.MinTrackPercent
	maxFixed := fn.Max.Kind == layout.MaxTrackLength || fn.Max.Kind == layout.MaxTrackPercent
	return minFixed || maxFixed
}

func encodeRepeatTracks(name string, tracks []GridTrack, requireFixed bool) (layout.GridTrackSizingList, string) {
	var stack [gridTrackInlineCap]layout.TrackSizingFunction
	var encoded []layout.TrackSizingFunction
	if len(tracks) <= gridTrackInlineCap {
		encoded = stack[:0]
	} else {
		encoded = make([]layout.TrackSizingFunction, 0, len(tracks))
	}
	for i, tr := range tracks {
		if tr.kind == gridTrackInvalid {
			return layout.GridTrackSizingList{}, fmt.Sprintf("%s: track[%d]: %s", name, i, tr.errMsg())
		}
		if tr.isRepeat() {
			return layout.GridTrackSizingList{}, fmt.Sprintf("%s: nested repeat is not allowed at track[%d]", name, i)
		}
		fn := tr.sizingFunc()
		if requireFixed && !trackSizingHasFixedComponent(fn) {
			return layout.GridTrackSizingList{}, fmt.Sprintf("%s: track[%d] must have a fixed or percentage size component", name, i)
		}
		encoded = append(encoded, fn)
	}
	return layout.NewGridAutoTracks(encoded...), ""
}

func buildGridTemplateTracks(axisName string, tracks []GridTrack) layout.GridTemplateTrackList {
	if len(tracks) == 0 {
		return layout.GridTemplateTrackList{}
	}
	autoRepeatCount := 0
	hasNonFixedTrack := false
	var nonAutoCount int64
	var autoMinCount int64
	totalRepeatSubs := 0

	for i, tr := range tracks {
		if tr.kind == gridTrackInvalid {
			return layout.InvalidGridTemplateTracks(fmt.Sprintf("%s: track[%d]: %s", axisName, i, tr.errMsg()))
		}
		switch tr.kind {
		case gridTrackRepeatCount:
			subLen := tr.tracks.Len()
			totalRepeatSubs += subLen
			nonAutoCount += int64(tr.count) * int64(subLen)
			for j := range subLen {
				if !trackSizingHasFixedComponent(tr.tracks.At(j)) {
					hasNonFixedTrack = true
				}
			}
		case gridTrackRepeatAutoFill, gridTrackRepeatAutoFit:
			autoRepeatCount++
			subLen := tr.tracks.Len()
			totalRepeatSubs += subLen
			autoMinCount += int64(subLen)
			for j := range subLen {
				if !trackSizingHasFixedComponent(tr.tracks.At(j)) {
					hasNonFixedTrack = true
				}
			}
		default:
			nonAutoCount++
			if !trackSizingHasFixedComponent(tr.sizingFunc()) {
				hasNonFixedTrack = true
			}
		}
	}

	if autoRepeatCount > 1 {
		return layout.InvalidGridTemplateTracks(axisName + ": at most one TrackRepeatAutoFill/TrackRepeatAutoFit is allowed per axis")
	}
	if autoRepeatCount == 1 && hasNonFixedTrack {
		return layout.InvalidGridTemplateTracks(axisName + ": auto-repeat cannot be combined with tracks lacking a fixed or percentage size component")
	}
	if nonAutoCount > int64(layout.MaxGridTracks) || nonAutoCount+autoMinCount > int64(layout.MaxGridTracks) {
		return layout.InvalidGridTemplateTracks(fmt.Sprintf("%s: total explicit track count exceeds maximum (%d)", axisName, layout.MaxGridTracks))
	}

	var compStack [gridTrackInlineCap]layout.GridTemplateComponent
	var comps []layout.GridTemplateComponent
	if len(tracks) <= gridTrackInlineCap {
		comps = compStack[:0]
	} else {
		comps = make([]layout.GridTemplateComponent, 0, len(tracks))
	}

	var subStack [gridTrackInlineCap]layout.TrackSizingFunction
	var subBuf []layout.TrackSizingFunction
	if totalRepeatSubs <= gridTrackInlineCap {
		subBuf = subStack[:0]
	} else {
		subBuf = make([]layout.TrackSizingFunction, 0, totalRepeatSubs)
	}

	for _, tr := range tracks {
		if !tr.isRepeat() {
			comps = append(comps, layout.GridTemplateSingle(tr.sizingFunc()))
			continue
		}
		start := len(subBuf)
		subLen := tr.tracks.Len()
		for j := range subLen {
			subBuf = append(subBuf, tr.tracks.At(j))
		}
		subSlice := subBuf[start : start+subLen]
		var rep layout.GridTrackRepetition
		switch tr.kind {
		case gridTrackRepeatCount:
			rep = layout.RepeatCount(tr.count)
		case gridTrackRepeatAutoFill:
			rep = layout.RepeatAutoFill()
		case gridTrackRepeatAutoFit:
			rep = layout.RepeatAutoFit()
		}
		comps = append(comps, layout.GridTemplateRepeat(rep, subSlice...))
	}
	return layout.NewGridTemplateTracks(comps...)
}

func buildGridColumnCount(n int) layout.GridTemplateTrackList {
	if n <= 0 {
		return layout.InvalidGridTemplateTracks(fmt.Sprintf("GridColumnCount(%d): count must be >= 1", n))
	}
	if n > layout.MaxGridTracks {
		return layout.InvalidGridTemplateTracks(fmt.Sprintf("GridColumnCount(%d): count exceeds maximum (%d)", n, layout.MaxGridTracks))
	}
	return layout.NewGridTemplateTracks(
		layout.GridTemplateRepeat(
			layout.RepeatCount(uint16(n)),
			layout.TrackMinMax(layout.MinTrackLengthFunc(0), layout.MaxTrackFlexFunc(1)),
		),
	)
}

func buildGridAutoTrack(axisName string, track GridTrack) layout.GridTrackSizingList {
	if track.kind == gridTrackInvalid {
		return layout.InvalidGridAutoTracks(axisName + ": " + track.errMsg())
	}
	if track.isRepeat() {
		return layout.InvalidGridAutoTracks(axisName + ": TrackRepeat is not allowed for implicit auto tracks")
	}
	if track == TrackAuto {
		return layout.GridTrackSizingList{}
	}
	return layout.NewGridAutoTracks(track.sizingFunc())
}

// encodeGridLine encodes a 0-based grid line index into 1-based storage:
// 0 means Auto, index+1 means 0-based index, and gridPlacementInvalid (-1)
// marks out-of-range input (< 0 or >= MaxGridTracks) for frame validation.
func encodeGridLine(index int) int16 {
	if index < 0 || index >= layout.MaxGridTracks {
		return gridPlacementInvalid
	}
	return int16(index + 1)
}

// encodeGridSpan encodes a positive track span (1..MaxGridTracks); 0 means unset,
// and gridPlacementInvalid (-1) marks invalid input (<= 0 or > MaxGridTracks).
func encodeGridSpan(n int) int16 {
	if n <= 0 || n > layout.MaxGridTracks {
		return gridPlacementInvalid
	}
	return int16(n)
}

// validateGridStyle reports any invalid grid declaration on n as a build error.
func (b *builder) validateGridStyle(n *node) {
	lv := n.style.layoutRareValues()
	if msg := lv.gridColumns.Error(); msg != "" {
		b.errorf("%s: %s", describeNode(n), msg)
	}
	if msg := lv.gridRows.Error(); msg != "" {
		b.errorf("%s: %s", describeNode(n), msg)
	}
	if msg := lv.gridAutoRows.Error(); msg != "" {
		b.errorf("%s: %s", describeNode(n), msg)
	}
	if msg := lv.gridAutoColumns.Error(); msg != "" {
		b.errorf("%s: %s", describeNode(n), msg)
	}
	if lv.gridColumn < 0 {
		b.errorf("%s: GridColumn index must be in 0..%d", describeNode(n), layout.MaxGridTracks-1)
	}
	if lv.gridRow < 0 {
		b.errorf("%s: GridRow index must be in 0..%d", describeNode(n), layout.MaxGridTracks-1)
	}
	if lv.gridColumnSpan < 0 {
		b.errorf("%s: GridColumnSpan must be in 1..%d", describeNode(n), layout.MaxGridTracks)
	}
	if lv.gridRowSpan < 0 {
		b.errorf("%s: GridRowSpan must be in 1..%d", describeNode(n), layout.MaxGridTracks)
	}
	if lv.gridAutoFlow > GridAutoFlowColumnDense {
		b.errorf("%s: invalid GridAutoFlow %d", describeNode(n), lv.gridAutoFlow)
	}
}
