// Ported from Taffy (MIT), commit 0064bd5, src/style/grid.rs.

package layout

import (
	"encoding/binary"
	"fmt"
	"math"
	"unique"
)

// MaxGridTracks is the CSS Grid overlarge-grid track limit enforced by the
// layout engine (https://www.w3.org/TR/css-grid-1/#overlarge-grids).
const MaxGridTracks = int(maxGridTracks)

// GridAutoFlow controls whether auto-placed grid items fill rows or columns
// and whether the sparse or dense packing algorithm is used.
type GridAutoFlow uint8

const (
	// GridAutoFlowRow fills each row in turn, adding rows as needed (the default).
	GridAutoFlowRow GridAutoFlow = iota
	// GridAutoFlowColumn fills each column in turn, adding columns as needed.
	GridAutoFlowColumn
	// GridAutoFlowRowDense fills each row and backfills earlier gaps.
	GridAutoFlowRowDense
	// GridAutoFlowColumnDense fills each column and backfills earlier gaps.
	GridAutoFlowColumnDense
)

func (f GridAutoFlow) valid() bool { return f <= GridAutoFlowColumnDense }

func (f GridAutoFlow) isDense() bool {
	return f == GridAutoFlowRowDense || f == GridAutoFlowColumnDense
}

func (f GridAutoFlow) primaryAxis() absoluteAxis {
	if f == GridAutoFlowColumn || f == GridAutoFlowColumnDense {
		return absoluteAxisVertical
	}
	return absoluteAxisHorizontal
}

// GridPlacementKind is the kind of a [GridPlacement].
type GridPlacementKind uint8

const (
	// GridPlacementKindAuto places the edge via auto-placement (the zero value).
	GridPlacementKindAuto GridPlacementKind = iota
	// GridPlacementKindLine places the edge at a CSS 1-based (or negative) grid line.
	GridPlacementKindLine
	// GridPlacementKindSpan spans a positive number of grid tracks.
	GridPlacementKindSpan
)

// GridPlacement specifies one edge (start or end) of a grid item's row or
// column placement. The zero value is auto.
type GridPlacement struct {
	Kind GridPlacementKind
	Line int16
	Span uint16
}

// GridPlacementAuto returns an automatic grid placement.
func GridPlacementAuto() GridPlacement { return GridPlacement{Kind: GridPlacementKindAuto} }

// GridPlacementLine returns a grid line placement (1-based positive or negative;
// 0 is invalid).
func GridPlacementLine(line int16) GridPlacement {
	return GridPlacement{Kind: GridPlacementKindLine, Line: line}
}

// GridPlacementSpan returns a grid span placement (must be at least 1).
func GridPlacementSpan(span uint16) GridPlacement {
	return GridPlacement{Kind: GridPlacementKindSpan, Span: span}
}

func (p GridPlacement) validate(name string) error {
	switch p.Kind {
	case GridPlacementKindAuto:
		return nil
	case GridPlacementKindLine:
		if p.Line == 0 {
			return fmt.Errorf("%s: grid line 0 is invalid", name)
		}
		return nil
	case GridPlacementKindSpan:
		if p.Span == 0 {
			return fmt.Errorf("%s: grid span must be at least 1", name)
		}
		return nil
	default:
		return fmt.Errorf("%s: invalid GridPlacement kind %d", name, p.Kind)
	}
}

// MinTrackKind is the kind of a [MinTrackSizingFunction].
type MinTrackKind uint8

const (
	MinTrackAuto MinTrackKind = iota
	MinTrackMinContent
	MinTrackMaxContent
	MinTrackLength
	MinTrackPercent
)

// MinTrackSizingFunction is the minimum sizing function of a grid track. The
// zero value is auto.
type MinTrackSizingFunction struct {
	Kind  MinTrackKind
	Value float32
}

// MinTrackAutoFunc returns the `auto` min track sizing function.
func MinTrackAutoFunc() MinTrackSizingFunction { return MinTrackSizingFunction{Kind: MinTrackAuto} }

