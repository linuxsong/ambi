//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestAXTitleUILogic(t *testing.T) {
	t.Parallel()

	// singleTitleUITargetID guards.
	if singleTitleUITargetID(nil) != "" {
		t.Fatal("nil node")
	}
	if singleTitleUITargetID(&platform.AXNode{LabelFromRelation: false, LabelledByIDs: []string{"a"}}) != "" {
		t.Fatal("LabelFromRelation=false must return empty")
	}
	if singleTitleUITargetID(&platform.AXNode{LabelFromRelation: true, LabelledByIDs: []string{"a", "b"}}) != "" {
		t.Fatal("multi-target must return empty")
	}
	if singleTitleUITargetID(&platform.AXNode{Role: "statictext", LabelFromRelation: true, LabelledByIDs: []string{"a"}}) != "" {
		t.Fatal("statictext host must return empty")
	}
	if singleTitleUITargetID(&platform.AXNode{Role: "text", LabelFromRelation: true, LabelledByIDs: []string{"a"}}) != "" {
		t.Fatal("text host must return empty")
	}
	if got := singleTitleUITargetID(&platform.AXNode{Role: "textfield", LabelFromRelation: true, LabelledByIDs: []string{"lbl"}}); got != "lbl" {
		t.Fatalf("got %q, want lbl", got)
	}

	// expectedTitleUILabel guards.
	if expectedTitleUILabel(nil) != "" {
		t.Fatal("nil info")
	}
	if got := expectedTitleUILabel(&axInfo{title: "BtnTitle", desc: "BtnDesc"}); got != "BtnTitle" {
		t.Fatalf("title precedence failed: %q", got)
	}
	if got := expectedTitleUILabel(&axInfo{desc: "FieldDesc"}); got != "FieldDesc" {
		t.Fatalf("desc fallback failed: %q", got)
	}

	// axInfoCanServeTitleUI strict AXStaticText allowlist & guards.
	validTarget := &axInfo{el: 0x123, role: "AXStaticText", value: "Name"}
	if !axInfoCanServeTitleUI(validTarget, "Name") {
		t.Fatal("valid AXStaticText target rejected")
	}
	if axInfoCanServeTitleUI(validTarget, "") {
		t.Fatal("empty expectedLabel must be rejected")
	}
	if axInfoCanServeTitleUI(nil, "Name") {
		t.Fatal("nil target must be rejected")
	}
	if axInfoCanServeTitleUI(&axInfo{el: 0, role: "AXStaticText", value: "Name"}, "Name") {
		t.Fatal("zero el target must be rejected")
	}
	if axInfoCanServeTitleUI(&axInfo{el: 1, role: "AXStaticText", value: "Name", titleUI: axTitleUIState{labelFromRelation: true}}, "Name") {
		t.Fatal("chained relation target must be rejected")
	}
	if axInfoCanServeTitleUI(&axInfo{el: 1, role: "AXStaticText", value: "Name", titleUI: axTitleUIState{targetID: "x"}}, "Name") {
		t.Fatal("target with targetID must be rejected")
	}
	for _, role := range []string{"AXGroup", "AXButton", "AXProgressIndicator", "AXTextField", "AXTextArea", "AXComboBox", "AXSlider", "AXIncrementor"} {
		if axInfoCanServeTitleUI(&axInfo{el: 1, role: role, value: "Name"}, "Name") {
			t.Fatalf("non-AXStaticText role %s must be rejected", role)
		}
	}
	if axInfoCanServeTitleUI(&axInfo{el: 1, role: "AXStaticText", value: "Name", titleUI: axTitleUIState{appliedTitle: "T"}}, "Name") {
		t.Fatal("target with appliedTitle must be rejected")
	}
	if axInfoCanServeTitleUI(&axInfo{el: 1, role: "AXStaticText", value: "Name", titleUI: axTitleUIState{appliedDesc: "D"}}, "Name") {
		t.Fatal("target with appliedDesc must be rejected")
	}
	if axInfoCanServeTitleUI(&axInfo{el: 1, role: "AXStaticText", value: ""}, "Name") {
		t.Fatal("empty value target must be rejected")
	}
	if axInfoCanServeTitleUI(&axInfo{el: 1, role: "AXStaticText", value: "Other"}, "Name") {
		t.Fatal("mismatched value target must be rejected")
	}

	// resolveAXTitleUIDecision guards.
	if _, ok := resolveAXTitleUIDecision(nil, validTarget); ok {
		t.Fatal("nil host")
	}
	if _, ok := resolveAXTitleUIDecision(&axInfo{el: 0, desc: "Name", titleUI: axTitleUIState{targetID: "t"}}, validTarget); ok {
		t.Fatal("zero el host")
	}
	if _, ok := resolveAXTitleUIDecision(&axInfo{el: 0x999, desc: "Name"}, validTarget); ok {
		t.Fatal("empty targetID")
	}
	if _, ok := resolveAXTitleUIDecision(&axInfo{el: 0x999, desc: "Wrong", titleUI: axTitleUIState{targetID: "t"}}, validTarget); ok {
		t.Fatal("mismatched target")
	}
	if _, ok := resolveAXTitleUIDecision(&axInfo{el: validTarget.el, desc: "Name", titleUI: axTitleUIState{targetID: "t"}}, validTarget); ok {
		t.Fatal("self target must be rejected")
	}
	if gotEl, ok := resolveAXTitleUIDecision(&axInfo{el: 0x999, desc: "Name", titleUI: axTitleUIState{targetID: "t"}}, validTarget); !ok || gotEl != validTarget.el {
		t.Fatalf("resolveAXTitleUIDecision = (%#x, %v), want (%#x, true)", gotEl, ok, validTarget.el)
	}

	// syncAXElementName nil/zero-el safety.
	syncAXElementName(nil, "a", "b")
	syncAXElementName(&axInfo{}, "a", "b")
}
