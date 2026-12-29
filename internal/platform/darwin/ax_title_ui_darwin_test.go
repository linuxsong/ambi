//go:build darwin && !ios && arm64

package darwin

import (
	"testing"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestGUIAXTitleUIElement(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax titleui", Width: 400, Height: 300, Hidden: true}, rec)

	lblNode := func(label, value string) *platform.AXNode {
		return &platform.AXNode{ID: "lbl", Role: "statictext", Label: label, Value: value, W: 80, H: 20, Checked: -1}
	}
	fieldNode := &platform.AXNode{
		ID: "field", Role: "textfield", Label: "Name", Description: "Enter name",
		LabelledByIDs: []string{"lbl"}, LabelFromRelation: true, W: 160, H: 24, Checked: -1,
	}
	mkTree := func(kids ...*platform.AXNode) *platform.AXNode {
		return &platform.AXNode{Role: "window", W: 400, H: 300, Checked: -1, Children: kids}
	}

	onMain(t, func() {
		// 1. Name -> Other -> Name 3-frame bind -> unbind -> auto rebind (host unchanged fast path).
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		fEl := w.ax.nodes[axKey{id: "field"}].el
		lEl := w.ax.nodes[axKey{id: "lbl"}].el
		if got := send(fEl, "accessibilityTitleUIElement"); got != lEl {
			mainFatalf("frame 1 accessibilityTitleUIElement = %#x, want %#x", got, lEl)
		}
		if got := goString(send(fEl, "accessibilityLabel")); got != "" {
			mainFatalf("frame 1 scalar label not suppressed: %q", got)
		}
		if got := goString(send(fEl, "accessibilityHelp")); got != "Enter name" {
			mainFatalf("frame 1 AXHelp lost: %q", got)
		}

		publishAXNow(w, mkTree(lblNode("Other", ""), fieldNode))
		if got := send(fEl, "accessibilityTitleUIElement"); got != 0 {
			mainFatalf("frame 2 mismatch must unbind titleUIElement, got %#x", got)
		}
		if got := goString(send(fEl, "accessibilityLabel")); got != "Name" {
			mainFatalf("frame 2 scalar label not restored: %q", got)
		}

		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		if got := send(fEl, "accessibilityTitleUIElement"); got != lEl {
			mainFatalf("frame 3 target recovery must auto rebind, got %#x want %#x", got, lEl)
		}
		if got := goString(send(fEl, "accessibilityLabel")); got != "" {
			mainFatalf("frame 3 scalar label not re-suppressed: %q", got)
		}

		// 2. Empty label target stays unbound.
		publishAXNow(w, mkTree(lblNode("", ""), fieldNode))
		if got := send(fEl, "accessibilityTitleUIElement"); got != 0 {
			mainFatalf("empty statictext target must unbind, got %#x", got)
		}

		// 3. Non-AXStaticText roles (AXGroup/AXButton/AXProgressIndicator/AXTextField/AXSlider) must all return 0 and preserve host scalar.
		nonStatic := []*platform.AXNode{
			{ID: "t-grp", Role: "group", Label: "Name", W: 60, H: 20, Checked: -1},
			{ID: "t-btn", Role: "button", Label: "Name", W: 60, H: 20, Checked: -1},
			{ID: "t-prog", Role: "progressbar", Label: "Name", Value: "50", Min: new(0.0), Max: new(100.0), W: 60, H: 20, Checked: -1},
			{ID: "t-tf", Role: "textfield", Label: "Name", Value: "Name", W: 60, H: 20, Checked: -1},
			{ID: "t-sl", Role: "slider", Label: "Name", Value: "50", Min: new(0.0), Max: new(100.0), W: 60, H: 20, Checked: -1},
		}
		for _, tgt := range nonStatic {
			host := &platform.AXNode{
				ID: "ns-host", Role: "button", Label: "Name",
				LabelledByIDs: []string{tgt.ID}, LabelFromRelation: true, W: 100, H: 24, Checked: -1,
			}
			publishAXNow(w, mkTree(tgt, host))
			hEl := w.ax.nodes[axKey{id: "ns-host"}].el
			if got := send(hEl, "accessibilityTitleUIElement"); got != 0 {
				mainFatalf("non-AXStaticText target %s (%s) unexpectedly bound: %#x", tgt.ID, tgt.Role, got)
			}
			if got := goString(send(hEl, "accessibilityTitle")); got != "Name" {
				mainFatalf("non-AXStaticText target %s cleared host title: %q", tgt.ID, got)
			}
		}

		// 4. Exiting host (declaration becomes empty) detaches and leaves titleUIHosts.
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		fieldCleared := &platform.AXNode{ID: "field", Role: "textfield", Label: "Manual", W: 160, H: 24, Checked: -1}
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldCleared))
		fEl2 := w.ax.nodes[axKey{id: "field"}].el
		if got := send(fEl2, "accessibilityTitleUIElement"); got != 0 {
			mainFatalf("cleared host kept titleUIElement %#x", got)
		}
		if got := goString(send(fEl2, "accessibilityLabel")); got != "Manual" {
			mainFatalf("cleared host label = %q, want Manual", got)
		}
		if _, inHosts := w.ax.titleUIHosts[axKey{id: "field"}]; inHosts {
			mainFail("cleared host remained in titleUIHosts")
		}

		// 5. Rebuild element (role change) resets physical titleUI state cleanly.
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		rebuiltHost := &platform.AXNode{
			ID: "field", Role: "button", Label: "Name",
			LabelledByIDs: []string{"lbl"}, LabelFromRelation: true, W: 160, H: 24, Checked: -1,
		}
		publishAXNow(w, mkTree(lblNode("Name", ""), rebuiltHost))
		fRebuilt := w.ax.nodes[axKey{id: "field"}].el
		lRebuilt := w.ax.nodes[axKey{id: "lbl"}].el
		if got := send(fRebuilt, "accessibilityTitleUIElement"); got != lRebuilt {
			mainFatalf("rebuilt host accessibilityTitleUIElement = %#x, want %#x", got, lRebuilt)
		}

		// 6. Retire host cleans titleUIHosts.
		publishAXNow(w, mkTree(lblNode("Name", "")))
		if len(w.ax.titleUIHosts) != 0 {
			mainFatalf("retired host left in titleUIHosts: %v", w.ax.titleUIHosts)
		}

		// 7. Re-bind, call clearAX(), then publishAXNow again (Neon P2-1 lazy init regression).
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		if got := send(w.ax.nodes[axKey{id: "field"}].el, "accessibilityTitleUIElement"); got != w.ax.nodes[axKey{id: "lbl"}].el {
			mainFatalf("pre-clearAX bind failed")
		}
		w.clearAX()
		if w.ax.titleUIHosts != nil {
			mainFail("clearAX must nil out titleUIHosts")
		}
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		fAfter := w.ax.nodes[axKey{id: "field"}].el
		lAfter := w.ax.nodes[axKey{id: "lbl"}].el
		if got := send(fAfter, "accessibilityTitleUIElement"); got != lAfter {
			mainFatalf("post-clearAX rebind accessibilityTitleUIElement = %#x, want %#x", got, lAfter)
		}
		if got := send(fAfter, "accessibilityTitleUIElement"); got == objc.ID(0) {
			mainFail("post-clearAX titleUIElement unexpectedly zero")
		}
		// 8. Ghost key in titleUIHosts (missing from ax.nodes) is evicted in Pass 1.
		w.ax.titleUIHosts[axKey{id: "ghost-retired"}] = struct{}{}
		publishAXNow(w, mkTree(lblNode("Name", ""), fieldNode))
		if _, exists := w.ax.titleUIHosts[axKey{id: "ghost-retired"}]; exists {
			mainFail("ghost key was not evicted from titleUIHosts")
		}

		// 9. Existing button migrating from explicit AXTitle (no relation) into relation clears AXTitle
		//    and binds accessibilityTitleUIElement; retiring only the target unbinds and restores AXTitle.
		btnExplicit := &platform.AXNode{ID: "mig-btn", Role: "button", Label: "Explicit", W: 100, H: 24, Checked: -1}
		btnRel := &platform.AXNode{
			ID: "mig-btn", Role: "button", Label: "Name",
			LabelledByIDs: []string{"lbl"}, LabelFromRelation: true, W: 100, H: 24, Checked: -1,
		}
		publishAXNow(w, mkTree(lblNode("Name", ""), btnExplicit))
		bEl1 := w.ax.nodes[axKey{id: "mig-btn"}].el
		if got := goString(send(bEl1, "accessibilityTitle")); got != "Explicit" {
			mainFatalf("pre-migration button title = %q, want Explicit", got)
		}
		publishAXNow(w, mkTree(lblNode("Name", ""), btnRel))
		bEl2 := w.ax.nodes[axKey{id: "mig-btn"}].el
		lMig := w.ax.nodes[axKey{id: "lbl"}].el
		if bEl2 != bEl1 {
			mainFatalf("expected button element reuse across relation migration: %#x != %#x", bEl2, bEl1)
		}
		if got := send(bEl2, "accessibilityTitleUIElement"); got != lMig {
			mainFatalf("migrated button accessibilityTitleUIElement = %#x, want %#x", got, lMig)
		}
		if got := goString(send(bEl2, "accessibilityTitle")); got != "" {
			mainFatalf("migrated button retained physical AXTitle: %q", got)
		}
		// Target retires alone while host keeps declaration.
		publishAXNow(w, mkTree(btnRel))
		bEl3 := w.ax.nodes[axKey{id: "mig-btn"}].el
		if got := send(bEl3, "accessibilityTitleUIElement"); got != 0 {
			mainFatalf("target-retired button kept titleUIElement %#x", got)
		}
		if got := goString(send(bEl3, "accessibilityTitle")); got != "Name" {
			mainFatalf("target-retired button title = %q, want Name", got)
		}
	})
}
