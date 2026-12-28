package core

import (
	"errors"
	"math"
	"slices"
	"testing"
)

func TestBlockedExtentIndexBoundsAndEquivalence(t *testing.T) {
	t.Parallel()

	t.Run("empty single and sanitized extents", func(t *testing.T) {
		t.Parallel()
		var idx blockedExtentIndex
		if idx.len() != 0 || idx.totalExtent() != 0 || idx.itemOffset(0) != 0 || idx.itemExtent(0) != 0 {
			t.Fatalf("zero index invariant violated: len=%d total=%v", idx.len(), idx.totalExtent())
		}
		if got, rem := idx.firstPositiveAtWithRemain(0); got != 0 || rem != 0 {
			t.Fatalf("empty firstPositiveAtWithRemain = (%d, %v), want (0, 0)", got, rem)
		}
		if got := idx.prevPositiveFrom(0); got != -1 {
			t.Fatalf("empty prevPositiveFrom = %d, want -1", got)
		}
		if got, trunc := idx.tailWindowFromEnd(100, 10, nil); len(got) != 0 || trunc {
			t.Fatalf("empty tailWindowFromEnd = (%v, %v), want ([], false)", got, trunc)
		}

		idx.rebuild(0, func(int) float32 { return 10 })
		if idx.len() != 0 || idx.backingBytes() != 0 {
			t.Fatalf("rebuild(0) left backing=%d", idx.backingBytes())
		}
		idx.rebuild(1, nil)
		if idx.len() != 0 {
			t.Fatalf("rebuild(nil) len=%d, want 0", idx.len())
		}

		raws := []float32{-10, 0, float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), 25}
		idx.rebuild(len(raws), func(i int) float32 { return raws[i] })
		if idx.len() != 6 || idx.totalExtent() != 25 {
			t.Fatalf("sanitized len=%d total=%v, want 6/25", idx.len(), idx.totalExtent())
		}
		for i := range 5 {
			if idx.itemExtent(i) != 0 {
				t.Fatalf("itemExtent(%d) = %v, want 0", i, idx.itemExtent(i))
			}
		}
		if idx.itemExtent(5) != 25 || idx.itemExtent(-1) != 0 || idx.itemExtent(6) != 0 {
			t.Fatalf("itemExtent bounds failed")
		}
		if idx.itemOffset(-1) != 0 || idx.itemOffset(5) != 0 || idx.itemOffset(6) != 25 || idx.itemOffset(100) != 25 {
			t.Fatalf("itemOffset bounds failed: [5]=%v [6]=%v", idx.itemOffset(5), idx.itemOffset(6))
		}
		if got, rem := idx.firstPositiveAtWithRemain(-5); got != 5 || rem != 25 {
			t.Fatalf("y<0 firstPositiveAtWithRemain = (%d, %v), want (5, 25)", got, rem)
		}
		if got := idx.nextPositiveFrom(-3); got != 5 {
			t.Fatalf("nextPositiveFrom(-3) = %d, want 5", got)
		}
		if got := idx.nextPositiveFrom(6); got != 6 {
			t.Fatalf("nextPositiveFrom(6) = %d, want 6", got)
		}
		if got := idx.prevPositiveFrom(10); got != 5 {
			t.Fatalf("prevPositiveFrom(10) = %d, want 5", got)
		}
		if got := idx.prevPositiveFrom(4); got != -1 {
			t.Fatalf("prevPositiveFrom(4) = %d, want -1", got)
		}
		if got := idx.prevPositiveFrom(-1); got != -1 {
			t.Fatalf("prevPositiveFrom(-1) = %d, want -1", got)
		}

		// All-zero index.
		idx.rebuild(130, func(int) float32 { return 0 })
		if got, rem := idx.firstPositiveAtWithRemain(-1); got != 130 || rem != 0 {
			t.Fatalf("all-zero y<0 = (%d, %v), want (130, 0)", got, rem)
		}
		if got, rem := idx.firstPositiveAtWithRemain(0); got != 130 || rem != 0 {
			t.Fatalf("all-zero y=0 = (%d, %v), want (130, 0)", got, rem)
		}
		if got, rem := idx.firstPositiveAtWithRemain(10); got != 130 || rem != 0 {
			t.Fatalf("all-zero y=10 = (%d, %v), want (130, 0)", got, rem)
		}
	})

	t.Run("tie-aware prefix absorption immunity", func(t *testing.T) {
		t.Parallel()
		big := float32(1e35)
		big64 := float64(big)
		// Counterexample 1: [1e35, 0x63, 40] -> cross-block absorption at y = 1e35.
		var idx1 blockedExtentIndex
		idx1.rebuild(65, func(i int) float32 {
			switch i {
			case 0:
				return big
			case 64:
				return 40
			default:
				return 0
			}
		})
		if idx1.totalExtent() != big64 || idx1.itemOffset(64) != big64 {
			t.Fatalf("expected absorbed prefix total=%v offset(64)=%v want %v", idx1.totalExtent(), idx1.itemOffset(64), big64)
		}
		if got, rem := idx1.firstPositiveAtWithRemain(big64); got != 64 || rem != 40 {
			t.Fatalf("[1e35,0x63,40] at big64 = (%d, %v), want (64, 40)", got, rem)
		}
		if got := idx1.firstPositiveAt(big64); got != 64 {
			t.Fatalf("firstPositiveAt(big64) = %d, want 64", got)
		}

		// Counterexample 2: [1e35, 40, 40] -> intra-block absorption at y = 1e35.
		var idx2 blockedExtentIndex
		idx2.rebuild(3, func(i int) float32 {
			if i == 0 {
				return big
			}
			return 40
		})
		if got, rem := idx2.firstPositiveAtWithRemain(big64); got != 1 || rem != 40 {
			t.Fatalf("[1e35,40,40] at big64 = (%d, %v), want (1, 40)", got, rem)
		}

		// Boundary precision around [40, 0x63, 40] at y = 40 and Nextafter.
		var idx3 blockedExtentIndex
		idx3.rebuild(65, func(i int) float32 {
			if i == 0 || i == 64 {
				return 40
			}
			return 0
		})
		if got, rem := idx3.firstPositiveAtWithRemain(40); got != 64 || rem != 40 {
			t.Fatalf("[40,0x63,40] at 40 = (%d, %v), want (64, 40)", got, rem)
		}
		before40 := math.Nextafter(40, 0)
		if got, rem := idx3.firstPositiveAtWithRemain(before40); got != 0 || !(rem > 0 && rem < 1e-10) {
			t.Fatalf("[40,0x63,40] at Nextafter(40,0) = (%d, %v), want (0, tiny>0)", got, rem)
		}
		after40 := math.Nextafter(40, 100)
		if got, rem := idx3.firstPositiveAtWithRemain(after40); got != 64 || !(rem > 39.9 && rem <= 40) {
			t.Fatalf("[40,0x63,40] at Nextafter(40,100) = (%d, %v), want (64, ~40)", got, rem)
		}
		if got, rem := idx3.firstPositiveAtWithRemain(80); got != 65 || rem != 0 {
			t.Fatalf("[40,0x63,40] at 80 = (%d, %v), want (65, 0)", got, rem)
		}
	})

	t.Run("30k equivalence multi-word bitmap and >4x shrink", func(t *testing.T) {
		t.Parallel()
		const n = 30_000
		var idx blockedExtentIndex
		idx.rebuild(n, func(i int) float32 {
			if i%5 == 0 {
				return 0
			}
			return float32(10 + (i % 7))
		})
		var prefix float64
		for i := range 200 {
			if got := idx.itemOffset(i); got != prefix {
				t.Fatalf("itemOffset(%d) = %v, want %v", i, got, prefix)
			}
			prefix += float64(idx.itemExtent(i))
		}
		// Multi-word zero gap (> 4096 zeros across multiple uint64 bitmap words).
		var sparse blockedExtentIndex
		sparse.rebuild(10_000, func(i int) float32 {
			if i == 10 || i == 9500 {
				return 30
			}
			return 0
		})
		if got := sparse.nextPositiveFrom(11); got != 9500 {
			t.Fatalf("multi-word nextPositiveFrom(11) = %d, want 9500", got)
		}
		if got := sparse.nextPositiveFrom(9501); got != 10_000 {
			t.Fatalf("multi-word nextPositiveFrom(9501) = %d, want 10000", got)
		}
		if got := sparse.prevPositiveFrom(9499); got != 10 {
			t.Fatalf("multi-word prevPositiveFrom(9499) = %d, want 10", got)
		}
		if got := sparse.prevPositiveFrom(9); got != -1 {
			t.Fatalf("multi-word prevPositiveFrom(9) = %d, want -1", got)
		}

		// Reuse within [need, 4*need], shrink when cap > max(64, 4*need).
		beforeBytes := idx.backingBytes()
		idx.rebuild(20_000, func(int) float32 { return 12 })
		if idx.backingBytes() != beforeBytes {
			t.Fatalf("expected buffer reuse within 4x: before=%d after=%d", beforeBytes, idx.backingBytes())
		}
		idx.rebuild(100, func(int) float32 { return 12 })
		if idx.backingBytes() >= beforeBytes/4 {
			t.Fatalf("expected >4x shrink: before=%d after=%d", beforeBytes, idx.backingBytes())
		}
		idx.reset()
		if idx.backingBytes() != 0 || idx.len() != 0 {
			t.Fatalf("reset failed: len=%d bytes=%d", idx.len(), idx.backingBytes())
		}
	})

	t.Run("1M single-container double-buffered memory <= 7.87 MiB << 12 MiB", func(t *testing.T) {
		t.Parallel()
		var oldIdx, newIdx blockedExtentIndex
		oldIdx.rebuild(maxVariableExtentItems, func(i int) float32 { return float32(20 + (i & 3)) })
		newIdx.rebuild(maxVariableExtentItems, func(i int) float32 { return float32(24 + (i & 3)) })
		const (
			wantSingle = 4_126_968 // 4,000,000 + 125,008 + 1,960 B (3.94 MiB)
			limit12MiB = 12 * 1024 * 1024
		)
		if got := oldIdx.backingBytes(); got != wantSingle {
			t.Fatalf("1M single blockedExtentIndex bytes = %d, want %d", got, wantSingle)
		}
		peak := oldIdx.backingBytes() + newIdx.backingBytes()
		if peak != 2*wantSingle || peak >= limit12MiB {
			t.Fatalf("1M double-buffered peak = %d B, want %d B << %d B", peak, 2*wantSingle, limit12MiB)
		}
		oldIdx.reset()
		newIdx.reset()
	})

	t.Run("tailWindowFromEnd counterexamples", func(t *testing.T) {
		t.Parallel()
		// [1e35, 40, 40, 0x4096]
		var idxA blockedExtentIndex
		idxA.rebuild(4099, func(i int) float32 {
			switch i {
			case 0:
				return 1e35
			case 1, 2:
				return 40
			default:
				return 0
			}
		})
		gotA, truncA := idxA.tailWindowFromEnd(100, maxVirtualWindowRows, nil)
		if truncA || !slices.Equal(gotA, []int{0, 1, 2}) {
			t.Fatalf("tail [1e35,40,40,0x4096] = (%v, %v), want ([0 1 2], false)", gotA, truncA)
		}

		// [60, 0x5000, 60]
		var idxB blockedExtentIndex
		idxB.rebuild(5002, func(i int) float32 {
			if i == 0 || i == 5001 {
				return 60
			}
			return 0
		})
		gotB, truncB := idxB.tailWindowFromEnd(100, maxVirtualWindowRows, nil)
		if truncB || !slices.Equal(gotB, []int{0, 5001}) {
			t.Fatalf("tail [60,0x5000,60] = (%v, %v), want ([0 5001], false)", gotB, truncB)
		}

		// [1e35, 1x5000, 0x100]
		var idxC blockedExtentIndex
		idxC.rebuild(5101, func(i int) float32 {
			if i == 0 {
				return 1e35
			}
			if i <= 5000 {
				return 1
			}
			return 0
		})
		gotC, truncC := idxC.tailWindowFromEnd(5000, maxVirtualWindowRows, nil)
		if !truncC || len(gotC) != maxVirtualWindowRows || gotC[0] != 905 || gotC[len(gotC)-1] != 5000 {
			t.Fatalf("tail [1e35,1x5000,0x100] = (len=%d [%d..%d], trunc=%v), want (4096 [905..5000], true)",
				len(gotC), gotC[0], gotC[len(gotC)-1], truncC)
		}
	})

	t.Run("placement math clamping and logicalScrollOffset", func(t *testing.T) {
		t.Parallel()
		if !isFiniteRowPlacement(10, 2e38, 1e38, false) {
			t.Fatal("finite LTR placement rejected")
		}
		if isFiniteRowPlacement(0, 2e38, 2e38, false) {
			t.Fatal("overflowing LTR end (4e38) must be non-finite")
		}
		if !isFiniteRowPlacement(100, 50, 20, true) {
			t.Fatal("finite RTL placement rejected")
		}
		if isFiniteRowPlacement(-2e38, 2e38, 2e38, true) {
			t.Fatal("overflowing RTL start must be non-finite")
		}
		if isFiniteRowPlacement(0, math.NaN(), 10, false) || isFiniteRowPlacement(0, 1e39, 10, false) {
			t.Fatal("NaN / >MaxFloat32 pos must be non-finite")
		}
		if clampFloatFloorToIndex(-1, 10) != 0 || clampFloatFloorToIndex(math.NaN(), 10) != 0 ||
			clampFloatFloorToIndex(3.9, 10) != 3 || clampFloatFloorToIndex(float64(math.MaxInt), math.MaxInt) != math.MaxInt {
			t.Fatal("clampFloatFloorToIndex mismatch")
		}
		if clampFloatCeilMinusOneToIndex(-1, 10) != 0 || clampFloatCeilMinusOneToIndex(0.5, 10) != 0 ||
			clampFloatCeilMinusOneToIndex(3.1, 10) != 3 || clampFloatCeilMinusOneToIndex(1e30, math.MaxInt) != math.MaxInt-1 {
			t.Fatal("clampFloatCeilMinusOneToIndex mismatch")
		}
		if got := logicalScrollOffset(Point{X: 0, Y: 0}, true, false, true); got != 0 || math.Signbit(got) {
			t.Fatalf("RTL -0 must normalize to +0: got=%v sign=%v", got, math.Signbit(got))
		}
		if got := logicalScrollOffset(Point{X: -45, Y: 9}, true, false, true); got != 45 {
			t.Fatalf("RTL logicalScrollOffset(-45) = %v, want 45", got)
		}
		if got := logicalScrollOffset(Point{X: 45, Y: 9}, true, false, false); got != 45 {
			t.Fatalf("LTR horiz logicalScrollOffset(45) = %v, want 45", got)
		}
		if got := logicalScrollOffset(Point{X: 45, Y: 9}, false, true, false); got != 9 {
			t.Fatalf("vertical logicalScrollOffset(9) = %v, want 9", got)
		}
	})
}

