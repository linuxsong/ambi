// Ported from Taffy (MIT), commit 0064bd5, src/compute/grid/types/grid_track.rs.

package layout

type gridTrackKind uint8

const (
	gridTrackKindTrack gridTrackKind = iota
	gridTrackKindGutter
)

// gridTrack holds internal sizing information for a single grid track or gutter.
type gridTrack struct {
	kind                       gridTrackKind
	isCollapsed                bool
	minTrackSizingFunction     MinTrackSizingFunction
	maxTrackSizingFunction     MaxTrackSizingFunction
	offset                     float32
	baseSize                   float32
	growthLimit                float32
	contentAlignmentAdjustment float32
	itemIncurredIncrease       float32
	baseSizePlannedIncrease    float32
	growthLimitPlannedIncrease float32
	infinitelyGrowable         bool
	fitContentLimitValue       float32
	preFlexBaseSize            float32
	alignOffset                float32
	isFree                     bool
}

func newGridTrack(minFn MinTrackSizingFunction, maxFn MaxTrackSizingFunction) gridTrack {
	return gridTrack{
		kind:                   gridTrackKindTrack,
		minTrackSizingFunction: minFn,
		maxTrackSizingFunction: maxFn,
		fitContentLimitValue:   posInf32,
	}
}

func newGridGutter(size Dimension) gridTrack {
	return gridTrack{
		kind:                   gridTrackKindGutter,
		minTrackSizingFunction: minTrackFromDim(size),
		maxTrackSizingFunction: maxTrackFromDim(size),
		fitContentLimitValue:   posInf32,
	}
}

func (tr *gridTrack) collapse() {
	tr.isCollapsed = true
	tr.minTrackSizingFunction = MinTrackLengthFunc(0)
	tr.maxTrackSizingFunction = MaxTrackLengthFunc(0)
	tr.fitContentLimitValue = posInf32
}

func (tr *gridTrack) isFlexible() bool {
	return tr.maxTrackSizingFunction.isFr()
}

func (tr *gridTrack) usesPercentage() bool {
	return tr.minTrackSizingFunction.usesPercentage() || tr.maxTrackSizingFunction.usesPercentage()
}

func (tr *gridTrack) hasIntrinsicSizingFunction() bool {
	return tr.minTrackSizingFunction.isIntrinsic() || tr.maxTrackSizingFunction.isIntrinsic()
}

func (tr *gridTrack) resolveFitContentLimit(axisInnerNodeSize optF32) {
	tr.fitContentLimitValue = tr.maxTrackSizingFunction.fitContentLimit(axisInnerNodeSize).unwrapOr(posInf32)
}

func (tr *gridTrack) fitContentLimit() float32 {
	return tr.fitContentLimitValue
}

func (tr *gridTrack) fitContentLimitedGrowthLimit() float32 {
	return f32Min(tr.growthLimit, tr.fitContentLimitValue)
}

func (tr *gridTrack) flexFactor() float32 {
	if tr.maxTrackSizingFunction.isFr() {
		return tr.maxTrackSizingFunction.Value
	}
	return 0
}
