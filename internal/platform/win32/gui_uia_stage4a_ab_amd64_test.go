//go:build windows && amd64

package win32

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const win32UIAStage4AABHostEnv = "AMBI_WIN32_UIA_STAGE4A_AB_HOST"

func stage4AReadElemPattern(elem comObject, patternID uintptr, iid *windows.GUID) comObject {
	return uiaPattern(elem, patternID, iid)
}

func stage4ASendLine(t *testing.T, w io.Writer, line string) {
	t.Helper()
	if _, err := io.WriteString(w, line+"\n"); err != nil {
		t.Fatalf("write %q: %v", line, err)
	}
}

func stage4AFindByName(walker, root comObject, wantName string, wantCT int32) comObject {
	var found comObject
	var visit func(el comObject, depth int)
	visit = func(el comObject, depth int) {
		if el == 0 || found != 0 || depth > 24 {
			return
		}
		ct, _ := getElemPropI4(el, uiaPropControlType)
		if getElemPropString(el, uiaPropName) == wantName && (wantCT == 0 || ct == wantCT) {
			el.call(unknownAddRef)
			found = el
			return
		}
		var child comObject
		if failed(walker.call(uiaWalkerFirstChild, uintptr(el), uintptr(unsafe.Pointer(&child)))) || child == 0 {
			return
		}
		for child != 0 {
			cur := child
			visit(cur, depth+1)
			var next comObject
			errNext := walker.call(uiaWalkerNextSibling, uintptr(cur), uintptr(unsafe.Pointer(&next)))
			cur.release()
			if failed(errNext) || found != 0 {
				if next != 0 {
					next.release()
				}
				break
			}
			child = next
		}
	}
	visit(root, 0)
	return found
}

type stage4AABHandler struct {
	recorder
	mu        sync.Mutex
	w         *window
	clicks    int
	checked   bool
	expanded  bool
	selected  string
	notes     string
	selStart  int
	selEnd    int
	sliderVal float64
	focusID   string
}

func (h *stage4AABHandler) AccessibilityPublicationChanged() {
	h.mu.Lock()
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) Frame(platform.FrameInfo) {
	h.mu.Lock()
	w := h.w
	if w == nil || !w.PublishesAccessibility() {
		h.mu.Unlock()
		return
	}
	root := h.buildTreeLocked()
	h.mu.Unlock()
	w.SetAccessibility(root)
}

func (h *stage4AABHandler) buildTreeLocked() *platform.AXNode {
	var chk int8
	if h.checked {
		chk = 1
	}
	exp := h.expanded
	minV, maxV := 0.0, 100.0
	rc, cc := 2, 2
	r0, r1 := 0, 1
	return &platform.AXNode{
		ID: "ab-win", Role: "window", Label: "Ambi AB Matrix", W: 640, H: 520, Checked: -1,
		Children: []*platform.AXNode{
			{ID: "nav", Role: "navigation", Label: "Nav", X: 10, Y: 10, W: 620, H: 32, Checked: -1},
			{ID: "h1", Role: "heading", Label: "Heading One", Level: 1, X: 10, Y: 48, W: 300, H: 28, Checked: -1},
			{ID: "apply", Role: "button", Label: "Apply", X: 10, Y: 82, W: 100, H: 32, Checked: -1, Focused: h.focusID == "apply", Actions: []string{"press", "focus"}},
			{ID: "blocked", Role: "button", Label: "Blocked", X: 120, Y: 82, W: 100, H: 32, Checked: -1, Disabled: true},
			{ID: "sync", Role: "checkbox", Label: "Enable sync", Checked: chk, X: 230, Y: 82, W: 140, H: 32, Actions: []string{"toggle", "focus"}},
			{ID: "notes", Role: "textfield", Label: "Notes", Value: h.notes, X: 10, Y: 124, W: 280, H: 32, Checked: -1, Focused: h.focusID == "notes", Actions: []string{"focus", "set_value"}},
			{ID: "secret", Role: "textfield", Label: "Secret", Value: "top-secret-pw", Secure: true, X: 300, Y: 124, W: 180, H: 32, Checked: -1, Actions: []string{"focus"}},
			{ID: "slider", Role: "slider", Label: "Volume", Value: fmt.Sprintf("%.0f", h.sliderVal), Min: &minV, Max: &maxV, X: 10, Y: 166, W: 240, H: 28, Checked: -1, Actions: []string{"focus", "set_value"}},
			{
				ID: "exp", Role: "button", Label: "Details", Expanded: &exp, X: 260, Y: 166, W: 120, H: 28, Checked: -1,
				Actions: []string{"expand", "collapse", "focus"},
			},
			{
				ID: "lb", Role: "listbox", Label: "Choices", X: 10, Y: 206, W: 180, H: 72, Checked: -1,
				Children: []*platform.AXNode{
					{ID: "opt1", Role: "option", Label: "Alpha", Selected: h.selected == "opt1", X: 10, Y: 206, W: 180, H: 28, Checked: -1, Actions: []string{"select"}},
					{ID: "opt2", Role: "option", Label: "Beta", Selected: h.selected == "opt2", X: 10, Y: 238, W: 180, H: 28, Checked: -1, Actions: []string{"select"}},
				},
			},
			{
				ID: "tbl", Role: "table", Label: "Summary", RowCount: &rc, ColumnCount: &cc, X: 210, Y: 206, W: 320, H: 96, Checked: -1,
				Children: []*platform.AXNode{
					{
						ID: "hr", Role: "row", RowIndex: &r0, X: 210, Y: 206, W: 320, H: 28, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "ch0", Role: "columnheader", Label: "Key", X: 210, Y: 206, W: 160, H: 28, Checked: -1},
							{ID: "ch1", Role: "columnheader", Label: "Val", X: 370, Y: 206, W: 160, H: 28, Checked: -1},
						},
					},
					{
						ID: "dr", Role: "row", RowIndex: &r1, X: 210, Y: 234, W: 320, H: 28, Checked: -1,
						Children: []*platform.AXNode{
							{ID: "c0", Role: "cell", Label: "Status", X: 210, Y: 234, W: 160, H: 28, Checked: -1},
							{ID: "c1", Role: "cell", Label: "OK", X: 370, Y: 234, W: 160, H: 28, Checked: -1},
						},
					},
				},
			},
			{ID: "clicks", Role: "statictext", Label: fmt.Sprintf("clicks=%d", h.clicks), X: 10, Y: 316, W: 160, H: 24, Checked: -1},
		},
	}
}