// MinTrackMinContentFunc returns the `min-content` min track sizing function.
func MinTrackMinContentFunc() MinTrackSizingFunction {
	return MinTrackSizingFunction{Kind: MinTrackMinContent}
}

// MinTrackMaxContentFunc returns the `max-content` min track sizing function.
func MinTrackMaxContentFunc() MinTrackSizingFunction {
	return MinTrackSizingFunction{Kind: MinTrackMaxContent}
}

// MinTrackLengthFunc returns a fixed-length min track sizing function in logical pixels.
func MinTrackLengthFunc(px float32) MinTrackSizingFunction {
	return MinTrackSizingFunction{Kind: MinTrackLength, Value: px}
}

// MinTrackPercentFunc returns a percentage min track sizing function (50 means 50%).
func MinTrackPercentFunc(pct float32) MinTrackSizingFunction {
	return MinTrackSizingFunction{Kind: MinTrackPercent, Value: pct}
}

func (m MinTrackSizingFunction) validate(name string) error {
	switch m.Kind {
	case MinTrackAuto, MinTrackMinContent, MinTrackMaxContent:
		return nil
	case MinTrackLength, MinTrackPercent:
		v := float64(m.Value)
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("%s: value must be finite and non-negative (got %v)", name, m.Value)
		}
		return nil
	default:
		return fmt.Errorf("%s: invalid MinTrackKind %d", name, m.Kind)
	}
}

func (m MinTrackSizingFunction) isAuto() bool       { return m.Kind == MinTrackAuto }
func (m MinTrackSizingFunction) isMaxContent() bool { return m.Kind == MinTrackMaxContent }
func (m MinTrackSizingFunction) isMinOrMaxContent() bool {
	return m.Kind == MinTrackMinContent || m.Kind == MinTrackMaxContent
}
func (m MinTrackSizingFunction) isIntrinsic() bool {
	return m.Kind == MinTrackAuto || m.Kind == MinTrackMinContent || m.Kind == MinTrackMaxContent
}
func (m MinTrackSizingFunction) usesPercentage() bool { return m.Kind == MinTrackPercent }
func (m MinTrackSizingFunction) isLengthOrPercent() bool {
	return m.Kind == MinTrackLength || m.Kind == MinTrackPercent
}
func (m MinTrackSizingFunction) behavesAsAuto(parentSize optF64) bool {
	return m.Kind == MinTrackAuto || (parentSize.isNone() && m.Kind == MinTrackPercent)
}
func (m MinTrackSizingFunction) definiteValue(parentSize optF64, effScale float64) optF64 {
	switch m.Kind {
	case MinTrackLength:
		return some(float64(m.Value) * effScale)
	case MinTrackPercent:
		if parentSize.isSome() {
			if m.Value == 100 {
				return parentSize
			}
			return some((float64(parentSize) * float64(m.Value)) / 100)
		}
	}
	return none
}

// MaxTrackKind is the kind of a [MaxTrackSizingFunction].
type MaxTrackKind uint8

const (
	MaxTrackAuto MaxTrackKind = iota
	MaxTrackMinContent
	MaxTrackMaxContent
	MaxTrackLength
	MaxTrackPercent
	MaxTrackFlex
	MaxTrackFitContentLength
	MaxTrackFitContentPercent
)

// MaxTrackSizingFunction is the maximum sizing function of a grid track. The
// zero value is auto.
type MaxTrackSizingFunction struct {
	Kind  MaxTrackKind
	Value float32
}

// MaxTrackAutoFunc returns the `auto` max track sizing function.
func MaxTrackAutoFunc() MaxTrackSizingFunction { return MaxTrackSizingFunction{Kind: MaxTrackAuto} }

// MaxTrackMinContentFunc returns the `min-content` max track sizing function.
func MaxTrackMinContentFunc() MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackMinContent}
}

