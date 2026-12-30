package win32

import (
	"math"
	"strings"
	"testing"
)

func baseABFixture() uiaABSnapshot {
	return uiaABSnapshot{
		Backend: "accesskit",
		Root: uiaABNode{
			Path:        "0",
			ControlType: uiaControlTypeWindow,
			Name:        "AB Host",
			Enabled:     true,
			RelBounds:   [4]int32{0, 0, 640, 480},
			Children: []uiaABNode{
				{
					Path:         "0/0",
					ControlType:  uiaControlTypeButton,
					Name:         "Apply",
					AutomationID: "btn-apply",
					Enabled:      true,
					Focusable:    true,
					RelBounds:    [4]int32{10, 10, 110, 42},
				},
				{
					Path:            "0/1",
					ControlType:     uiaControlTypeText,
					Name:            "Title",
					AutomationID:    "h1",
					Enabled:         true,
					RelBounds:       [4]int32{10, 50, 210, 74},
					HasHeadingLevel: true,
					HeadingLevel:    80051,
				},
				{
					Path:         "0/2",
					ControlType:  uiaControlTypeSlider,
					Name:         "Volume",
					AutomationID: "vol",
					Enabled:      true,
					RelBounds:    [4]int32{10, 90, 210, 118},
					HasRange:     true,
					RangeValue:   40,
					RangeMin:     0,
					RangeMax:     100,
				},
				{
					Path:         "0/3",
					ControlType:  uiaControlTypeTable,
					Name:         "Data",
					AutomationID: "tbl",
					Enabled:      true,
					RelBounds:    [4]int32{10, 130, 310, 260},
					HasGrid:      true,
					RowCount:     2,
					ColCount:     2,
					HasTable:     true,
				},
			},
		},
		Actions: uiaABActionResult{
			InvokeClicks:            1,
			ToggleAfter:             1,
			NotesAfterSetValue:      "updated",
			SliderAfterSetValue:     75,
			ExpandedAfter:           true,
			SelectedOption:          "opt2",
			PasswordSetValueBlocked: true,
			TextDocument:            "Hello Brave World",
			TextSelection:           "Brave",
			TextWord:                "Hello",
			TextLine:                "Hello Brave World",
			TextFindHit:             "Brave",
			TextRectNonEmpty:        true,
			TextCaretActive:         true,
			TextAfterSelect:         "Brave",
			Announcements:           []uiaABAnnounceObs{{Channel: "live", Message: "Saved"}},
		},
	}
}

func TestUIADiffABSnapshotsIdenticalAndBoundsTolerance(t *testing.T) {
	base := baseABFixture()
	native := baseABFixture()
	native.Backend = "native"
	native.Root.Children[0].RelBounds = [4]int32{11, 9, 111, 41}
	native.Root.Children[2].RangeValue = 40.25
	native.Actions.SliderAfterSetValue = 75.4

	rep := uiaDiffABSnapshots(base, native, nil)
	if !rep.ok() || len(rep.Allowlisted) != 0 || len(rep.UnusedAllowlist) != 0 {
		t.Fatalf("expected clean diff, got:\n%s", rep.format())
	}
}

