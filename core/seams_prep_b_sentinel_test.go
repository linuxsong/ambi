package core_test

import (
	"image"
	"reflect"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
)

// Compile-time exact-signature sentinel locking all 14 M1.6-prep-b public API
// groups exposed by package core (P14 TextRole is a pure semantic revision;
// dev.ActionInfo / (*dev.Headless).Actions / PerformAction are locked in
// dev/action_test.go to keep core free of dev imports).
var (
	// Group 1 (P1): Cx.Dispatch and Ref.Activate (no return value).
	_ func(*core.Cx, core.ActionCall) error = (*core.Cx).Dispatch
	_ func(*core.Ref, *core.Cx)             = (*core.Ref).Activate

	// Group 2 (P2): OverlaySpec.DismissOnHidden.
	_ bool = (core.OverlaySpec{}).DismissOnHidden

	// Group 3 (P3): Immutable ImageData + mutable ImageBuffer dual-type split.
	_ func(*image.RGBA) *core.ImageData                                           = core.NewImageFromRGBA
	_ func(image.Image) *core.ImageData                                           = core.NewImage
	_ func(*core.ImageData) (int, int)                                            = (*core.ImageData).Size
	_ func(*core.Painter, *core.ImageData, core.Rect, ...core.DrawImageOptions)   = (*core.Painter).DrawImage
	_ *core.ImageBuffer                                                           = (*core.ImageBuffer)(nil)
	_ func(image.Image) *core.ImageBuffer                                         = core.NewImageBuffer
	_ func(*core.ImageBuffer) (int, int)                                          = (*core.ImageBuffer).Size
	_ func(*core.ImageBuffer, image.Image)                                        = (*core.ImageBuffer).Update
	_ func(*core.Painter, *core.ImageBuffer, core.Rect, ...core.DrawImageOptions) = (*core.Painter).DrawImageBuffer

	// Group 4 (P4): AnimationTime.
	_ func(core.FrameClock) time.Time = core.AnimationTime

	// Group 5 (P5): IgnorePointer.
	_ func(core.Element) core.Element = core.IgnorePointer

	// Group 6 (P6): DivElement.DeclareAction.
	_ func(*core.DivElement, core.ActionDescriptor) *core.DivElement = (*core.DivElement).DeclareAction

	// Group 7 (P7): DivElement interaction scope.
	_ func(*core.DivElement, bool) *core.DivElement = (*core.DivElement).InteractionScope
	_ func(*core.DivElement, bool) *core.DivElement = (*core.DivElement).InheritInteractionState

	// Group 8 (P8): DivElement.BlockActivation.
	_ func(*core.DivElement, bool) *core.DivElement = (*core.DivElement).BlockActivation

	// Group 9 (P9): DivElement.ExcludeFocus.
	_ func(*core.DivElement, bool) *core.DivElement = (*core.DivElement).ExcludeFocus

	// Group 10 (P10): RovingActive and RovingOptions.ActivateOnMove.
	_ func(core.Element) core.Element = core.RovingActive
	_ bool                            = (core.RovingOptions{}).ActivateOnMove

	// Group 11 (P11a): Painter.LayoutDirection.
	_ func(*core.Painter) core.LayoutDirection = (*core.Painter).LayoutDirection

	// Group 12 (P12): IsComparable (no SafeEqual).
	_ func(any) bool = core.IsComparable[any]
	_ func(int) bool = core.IsComparable[int]

	// Group 13 (P13): StyleBuilder.FocusRing.
	_ func(*core.StyleBuilder, core.FocusRingMode) *core.StyleBuilder = (*core.StyleBuilder).FocusRing

	// Group 14 (P15): SingleSlot.
	_ func(core.Element) (core.Element, bool) = core.SingleSlot
)

func TestM16PrepBPublicSurfaceSentinel(t *testing.T) {
	t.Parallel()

	// Negative assertions: immutable ImageData must not expose Update or Immutable.
	imgPtrType := reflect.TypeFor[*core.ImageData]()
	if _, ok := imgPtrType.MethodByName("Update"); ok {
		t.Fatal("immutable *core.ImageData must not expose Update method")
	}
	if _, ok := imgPtrType.MethodByName("Immutable"); ok {
		t.Fatal("immutable *core.ImageData must not expose Immutable method")
	}

	// Negative assertion: (*core.Ref).Activate has exact 1-arg, 0-return signature.
	actMethod, ok := reflect.TypeFor[*core.Ref]().MethodByName("Activate")
	if !ok || actMethod.Type.NumIn() != 2 || actMethod.Type.NumOut() != 0 {
		t.Fatalf("unexpected (*core.Ref).Activate reflection signature: ok=%v type=%v", ok, actMethod.Type)
	}

	// Smoke assertions on pure stateless primitives.
	if !core.IsComparable(42) || core.IsComparable([]int{1}) {
		t.Fatal("unexpected core.IsComparable behavior")
	}
	if el, ok := core.SingleSlot(nil); el == nil || ok {
		t.Fatalf("SingleSlot(nil) = (%T, %v), want (non-nil empty sentinel, false)", el, ok)
	}
	if !core.AnimationTime(nil).IsZero() {
		t.Fatal("AnimationTime(nil) must return zero time")
	}
}
