package core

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
	GridAutoFlowRowDense
	// GridAutoFlowColumnDense fills columns and backfills earlier empty cells.
	GridAutoFlowColumnDense
)

const gridPlacementInvalid int16 = -1

const gridTrackInlineCap = 8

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
// The zero value is TrackAuto. GridTrack values are comparable.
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
	// TrackMinContent sizes a grid track to the minimum size fitting without overflow.
	TrackMinContent = GridTrack{
		kind: gridTrackMinContent,
		min:  layout.MinTrackMinContentFunc(),
		max:  layout.MaxTrackMinContentFunc(),
	}
	// TrackMaxContent sizes a grid track to the ideal size of its content without wrapping.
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

func normFiniteZero(v float32) float32 {
	if !isFinite(v) || v == 0 {
		return 0
	}
	return v
}

// TrackFixed returns a fixed-size grid track in logical pixels.
func TrackFixed(pixels float32) GridTrack {
	if !isFinite(pixels) || pixels < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackFixed(%v): length must be finite and >= 0", pixels))
	}
	pixels = normFiniteZero(pixels)
	return GridTrack{
		kind: gridTrackFixed,
		min:  layout.MinTrackLengthFunc(pixels),
		max:  layout.MaxTrackLengthFunc(pixels),
	}
}

// TrackPercent returns a percentage-sized grid track (0..100).
func TrackPercent(percentValue float32) GridTrack {
	if !isFinite(percentValue) || percentValue < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackPercent(%v): percentage must be finite and >= 0", percentValue))
	}
	frac := normFiniteZero(percentValue / 100)
	return GridTrack{
		kind: gridTrackPercent,
		min:  layout.MinTrackPercentFunc(frac),
		max:  layout.MaxTrackPercentFunc(frac),
	}
}

// TrackFraction returns a flexible grid track (CSS fr, equivalent to minmax(auto, fraction)).
func TrackFraction(fraction float32) GridTrack {
	if !isFinite(fraction) || fraction < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackFraction(%v): fraction must be finite and >= 0", fraction))
	}
	fraction = normFiniteZero(fraction)
	return GridTrack{
		kind: gridTrackFraction,
		min:  layout.MinTrackAutoFunc(),
		max:  layout.MaxTrackFlexFunc(fraction),
	}
}

// TrackFitContent returns a grid track clamped to at most pixels logical pixels.
func TrackFitContent(pixels float32) GridTrack {
	if !isFinite(pixels) || pixels < 0 {
		return invalidGridTrack(fmt.Sprintf("TrackFitContent(%v): limit must be finite and >= 0", pixels))
	}
	pixels = normFiniteZero(pixels)
	return GridTrack{
		kind: gridTrackFitContent,
		min:  layout.MinTrackAutoFunc(),
		max:  layout.MaxTrackFitContentLengthFunc(pixels),
	}
}

// TrackMinMax returns a grid track with minimum and maximum sizing bounds (CSS minmax).
func TrackMinMax(minTrack, maxTrack GridTrack) GridTrack {
	if minTrack.kind == gridTrackInvalid {
		return invalidGridTrack("TrackMinMax min: " + minTrack.errMsg())
	}
	if maxTrack.kind == gridTrackInvalid {
		return invalidGridTrack("TrackMinMax max: " + maxTrack.errMsg())
	}

	minFn, errMsg := resolveMinTrackBound(minTrack)
	if errMsg != "" {
		return invalidGridTrack(errMsg)
	}
	maxFn, errMsg := resolveMaxTrackBound(maxTrack)
	if errMsg != "" {
		return invalidGridTrack(errMsg)
	}
	if minTrack.kind == gridTrackFixed && maxTrack.kind == gridTrackFixed && minFn.Value > maxFn.Value {
		return invalidGridTrack(fmt.Sprintf("TrackMinMax: fixed min (%v) exceeds max (%v)", minFn.Value, maxFn.Value))
	}
	if minTrack.kind == gridTrackPercent && maxTrack.kind == gridTrackPercent && minFn.Value > maxFn.Value {
		return invalidGridTrack(fmt.Sprintf("TrackMinMax: percent min (%v%%) exceeds max (%v%%)", minFn.Value*100, maxFn.Value*100))
	}
	return GridTrack{kind: gridTrackMinMax, min: minFn, max: maxFn}
}

func resolveMinTrackBound(t GridTrack) (layout.MinTrackSizingFunction, string) {
	switch t.kind {
	case gridTrackAuto:
		return layout.MinTrackAutoFunc(), ""
	case gridTrackMinContent:
		return layout.MinTrackMinContentFunc(), ""
	case gridTrackMaxContent:
		return layout.MinTrackMaxContentFunc(), ""
	case gridTrackFixed, gridTrackPercent:
		return t.min, ""
	case gridTrackFraction:
		return layout.MinTrackSizingFunction{}, "TrackMinMax: min cannot be TrackFraction"
	case gridTrackFitContent:
		return layout.MinTrackSizingFunction{}, "TrackMinMax: min cannot be TrackFitContent"
	case gridTrackMinMax:
		return layout.MinTrackSizingFunction{}, "TrackMinMax: nested TrackMinMax is not allowed"
	case gridTrackRepeatCount, gridTrackRepeatAutoFill, gridTrackRepeatAutoFit:
		return layout.MinTrackSizingFunction{}, "TrackMinMax: min cannot be a TrackRepeat"
	default:
		return layout.MinTrackSizingFunction{}, fmt.Sprintf("TrackMinMax: invalid min track kind %d", t.kind)
	}
}