// MaxTrackMaxContentFunc returns the `max-content` max track sizing function.
func MaxTrackMaxContentFunc() MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackMaxContent}
}

// MaxTrackLengthFunc returns a fixed-length max track sizing function in logical pixels.
func MaxTrackLengthFunc(px float32) MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackLength, Value: px}
}

// MaxTrackPercentFunc returns a percentage max track sizing function (50 means 50%).
func MaxTrackPercentFunc(pct float32) MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackPercent, Value: pct}
}

// MaxTrackFlexFunc returns a flexible (`fr`) max track sizing function.
func MaxTrackFlexFunc(fr float32) MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackFlex, Value: fr}
}

// MaxTrackFitContentLengthFunc returns a `fit-content(<length>)` max track sizing function.
func MaxTrackFitContentLengthFunc(px float32) MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackFitContentLength, Value: px}
}

// MaxTrackFitContentPercentFunc returns a `fit-content(<percentage>)` max track sizing function (50 means 50%).
func MaxTrackFitContentPercentFunc(pct float32) MaxTrackSizingFunction {
	return MaxTrackSizingFunction{Kind: MaxTrackFitContentPercent, Value: pct}
}

func (m MaxTrackSizingFunction) validate(name string) error {
	switch m.Kind {
	case MaxTrackAuto, MaxTrackMinContent, MaxTrackMaxContent:
		return nil
	case MaxTrackLength, MaxTrackPercent, MaxTrackFlex, MaxTrackFitContentLength, MaxTrackFitContentPercent:
		v := float64(m.Value)
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("%s: value must be finite and non-negative (got %v)", name, m.Value)
		}
		return nil
	default:
		return fmt.Errorf("%s: invalid MaxTrackKind %d", name, m.Kind)
	}
}

func (m MaxTrackSizingFunction) isAuto() bool       { return m.Kind == MaxTrackAuto }
func (m MaxTrackSizingFunction) isMinContent() bool { return m.Kind == MaxTrackMinContent }
func (m MaxTrackSizingFunction) isFr() bool         { return m.Kind == MaxTrackFlex }
func (m MaxTrackSizingFunction) isFitContent() bool {
	return m.Kind == MaxTrackFitContentLength || m.Kind == MaxTrackFitContentPercent
}
func (m MaxTrackSizingFunction) isMaxOrFitContent() bool {
	return m.Kind == MaxTrackMaxContent || m.isFitContent()
}
func (m MaxTrackSizingFunction) isMaxContentAlike() bool {
	return m.Kind == MaxTrackAuto || m.Kind == MaxTrackMaxContent || m.isFitContent()
}
func (m MaxTrackSizingFunction) isIntrinsic() bool {
	return m.Kind == MaxTrackAuto || m.Kind == MaxTrackMinContent || m.Kind == MaxTrackMaxContent || m.isFitContent()
}
func (m MaxTrackSizingFunction) usesPercentage() bool {
	return m.Kind == MaxTrackPercent || m.Kind == MaxTrackFitContentPercent
}
func (m MaxTrackSizingFunction) isLengthOrPercent() bool {
	return m.Kind == MaxTrackLength || m.Kind == MaxTrackPercent
}
func (m MaxTrackSizingFunction) hasDefiniteValue(parentSize optF64) bool {
	return m.Kind == MaxTrackLength || (m.Kind == MaxTrackPercent && parentSize.isSome())
}
func (m MaxTrackSizingFunction) definiteValue(parentSize optF64, effScale float64) optF64 {
	switch m.Kind {
	case MaxTrackLength:
		return some(float64(m.Value) * effScale)
	case MaxTrackPercent:
		if parentSize.isSome() {
			if m.Value == 100 {
				return parentSize
			}
			return some((float64(parentSize) * float64(m.Value)) / 100)
		}
	}
	return none
}
func (m MaxTrackSizingFunction) fitContentLimit(parentSize optF64, effScale float64) optF64 {
	switch m.Kind {
	case MaxTrackFitContentLength:
		return some(float64(m.Value) * effScale)
	case MaxTrackFitContentPercent:
		if parentSize.isSome() {
			if m.Value == 100 {
				return parentSize
			}
			return some((float64(parentSize) * float64(m.Value)) / 100)
		}
	}
	return none
}
func (m MaxTrackSizingFunction) definiteLimit(parentSize optF64, effScale float64) optF64 {
	if m.Kind == MaxTrackFitContentLength || m.Kind == MaxTrackFitContentPercent {
		return m.fitContentLimit(parentSize, effScale)
	}
	return m.definiteValue(parentSize, effScale)
}