func (h *stage4AABHandler) AXAction(id, action string) {
	h.mu.Lock()
	switch {
	case id == "apply" && action == "press":
		h.clicks++
	case id == "sync" && action == "toggle":
		h.checked = !h.checked
	case id == "exp" && action == "expand":
		h.expanded = true
	case id == "exp" && action == "collapse":
		h.expanded = false
	case (id == "opt1" || id == "opt2") && action == "select":
		h.selected = id
	case action == "focus":
		h.focusID = id
	}
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) AXSetValue(id, value string) {
	h.mu.Lock()
	switch id {
	case "notes":
		h.notes = value
	case "slider":
		var v float64
		if _, err := fmt.Sscanf(value, "%f", &v); err == nil {
			h.sliderVal = v
		}
	}
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) AXTextTarget(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return id == "notes" && h.focusID == "notes"
}

func (h *stage4AABHandler) SelectText(start, end int) {
	h.mu.Lock()
	h.selStart = max(0, min(start, len(h.notes)))
	h.selEnd = max(0, min(end, len(h.notes)))
	w := h.w
	h.mu.Unlock()
	if w != nil {
		w.RequestFrame()
	}
}

func (h *stage4AABHandler) TextState() (platform.TextState, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.focusID != "notes" {
		return platform.TextState{}, false
	}
	return platform.TextState{
		Text:      h.notes,
		SelStart:  min(h.selStart, len(h.notes)),
		SelEnd:    min(h.selEnd, len(h.notes)),
		MarkStart: -1,
		MarkEnd:   -1,
	}, true
}

func (h *stage4AABHandler) TextLines(id string) (platform.AccessibleText, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if id != "notes" || h.focusID != "notes" {
		return platform.AccessibleText{}, false
	}
	return platform.AccessibleText{
		ID:     "notes",
		Text:   h.notes,
		Caret:  min(h.selEnd, len(h.notes)),
		Anchor: min(h.selStart, len(h.notes)),
		Lines:  []platform.TextLine{makeStage3BPlainLine(h.notes, 10, 124, 260, 28)},
	}, true
}

// stage4AABAllowlist enumerates every exact (Key, Field, WantNative) difference
// verified against real AccessKit 0.23.2 baseline captures in Win11 VM.
// Global field-only ignores are forbidden.
var stage4AABAllowlist = buildStage4AABAllowlist()

func buildStage4AABAllowlist() []uiaABAllowlistEntry {
	var out []uiaABAllowlistEntry
	add := func(key, field, wantNative, reason string) {
		out = append(out, uiaABAllowlistEntry{Key: key, Field: field, WantNative: wantNative, Reason: reason})
	}
	const (
		rAutoID   = "AccessKit wrapper does not populate author_id/UIA_AutomationIdPropertyId; native exposes semantic ID (ADR-136 §4.4)"
		rAriaRole = "AccessKit 0.23.2 always sets AriaRole string; native sets AriaRole only where ControlType is ambiguous (ADR-136 §4.4)"
		rAriaProp = "Native exposes explicit ARIA state properties per ADR-136 §4.4 not emitted by AccessKit 0.23.2"
		rGrid     = "AccessKit #871 lacks Grid/Table/Selection patterns and maps columnheader to DataItem (ADR-136 §2, §4.4)"
	)
	for _, id := range []string{
		"id:ab-win", "id:nav", "id:h1", "id:apply", "id:blocked", "id:sync",
		"id:notes", "id:secret", "id:slider", "id:exp", "id:lb", "id:opt1",
		"id:opt2", "id:tbl", "id:hr", "id:ch0", "id:ch1", "id:dr", "id:c0",
		"id:c1", "id:clicks",
	} {
		add(id, "automation_id", strings.TrimPrefix(id, "id:"), rAutoID)
	}
	for _, id := range []string{
		"id:ab-win", "id:nav", "id:apply", "id:blocked", "id:sync",
		"id:notes", "id:secret", "id:slider", "id:exp", "id:opt1",
		"id:opt2", "id:hr", "id:ch0", "id:ch1", "id:dr", "id:c0", "id:c1",
	} {
		add(id, "aria_role", "", rAriaRole)
	}
	ariaProps := map[string]string{
		"id:sync": "checked=false",
		"id:exp":  "expanded=false",
		"id:opt1": "selected=true",
		"id:opt2": "selected=false",
		"id:hr":   "selected=false",
		"id:dr":   "selected=false",
	}
	for id, want := range ariaProps {
		add(id, "aria_properties", want, rAriaProp)
	}
	add("id:nav", "landmark_type", "80003", "AccessKit 0.23.2 omits UIA_NavigationLandmarkTypeId (80003); native exposes it (ADR-136 §4.4)")
	add("id:h1", "aria_properties", "", "AccessKit 0.23.2 writes level=0 on heading; native exposes Level=1 and HeadingLevel=80051 (ADR-136 §4.4)")
	add("id:h1", "heading_level", "80051", "AccessKit #840 lacks HeadingLevel (returns 80050 None); native exposes 80051 (ADR-136 §2, §4.4)")
	add("id:secret", "has_value", "true", "AccessKit 0.23.2 omits ValuePattern on Secure field; native exposes read-only empty ValuePattern (ADR-136 §4.4)")
	add("id:secret", "text", "", "AccessKit 0.23.2 omits TextPattern on Secure field; native keeps masked zero-plaintext TextPattern2 (ADR-136 §4.7)")
	add("id:tbl", "selection", "false", rGrid)
	add("id:tbl", "grid", "(true:2x2)", rGrid)
	add("id:tbl", "table_col_headers", "2", rGrid)
	add("id:ch0", "control_type", "50035", rGrid)
	add("id:ch1", "control_type", "50035", rGrid)
	add("id:dr", "selection_item", "false", rGrid)
	add("actions", "password_set_value_blocked", "true", "AccessKit 0.23.2 lacks ValuePattern on Secure field; native rejects SetValue with UIA_E_INVALIDOPERATION (ADR-136 §4.5)")
	add("actions", "text_word", "Hello ", "AccessKit 0.23.2 does not narrow Word unit beyond line; native expands to first word 'Hello ' (ADR-136 §4.7)")
	add("actions", "text_find_hit", "Brave", "AccessKit 0.23.2 FindText returns null for 'Brave'; native matches 'Brave' (ADR-136 §4.7)")
	add("actions", "text_caret_active", "true", "AccessKit 0.23.2 exposes ITextProvider (10014) without ITextProvider2::GetCaretRange; native implements ITextProvider2 (ADR-136 §4.7)")
	add("actions", "text_after_select", "Brave", "AccessKit 0.23.2 FindText returned null so Select was skipped; native selects 'Brave' (ADR-136 §4.7)")
	add("actions", "announcements", "[{Channel:notification Kind:2 Processing:4 ActivityID:ambi.announce Message:Saved AB}]", "AccessKit 0.23.2 lacks UiaRaiseNotificationEvent C export (ADR-136 §2) and falls back to LiveRegionChanged; native raises ActionCompleted/CurrentThenMostRecent/'ambi.announce' (ADR-136 §4.5, 4A-D1)")
	return out
}

