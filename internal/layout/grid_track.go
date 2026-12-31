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
	offset                     float64
	baseSize                   float64
	growthLimit                float64
	contentAlignmentAdjustment float64
	itemIncurredIncrease       float64
	baseSizePlannedIncrease    float64
	growthLimitPlannedIncrease float64
	infinitelyGrowable         bool
	fitContentLimitValue       float64
	expandedFrFixed            bool
	stretchedSingleAuto        bool
}

func newGridTrack(minFn MinTrackSizingFunction, maxFn MaxTrackSizingFunction) gridTrack {
	return gridTrack{
		kind:                   gridTrackKindTrack,
		minTrackSizingFunction: minFn,
		maxTrackSizingFunction: maxFn,
		fitContentLimitValue:   posInf64,
	}
}

func newGridGutter(size Dimension) gridTrack {
	return gridTrack{
		kind:                   gridTrackKindGutter,
		minTrackSizingFunction: minTrackFromDim(size),
		maxTrackSizingFunction: maxTrackFromDim(size),
		fitContentLimitValue:   posInf64,
	}
}

func (tr *gridTrack) collapse() {
	tr.isCollapsed = true
	tr.minTrackSizingFunction = MinTrackLengthFunc(0)
	tr.maxTrackSizingFunction = MaxTrackLengthFunc(0)
	tr.fitContentLimitValue = posInf64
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

func (tr *gridTrack) resolveFitContentLimit(axisInnerNodeSize optF64, effScale float64) {
	tr.fitContentLimitValue = tr.maxTrackSizingFunction.fitContentLimit(axisInnerNodeSize, effScale).unwrapOr(posInf64)
}

func (tr *gridTrack) fitContentLimit() float64 {
	return tr.fitContentLimitValue
}

func (tr *gridTrack) fitContentLimitedGrowthLimit() float64 {
	return f64Min(tr.growthLimit, tr.fitContentLimitValue)
}

func (tr *gridTrack) flexFactor() float64 {
	if tr.maxTrackSizingFunction.isFr() {
		return float64(tr.maxTrackSizingFunction.Value)
	}
	return 0
}