// TrackSizingFunction is the min/max sizing function pair for a grid track.
// The zero value is auto (min auto, max auto).
type TrackSizingFunction struct {
	Min MinTrackSizingFunction
	Max MaxTrackSizingFunction
}

// TrackAuto returns an `auto` grid track sizing function.
func TrackAuto() TrackSizingFunction { return TrackSizingFunction{} }

// TrackMinContent returns a `min-content` grid track sizing function.
func TrackMinContent() TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackMinContentFunc(), Max: MaxTrackMinContentFunc()}
}

// TrackMaxContent returns a `max-content` grid track sizing function.
func TrackMaxContent() TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackMaxContentFunc(), Max: MaxTrackMaxContentFunc()}
}

// TrackLength returns a fixed-length grid track sizing function in logical pixels.
func TrackLength(px float32) TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackLengthFunc(px), Max: MaxTrackLengthFunc(px)}
}

// TrackPercent returns a percentage grid track sizing function (50 means 50%).
func TrackPercent(pct float32) TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackPercentFunc(pct), Max: MaxTrackPercentFunc(pct)}
}

// TrackFlex returns a flexible (`fr`) grid track sizing function (`minmax(auto, <fr>fr)`).
func TrackFlex(fr float32) TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackAutoFunc(), Max: MaxTrackFlexFunc(fr)}
}

// TrackFitContentLength returns a `fit-content(<length>)` grid track sizing function.
func TrackFitContentLength(px float32) TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackAutoFunc(), Max: MaxTrackFitContentLengthFunc(px)}
}

// TrackFitContentPercent returns a `fit-content(<percentage>)` grid track sizing function (50 means 50%).
func TrackFitContentPercent(pct float32) TrackSizingFunction {
	return TrackSizingFunction{Min: MinTrackAutoFunc(), Max: MaxTrackFitContentPercentFunc(pct)}
}

// TrackMinMax returns a `minmax(min, max)` grid track sizing function.
func TrackMinMax(min MinTrackSizingFunction, max MaxTrackSizingFunction) TrackSizingFunction {
	return TrackSizingFunction{Min: min, Max: max}
}

func (t TrackSizingFunction) hasFixedComponent() bool {
	return t.Min.isLengthOrPercent() || t.Max.isLengthOrPercent()
}

func (t TrackSizingFunction) validate(name string) error {
	if err := t.Min.validate(name + ".Min"); err != nil {
		return err
	}
	return t.Max.validate(name + ".Max")
}

// minTrackFromLengthPercent converts a length-or-percentage Dimension (from Gap)
// into a MinTrackSizingFunction.
func minTrackFromDim(d Dimension) MinTrackSizingFunction {
	switch d.Kind {
	case DimLength:
		return MinTrackLengthFunc(d.Value)
	case DimPercent:
		return MinTrackPercentFunc(d.Value)
	default:
		return MinTrackAutoFunc()
	}
}

// maxTrackFromDim converts a length-or-percentage Dimension (from Gap) into a
// MaxTrackSizingFunction.
func maxTrackFromDim(d Dimension) MaxTrackSizingFunction {
	switch d.Kind {
	case DimLength:
		return MaxTrackLengthFunc(d.Value)
	case DimPercent:
		return MaxTrackPercentFunc(d.Value)
	default:
		return MaxTrackAutoFunc()
	}
}