func findABNodeByID(n uiaABNode, id string) (uiaABNode, bool) {
	if n.AutomationID == id {
		return n, true
	}
	for i := range n.Children {
		if got, ok := findABNodeByID(n.Children[i], id); ok {
			return got, true
		}
	}
	return uiaABNode{}, false
}

func assertNativeABPositiveInvariants(t *testing.T, snap uiaABSnapshot) {
	t.Helper()
	secret, ok := findABNodeByID(snap.Root, "secret")
	if !ok || !secret.Password || !secret.HasValue || !secret.ReadOnly || strings.Contains(secret.Value, "top-secret-pw") || strings.Contains(secret.Text, "top-secret-pw") {
		t.Fatalf("native secret node invariant failed: ok=%v node=%+v", ok, secret)
	}
	h1, ok := findABNodeByID(snap.Root, "h1")
	if !ok || !h1.HasHeadingLevel || h1.HeadingLevel != 80051 {
		t.Fatalf("native h1 invariant failed: ok=%v node=%+v", ok, h1)
	}
	nav, ok := findABNodeByID(snap.Root, "nav")
	if !ok || !nav.HasLandmarkType || nav.LandmarkType != uiaLandmarkNavigation {
		t.Fatalf("native nav invariant failed: ok=%v node=%+v", ok, nav)
	}
	tbl, ok := findABNodeByID(snap.Root, "tbl")
	if !ok || !tbl.HasGrid || tbl.RowCount != 2 || tbl.ColCount != 2 || !tbl.HasTable || tbl.ColumnHeaderCount != 2 {
		t.Fatalf("native tbl invariant failed: ok=%v node=%+v", ok, tbl)
	}
	act := snap.Actions
	if !act.PasswordSetValueBlocked || act.PasswordFindPlainFound ||
		act.TextWord != "Hello " || act.TextFindHit != "Brave" || !act.TextCaretActive || act.TextAfterSelect != "Brave" {
		t.Fatalf("native action invariants failed: %+v", act)
	}
	if len(act.Announcements) != 1 {
		t.Fatalf("native announcements len = %d, want 1: %+v", len(act.Announcements), act.Announcements)
	}
	ann := act.Announcements[0]
	if ann.Channel != "notification" || ann.Kind != uiaNotificationKindActionCompleted ||
		ann.Processing != uiaNotificationProcessingCurrentThenMostRecent ||
		ann.ActivityID != uiaAnnounceActivityID || ann.Message != "Saved AB" {
		t.Fatalf("native announcement mismatch: %+v", ann)
	}
}

func assertCommonABActionState(t *testing.T, backend string, act uiaABActionResult) {
	t.Helper()
	if act.InvokeClicks != 1 || act.ToggleAfter != 1 || !act.ExpandedAfter ||
		act.SelectedOption != "opt2" || act.NotesAfterSetValue != "updated via AB" ||
		math.Abs(act.SliderAfterSetValue-75) > 0.5 {
		t.Fatalf("backend %s settled action state mismatch: %+v", backend, act)
	}
}

func TestWin32UIAStage4AABDiff(t *testing.T) {
	if backend := os.Getenv(win32UIAStage4AABHostEnv); backend != "" {
		runStage4AABHost(t, backend)
		return
	}
	baseSnap := collectStage4ABackendSnapshot(t, "accesskit")
	nativeSnap := collectStage4ABackendSnapshot(t, "native")

	assertCommonABActionState(t, "accesskit", baseSnap.Actions)
	assertCommonABActionState(t, "native", nativeSnap.Actions)
	assertNativeABPositiveInvariants(t, nativeSnap)

	if raw, err := json.MarshalIndent(baseSnap, "", "  "); err == nil {
		writeUIAArtifact("stage4a-ab-accesskit.json", string(raw))
		t.Logf("AB accesskit snapshot bytes=%d", len(raw))
	}
	if raw, err := json.MarshalIndent(nativeSnap, "", "  "); err == nil {
		writeUIAArtifact("stage4a-ab-native.json", string(raw))
		t.Logf("AB native snapshot bytes=%d", len(raw))
	}

	rep := uiaDiffABSnapshots(baseSnap, nativeSnap, stage4AABAllowlist)
	writeUIAArtifact("stage4a-ab-diff.txt", rep.format())
	t.Logf("AB diff summary: mismatches=%d allowlisted=%d unused=%d\n%s",
		len(rep.Mismatches), len(rep.Allowlisted), len(rep.UnusedAllowlist), rep.format())
	if !rep.ok() || len(rep.UnusedAllowlist) > 0 {
		t.Fatalf("AB diff failed:\n%s", rep.format())
	}
}