func TestUIADiffABSnapshotsExactAllowlistAndUnused(t *testing.T) {
	base := baseABFixture()
	native := baseABFixture()
	native.Root.Children[1].HasHeadingLevel = true
	native.Root.Children[1].HeadingLevel = 80052
	native.Root.Children[0].Name = "Apply Now"
	native.Root.Children[0].RelBounds = [4]int32{10, 10, 120, 42}
	native.Root.Children[2].RangeValue = math.NaN()
	native.Root.Children[3].RowCount = 3
	native.Root.Children = append(native.Root.Children, uiaABNode{
		ControlType:  uiaControlTypeButton,
		Name:         "Extra",
		AutomationID: "extra",
	})
	native.Actions.Announcements = []uiaABAnnounceObs{{
		Channel:    "notification",
		Kind:       uiaNotificationKindActionCompleted,
		Processing: uiaNotificationProcessingCurrentThenMostRecent,
		ActivityID: uiaAnnounceActivityID,
		Message:    "Saved",
	}}
	native.Actions.SliderAfterSetValue = 80

	allow := []uiaABAllowlistEntry{
		{Key: "id:h1", Field: "heading_level", WantNative: "80052", Reason: "AccessKit #840"},
		{Key: "id:ghost", Field: "name", Reason: "stale entry"},
		{Key: "id:btn-apply", Field: "name", Reason: ""}, // empty reason must not suppress mismatch
	}
	rep := uiaDiffABSnapshots(base, native, allow)
	if rep.ok() {
		t.Fatal("expected mismatches for unallowlisted diffs")
	}
	if len(rep.Allowlisted) != 1 || rep.Allowlisted[0].Key != "id:h1" {
		t.Fatalf("unexpected allowlisted: %+v", rep.Allowlisted)
	}
	if len(rep.UnusedAllowlist) != 2 {
		t.Fatalf("expected 2 unused allowlist entries (ghost + empty reason), got %+v", rep.UnusedAllowlist)
	}
	formatted := rep.format()
	for _, want := range []string{
		"MISMATCH key=id:btn-apply field=name",
		"MISMATCH key=id:btn-apply field=rel_bounds",
		"MISMATCH key=id:vol field=range",
		"MISMATCH key=id:tbl field=grid",
		"MISMATCH key=ct:50032:name:AB Host/id:extra field=child_presence",
		"MISMATCH key=actions field=announcements",
		"MISMATCH key=actions field=slider_after_set_value",
		"ALLOWLISTED key=id:h1 field=heading_level",
		"UNUSED_ALLOWLIST key=id:ghost field=name",
	} {
		if !strings.Contains(formatted, want) {
			t.Errorf("diff report missing %q:\n%s", want, formatted)
		}
	}

	// Verify global-style mismatch on a sibling missing child, text/value/read_only diffs, and NaN equality helper.
	native2 := baseABFixture()
	native2.Root.Children = native2.Root.Children[:3]
	native2.Root.Children[0].HasValue = true
	native2.Root.Children[0].Value = "a"
	native2.Root.Children[0].ReadOnly = true
	native2.Root.Children[0].HasText = true
	native2.Root.Children[0].Text = "hello"
	base2 := baseABFixture()
	base2.Root.Children[0].HasValue = true
	base2.Root.Children[0].Value = "b"
	base2.Root.Children[0].ReadOnly = false
	rep2 := uiaDiffABSnapshots(base2, native2, nil)
	f2 := rep2.format()
	for _, want := range []string{
		"field=child_presence baseline=present native=missing",
		"field=value baseline=b native=a",
		"field=read_only baseline=false native=true",
		"field=text baseline=<absent> native=hello",
	} {
		if !strings.Contains(f2, want) {
			t.Fatalf("expected %q in diff:\n%s", want, f2)
		}
	}
	if !uiaFloatClose(math.NaN(), math.NaN()) || uiaFloatClose(math.NaN(), 1) {
		t.Fatal("uiaFloatClose NaN handling unexpected")
	}
	if got := uiaNodeMatchKey(uiaABNode{ControlType: uiaControlTypeText, Name: "Anon"}); got != "ct:50020:name:Anon" {
		t.Fatalf("fallback match key = %q", got)
	}
	var d uiaABDiffer
	d.allow = map[uiaABAllowKey]uiaABAllowlistEntry{}
	d.used = map[uiaABAllowKey]bool{}
	uiaCmpOpt(&d, "id:x", "is_dialog", true, true, false, false)
	if len(d.rep.Mismatches) != 1 || d.rep.Mismatches[0].Baseline != "true" || d.rep.Mismatches[0].Native != "<absent>" {
		t.Fatalf("uiaCmpOpt unexpected: %+v", d.rep.Mismatches)
	}

	// Verify pairing fallback when baseline omits AutomationID (AccessKit 0.23.2 shape)
	// and when columnheader ControlType differs (50029 vs 50035).
	akTree := uiaABSnapshot{
		Root: uiaABNode{
			ControlType: uiaControlTypeWindow,
			Name:        "W",
			Children: []uiaABNode{
				{ControlType: uiaControlTypeButton, Name: "OK"},
				{ControlType: uiaControlTypeDataItem, Name: "ColA"},
			},
		},
	}
	nvTree := uiaABSnapshot{
		Root: uiaABNode{
			ControlType:  uiaControlTypeWindow,
			Name:         "W",
			AutomationID: "win",
			Children: []uiaABNode{
				{ControlType: uiaControlTypeButton, Name: "OK", AutomationID: "ok"},
				{ControlType: uiaControlTypeHeaderItem, Name: "ColA", AutomationID: "col-a"},
			},
		},
	}
	repPair := uiaDiffABSnapshots(akTree, nvTree, nil)
	fPair := repPair.format()
	for _, want := range []string{
		"MISMATCH key=id:ok field=automation_id baseline= native=ok",
		"MISMATCH key=id:col-a field=control_type baseline=50029 native=50035",
		"MISMATCH key=id:col-a field=automation_id baseline= native=col-a",
	} {
		if !strings.Contains(fPair, want) {
			t.Fatalf("fallback pairing missing %q:\n%s", want, fPair)
		}
	}

	// Swapped sibling order must fail with child_order mismatch.
	swapped := baseABFixture()
	swapped.Root.Children[0], swapped.Root.Children[1] = swapped.Root.Children[1], swapped.Root.Children[0]
	repSwap := uiaDiffABSnapshots(baseABFixture(), swapped, nil)
	if !strings.Contains(repSwap.format(), "field=child_order") {
		t.Fatalf("expected child_order mismatch for swapped siblings:\n%s", repSwap.format())
	}

	// WantNative constraint must reject a mismatched native value even when (Key, Field) matches.
	wantBase := baseABFixture()
	wantNative := baseABFixture()
	wantNative.Root.Children[1].HeadingLevel = 80053
	repWant := uiaDiffABSnapshots(wantBase, wantNative, []uiaABAllowlistEntry{
		{Key: "id:h1", Field: "heading_level", WantNative: "80051", Reason: "must stay H1"},
	})
	if repWant.ok() || !strings.Contains(repWant.format(), "MISMATCH key=id:h1 field=heading_level baseline=80051 native=80053") {
		t.Fatalf("WantNative mismatch must fail:\n%s", repWant.format())
	}
	if len(repWant.Allowlisted) != 0 || len(repWant.UnusedAllowlist) != 1 {
		t.Fatalf("unexpected allowlist stats for WantNative mismatch: allow=%+v unused=%+v", repWant.Allowlisted, repWant.UnusedAllowlist)
	}

	// Empty WantNative means an exact empty native value, never a wildcard.
	emptyBase := baseABFixture()
	emptyBase.Root.Children[0].AriaRole = "button"
	emptyNativeBad := baseABFixture()
	emptyNativeBad.Root.Children[0].AriaRole = "bogus"
	emptyAllow := []uiaABAllowlistEntry{
		{Key: "id:btn-apply", Field: "aria_role", WantNative: "", Reason: "native omits redundant AriaRole"},
	}
	repEmptyBad := uiaDiffABSnapshots(emptyBase, emptyNativeBad, emptyAllow)
	if repEmptyBad.ok() || !strings.Contains(repEmptyBad.format(), "MISMATCH key=id:btn-apply field=aria_role baseline=button native=bogus") {
		t.Fatalf("empty WantNative must reject non-empty native value:\n%s", repEmptyBad.format())
	}
	if len(repEmptyBad.Allowlisted) != 0 || len(repEmptyBad.UnusedAllowlist) != 1 {
		t.Fatalf("unexpected allowlist stats for empty WantNative mismatch: allow=%+v unused=%+v", repEmptyBad.Allowlisted, repEmptyBad.UnusedAllowlist)
	}
	emptyNativeGood := baseABFixture()
	emptyNativeGood.Root.Children[0].AriaRole = ""
	repEmptyGood := uiaDiffABSnapshots(emptyBase, emptyNativeGood, emptyAllow)
	if !repEmptyGood.ok() || len(repEmptyGood.Allowlisted) != 1 || len(repEmptyGood.UnusedAllowlist) != 0 {
		t.Fatalf("empty WantNative must accept exact empty native value:\n%s", repEmptyGood.format())
	}
}
