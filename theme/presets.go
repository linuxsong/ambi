package theme

import (
	"sync"

	"github.com/linuxsong/ambi/core"
)

// Each preset keeps its own zero-value sync.Once and core.Style cache so the
// package emits no init code and unused presets remain dead-code eliminable.

var (
	gapExtraSmallOnce sync.Once
	gapExtraSmallVal  core.Style
)

// GapExtraSmall returns a cached immutable Style with Gap(4).
func GapExtraSmall() core.Style {
	gapExtraSmallOnce.Do(func() {
		gapExtraSmallVal = core.NewStyle().Gap(defaultSpacingExtraSmall).Build()
	})
	return gapExtraSmallVal
}

var (
	gapSmallOnce sync.Once
	gapSmallVal  core.Style
)

// GapSmall returns a cached immutable Style with Gap(8).
func GapSmall() core.Style {
	gapSmallOnce.Do(func() {
		gapSmallVal = core.NewStyle().Gap(defaultSpacingSmall).Build()
	})
	return gapSmallVal
}

var (
	gapMediumOnce sync.Once
	gapMediumVal  core.Style
)

// GapMedium returns a cached immutable Style with Gap(12).
func GapMedium() core.Style {
	gapMediumOnce.Do(func() {
		gapMediumVal = core.NewStyle().Gap(defaultSpacingMedium).Build()
	})
	return gapMediumVal
}

var (
	gapLargeOnce sync.Once
	gapLargeVal  core.Style
)

// GapLarge returns a cached immutable Style with Gap(16).
func GapLarge() core.Style {
	gapLargeOnce.Do(func() {
		gapLargeVal = core.NewStyle().Gap(defaultSpacingLarge).Build()
	})
	return gapLargeVal
}

var (
	gapExtraLargeOnce sync.Once
	gapExtraLargeVal  core.Style
)

// GapExtraLarge returns a cached immutable Style with Gap(24).
func GapExtraLarge() core.Style {
	gapExtraLargeOnce.Do(func() {
		gapExtraLargeVal = core.NewStyle().Gap(defaultSpacingExtraLarge).Build()
	})
	return gapExtraLargeVal
}

var (
	paddingExtraSmallOnce sync.Once
	paddingExtraSmallVal  core.Style
)

// PaddingExtraSmall returns a cached immutable Style with Padding(4).
func PaddingExtraSmall() core.Style {
	paddingExtraSmallOnce.Do(func() {
		paddingExtraSmallVal = core.NewStyle().Padding(defaultSpacingExtraSmall).Build()
	})
	return paddingExtraSmallVal
}

var (
	paddingSmallOnce sync.Once
	paddingSmallVal  core.Style
)

// PaddingSmall returns a cached immutable Style with Padding(8).
func PaddingSmall() core.Style {
	paddingSmallOnce.Do(func() {
		paddingSmallVal = core.NewStyle().Padding(defaultSpacingSmall).Build()
	})
	return paddingSmallVal
}

var (
	paddingMediumOnce sync.Once
	paddingMediumVal  core.Style
)

// PaddingMedium returns a cached immutable Style with Padding(12).
func PaddingMedium() core.Style {
	paddingMediumOnce.Do(func() {
		paddingMediumVal = core.NewStyle().Padding(defaultSpacingMedium).Build()
	})
	return paddingMediumVal
}

var (
	paddingLargeOnce sync.Once
	paddingLargeVal  core.Style
)

// PaddingLarge returns a cached immutable Style with Padding(16).
func PaddingLarge() core.Style {
	paddingLargeOnce.Do(func() {
		paddingLargeVal = core.NewStyle().Padding(defaultSpacingLarge).Build()
	})
	return paddingLargeVal
}

var (
	paddingExtraLargeOnce sync.Once
	paddingExtraLargeVal  core.Style
)

// PaddingExtraLarge returns a cached immutable Style with Padding(24).
func PaddingExtraLarge() core.Style {
	paddingExtraLargeOnce.Do(func() {
		paddingExtraLargeVal = core.NewStyle().Padding(defaultSpacingExtraLarge).Build()
	})
	return paddingExtraLargeVal
}

var (
	flexGrowOnce sync.Once
	flexGrowVal  core.Style
)

// FlexGrow returns a cached immutable Style with Grow(1).
func FlexGrow() core.Style {
	flexGrowOnce.Do(func() {
		flexGrowVal = core.NewStyle().Grow(1).Build()
	})
	return flexGrowVal
}