func runStage4AABHost(t *testing.T, backend string) {
	t.Helper()
	switch backend {
	case "native":
		t.Setenv("AMBI_WIN32_UIA", "1")
		t.Setenv("AMBI_ACCESSKIT", "")
	case "accesskit":
		t.Setenv("AMBI_WIN32_UIA", "0")
		t.Setenv("AMBI_ACCESSKIT", "1")
	default:
		t.Fatalf("unknown AB backend %q", backend)
	}

	h := &stage4AABHandler{
		notes:     "Hello Brave World",
		selStart:  0,
		selEnd:    5,
		sliderVal: 40,
		selected:  "opt1",
		focusID:   "notes",
	}
	pRaw, err := New()
	if err != nil {
		t.Fatalf("New(%s): %v", backend, err)
	}
	p := pRaw.(*plat)
	if backend == "native" {
		installSkipDisconnectAllGuard(t, p)
	}

	var mainWin *window
	ready := make(chan uintptr, 1)
	errCh := make(chan error, 4)
	go func() {
		errCh <- p.Run(func() {
			wRaw, err := p.NewWindow(platform.WindowOptions{Title: "Ambi AB Matrix", Width: 640, Height: 520, Hidden: true}, h)
			if err != nil {
				errCh <- fmt.Errorf("NewWindow(%s): %w", backend, err)
				p.Quit()
				return
			}
			mainWin = wRaw.(*window)
			h.mu.Lock()
			h.w = mainWin
			h.mu.Unlock()
			if mainWin.ax == nil {
				errCh <- fmt.Errorf("backend %s failed to initialize accessibility adapter", backend)
				p.Quit()
				return
			}
			_, isUIA := mainWin.ax.adapter.(*uiaBridge)
			if backend == "native" && !isUIA {
				errCh <- fmt.Errorf("native backend got %T, want *uiaBridge", mainWin.ax.adapter)
				p.Quit()
				return
			}
			if backend == "accesskit" && isUIA {
				errCh <- fmt.Errorf("accesskit backend unexpectedly got *uiaBridge")
				p.Quit()
				return
			}
			mainWin.Activate()
			ready <- mainWin.hwnd
		})
	}()

	var hwnd uintptr
	select {
	case hwnd = <-ready:
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(15 * time.Second):
		p.Quit()
		t.Fatalf("timed out waiting for %s AB host window", backend)
	}

	fmt.Printf("READY:%d\n", hwnd)
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		cmd := strings.TrimSpace(sc.Text())
		switch cmd {
		case "QUIT":
			stage4ADrainAndQuit(t, p, func() {
				mainWin.Close()
			})
			if runErr := <-errCh; runErr != nil {
				t.Fatalf("plat.Run(%s): %v", backend, runErr)
			}
			if backend == "native" {
				uiaAssertPoolsEmpty(t)
			}
			fmt.Println("BYE")
			return
		case "ANNOUNCE":
			done := make(chan platform.AnnounceResult, 1)
			p.Post(func() {
				done <- mainWin.Announce("Saved AB", false)
			})
			fmt.Printf("OK:%d\n", <-done)
		case "STATE":
			h.mu.Lock()
			st := fmt.Sprintf("OK:%d:%v:%v:%s:%s:%.0f", h.clicks, h.checked, h.expanded, h.selected, h.notes, h.sliderVal)
			h.mu.Unlock()
			fmt.Println(st)
		default:
			fmt.Println("ERR:unknown")
		}
	}
	p.Quit()
	<-errCh
}

func collectStage4ABackendSnapshot(t *testing.T, backend string) uiaABSnapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.v", "-test.run=^TestWin32UIAStage4AABDiff$")
	cmd.WaitDelay = 5 * time.Second
	env := append(os.Environ(), "AMBI_GUI_TESTS=0", win32UIAStage4AABHostEnv+"="+backend)
	if backend == "native" {
		env = append(env, "AMBI_WIN32_UIA=1", "AMBI_ACCESSKIT=")
	} else {
		env = append(env, "AMBI_WIN32_UIA=0", "AMBI_ACCESSKIT=1")
	}
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	var hostLog strings.Builder
	var hwnd uintptr
	for {
		line, rerr := r.ReadString('\n')
		if rerr != nil {
			_ = cmd.Wait()
			t.Fatalf("AB host %s failed before READY: %v\n%s", backend, rerr, hostLog.String())
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "READY:") {
			if _, err := fmt.Sscanf(line, "READY:%d", &hwnd); err != nil || hwnd == 0 {
				t.Fatalf("bad READY line %q", line)
			}
			break
		}
		hostLog.WriteString(line)
		hostLog.WriteByte('\n')
	}

	snap := captureStage4AABOnMTA(t, backend, hwnd, stdin, r)
	stage4ASendLine(t, stdin, "QUIT")
	for {
		line, rerr := r.ReadString('\n')
		if rerr != nil {
			break
		}
		hostLog.WriteString(line)
	}
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("AB host %s exited with error: %v\n%s", backend, err, hostLog.String())
	}
	return snap
}