// GridRepetitionKind is the repetition mode of a `repeat()` template component.
type GridRepetitionKind uint8

const (
	GridRepeatCount GridRepetitionKind = iota
	GridRepeatAutoFill
	GridRepeatAutoFit
)

// GridTrackRepetition describes the repetition count of a `repeat()` component.
type GridTrackRepetition struct {
	Kind  GridRepetitionKind
	Count uint16
}

// RepeatCount repeats the tracks n times (n must be at least 1).
func RepeatCount(n uint16) GridTrackRepetition {
	return GridTrackRepetition{Kind: GridRepeatCount, Count: n}
}

// RepeatAutoFill repeats the tracks to fill the container (`auto-fill`).
func RepeatAutoFill() GridTrackRepetition {
	return GridTrackRepetition{Kind: GridRepeatAutoFill}
}

// RepeatAutoFit repeats the tracks to fit the container (`auto-fit`), collapsing empty tracks.
func RepeatAutoFit() GridTrackRepetition {
	return GridTrackRepetition{Kind: GridRepeatAutoFit}
}

func (r GridTrackRepetition) isAuto() bool {
	return r.Kind == GridRepeatAutoFill || r.Kind == GridRepeatAutoFit
}

// GridTemplateComponent is one element of `grid-template-columns` or
// `grid-template-rows`: either a single track or a `repeat(...)` clause.
type GridTemplateComponent struct {
	IsRepeat   bool
	Track      TrackSizingFunction
	Repetition GridTrackRepetition
	Tracks     []TrackSizingFunction
}

// GridTemplateSingle wraps a single track sizing function.
func GridTemplateSingle(track TrackSizingFunction) GridTemplateComponent {
	return GridTemplateComponent{Track: track}
}

// GridTemplateRepeat constructs a `repeat(rep, tracks...)` template component.
func GridTemplateRepeat(rep GridTrackRepetition, tracks ...TrackSizingFunction) GridTemplateComponent {
	return GridTemplateComponent{IsRepeat: true, Repetition: rep, Tracks: tracks}
}

// Interned track list types. Each wraps a single unique.Handle[string] so that
// Style remains value-comparable (`==`), compact and free of heap churn when
// constructing or copying styles.
//
// Binary layout of the interned string:
//   - Byte 0: 0 if valid, 1 if invalid (followed by the error message).
//   - For GridTrackSizingList (valid): sequence of 10-byte encoded tracks.
//   - For GridTemplateTrackList (valid): sequence of components:
//       - Single: tag=0 (1B) + 10-byte track
//       - Repeat: tag=1 (1B) + kind (1B) + count (2B LE) + nTracks (4B LE) + nTracks*10B tracks

const encodedTrackSize = 10

func appendEncodedTrack(buf []byte, t TrackSizingFunction) []byte {
	minVal := t.Min.Value
	if minVal == 0 {
		minVal = 0 // normalize -0.0 to +0.0
	}
	maxVal := t.Max.Value
	if maxVal == 0 {
		maxVal = 0 // normalize -0.0 to +0.0
	}
	var rec [encodedTrackSize]byte
	rec[0] = byte(t.Min.Kind)
	binary.LittleEndian.PutUint32(rec[1:5], math.Float32bits(minVal))
	rec[5] = byte(t.Max.Kind)
	binary.LittleEndian.PutUint32(rec[6:10], math.Float32bits(maxVal))
	return append(buf, rec[:]...)
}

func decodeTrack(s string, off int) TrackSizingFunction {
	return TrackSizingFunction{
		Min: MinTrackSizingFunction{
			Kind:  MinTrackKind(s[off]),
			Value: math.Float32frombits(binary.LittleEndian.Uint32([]byte(s[off+1 : off+5]))),
		},
		Max: MaxTrackSizingFunction{
			Kind:  MaxTrackKind(s[off+5]),
			Value: math.Float32frombits(binary.LittleEndian.Uint32([]byte(s[off+6 : off+10]))),
		},
	}
}