func TestVirtualScrollSchemeIWindowingMaxIntAndBudget(t *testing.T) {
	t.Parallel()

	dummyBuild := func(*VirtualScrollContext, int) Element { return Div() }

	t.Run("config validation and DE-1 1M cap", func(t *testing.T) {
		t.Parallel()
		if v := validateVirtualScrollConfig(nil); !errors.Is(v.blockingErr, errVirtualScrollNilBuildItem) {
			t.Fatalf("nil vc err = %v", v.blockingErr)
		}
		vc := newVirtualScrollCold()
		if vc.pinnedTargetIdx != -1 {
			t.Fatalf("newVirtualScrollCold pinnedTargetIdx = %d, want -1", vc.pinnedTargetIdx)
		}
		vc.itemCount = -1
		vc.rawAxisInvalid = true
		if v := validateVirtualScrollConfig(vc); !errors.Is(v.blockingErr, errVirtualScrollInvalidItemCount) || !errors.Is(v.axisErr, errVirtualScrollInvalidAxis) {
			t.Fatalf("negative count + invalid axis = %+v", v)
		}

		vc.itemCount = 10
		vc.rawAxisInvalid = false
		if v := validateVirtualScrollConfig(vc); !errors.Is(v.blockingErr, errVirtualScrollInvalidExtentMode) {
			t.Fatalf("neither extent mode = %+v", v)
		}
		vc.itemExtent = 20
		vc.itemExtentAt = func(int) float32 { return 20 }
		if v := validateVirtualScrollConfig(vc); !errors.Is(v.blockingErr, errVirtualScrollInvalidExtentMode) {
			t.Fatalf("both extent modes = %+v", v)
		}
		vc.itemExtentAt = nil
		vc.itemExtent = -5
		if v := validateVirtualScrollConfig(vc); !errors.Is(v.blockingErr, errVirtualScrollInvalidExtentMode) {
			t.Fatalf("negative fixed extent = %+v", v)
		}
		vc.itemExtent = float32(math.NaN())
		if v := validateVirtualScrollConfig(vc); !errors.Is(v.blockingErr, errVirtualScrollInvalidExtentMode) {
			t.Fatalf("NaN fixed extent = %+v", v)
		}
		vc.itemExtent = 0
		vc.itemExtentAt = func(int) float32 { return 20 }
		vc.itemCount = maxVariableExtentItems + 1
		vc.buildItem = dummyBuild
		vOver := validateVirtualScrollConfig(vc)
		if !errors.Is(vOver.blockingErr, ErrInvalidInput) || !errors.Is(vOver.blockingErr, errVirtualScrollVariableItemCountExceeded) || vOver.mode != virtualExtentInvalid {
			t.Fatalf("DE-1 1_000_001 = %+v, want ErrInvalidInput + virtualExtentInvalid", vOver)
		}
		vc.itemCount = maxVariableExtentItems
		if vCap := validateVirtualScrollConfig(vc); vCap.blockingErr != nil || vCap.mode != virtualExtentVariable {
			t.Fatalf("DE-1 1_000_000 = %+v, want valid variable", vCap)
		}
		vc.buildItem = nil
		if vNilBuild := validateVirtualScrollConfig(vc); !errors.Is(vNilBuild.blockingErr, errVirtualScrollNilBuildItem) {
			t.Fatalf("nil BuildItem = %+v", vNilBuild)
		}
	})

	t.Run("tie-aware non-bottom window mounts absorbed tail row 64", func(t *testing.T) {
		t.Parallel()
		big := float32(1e35)
		vc := newVirtualScrollCold()
		vc.itemCount = 65
		vc.itemExtentAt = func(i int) float32 {
			if i == 0 {
				return big
			}
			if i == 64 {
				return 40
			}
			return 0
		}
		vc.buildItem = dummyBuild
		vc.extents.rebuild(vc.itemCount, vc.itemExtentAt)
		vc.extentsValid = true
		padEnd := float32(1e32)
		maxLog := vc.extents.totalExtent() + float64(padEnd) - 100
		res := computeVirtualWindow(vc, &vc.extents, float64(big), maxLog, 100, 0, padEnd, 0, false, 0, -1, nil)
		if !res.hasWindow || res.truncated || !slices.Equal(res.indices, []int{64}) {
			t.Fatalf("[1e35,0x63,40] non-bottom window = %+v, want indices=[64]", res)
		}
	})

	t.Run("fixed vs variable remBudget equivalence under large leading padding", func(t *testing.T) {
		t.Parallel()
		const (
			itemCount = 5000
			ext       = float32(0.01)
			vpMain    = float32(100)
			padStart  = float32(80)
		)
		fixedVC := newVirtualScrollCold()
		fixedVC.itemCount = itemCount
		fixedVC.itemExtent = ext
		fixedVC.buildItem = dummyBuild

		varVC := newVirtualScrollCold()
		varVC.itemCount = itemCount
		varVC.itemExtentAt = func(int) float32 { return ext }
		varVC.buildItem = dummyBuild
		varVC.extents.rebuild(itemCount, varVC.itemExtentAt)
		varVC.extentsValid = true

		fixRes := computeVirtualWindow(fixedVC, nil, 0, 1000, vpMain, padStart, 0, 0, false, 0, -1, nil)
		varRes := computeVirtualWindow(varVC, &varVC.extents, 0, 1000, vpMain, padStart, 0, 0, false, 0, -1, nil)
		if fixRes.truncated || varRes.truncated {
			t.Fatalf("large leading padding must not falsely truncate 4096: fix=%+v var=%+v", fixRes, varRes)
		}
		if !fixRes.hasWindow || !varRes.hasWindow || fixRes.rawStart != varRes.rawStart || fixRes.rawEnd != varRes.rawEnd {
			t.Fatalf("fixed vs variable remBudget mismatch: fix=[%d..%d] var=[%d..%d]",
				fixRes.rawStart, fixRes.rawEnd, varRes.rawStart, varRes.rawEnd)
		}
	})

	t.Run("zero-extent gaps do not consume 4096 quota", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			count  int
			extFn  func(int) float32
			want   []int
			atEnd  bool
			vpMain float32
		}{
			{
				name:  "[40,0x5000,40]",
				count: 5002,
				extFn: func(i int) float32 {
					if i == 0 || i == 5001 {
						return 40
					}
					return 0
				},
				want:   []int{0, 5001},
				vpMain: 100,
			},
			{
				name:  "[60,0x5000,60] atBottom",
				count: 5002,
				extFn: func(i int) float32 {
					if i == 0 || i == 5001 {
						return 60
					}
					return 0
				},
				want:   []int{0, 5001},
				atEnd:  true,
				vpMain: 100,
			},
			{
				name:  "[0x5000,40]",
				count: 5001,
				extFn: func(i int) float32 {
					if i == 5000 {
						return 40
					}
					return 0
				},
				want:   []int{5000},
				vpMain: 100,
			},
		}
		for _, tc := range cases {
			vc := newVirtualScrollCold()
			vc.itemCount = tc.count
			vc.itemExtentAt = tc.extFn
			vc.buildItem = dummyBuild
			vc.extents.rebuild(tc.count, tc.extFn)
			maxLog := max(0.0, vc.extents.totalExtent()-float64(tc.vpMain))
			off := 0.0
			if tc.atEnd {
				off = maxLog
			}
			res := computeVirtualWindow(vc, &vc.extents, off, maxLog, tc.vpMain, 0, 0, 0, false, 4, -1, nil)
			if res.truncated || !res.hasWindow || !slices.Equal(res.indices, tc.want) {
				t.Fatalf("%s: got %+v, want indices=%v truncated=false", tc.name, res, tc.want)
			}
		}
	})

	t.Run("tiny extent no int overflow MaxInt overscan clamp and 4096 truncation", func(t *testing.T) {
		t.Parallel()
		// ItemCount=10, ItemExtent=1e-30 must not overflow int(reqF) or falsely truncate.
		vcTiny := newVirtualScrollCold()
		vcTiny.itemCount = 10
		vcTiny.itemExtent = 1e-30
		vcTiny.buildItem = dummyBuild
		resTiny := computeVirtualWindow(vcTiny, nil, 0, 0, 100, 0, 0, 0, false, 0, -1, nil)
		if resTiny.truncated || !resTiny.hasWindow || resTiny.winStart != 0 || resTiny.winEnd != 9 {
			t.Fatalf("tiny extent = %+v, want [0..9] truncated=false", resTiny)
		}
		// Empty viewport cases.
		for _, vp := range []float32{0, -10, float32(math.NaN()), float32(math.Inf(1))} {
			if r := computeVirtualWindow(vcTiny, nil, 0, 0, vp, 0, 0, 0, false, 0, -1, nil); r.hasWindow || r.nextPinnedTarget != -1 {
				t.Fatalf("vp=%v must return empty window, got %+v", vp, r)
			}
		}
		if r := computeVirtualWindow(nil, nil, 0, 0, 100, 0, 0, 0, false, 0, -1, nil); r.hasWindow {
			t.Fatalf("nil vc must return empty window")
		}

		// 5000x1px at top and bottom (fixed) -> truncated at 4096.
		vc5k := newVirtualScrollCold()
		vc5k.itemCount = 5000
		vc5k.itemExtent = 1
		vc5k.buildItem = dummyBuild
		resTop := computeVirtualWindow(vc5k, nil, 0, 500, 4500, 0, 0, 0, false, 10, -1, nil)
		if !resTop.truncated || resTop.winStart != 0 || resTop.winEnd != 4095 {
			t.Fatalf("5000x1px top = %+v, want [0..4095] truncated=true", resTop)
		}
		resBot := computeVirtualWindow(vc5k, nil, 500, 500, 4500, 0, 0, 0, false, 10, -1, nil)
		if !resBot.truncated || resBot.winStart != 904 || resBot.winEnd != 4999 {
			t.Fatalf("5000x1px bottom = %+v, want [904..4999] truncated=true", resBot)
		}
		// atBottom with bottomRowBudget <= 0 -> empty.
		resPadEnd := computeVirtualWindow(vc5k, nil, 500, 500, 100, 0, 100, 0, false, 0, -1, nil)
		if resPadEnd.hasWindow {
			t.Fatalf("atBottom bottomRowBudget<=0 must have empty window, got %+v", resPadEnd)
		}

		// Fixed math.MaxInt items + overscan clamping (-1 / 0 / 64 / 65).
		vcMax := newVirtualScrollCold()
		vcMax.itemCount = math.MaxInt
		vcMax.itemExtent = 20
		vcMax.overscan = 65
		vcMax.buildItem = dummyBuild
		rNeg := computeVirtualWindow(vcMax, nil, 2000, 1e12, 100, 0, 0, 0, false, -1, -1, nil)
		rZero := computeVirtualWindow(vcMax, nil, 2000, 1e12, 100, 0, 0, 0, false, 0, -1, nil)
		r64 := computeVirtualWindow(vcMax, nil, 2000, 1e12, 100, 0, 0, 0, false, 64, -1, nil)
		r65 := computeVirtualWindow(vcMax, nil, 2000, 1e12, 100, 0, 0, 0, false, 65, -1, nil)
		if rNeg.winStart != rZero.winStart || rNeg.winEnd != rZero.winEnd {
			t.Fatalf("overscan -1 must equal 0: %+v vs %+v", rNeg, rZero)
		}
		if r64.winStart != r65.winStart || r64.winEnd != r65.winEnd || r64.winStart != 100-64 || r64.winEnd != 104+64 {
			t.Fatalf("overscan 64/65 clamp mismatch: r64=%+v r65=%+v", r64, r65)
		}
	})

	t.Run("discrete pinnedTargetIdx and overscan yield within 4096", func(t *testing.T) {
		t.Parallel()
		// 4090 positive 1px rows + 0px target at index 0 + overscan 10 -> 4096 total -> pin yields 1 overscan slot.
		vc := newVirtualScrollCold()
		vc.itemCount = 4120
		vc.itemExtentAt = func(i int) float32 {
			if i == 0 {
				return 0
			}
			return 1
		}
		vc.buildItem = dummyBuild
		vc.extents.rebuild(vc.itemCount, vc.itemExtentAt)
		vc.extentsValid = true

		res := computeVirtualWindow(vc, &vc.extents, 0, 100, 4090, 0, 0, 0, false, 10, 0, make([]int, 0, 4096))
		if !res.hasWindow || !res.hasPinnedTarget || res.pinnedTargetIdx != 0 || res.nextPinnedTarget != 0 {
			t.Fatalf("pinnedTargetIdx not preserved: %+v", res)
		}
		if len(res.indices)+1 != maxVirtualWindowRows {
			t.Fatalf("positive(%d) + pin(1) = %d, want %d", len(res.indices), len(res.indices)+1, maxVirtualWindowRows)
		}
		if res.winStart != 1 {
			t.Fatalf("pin must not expand winStart: got %d, want 1", res.winStart)
		}
		// Out-of-view pinned target clears nextPinnedTarget.
		resOut := computeVirtualWindow(vc, &vc.extents, 50, 100, 100, 0, 0, 0, false, 2, 0, nil)
		if resOut.hasPinnedTarget || resOut.nextPinnedTarget != -1 {
			t.Fatalf("out-of-view pin must clear: %+v", resOut)
		}
		// Positive-extent pinned target clears.
		resPos := computeVirtualWindow(vc, &vc.extents, 0, 100, 100, 0, 0, 0, false, 2, 5, nil)
		if resPos.hasPinnedTarget || resPos.nextPinnedTarget != -1 {
			t.Fatalf("positive-extent pin must clear: %+v", resPos)
		}
		// All-zero list mounts discrete pinned target alone.
		vcZero := newVirtualScrollCold()
		vcZero.itemCount = 5
		vcZero.itemExtentAt = func(int) float32 { return 0 }
		vcZero.buildItem = dummyBuild
		vcZero.extents.rebuild(5, vcZero.itemExtentAt)
		resZero := computeVirtualWindow(vcZero, &vcZero.extents, 0, 0, 100, 0, 0, 200, true, 0, 2, nil)
		if resZero.hasWindow || !resZero.hasPinnedTarget || resZero.pinnedTargetIdx != 2 || resZero.nextPinnedTarget != 2 {
			t.Fatalf("all-zero discrete pin = %+v, want pinned=2", resZero)
		}
		// Non-finite RTL placement rejects pinned target.
		resNonFinite := computeVirtualWindow(vcZero, &vcZero.extents, 0, 0, 100, 0, 0, float32(math.Inf(1)), true, 0, 2, nil)
		if resNonFinite.hasPinnedTarget || resNonFinite.nextPinnedTarget != -1 {
			t.Fatalf("non-finite RTL pin must clear: %+v", resNonFinite)
		}
	})

	t.Run("VirtualScrollElement fields and VirtualScrollContext liveness", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		gk := NewGlobalKey()
		ctrl := NewScrollController()
		wheelFn := func(*Cx, WheelEvent) bool { return false }
		el := VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			Controller: ctrl,
			ItemCount:  5,
			ItemExtent: 20,
			BuildItem:  dummyBuild,
		}).
			Style(NewStyle().Width(100).Build()).
			Paint(PaintBindings{Opacity: NewState[float32](1)}).
			Ref(ref).
			ID("vs-id").
			ScopeID("vs-scope").
			Key("vs-key").
			GlobalKey(gk).
			Private().
			Disabled(true).
			Focusable(true).
			OnWheel(wheelFn)
		if el.isNilElem() || el.spec.Controller != ctrl || el.style.s0 == nil || el.paint == nil ||
			el.ref != ref || el.id != "vs-id" || el.scopeID != "vs-scope" || el.key != "vs-key" ||
			!el.hasKey || el.globalKey != gk || !el.private || !el.disabled || !el.focusable || el.onWheel == nil {
			t.Fatalf("VirtualScrollElement fluent fields mismatch: %+v", el)
		}
		el.Paint(PaintBindings{})
		if el.paint != nil {
			t.Fatal("empty PaintBindings must clear el.paint")
		}
		if !(*VirtualScrollElement)(nil).isNilElem() {
			t.Fatal("nil VirtualScrollElement must report isNilElem() == true")
		}

		appA := NewApp()
		appB := NewApp()
		envKey := NewEnvironmentKey("default-v")
		baseCx := newCx(appA).withEnv(envKey.id, "scoped-v", nil)
		tok := &ctxLiveness{}
		tok.live.Store(true)
		fixedCold := newVirtualScrollCold()
		fixedCold.itemCount = 3
		fixedCold.itemExtent = 24
		vcFixed := &VirtualScrollContext{
			app:          appA,
			cx:           baseCx,
			vc:           fixedCold,
			viewport:     Size{Width: 100, Height: 200},
			scale:        2,
			scrollOffset: Point{X: 0, Y: 12},
			liveness:     tok,
		}
		if vcFixed.Cx() != baseCx || vcFixed.Viewport() != (Size{Width: 100, Height: 200}) ||
			vcFixed.Scale() != 2 || vcFixed.ScrollOffset() != (Point{X: 0, Y: 12}) {
			t.Fatal("live VirtualScrollContext getters mismatch")
		}
		if ext, ok := vcFixed.ItemExtent(1); !ok || ext != 24 {
			t.Fatalf("fixed ItemExtent(1) = (%v, %v), want (24, true)", ext, ok)
		}
		if _, ok := vcFixed.ItemExtent(3); ok {
			t.Fatal("fixed ItemExtent(3) must be false")
		}
		if val, ok := vcFixed.readEnvironment(envKey.id); !ok || val != "scoped-v" {
			t.Fatalf("live readEnvironment = (%v, %v), want (scoped-v, true)", val, ok)
		}
		vcFixed.recordRead(nil)

		var varExt blockedExtentIndex
		varExt.rebuild(2, func(i int) float32 { return float32(10 * (i + 1)) })
		vcVar := &VirtualScrollContext{
			app:      appA,
			cx:       baseCx,
			extents:  &varExt,
			liveness: tok,
		}
		if ext, ok := vcVar.ItemExtent(1); !ok || ext != 20 {
			t.Fatalf("var ItemExtent(1) = (%v, %v), want (20, true)", ext, ok)
		}
		if _, ok := vcVar.ItemExtent(-1); ok {
			t.Fatal("var ItemExtent(-1) must be false")
		}

		// Live cross-app check via appB.Batch.
		panicked := false
		appB.Batch(func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			_ = vcFixed.Viewport()
		})
		if !panicked {
			t.Fatal("live VirtualScrollContext inside appB.Batch must panic cross-app")
		}

		// Expire liveness -> zero-value no-ops on owning App, still panics cross-App.
		tok.live.Store(false)
		if vcFixed.Cx() != nil || vcFixed.Viewport() != (Size{}) || vcFixed.Scale() != 0 ||
			vcFixed.ScrollOffset() != (Point{}) {
			t.Fatal("expired VirtualScrollContext must return zero values")
		}
		if ext, ok := vcFixed.ItemExtent(0); ok || ext != 0 {
			t.Fatalf("expired ItemExtent = (%v, %v), want (0, false)", ext, ok)
		}
		if val, ok := vcFixed.readEnvironment(envKey.id); ok || val != nil {
			t.Fatalf("expired readEnvironment = (%v, %v), want (nil, false)", val, ok)
		}
		vcFixed.recordRead(nil)

		panickedExpired := false
		appB.Batch(func() {
			defer func() {
				if r := recover(); r != nil {
					panickedExpired = true
				}
			}()
			_ = vcFixed.Cx()
		})
		if !panickedExpired {
			t.Fatal("expired VirtualScrollContext inside appB.Batch must still panic cross-app")
		}

		var nilVC *VirtualScrollContext
		if nilVC.Cx() != nil || nilVC.Viewport() != (Size{}) || nilVC.Scale() != 0 || nilVC.ScrollOffset() != (Point{}) {
			t.Fatal("nil VirtualScrollContext must return zero values")
		}
		if _, ok := nilVC.ItemExtent(0); ok {
			t.Fatal("nil VirtualScrollContext.ItemExtent must return false")
		}
	})
}