var (
	widthFullOnce sync.Once
	widthFullVal  core.Style
)

// WidthFull returns a cached immutable Style with WidthFull().
func WidthFull() core.Style {
	widthFullOnce.Do(func() {
		widthFullVal = core.NewStyle().WidthFull().Build()
	})
	return widthFullVal
}

var (
	heightFullOnce sync.Once
	heightFullVal  core.Style
)

// HeightFull returns a cached immutable Style with HeightFull().
func HeightFull() core.Style {
	heightFullOnce.Do(func() {
		heightFullVal = core.NewStyle().HeightFull().Build()
	})
	return heightFullVal
}

var (
	sizeFullOnce sync.Once
	sizeFullVal  core.Style
)

// SizeFull returns a cached immutable Style with SizeFull().
func SizeFull() core.Style {
	sizeFullOnce.Do(func() {
		sizeFullVal = core.NewStyle().SizeFull().Build()
	})
	return sizeFullVal
}

var (
	alignItemsStartOnce sync.Once
	alignItemsStartVal  core.Style
)

// AlignItemsStart returns a cached immutable Style with AlignItems(core.Start).
func AlignItemsStart() core.Style {
	alignItemsStartOnce.Do(func() {
		alignItemsStartVal = core.NewStyle().AlignItems(core.Start).Build()
	})
	return alignItemsStartVal
}

var (
	alignItemsCenterOnce sync.Once
	alignItemsCenterVal  core.Style
)

// AlignItemsCenter returns a cached immutable Style with AlignItems(core.Center).
func AlignItemsCenter() core.Style {
	alignItemsCenterOnce.Do(func() {
		alignItemsCenterVal = core.NewStyle().AlignItems(core.Center).Build()
	})
	return alignItemsCenterVal
}

var (
	alignItemsEndOnce sync.Once
	alignItemsEndVal  core.Style
)

// AlignItemsEnd returns a cached immutable Style with AlignItems(core.End).
func AlignItemsEnd() core.Style {
	alignItemsEndOnce.Do(func() {
		alignItemsEndVal = core.NewStyle().AlignItems(core.End).Build()
	})
	return alignItemsEndVal
}

var (
	alignItemsStretchOnce sync.Once
	alignItemsStretchVal  core.Style
)

// AlignItemsStretch returns a cached immutable Style with AlignItems(core.Stretch).
func AlignItemsStretch() core.Style {
	alignItemsStretchOnce.Do(func() {
		alignItemsStretchVal = core.NewStyle().AlignItems(core.Stretch).Build()
	})
	return alignItemsStretchVal
}

var (
	justifyContentStartOnce sync.Once
	justifyContentStartVal  core.Style
)

// JustifyContentStart returns a cached immutable Style with JustifyContent(core.Start).
func JustifyContentStart() core.Style {
	justifyContentStartOnce.Do(func() {
		justifyContentStartVal = core.NewStyle().JustifyContent(core.Start).Build()
	})
	return justifyContentStartVal
}

var (
	justifyContentCenterOnce sync.Once
	justifyContentCenterVal  core.Style
)

// JustifyContentCenter returns a cached immutable Style with JustifyContent(core.Center).
func JustifyContentCenter() core.Style {
	justifyContentCenterOnce.Do(func() {
		justifyContentCenterVal = core.NewStyle().JustifyContent(core.Center).Build()
	})
	return justifyContentCenterVal
}

var (
	justifyContentEndOnce sync.Once
	justifyContentEndVal  core.Style
)

// JustifyContentEnd returns a cached immutable Style with JustifyContent(core.End).
func JustifyContentEnd() core.Style {
	justifyContentEndOnce.Do(func() {
		justifyContentEndVal = core.NewStyle().JustifyContent(core.End).Build()
	})
	return justifyContentEndVal
}

var (
	justifyContentSpaceBetweenOnce sync.Once
	justifyContentSpaceBetweenVal  core.Style
)

// JustifyContentSpaceBetween returns a cached immutable Style with JustifyContent(core.SpaceBetween).
func JustifyContentSpaceBetween() core.Style {
	justifyContentSpaceBetweenOnce.Do(func() {
		justifyContentSpaceBetweenVal = core.NewStyle().JustifyContent(core.SpaceBetween).Build()
	})
	return justifyContentSpaceBetweenVal
}