func resolveMaxTrackBound(t GridTrack) (layout.MaxTrackSizingFunction, string) {
	switch t.kind {
	case gridTrackAuto:
		return layout.MaxTrackAutoFunc(), ""
	case gridTrackMinContent:
		return layout.MaxTrackMinContentFunc(), ""
	case gridTrackMaxContent:
		return layout.MaxTrackMaxContentFunc(), ""
	case gridTrackFixed, gridTrackPercent, gridTrackFraction:
		return t.max, ""
	case gridTrackFitContent:
		return layout.MaxTrackSizingFunction{}, "TrackMinMax: max cannot be TrackFitContent"
	case gridTrackMinMax:
		return layout.MaxTrackSizingFunction{}, "TrackMinMax: nested TrackMinMax is not allowed"
	case gridTrackRepeatCount, gridTrackRepeatAutoFill, gridTrackRepeatAutoFit:
		return layout.MaxTrackSizingFunction{}, "TrackMinMax: max cannot be a TrackRepeat"
	default:
		return layout.MaxTrackSizingFunction{}, fmt.Sprintf("TrackMinMax: invalid max track kind %d", t.kind)
	}
}

// TrackRepeat repeats tracks a fixed number of times (CSS repeat(count, tracks...)).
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
func TrackRepeatAutoFill(tracks ...GridTrack) GridTrack {
	return makeAutoRepeatTrack(gridTrackRepeatAutoFill, "TrackRepeatAutoFill", tracks)
}

// TrackRepeatAutoFit repeats tracks to fit the container and collapses empty tracks (CSS repeat(auto-fit, ...)).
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

type gridTrackSummary struct {
	nonAutoCount     int64
	autoMinCount     int64
	autoRepeatCount  int
	totalRepeatSubs  int
	hasNonFixedTrack bool
	errMsg           string
}

func inspectGridTemplateTracks(axisName string, tracks []GridTrack) gridTrackSummary {
	var s gridTrackSummary
	for i, tr := range tracks {
		if tr.kind == gridTrackInvalid {
			s.errMsg = fmt.Sprintf("%s: track[%d]: %s", axisName, i, tr.errMsg())
			return s
		}
		switch tr.kind {
		case gridTrackRepeatCount:
			s.nonAutoCount += int64(tr.count) * int64(tr.tracks.Len())
			s.totalRepeatSubs += tr.tracks.Len()
			if repeatHasNonFixed(tr.tracks) {
				s.hasNonFixedTrack = true
			}
		case gridTrackRepeatAutoFill, gridTrackRepeatAutoFit:
			s.autoRepeatCount++
			s.autoMinCount += int64(tr.tracks.Len())
			s.totalRepeatSubs += tr.tracks.Len()
			if repeatHasNonFixed(tr.tracks) {
				s.hasNonFixedTrack = true
			}
		default:
			s.nonAutoCount++
			if !trackSizingHasFixedComponent(tr.sizingFunc()) {
				s.hasNonFixedTrack = true
			}
		}
	}
	if s.autoRepeatCount > 1 {
		s.errMsg = axisName + ": at most one TrackRepeatAutoFill/TrackRepeatAutoFit is allowed per axis"
	} else if s.autoRepeatCount == 1 && s.hasNonFixedTrack {
		s.errMsg = axisName + ": auto-repeat cannot be combined with tracks lacking a fixed or percentage size component"
	} else if s.nonAutoCount > int64(layout.MaxGridTracks) || s.nonAutoCount+s.autoMinCount > int64(layout.MaxGridTracks) {
		s.errMsg = fmt.Sprintf("%s: total explicit track count exceeds maximum (%d)", axisName, layout.MaxGridTracks)
	}
	return s
}

func repeatHasNonFixed(list layout.GridTrackSizingList) bool {
	for j := range list.Len() {
		if !trackSizingHasFixedComponent(list.At(j)) {
			return true
		}
	}
	return false
}

func buildGridTemplateTracks(axisName string, tracks []GridTrack) layout.GridTemplateTrackList {
	if len(tracks) == 0 {
		return layout.GridTemplateTrackList{}
	}
	summary := inspectGridTemplateTracks(axisName, tracks)
	if summary.errMsg != "" {
		return layout.InvalidGridTemplateTracks(summary.errMsg)
	}

	var compStack [gridTrackInlineCap]layout.GridTemplateComponent
	comps := compStack[:0]
	if len(tracks) > gridTrackInlineCap {
		comps = make([]layout.GridTemplateComponent, 0, len(tracks))
	}

	var subStack [gridTrackInlineCap]layout.TrackSizingFunction
	subBuf := subStack[:0]
	if summary.totalRepeatSubs > gridTrackInlineCap {
		subBuf = make([]layout.TrackSizingFunction, 0, summary.totalRepeatSubs)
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
		default:
			rep = layout.RepeatCount(tr.count)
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

func encodeGridLine(index int) int16 {
	if index < 0 || index >= layout.MaxGridTracks {
		return gridPlacementInvalid
	}
	return int16(index + 1)
}

func encodeGridSpan(n int) int16 {
	if n <= 0 || n > layout.MaxGridTracks {
		return gridPlacementInvalid
	}
	return int16(n)
}
