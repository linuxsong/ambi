package core

import (
	"testing"
	"unsafe"
)

func TestFlagAndEnumRegistries(t *testing.T) {
	t.Parallel()

	t.Run("inheritedDirtyMask preserves bit 6 tombstone and stable high bits", func(t *testing.T) {
		t.Parallel()
		entries := []struct {
			name string
			bit  inheritedDirtyMask
			want inheritedDirtyMask
		}{
			{"inhTheme", inhTheme, 1 << 0},
			{"inhTextStyle", inhTextStyle, 1 << 1},
			{"inhTextColor", inhTextColor, 1 << 2},
			{"inhDisabled", inhDisabled, 1 << 3},
			{"inhHidden", inhHidden, 1 << 4},
			{"inhPrivate", inhPrivate, 1 << 5},
			// bit 6 (1 << 6) is permanently reserved as a tombstone for retired inhControlSize.
			{"inhLayoutDir", inhLayoutDir, 1 << 7},
			{"inhFallback", inhFallback, 1 << 8},
			{"inhInteraction", inhInteraction, 1 << 9},
			{"inhFocusExcluded", inhFocusExcluded, 1 << 10},
		}
		var union inheritedDirtyMask
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier bit in %#x", e.name, union)
			}
			union |= e.bit
		}
		const tombstone inheritedDirtyMask = 1 << 6
		if inhAll&tombstone != 0 {
			t.Fatalf("inhAll (%#x) must not contain retired bit 6 tombstone", inhAll)
		}
		if inhAll != union {
			t.Fatalf("inhAll = %#x, want %#x", inhAll, union)
		}
		if uint16(inhAll) > arenaFlagInhMask {
			t.Fatalf("inhAll (%#x) exceeds arenaFlagInhMask (%#x)", inhAll, arenaFlagInhMask)
		}
	})

	t.Run("PartStyleFlags bit positions", func(t *testing.T) {
		t.Parallel()
		entries := []struct {
			name string
			bit  PartStyleFlags
			want PartStyleFlags
		}{
			{"PartChecked", PartChecked, 1 << 0},
			{"PartSelected", PartSelected, 1 << 1},
			{"PartHighlighted", PartHighlighted, 1 << 2},
			{"PartNoSelectedBaseHover", PartNoSelectedBaseHover, 1 << 3},
			{"PartSkipDisabled", PartSkipDisabled, 1 << 4},
			{"PartSkipHoverActive", PartSkipHoverActive, 1 << 5},
		}
		var union PartStyleFlags
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier bit", e.name)
			}
			union |= e.bit
		}
	})

	t.Run("semNodeFlags uint32 bit ownership 0..21", func(t *testing.T) {
		t.Parallel()
		if got := unsafe.Sizeof(semNodeFlags(0)); got != 4 {
			t.Fatalf("sizeof(semNodeFlags) = %d, want 4 (uint32)", got)
		}
		entries := []struct {
			name string
			bit  semNodeFlags
			want semNodeFlags
		}{
			{"semFlagDisabled", semFlagDisabled, 1 << 0},
			{"semFlagReadOnly", semFlagReadOnly, 1 << 1},
			{"semFlagRequired", semFlagRequired, 1 << 2},
			{"semFlagInvalid", semFlagInvalid, 1 << 3},
			{"semFlagFocused", semFlagFocused, 1 << 4},
			{"semFlagSelected", semFlagSelected, 1 << 5},
			{"semFlagSecure", semFlagSecure, 1 << 6},
			{"semFlagModal", semFlagModal, 1 << 7},
			{"semFlagBusy", semFlagBusy, 1 << 8},
			{"semFlagPrivate", semFlagPrivate, 1 << 9},
			{"semFlagMultiselectable", semFlagMultiselectable, 1 << 10},
			{"semFlagLiveAtomic", semFlagLiveAtomic, 1 << 11},
			{"semFlagExpandedVal", semFlagExpandedVal, 1 << 12},
			{"semFlagEditable", semFlagEditable, 1 << 13},
			{"semFlagMultiline", semFlagMultiline, 1 << 14},
			{"semFlagScroller", semFlagScroller, 1 << 15},
			{"semFlagHighlightableSuggestion", semFlagHighlightableSuggestion, 1 << 16},
			{"semFlagGridView", semFlagGridView, 1 << 17},
			{"semFlagLabelFromRelation", semFlagLabelFromRelation, 1 << 18},
			{"semFlagDescFromRelation", semFlagDescFromRelation, 1 << 19},
			{"semFlagLabelDerivedPrivate", semFlagLabelDerivedPrivate, 1 << 20},
			{"semFlagDescDerivedPrivate", semFlagDescDerivedPrivate, 1 << 21},
		}
		var union semNodeFlags
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier bit", e.name)
			}
			union |= e.bit
		}
	})

	t.Run("semFieldPresence and semRarePresentMask", func(t *testing.T) {
		t.Parallel()
		entries := []struct {
			name string
			bit  semFieldPresence
			want semFieldPresence
		}{
			{"semHasRange", semHasRange, 1 << 0},
			{"semHasExpanded", semHasExpanded, 1 << 1},
			{"semHasIndex", semHasIndex, 1 << 2},
			{"semHasCount", semHasCount, 1 << 3},
			{"semHasRowIndex", semHasRowIndex, 1 << 4},
			{"semHasColumnIndex", semHasColumnIndex, 1 << 5},
			{"semHasRowCount", semHasRowCount, 1 << 6},
			{"semHasColumnCount", semHasColumnCount, 1 << 7},
			{"semHasLabelledBy", semHasLabelledBy, 1 << 8},
			{"semHasDescribedBy", semHasDescribedBy, 1 << 9},
		}
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
		}
		wantRare := semHasRange | semHasIndex | semHasCount |
			semHasRowIndex | semHasColumnIndex | semHasRowCount | semHasColumnCount |
			semHasLabelledBy | semHasDescribedBy
		if semRarePresentMask != wantRare {
			t.Fatalf("semRarePresentMask = %#x, want %#x", semRarePresentMask, wantRare)
		}
		if semRarePresentMask&semHasExpanded != 0 {
			t.Fatal("semRarePresentMask must not include semHasExpanded")
		}
	})

	t.Run("ControlSize, internalTimerKind, timerLimitMask, and timer budgets", func(t *testing.T) {
		t.Parallel()
		if ControlSizeInherit != 0 || ControlSizeCompact != 1 || ControlSizeRegular != 2 || ControlSizeLarge != 3 {
			t.Fatalf("ControlSize enum drift: %d %d %d %d",
				ControlSizeInherit, ControlSizeCompact, ControlSizeRegular, ControlSizeLarge)
		}
		if internalTimerScrollbar != 0 || internalTimerMotion != 1 || internalTimerEdgeScroll != 2 ||
			internalTimerCaretBlink != 3 || internalTimerTextSelect != 4 || internalTimerAnimSettle != 5 {
			t.Fatalf("internalTimerKind enum drift: %d %d %d %d %d %d",
				internalTimerScrollbar, internalTimerMotion, internalTimerEdgeScroll,
				internalTimerCaretBlink, internalTimerTextSelect, internalTimerAnimSettle)
		}
		if internalTimerMetaColorNonLoop != 1<<0 || internalTimerMetaAnimDelayWake != 1<<1 {
			t.Fatalf("internalTimerMeta drift: color=%#x delay=%#x", internalTimerMetaColorNonLoop, internalTimerMetaAnimDelayWake)
		}
		if unsafe.Sizeof(uintptr(0)) == 8 {
			if got := unsafe.Sizeof(internalTimerEntry{}); got != 72 {
				t.Fatalf("sizeof(internalTimerEntry) = %d, want 72", got)
			}
		}
		if timerLimitUser != 1<<0 || timerLimitInternal != 1<<1 || timerLimitUser&timerLimitInternal != 0 {
			t.Fatalf("timerLimitMask drift: user=%#x internal=%#x", timerLimitUser, timerLimitInternal)
		}
		if maxTimersPerTurn != 256 || maxTimersPerAdvance != 1024 ||
			maxInternalTimersPerTurn != 512 || maxInternalTimersPerAdvance != 2048 {
			t.Fatalf("timer budget constant drift: user=(%d,%d) internal=(%d,%d)",
				maxTimersPerTurn, maxTimersPerAdvance, maxInternalTimersPerTurn, maxInternalTimersPerAdvance)
		}
	})

	t.Run("textSpanFlags bit positions and SpanRole order", func(t *testing.T) {
		t.Parallel()
		if got := unsafe.Sizeof(textSpanFlags(0)); got != 1 {
			t.Fatalf("sizeof(textSpanFlags) = %d, want 1 (uint8)", got)
		}
		entries := []struct {
			name string
			bit  textSpanFlags
			want textSpanFlags
		}{
			{"spanFlagHasColor", spanFlagHasColor, 1 << 0},
			{"spanFlagItalic", spanFlagItalic, 1 << 1},
			{"spanFlagUnderline", spanFlagUnderline, 1 << 2},
			{"spanFlagStrike", spanFlagStrike, 1 << 3},
			{"spanUnderlineMask", spanUnderlineMask, 0x7 << 4},
		}
		var union textSpanFlags
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier bit in %#x", e.name, union)
			}
			union |= e.bit
		}
		if spanUnderlineShift != 4 {
			t.Fatalf("spanUnderlineShift = %d, want 4", spanUnderlineShift)
		}
		if SpanRoleNone != 0 || SpanRoleCode != 1 || SpanRoleEmphasis != 2 || SpanRoleStrong != 3 ||
			SpanRoleMark != 4 || SpanRoleInsertion != 5 || SpanRoleDeletion != 6 {
			t.Fatalf("SpanRole enum drift: %d %d %d %d %d %d %d",
				SpanRoleNone, SpanRoleCode, SpanRoleEmphasis, SpanRoleStrong,
				SpanRoleMark, SpanRoleInsertion, SpanRoleDeletion)
		}
	})

	t.Run("nodeFlags, subtreeFlags, and divFlag cross-line bit registry", func(t *testing.T) {
		t.Parallel()
		if got := unsafe.Sizeof(nodeFlags(0)); got != 8 {
			t.Fatalf("sizeof(nodeFlags) = %d, want 8 (uint64)", got)
		}
		nodeEntries := []struct {
			name string
			bit  nodeFlags
			want nodeFlags
		}{
			{"flagMounted", flagMounted, 1 << 0},
			{"flagOwnPrivate", flagOwnPrivate, 1 << 1},
			{"flagDead", flagDead, 1 << 2},
			{"flagPrivate", flagPrivate, 1 << 3},
			{"flagHidden", flagHidden, 1 << 4},
			{"flagOwnHidden", flagOwnHidden, 1 << 5},
			{"flagDisabled", flagDisabled, 1 << 6},
			{"flagOwnDisabled", flagOwnDisabled, 1 << 7},
			{"flagOpaque", flagOpaque, 1 << 8},
			{"flagClips", flagClips, 1 << 9},
			{"flagHasHover", flagHasHover, 1 << 10},
			{"flagHasFocus", flagHasFocus, 1 << 11},
			{"flagHasActive", flagHasActive, 1 << 12},
			{"flagRedacted", flagRedacted, 1 << 13},
			{"flagInErrorFallback", flagInErrorFallback, 1 << 14},
			{"flagFocusable", flagFocusable, 1 << 15},
			{"flagScrollable", flagScrollable, 1 << 16},
			{"flagStyleHidden", flagStyleHidden, 1 << 17},
			{"flagCollapsed", flagCollapsed, 1 << 18},
			{"flagHasDragging", flagHasDragging, 1 << 19},
			{"flagStylePresented", flagStylePresented, 1 << 20},
			{"flagIgnorePointer", flagIgnorePointer, 1 << 21},
			{"flagRovingActive", flagRovingActive, 1 << 22},
			{"flagInteractionScope", flagInteractionScope, 1 << 23},
			{"flagInheritInteraction", flagInheritInteraction, 1 << 24},
			{"flagBlockActivation", flagBlockActivation, 1 << 25},
			{"flagOwnFocusExcluded", flagOwnFocusExcluded, 1 << 26},
			{"flagFocusExcluded", flagFocusExcluded, 1 << 27},
			{"flagHasDragOver", flagHasDragOver, 1 << 28},
			{"flagSelectableText", flagSelectableText, 1 << 29},
			{"flagSelectionScope", flagSelectionScope, 1 << 30},
			{"flagSelectionExcluded", flagSelectionExcluded, 1 << 31},
			{"flagHasFocusWithin", flagHasFocusWithin, 1 << 32},
			{"flagRovingExcluded", flagRovingExcluded, 1 << 33},
		}
		var nodeUnion nodeFlags
		for _, e := range nodeEntries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if nodeUnion&e.bit != 0 {
				t.Fatalf("%s collides with earlier nodeFlags bit", e.name)
			}
			nodeUnion |= e.bit
		}
		const reservedNodeBits nodeFlags = 0
		if nodeUnion&reservedNodeBits != 0 {
			t.Fatalf("nodeFlags union (%#x) overlaps reserved bits (%#x)", nodeUnion, reservedNodeBits)
		}
		const wantAssigned nodeFlags = (1 << 34) - 1
		if nodeUnion != wantAssigned {
			t.Fatalf("nodeFlags union = %#x, want bits 0..33 assigned (%#x)", nodeUnion, wantAssigned)
		}
		if subHasPrivate != 1<<0 || subHasOpaque != 1<<1 || subHasFocus != 1<<2 || subRovingActive != 1<<3 || subHasSelectionScope != 1<<4 || subRovingExcluded != 1<<5 {
			t.Fatalf("subtreeFlags drift: %#x %#x %#x %#x %#x %#x", subHasPrivate, subHasOpaque, subHasFocus, subRovingActive, subHasSelectionScope, subRovingExcluded)
		}
		if divFlagInteractionScope != 1<<0 || divFlagInheritInteraction != 1<<1 || divFlagBlockActivation != 1<<2 || divFlagExcludeFocus != 1<<3 {
			t.Fatalf("divFlag drift: %#x %#x %#x %#x", divFlagInteractionScope, divFlagInheritInteraction, divFlagBlockActivation, divFlagExcludeFocus)
		}
	})

	t.Run("semActionMask bit positions and semActionNames cap", func(t *testing.T) {
		t.Parallel()
		entries := []struct {
			name string
			bit  semActionMask
			want semActionMask
		}{
			{"semActActivate", semActActivate, 1 << 0},
			{"semActToggle", semActToggle, 1 << 1},
			{"semActFocus", semActFocus, 1 << 2},
			{"semActSetValue", semActSetValue, 1 << 3},
			{"semActIncrement", semActIncrement, 1 << 4},
			{"semActDecrement", semActDecrement, 1 << 5},
			{"semActExpand", semActExpand, 1 << 6},
			{"semActCollapse", semActCollapse, 1 << 7},
			{"semActContextMenu", semActContextMenu, 1 << 8},
			{"semActSelect", semActSelect, 1 << 9},
			{"semActDeselect", semActDeselect, 1 << 10},
			{"semActFocusEligible", semActFocusEligible, 1 << 11},
		}
		var union semActionMask
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier semActionMask bit", e.name)
			}
			union |= e.bit
		}
		if len(semActionNames) != 11 {
			t.Fatalf("len(semActionNames) = %d, want 11 (semActFocusEligible folds into focus)", len(semActionNames))
		}
	})

	t.Run("style set[1] paintRare bits including sFocusRing", func(t *testing.T) {
		t.Parallel()
		if sFocusRing != 1<<41 {
			t.Fatalf("sFocusRing = %#x, want %#x", sFocusRing, uint64(1<<41))
		}
		if sElevation != 1<<47 {
			t.Fatalf("sElevation = %#x, want %#x", sElevation, uint64(1<<47))
		}
		wantPaintRare := sShadow | sRadiusLogical | sFocusRing | sElevation
		if paintRareBits != wantPaintRare {
			t.Fatalf("paintRareBits = %#x, want %#x", paintRareBits, wantPaintRare)
		}
	})

	t.Run("semanticsSpec setMask relation bits 41..42 and disabled bit 46", func(t *testing.T) {
		t.Parallel()
		if semSetLabelledBy != 1<<41 || semSetDescribedBy != 1<<42 {
			t.Fatalf("setMask drift: labelledBy=%#x describedBy=%#x", semSetLabelledBy, semSetDescribedBy)
		}
		if semSetDisabled != 1<<46 {
			t.Fatalf("semSetDisabled = %#x, want %#x", semSetDisabled, uint64(1<<46))
		}
		if semAgentMetaPhysDisabled != 1<<4 {
			t.Fatalf("semAgentMetaPhysDisabled = %#x, want %#x", semAgentMetaPhysDisabled, uint8(1<<4))
		}
		if semAgentMetaPhysDisabled&(semAgentMetaBlockedByOverlay|semAgentMetaHasOnExpand|semAgentMetaActivateCapMask) != 0 {
			t.Fatalf("semAgentMetaPhysDisabled overlaps existing meta bits: %#x", semAgentMetaPhysDisabled)
		}
	})

	t.Run("nodeKind iota order", func(t *testing.T) {
		t.Parallel()
		kinds := []struct {
			name string
			got  nodeKind
			want nodeKind
			tag  string
		}{
			{"kindDiv", kindDiv, 0, "div"},
			{"kindText", kindText, 1, "text"},
			{"kindComponent", kindComponent, 2, "component"},
			{"kindFunc", kindFunc, 3, "func"},
			{"kindErrorBoundary", kindErrorBoundary, 4, "error-boundary"},
			{"kindOverlay", kindOverlay, 5, "overlay"},
			{"kindEditableText", kindEditableText, 6, "editable-text"},
			{"kindScrollView", kindScrollView, 7, "scroll-view"},
			{"kindCanvas", kindCanvas, 8, "canvas"},
			{"kindOverflowRow", kindOverflowRow, 9, "overflow-row"},
			{"kindTextLink", kindTextLink, 10, "link"},
			{"kindPinnedRow", kindPinnedRow, 11, "pinned-row"},
			{"kindVirtualScroll", kindVirtualScroll, 12, "virtual-scroll"},
			{"kindLayoutBuilder", kindLayoutBuilder, 13, "layout-builder"},
		}
		for _, k := range kinds {
			if k.got != k.want {
				t.Fatalf("%s = %d, want %d", k.name, k.got, k.want)
			}
			if gotTag := kindTagName(k.got); gotTag != k.tag {
				t.Fatalf("kindTagName(%s) = %q, want %q", k.name, gotTag, k.tag)
			}
		}
	})

	t.Run("dirtyFlags 16-bit ownership 0..15", func(t *testing.T) {
		t.Parallel()
		if got := unsafe.Sizeof(dirtyFlags(0)); got != 2 {
			t.Fatalf("sizeof(dirtyFlags) = %d, want 2 (uint16)", got)
		}
		entries := []struct {
			name string
			bit  dirtyFlags
			want dirtyFlags
		}{
			{"dirtyReconcile", dirtyReconcile, 1 << 0},
			{"subDirtyReconcile", subDirtyReconcile, 1 << 1},
			{"dirtyStyle", dirtyStyle, 1 << 2},
			{"subDirtyStyle", subDirtyStyle, 1 << 3},
			{"dirtyLayout", dirtyLayout, 1 << 4},
			{"subDirtyLayout", subDirtyLayout, 1 << 5},
			{"dirtyPaint", dirtyPaint, 1 << 6},
			{"subDirtyPaint", subDirtyPaint, 1 << 7},
			{"dirtySemantics", dirtySemantics, 1 << 8},
			{"dirtySummary", dirtySummary, 1 << 9},
			{"subDirtySummary", subDirtySummary, 1 << 10},
			{"subDirtyOverlay", subDirtyOverlay, 1 << 11},
			{"subDirtySemantics", subDirtySemantics, 1 << 12},
			{"subDirtyCanvasCheck", subDirtyCanvasCheck, 1 << 13},
			{"dirtyPostLayout", dirtyPostLayout, 1 << 14},
			{"subDirtyPostLayout", subDirtyPostLayout, 1 << 15},
		}
		var union dirtyFlags
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier bit in %#x", e.name, union)
			}
			union |= e.bit
		}
	})

	t.Run("overlayDirtyFlags 16-bit ownership 0..9", func(t *testing.T) {
		t.Parallel()
		if got := unsafe.Sizeof(overlayDirtyFlags(0)); got != 2 {
			t.Fatalf("sizeof(overlayDirtyFlags) = %d, want 2 (uint16)", got)
		}
		entries := []struct {
			name string
			bit  overlayDirtyFlags
			want overlayDirtyFlags
		}{
			{"ovDirtySpec", ovDirtySpec, 1 << 0},
			{"ovDirtyContent", ovDirtyContent, 1 << 1},
			{"ovDirtySubReconcile", ovDirtySubReconcile, 1 << 2},
			{"ovDirtyStyle", ovDirtyStyle, 1 << 3},
			{"ovDirtyLayout", ovDirtyLayout, 1 << 4},
			{"ovDirtySummary", ovDirtySummary, 1 << 5},
			{"ovDirtyPaint", ovDirtyPaint, 1 << 6},
			{"ovDirtySemantics", ovDirtySemantics, 1 << 7},
			{"ovDirtySubPaint", ovDirtySubPaint, 1 << 8},
			{"ovDirtyPostLayout", ovDirtyPostLayout, 1 << 9},
		}
		var union overlayDirtyFlags
		for _, e := range entries {
			if e.bit != e.want {
				t.Fatalf("%s = %#x, want %#x", e.name, e.bit, e.want)
			}
			if union&e.bit != 0 {
				t.Fatalf("%s collides with earlier bit in %#x", e.name, union)
			}
			union |= e.bit
		}
	})

	t.Run("subscriberKind registry 0..6", func(t *testing.T) {
		t.Parallel()
		entries := []struct {
			name string
			kind subscriberKind
			want subscriberKind
		}{
			{"subReconcile", subReconcile, 0},
			{"subPaint", subPaint, 1},
			{"subEditableText", subEditableText, 2},
			{"subEditableSelection", subEditableSelection, 3},
			{"subCanvas", subCanvas, 4},
			{"subVirtualRow", subVirtualRow, 5},
			{"subPostLayout", subPostLayout, 6},
		}
		for _, e := range entries {
			if e.kind != e.want {
				t.Fatalf("%s = %d, want %d", e.name, e.kind, e.want)
			}
		}
	})
}