func captureStage4AABOnMTA(t *testing.T, backend string, hwnd uintptr, stdin io.Writer, r *bufio.Reader) uiaABSnapshot {
	t.Helper()
	client, err := newUIAClient()
	if err != nil {
		t.Fatalf("newUIAClient(%s): %v", backend, err)
	}
	defer client.close()

	root, err := client.elementFromHandle(hwnd)
	if err != nil {
		t.Fatalf("elementFromHandle(%s): %v", backend, err)
	}
	defer root.release()

	deadline := time.Now().Add(10 * time.Second)
	var rootBounds rect
	for {
		if !failed(root.call(uiaElemBoundingRectangle, uintptr(unsafe.Pointer(&rootBounds)))) {
			if n := stage4AFindByName(client.walker, root, "clicks=0", uiaControlTypeText); n != 0 {
				n.release()
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s AB matrix", backend)
		}
		time.Sleep(40 * time.Millisecond)
	}

	snap := uiaABSnapshot{
		Backend: backend,
		Root:    captureABNode(client, root, rootBounds.left, rootBounds.top, "0", 0),
	}
	snap.Actions = exerciseStage4AABActions(t, backend, client, root, stdin, r)
	return snap
}

func captureABNode(client *uiaClient, elem comObject, originX, originY int32, path string, depth int) uiaABNode {
	n := uiaABNode{
		Path:           path,
		Name:           getElemPropString(elem, uiaPropName),
		AutomationID:   getElemPropString(elem, uiaPropAutomationID),
		AriaRole:       getElemPropString(elem, uiaPropAriaRole),
		AriaProperties: getElemPropString(elem, uiaPropAriaProperties),
	}
	if v, ok := getElemPropI4(elem, uiaPropControlType); ok {
		n.ControlType = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsEnabled); ok {
		n.Enabled = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsKeyboardFocusable); ok {
		n.Focusable = v
	}
	if v, ok := getElemPropBool(elem, uiaPropHasKeyboardFocus); ok {
		n.Focused = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsOffscreen); ok {
		n.Offscreen = v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsPassword); ok {
		n.Password = v
	}
	var rc rect
	if !failed(elem.call(uiaElemBoundingRectangle, uintptr(unsafe.Pointer(&rc)))) {
		n.RelBounds = [4]int32{rc.left - originX, rc.top - originY, rc.right - originX, rc.bottom - originY}
	}
	if v, ok := getElemPropI4(elem, uiaPropLiveSetting); ok {
		n.HasLiveSetting, n.LiveSetting = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropHeadingLevel); ok {
		n.HasHeadingLevel, n.HeadingLevel = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropLevel); ok {
		n.HasLevel, n.Level = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropPositionInSet); ok {
		n.HasPosInSet, n.PosInSet = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropSizeOfSet); ok {
		n.HasSizeOfSet, n.SizeOfSet = true, v
	}
	if v, ok := getElemPropI4(elem, uiaPropLandmarkType); ok {
		n.HasLandmarkType, n.LandmarkType = true, v
	}
	if v, ok := getElemPropBool(elem, uiaPropIsDialog); ok {
		n.HasIsDialog, n.IsDialog = true, v
	}
	captureABNodePatterns(elem, &n)
	if depth >= 16 {
		return n
	}
	var child comObject
	if failed(client.walker.call(uiaWalkerFirstChild, uintptr(elem), uintptr(unsafe.Pointer(&child)))) || child == 0 {
		return n
	}
	idx := 0
	for child != 0 {
		cur := child
		n.Children = append(n.Children, captureABNode(client, cur, originX, originY, fmt.Sprintf("%s/%d", path, idx), depth+1))
		idx++
		var next comObject
		errNext := client.walker.call(uiaWalkerNextSibling, uintptr(cur), uintptr(unsafe.Pointer(&next)))
		cur.release()
		if failed(errNext) {
			if next != 0 {
				next.release()
			}
			break
		}
		child = next
	}
	return n
}

func captureABNodePatterns(elem comObject, n *uiaABNode) {
	if pat := stage4AReadElemPattern(elem, uiaPatternValue, &iidUIAValuePattern); pat != 0 {
		n.HasValue = true
		var val uintptr
		if !failed(pat.call(uiaValueCurrentValue, uintptr(unsafe.Pointer(&val)))) {
			n.Value = decodeBSTR(val)
		}
		var ro int32
		if !failed(pat.call(uiaValueCurrentIsReadOnly, uintptr(unsafe.Pointer(&ro)))) {
			n.ReadOnly = ro != 0
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternToggle, &iidUIATogglePattern); pat != 0 {
		n.HasToggle = true
		var st int32
		if !failed(pat.call(uiaToggleCurrentState, uintptr(unsafe.Pointer(&st)))) {
			n.ToggleState = st
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternSelection, &iidUIASelectionPatternClient); pat != 0 {
		n.HasSelection = true
		var multi int32
		if !failed(pat.call(uiaClientSelCanMulti, uintptr(unsafe.Pointer(&multi)))) {
			n.CanSelectMultiple = multi != 0
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternSelectionItem, &iidUIASelectionItemPatternClient); pat != 0 {
		n.HasSelectionItem = true
		var sel int32
		if !failed(pat.call(uiaSelItemIsSelected, uintptr(unsafe.Pointer(&sel)))) {
			n.IsSelected = sel != 0
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient); pat != 0 {
		n.HasExpandCollapse = true
		var st int32
		if !failed(pat.call(uiaExpColCurrentState, uintptr(unsafe.Pointer(&st)))) {
			n.ExpandCollapseState = st
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternRangeValue, &iidUIARangePattern); pat != 0 {
		n.HasRange = true
		var v, mn, mx float64
		if !failed(pat.call(uiaRangeCurrentValue, uintptr(unsafe.Pointer(&v)))) {
			n.RangeValue = v
		}
		if !failed(pat.call(uiaRangeCurrentMinimum, uintptr(unsafe.Pointer(&mn)))) {
			n.RangeMin = mn
		}
		if !failed(pat.call(uiaRangeCurrentMaximum, uintptr(unsafe.Pointer(&mx)))) {
			n.RangeMax = mx
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternGrid, &iidUIAGridPatternClient); pat != 0 {
		n.HasGrid = true
		var rows, cols int32
		if !failed(pat.call(uiaClientGridRowCount, uintptr(unsafe.Pointer(&rows)))) {
			n.RowCount = rows
		}
		if !failed(pat.call(uiaClientGridColCount, uintptr(unsafe.Pointer(&cols)))) {
			n.ColCount = cols
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternTable, &iidUIATablePatternClient); pat != 0 {
		n.HasTable = true
		var hdrs uintptr
		if !failed(pat.call(uiaClientTableColHdrs, uintptr(unsafe.Pointer(&hdrs)))) && hdrs != 0 {
			arr := comObject(hdrs)
			var cnt int32
			if !failed(arr.call(uiaElemArrGetLen, uintptr(unsafe.Pointer(&cnt)))) {
				n.ColumnHeaderCount = int(cnt)
			}
			arr.release()
		}
		pat.release()
	}
	if pat := stage4AReadElemPattern(elem, uiaPatternWindow, &iidUIAWindowPatternClient); pat != 0 {
		n.HasWindow = true
		var vis int32
		if !failed(pat.call(uiaClientWinVisState, uintptr(unsafe.Pointer(&vis)))) {
			n.WindowVisualState = vis
		}
		pat.release()
	}
	if pat := stage4AOpenTextPattern(elem); pat.obj != 0 {
		var docR uintptr
		if !failed(pat.obj.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR)))) && docR != 0 {
			n.HasText = true
			n.Text = stage4AReadRangeText(comObject(docR))
			comObject(docR).release()
		}
		pat.obj.release()
	}
}

type stage4ATextPat struct {
	obj comObject
	is2 bool
}

func stage4AOpenTextPattern(elem comObject) stage4ATextPat {
	if tp2 := stage4AReadElemPattern(elem, uiaPatternText2Client, &iidUIATextPattern2Client); tp2 != 0 {
		return stage4ATextPat{obj: tp2, is2: true}
	}
	if tp1 := stage4AReadElemPattern(elem, uiaPatternText, &iidUIATextPatternClient); tp1 != 0 {
		return stage4ATextPat{obj: tp1, is2: false}
	}
	return stage4ATextPat{}
}

func stage4AReadRangeText(r comObject) string {
	var bstr uintptr
	if failed(r.call(uiaProvRangeGetText, uintptr(^uint32(0)), uintptr(unsafe.Pointer(&bstr)))) || bstr == 0 {
		return ""
	}
	return decodeBSTR(bstr)
}

func stage4AFindRangeText(docR uintptr, needle string, backward, ignoreCase uintptr) uintptr {
	b, err := allocBSTR(needle)
	if err != nil {
		return 0
	}
	defer call(procUiaSysFreeString, b)
	var match uintptr
	if failed(comObject(docR).call(uiaProvRangeFindText, b, backward, ignoreCase, uintptr(unsafe.Pointer(&match)))) {
		return 0
	}
	return match
}

func stage4AHasF64SafeArrayRects(sa uintptr) bool {
	if sa == 0 {
		return false
	}
	defer call(procUiaSafeArrayDestroy, sa)
	var lo, hi int32
	if failed(uint32(call(procTestSafeArrayGetLBound, sa, 1, uintptr(unsafe.Pointer(&lo))))) ||
		failed(uint32(call(procTestSafeArrayGetUBound, sa, 1, uintptr(unsafe.Pointer(&hi))))) || hi < lo {
		return false
	}
	return int(hi-lo+1) >= 4
}

func readFirstTextSelection(t *testing.T, tp comObject) string {
	t.Helper()
	var selArr uintptr
	if failed(tp.call(uiaVtblTPSelection, uintptr(unsafe.Pointer(&selArr)))) || selArr == 0 {
		return ""
	}
	arr := comObject(selArr)
	defer arr.release()
	var cnt int32
	if failed(arr.call(uiaElemArrGetLen, uintptr(unsafe.Pointer(&cnt)))) || cnt <= 0 {
		return ""
	}
	var first uintptr
	if failed(arr.call(uiaElemArrGetElem, 0, uintptr(unsafe.Pointer(&first)))) || first == 0 {
		return ""
	}
	defer comObject(first).release()
	return stage3BClientRangeText(t, comObject(first))
}

func mustFindABElem(t *testing.T, backend string, walker, root comObject, name string, ct int32) comObject {
	t.Helper()
	el := stage4AFindByName(walker, root, name, ct)
	if el == 0 {
		t.Fatalf("%s missing element name=%q ct=%d", backend, name, ct)
	}
	return el
}

func mustOpenABPattern(t *testing.T, backend string, elem comObject, label string, patternID uintptr, iid *windows.GUID) comObject {
	t.Helper()
	pat := stage4AReadElemPattern(elem, patternID, iid)
	if pat == 0 {
		t.Fatalf("%s element missing pattern %s", backend, label)
	}
	return pat
}

func exerciseStage4AABActions(t *testing.T, backend string, client *uiaClient, root comObject, stdin io.Writer, r *bufio.Reader) uiaABActionResult {
	t.Helper()
	var res uiaABActionResult

	// Collect text details before mutating Notes (locate controls by Name/ControlType).
	notes := mustFindABElem(t, backend, client.walker, root, "Notes", uiaControlTypeEdit)
	tp := stage4AOpenTextPattern(notes)
	notes.release()
	if tp.obj == 0 {
		t.Fatalf("%s Notes missing TextPattern", backend)
	}
	res.TextSelection = readFirstTextSelection(t, tp.obj)
	var docR uintptr
	if hr := tp.obj.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&docR))); failed(hr) || docR == 0 {
		tp.obj.release()
		t.Fatalf("%s Notes GetDocumentRange hr=%#x", backend, hr)
	}
	res.TextDocument = stage3BClientRangeText(t, comObject(docR))
	var rects uintptr
	if hr := comObject(docR).call(uiaProvRangeGetRects, uintptr(unsafe.Pointer(&rects))); failed(hr) || rects == 0 {
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes GetBoundingRectangles hr=%#x", backend, hr)
	}
	res.TextRectNonEmpty = stage4AHasF64SafeArrayRects(rects)
	var cloned uintptr
	if hr := comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&cloned))); failed(hr) || cloned == 0 {
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes Clone(word) hr=%#x", backend, hr)
	}
	if hr := comObject(cloned).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointEnd), docR, uintptr(uiaTextEndpointStart)); failed(hr) {
		comObject(cloned).release()
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes MoveEndpointByRange(word) hr=%#x", backend, hr)
	}
	if hr := comObject(cloned).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitWord)); failed(hr) {
		comObject(cloned).release()
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes ExpandToEnclosingUnit(word) hr=%#x", backend, hr)
	}
	res.TextWord = stage3BClientRangeText(t, comObject(cloned))
	comObject(cloned).release()
	if hr := comObject(docR).call(uiaProvRangeClone, uintptr(unsafe.Pointer(&cloned))); failed(hr) || cloned == 0 {
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes Clone(line) hr=%#x", backend, hr)
	}
	if hr := comObject(cloned).call(uiaProvRangeMoveEndRange, uintptr(uiaTextEndpointEnd), docR, uintptr(uiaTextEndpointStart)); failed(hr) {
		comObject(cloned).release()
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes MoveEndpointByRange(line) hr=%#x", backend, hr)
	}
	if hr := comObject(cloned).call(uiaProvRangeExpandUnit, uintptr(uiaTextUnitLine)); failed(hr) {
		comObject(cloned).release()
		comObject(docR).release()
		tp.obj.release()
		t.Fatalf("%s Notes ExpandToEnclosingUnit(line) hr=%#x", backend, hr)
	}
	res.TextLine = stage3BClientRangeText(t, comObject(cloned))
	comObject(cloned).release()
	if hit := stage4AFindRangeText(docR, "Brave", 0, 0); hit != 0 {
		res.TextFindHit = stage3BClientRangeText(t, comObject(hit))
		if hr := comObject(hit).call(uiaProvRangeSelect); failed(hr) {
			comObject(hit).release()
			comObject(docR).release()
			tp.obj.release()
			t.Fatalf("%s Notes Select(Brave) hr=%#x", backend, hr)
		}
		comObject(hit).release()
	}
	comObject(docR).release()
	if res.TextFindHit == "Brave" {
		selDeadline := time.Now().Add(3 * time.Second)
		for {
			res.TextAfterSelect = readFirstTextSelection(t, tp.obj)
			if res.TextAfterSelect == "Brave" {
				break
			}
			if time.Now().After(selDeadline) {
				tp.obj.release()
				t.Fatalf("%s Notes TextAfterSelect timed out, last=%q", backend, res.TextAfterSelect)
			}
			time.Sleep(25 * time.Millisecond)
		}
	} else {
		res.TextAfterSelect = readFirstTextSelection(t, tp.obj)
	}
	if tp.is2 {
		var active int32
		var caretR uintptr
		if hr := tp.obj.call(uiaVtblTP2Caret, uintptr(unsafe.Pointer(&active)), uintptr(unsafe.Pointer(&caretR))); failed(hr) {
			tp.obj.release()
			t.Fatalf("%s Notes GetCaretRange hr=%#x", backend, hr)
		}
		res.TextCaretActive = active != 0
		if caretR != 0 {
			comObject(caretR).release()
		}
	}
	tp.obj.release()

	// Password masking & SetValue blocking.
	pw := mustFindABElem(t, backend, client.walker, root, "Secret", uiaControlTypeEdit)
	if vp := stage4AReadElemPattern(pw, uiaPatternValue, &iidUIAValuePattern); vp != 0 {
		b, err := allocBSTR("hack")
		if err != nil {
			vp.release()
			pw.release()
			t.Fatalf("allocBSTR(hack): %v", err)
		}
		res.PasswordSetValueBlocked = failed(vp.call(uiaValueSetValue, b))
		call(procUiaSysFreeString, b)
		vp.release()
	}
	if ptp := stage4AOpenTextPattern(pw); ptp.obj != 0 {
		var pdoc uintptr
		if hr := ptp.obj.call(uiaVtblTPDocRange, uintptr(unsafe.Pointer(&pdoc))); failed(hr) || pdoc == 0 {
			ptp.obj.release()
			pw.release()
			t.Fatalf("%s Secret GetDocumentRange hr=%#x", backend, hr)
		}
		if hit := stage4AFindRangeText(pdoc, "top-secret-pw", 0, 0); hit != 0 {
			res.PasswordFindPlainFound = true
			comObject(hit).release()
		}
		comObject(pdoc).release()
		ptp.obj.release()
	}
	pw.release()

	// Drive Invoke / Toggle / Expand / Select / Value / Range with strict HRESULT checks.
	btn := mustFindABElem(t, backend, client.walker, root, "Apply", uiaControlTypeButton)
	inv := mustOpenABPattern(t, backend, btn, "Invoke", uiaPatternInvoke, &iidUIAInvokePattern)
	if hr := inv.call(uiaInvokeMethod); failed(hr) {
		inv.release()
		btn.release()
		t.Fatalf("%s Apply Invoke hr=%#x", backend, hr)
	}
	inv.release()
	btn.release()

	chk := mustFindABElem(t, backend, client.walker, root, "Enable sync", uiaControlTypeCheckBox)
	tog := mustOpenABPattern(t, backend, chk, "Toggle", uiaPatternToggle, &iidUIATogglePattern)
	if hr := tog.call(uiaToggleMethod); failed(hr) {
		tog.release()
		chk.release()
		t.Fatalf("%s Toggle hr=%#x", backend, hr)
	}
	tog.release()
	chk.release()

	exp := mustFindABElem(t, backend, client.walker, root, "Details", uiaControlTypeButton)
	ep := mustOpenABPattern(t, backend, exp, "ExpandCollapse", uiaPatternExpandColl, &iidUIAExpandCollapsePatternClient)
	if hr := ep.call(uiaExpColExpand); failed(hr) {
		ep.release()
		exp.release()
		t.Fatalf("%s Expand hr=%#x", backend, hr)
	}
	ep.release()
	exp.release()

	opt2 := mustFindABElem(t, backend, client.walker, root, "Beta", uiaControlTypeListItem)
	sp := mustOpenABPattern(t, backend, opt2, "SelectionItem", uiaPatternSelectionItem, &iidUIASelectionItemPatternClient)
	if hr := sp.call(uiaSelItemSelect); failed(hr) {
		sp.release()
		opt2.release()
		t.Fatalf("%s Select(Beta) hr=%#x", backend, hr)
	}
	sp.release()
	opt2.release()

	// SetFocus on Notes and wait for focus before Value.SetValue so AccessKit 0.23.2
	// accepts the text-field set_value action deterministically.
	notes = mustFindABElem(t, backend, client.walker, root, "Notes", uiaControlTypeEdit)
	if hr := notes.call(uiaElemSetFocus); failed(hr) {
		notes.release()
		t.Fatalf("%s Notes SetFocus hr=%#x", backend, hr)
	}
	focDeadline := time.Now().Add(2 * time.Second)
	for {
		if foc, ok := getElemPropBool(notes, uiaPropHasKeyboardFocus); ok && foc {
			break
		}
		if time.Now().After(focDeadline) {
			notes.release()
			t.Fatalf("%s Notes failed to gain focus before SetValue", backend)
		}
		time.Sleep(20 * time.Millisecond)
	}
	vp := mustOpenABPattern(t, backend, notes, "Value", uiaPatternValue, &iidUIAValuePattern)
	bVal, err := allocBSTR("updated via AB")
	if err != nil {
		vp.release()
		notes.release()
		t.Fatalf("allocBSTR(updated via AB): %v", err)
	}
	hrVal := vp.call(uiaValueSetValue, bVal)
	call(procUiaSysFreeString, bVal)
	vp.release()
	notes.release()
	if failed(hrVal) {
		t.Fatalf("%s Notes SetValue hr=%#x", backend, hrVal)
	}

	sl := mustFindABElem(t, backend, client.walker, root, "Volume", uiaControlTypeSlider)
	rp := mustOpenABPattern(t, backend, sl, "RangeValue", uiaPatternRangeValue, &iidUIARangePattern)
	hrRng := uiaRangeSetFloat(rp, 75.0)
	rp.release()
	sl.release()
	if failed(hrRng) {
		t.Fatalf("%s Slider SetValue hr=%#x", backend, hrRng)
	}

	// Poll host state until all async actions settle; fail hard on timeout.
	deadline := time.Now().Add(5 * time.Second)
	for {
		stage4ASendLine(t, stdin, "STATE")
		st := stage4AReadCmd(t, r, "STATE")
		if st == "OK:1:true:true:opt2:updated via AB:75" {
			var checked, expanded bool
			_, _ = fmt.Sscanf(st, "OK:%d:%t:%t:", &res.InvokeClicks, &checked, &expanded)
			if checked {
				res.ToggleAfter = 1
			}
			res.ExpandedAfter = expanded
			parts := strings.SplitN(st, ":", 7)
			if len(parts) == 7 {
				res.SelectedOption = parts[4]
				res.NotesAfterSetValue = parts[5]
				_, _ = fmt.Sscanf(parts[6], "%f", &res.SliderAfterSetValue)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s STATE timed out waiting for settled actions, last=%q", backend, st)
		}
		time.Sleep(30 * time.Millisecond)
	}

	// Subscribe to NotificationEvent and LiveRegionChanged, failing hard on subscribe errors.
	notifLog := &stage4ANotifLog{}
	liveLog := &stage4ALiveLog{}
	auto5 := stage4AGetAuto5(t, client)
	defer auto5.release()
	nH, err := newStage4ANotifHandler(notifLog)
	if err != nil {
		t.Fatalf("%s newStage4ANotifHandler: %v", backend, err)
	}
	defer nH.release()
	if hr := auto5.call(uiaVtblAuto5AddNotifHandler, uintptr(root), uiaTreeScopeSubtree, 0, uintptr(nH)); failed(hr) {
		t.Fatalf("%s AddNotificationEventHandler hr=%#x", backend, hr)
	}
	defer auto5.call(uiaVtblAuto5RemNotifHandler, uintptr(root), uintptr(nH))

	lH, err := newStage4ALiveHandler(liveLog)
	if err != nil {
		t.Fatalf("%s newStage4ALiveHandler: %v", backend, err)
	}
	defer lH.release()
	if hr := client.auto.call(uiaVtblAutoAddEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uiaTreeScopeSubtree, 0, uintptr(lH)); failed(hr) {
		t.Fatalf("%s AddAutomationEventHandler(LiveRegionChanged) hr=%#x", backend, hr)
	}
	defer client.auto.call(uiaVtblAutoRemEvent, uintptr(uint32(uiaEventIDLiveRegionChanged)), uintptr(root), uintptr(lH))

	stage4ASendLine(t, stdin, "ANNOUNCE")
	if reply := stage4AReadCmd(t, r, "ANNOUNCE"); reply != fmt.Sprintf("OK:%d", platform.AnnounceDelivered) {
		t.Fatalf("%s ANNOUNCE reply = %q, want OK:%d", backend, reply, platform.AnnounceDelivered)
	}
	annDeadline := time.Now().Add(3 * time.Second)
	for {
		notifLog.mu.Lock()
		nLen := len(notifLog.events)
		notifLog.mu.Unlock()
		liveLog.mu.Lock()
		lLen := len(liveLog.events)
		liveLog.mu.Unlock()
		if nLen > 0 || lLen > 0 {
			break
		}
		if time.Now().After(annDeadline) {
			t.Fatalf("%s timed out waiting for announcement event", backend)
		}
		time.Sleep(25 * time.Millisecond)
	}
	notifLog.mu.Lock()
	for _, ev := range notifLog.events {
		res.Announcements = append(res.Announcements, uiaABAnnounceObs{
			Channel:    "notification",
			Kind:       ev.Kind,
			Processing: ev.Processing,
			ActivityID: ev.ActivityID,
			Message:    ev.Message,
		})
	}
	notifLog.mu.Unlock()
	liveLog.mu.Lock()
	for _, ev := range liveLog.events {
		if ev.EventID == uiaEventIDLiveRegionChanged {
			res.Announcements = append(res.Announcements, uiaABAnnounceObs{
				Channel: "live",
				Message: ev.Name,
			})
		}
	}
	liveLog.mu.Unlock()
	return res
}