func invalidHandle(msg string) unique.Handle[string] {
	return unique.Make("\x01" + msg)
}

// GridTemplateTrackList is an interned, comparable list of
// [GridTemplateComponent] values. The zero value is empty.
type GridTemplateTrackList struct {
	handle unique.Handle[string]
}

// NewGridTemplateTracks interns components into a comparable [GridTemplateTrackList].
func NewGridTemplateTracks(components ...GridTemplateComponent) GridTemplateTrackList {
	if len(components) == 0 {
		return GridTemplateTrackList{}
	}
	buf := make([]byte, 1, 1+len(components)*12)
	buf[0] = 0
	for i, c := range components {
		if !c.IsRepeat {
			if err := c.Track.validate(fmt.Sprintf("track[%d]", i)); err != nil {
				return GridTemplateTrackList{handle: invalidHandle(err.Error())}
			}
			buf = append(buf, 0)
			buf = appendEncodedTrack(buf, c.Track)
			continue
		}
		if c.Repetition.Kind > GridRepeatAutoFit {
			return GridTemplateTrackList{handle: invalidHandle(fmt.Sprintf("track[%d]: invalid repetition kind %d", i, c.Repetition.Kind))}
		}
		if c.Repetition.Kind == GridRepeatCount && c.Repetition.Count == 0 {
			return GridTemplateTrackList{handle: invalidHandle(fmt.Sprintf("track[%d]: repeat count must be at least 1", i))}
		}
		if len(c.Tracks) == 0 {
			return GridTemplateTrackList{handle: invalidHandle(fmt.Sprintf("track[%d]: repeat must contain at least one track", i))}
		}
		buf = append(buf, 1, byte(c.Repetition.Kind))
		var counts [6]byte
		binary.LittleEndian.PutUint16(counts[0:2], c.Repetition.Count)
		binary.LittleEndian.PutUint32(counts[2:6], uint32(len(c.Tracks)))
		buf = append(buf, counts[:]...)
		for j, tr := range c.Tracks {
			if err := tr.validate(fmt.Sprintf("track[%d].Tracks[%d]", i, j)); err != nil {
				return GridTemplateTrackList{handle: invalidHandle(err.Error())}
			}
			buf = appendEncodedTrack(buf, tr)
		}
	}
	return GridTemplateTrackList{handle: unique.Make(string(buf))}
}

// InvalidGridTemplateTracks returns a GridTemplateTrackList that reports msg as
// a validation error when set on a [Tree].
func InvalidGridTemplateTracks(msg string) GridTemplateTrackList {
	return GridTemplateTrackList{handle: invalidHandle(msg)}
}

// IsEmpty reports whether l contains no components.
func (l GridTemplateTrackList) IsEmpty() bool {
	return l.handle == (unique.Handle[string]{})
}

// Error returns the validation error message stored in l, or "" if valid.
func (l GridTemplateTrackList) Error() string {
	if l.IsEmpty() {
		return ""
	}
	s := l.handle.Value()
	if len(s) > 0 && s[0] != 0 {
		return s[1:]
	}
	return ""
}

// Raw returns the canonical encoded bytes of l, or "" if empty.
func (l GridTemplateTrackList) Raw() string {
	if l.IsEmpty() {
		return ""
	}
	return l.handle.Value()
}

func (l GridTemplateTrackList) validate(name string) error {
	if msg := l.Error(); msg != "" {
		return fmt.Errorf("%s: %s", name, msg)
	}
	return nil
}

// templateIter iterates encoded components in a GridTemplateTrackList with zero
// heap allocations.
type templateIter struct {
	data string
	off  int
}

func (l GridTemplateTrackList) iter() templateIter {
	if l.IsEmpty() {
		return templateIter{}
	}
	s := l.handle.Value()
	if len(s) <= 1 || s[0] != 0 {
		return templateIter{}
	}
	return templateIter{data: s, off: 1}
}

func (it *templateIter) next() (isRepeat bool, single TrackSizingFunction, rep GridTrackRepetition, trackOff, trackCount int, ok bool) {
	if it.off >= len(it.data) {
		return false, TrackSizingFunction{}, GridTrackRepetition{}, 0, 0, false
	}
	if it.data[it.off] == 0 {
		single = decodeTrack(it.data, it.off+1)
		it.off += 1 + encodedTrackSize
		return false, single, GridTrackRepetition{}, 0, 0, true
	}
	rep = GridTrackRepetition{
		Kind:  GridRepetitionKind(it.data[it.off+1]),
		Count: binary.LittleEndian.Uint16([]byte(it.data[it.off+2 : it.off+4])),
	}
	n := int(binary.LittleEndian.Uint32([]byte(it.data[it.off+4 : it.off+8])))
	trackOff = it.off + 8
	it.off = trackOff + n*encodedTrackSize
	return true, TrackSizingFunction{}, rep, trackOff, n, true
}

func (it *templateIter) trackAt(trackOff, i int) TrackSizingFunction {
	return decodeTrack(it.data, trackOff+i*encodedTrackSize)
}

// GridTrackSizingList is an interned, comparable list of [TrackSizingFunction]
// values (used for GridAutoRows and GridAutoColumns). The zero value is empty.
type GridTrackSizingList struct {
	handle unique.Handle[string]
}

// NewGridAutoTracks interns tracks into a comparable [GridTrackSizingList].
func NewGridAutoTracks(tracks ...TrackSizingFunction) GridTrackSizingList {
	if len(tracks) == 0 {
		return GridTrackSizingList{}
	}
	buf := make([]byte, 1, 1+len(tracks)*encodedTrackSize)
	buf[0] = 0
	for i, tr := range tracks {
		if err := tr.validate(fmt.Sprintf("track[%d]", i)); err != nil {
			return GridTrackSizingList{handle: invalidHandle(err.Error())}
		}
		buf = appendEncodedTrack(buf, tr)
	}
	return GridTrackSizingList{handle: unique.Make(string(buf))}
}

// InvalidGridAutoTracks returns a GridTrackSizingList that reports msg as a
// validation error when set on a [Tree].
func InvalidGridAutoTracks(msg string) GridTrackSizingList {
	return GridTrackSizingList{handle: invalidHandle(msg)}
}

// IsEmpty reports whether l contains no tracks.
func (l GridTrackSizingList) IsEmpty() bool {
	return l.handle == (unique.Handle[string]{})
}

// Error returns the validation error message stored in l, or "" if valid.
func (l GridTrackSizingList) Error() string {
	if l.IsEmpty() {
		return ""
	}
	s := l.handle.Value()
	if len(s) > 0 && s[0] != 0 {
		return s[1:]
	}
	return ""
}

// Raw returns the canonical encoded bytes of l, or "" if empty.
func (l GridTrackSizingList) Raw() string {
	if l.IsEmpty() {
		return ""
	}
	return l.handle.Value()
}

// Len returns the number of valid encoded tracks in l.
func (l GridTrackSizingList) Len() int { return l.len() }

// At returns the i-th valid encoded track in l.
func (l GridTrackSizingList) At(i int) TrackSizingFunction { return l.at(i) }

func (l GridTrackSizingList) validate(name string) error {
	if msg := l.Error(); msg != "" {
		return fmt.Errorf("%s: %s", name, msg)
	}
	return nil
}

func (l GridTrackSizingList) len() int {
	if l.IsEmpty() {
		return 0
	}
	s := l.handle.Value()
	if len(s) <= 1 || s[0] != 0 {
		return 0
	}
	return (len(s) - 1) / encodedTrackSize
}

func (l GridTrackSizingList) at(i int) TrackSizingFunction {
	return decodeTrack(l.handle.Value(), 1+i*encodedTrackSize)
}
