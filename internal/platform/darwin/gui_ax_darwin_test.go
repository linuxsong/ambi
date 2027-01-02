//go:build darwin && !ios && arm64

package darwin

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

// publishAXNow stages root and synchronously activates/flushes the built-in
// NSAccessibility tree for tests that inspect w.ax directly.
func publishAXNow(w *window, root *platform.AXNode) {
	w.SetAccessibility(root)
	w.ensureAXActive()
}

// checkAXElements compares the published elements with root: each node has
// the element of its key, or the island standing in for it, with its label,
// parent and children, actionable elements are registered, and no other
// element is left.
func checkAXElements(t *testing.T, w *window, root *platform.AXNode) {
	t.Helper()
	seen := map[axKey]bool{}
	expectedRegistry := 0
	var expandTableKids func(nodes []*platform.AXNode, tp *axplan.TablePlan, visiting map[*platform.AXNode]struct{}, depth int, out *[]*platform.AXNode)
	expandTableKids = func(nodes []*platform.AXNode, tp *axplan.TablePlan, visiting map[*platform.AXNode]struct{}, depth int, out *[]*platform.AXNode) {
		if depth > axplan.MaxTableWalkDepth {
			return
		}
		for _, c := range nodes {
			if c == nil {
				continue
			}
			if _, dup := visiting[c]; dup {
				continue
			}
			if c == tp.DataList || tp.IsNeutralWrapper(c) {
				visiting[c] = struct{}{}
				expandTableKids(c.Children, tp, visiting, depth+1, out)
				delete(visiting, c)
				continue
			}
			*out = append(*out, c)
		}
	}
	var walk func(nodes []*platform.AXNode, parentKey axKey, parent objc.ID, tp *axplan.TablePlan, visiting map[*platform.AXNode]struct{}, depth int) []objc.ID
	walk = func(nodes []*platform.AXNode, parentKey axKey, parent objc.ID, tp *axplan.TablePlan, visiting map[*platform.AXNode]struct{}, depth int) []objc.ID {
		var els []objc.ID
		for i, n := range nodes {
			key := nodeKey(n, parentKey, i)
			info := w.ax.nodes[key]
			if info == nil {
				t.Errorf("%v: no element", key)
				continue
			}
			seen[key] = true
			wantReg := info.classKind.isActionable() || info.ext.hasAny()
			if info.inRegistry != wantReg {
				t.Errorf("%v: inRegistry = %v, want %v", key, info.inRegistry, wantReg)
			}
			el := info.el
			axRegistry.Lock()
			_, inMap := axRegistry.m[el]
			axRegistry.Unlock()
			if inMap != info.inRegistry {
				t.Errorf("%v: axRegistry membership = %v, want %v", key, inMap, info.inRegistry)
			}
			if info.inRegistry {
				expectedRegistry++
			}
			els = append(els, el)
			wantTitle, wantDesc, wantVal := resolveAXNameAndValue(n)
			if got := goString(send(el, "accessibilityTitle")); got != wantTitle {
				t.Errorf("%v: title %q, want %q", key, got, wantTitle)
			}
			if got := goString(send(el, "accessibilityLabel")); got != wantDesc {
				t.Errorf("%v: label %q, want %q", key, got, wantDesc)
			}
			if (n.Role == "statictext" || n.Role == "text") && n.Value == "" {
				if got := goString(send(el, "accessibilityValue")); got != wantVal {
					t.Errorf("%v: statictext value %q, want %q", key, got, wantVal)
				}
			}
			if got := send(el, "accessibilityParent"); got != parent {
				t.Errorf("%v: parent %#x, want %#x", key, got, parent)
			}
			kids := n.Children
			var childTP *axplan.TablePlan
			var childVisiting map[*platform.AXNode]struct{}
			childDepth := 0
			switch {
			case isDarwinTableContainer(n):
				plan := axplan.PlanTable(n)
				childTP = &plan
				childVisiting = map[*platform.AXNode]struct{}{n: {}}
				kids = nil
				expandTableKids(n.Children, childTP, childVisiting, 0, &kids)
			case tp != nil && tp.IsRetainedWrapper(n):
				childTP = tp
				childVisiting = visiting
				childDepth = depth + 1
				visiting[n] = struct{}{}
				kids = nil
				expandTableKids(n.Children, tp, visiting, childDepth, &kids)
				delete(visiting, n)
			}
			want := walk(kids, key, el, childTP, childVisiting, childDepth)
			if got := axArray(send(el, "accessibilityChildren")); !slices.Equal(got, want) {
				t.Errorf("%v: children %v, want %v", key, got, want)
			}
		}
		return els
	}
	want := walk(root.Children, axKey{}, w.view, nil, nil, 0)
	if got := axArray(send(w.view, "accessibilityChildren")); !slices.Equal(got, want) {
		t.Errorf("content view children %v, want %v", got, want)
	}
	for key := range w.ax.nodes {
		if !seen[key] {
			t.Errorf("%v: element left", key)
		}
	}
	registered := 0
	axRegistry.Lock()
	for _, r := range axRegistry.m {
		if r.win == w {
			registered++
		}
	}
	axRegistry.Unlock()
	if registered != expectedRegistry {
		t.Errorf("%d registered elements, want %d", registered, expectedRegistry)
	}
}

// A publish processes the nodes that changed and the paths to them: the
// elements of shared subtrees are kept untouched, removed ones retire with
// their descendants, moved ones keep their element, and the focus and the
// island stand-in hold in subtrees published unchanged.
func TestGUIAccessibilityIncremental(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax incremental", Width: 300, Height: 400, Hidden: true}, rec)
	row := func(i int, label string, focused bool) *platform.AXNode {
		id, y := fmt.Sprint("items/", i), float32(20*i)
		return &platform.AXNode{ID: id, Role: "row", Label: label, Y: y, W: 300, H: 20, Checked: -1, Children: []*platform.AXNode{
			{Role: "statictext", Label: label, Y: y, W: 200, H: 20, Checked: -1},
			{ID: id + "/b", Role: "button", Label: "x", X: 200, Y: y, W: 20, H: 20, Checked: -1, Focused: focused,
				Actions: []string{"press", "focus"}},
		}}
	}
	tree := func(rows []*platform.AXNode) *platform.AXNode {
		return &platform.AXNode{ID: "root", Role: "window", Label: "List", Children: []*platform.AXNode{
			{ID: "items", Role: "list", Label: "Items", W: 300, H: 400, Checked: -1, Children: rows},
		}}
	}
	id := func(s string) axKey { return axKey{id: s} }
	anon := func(parent string, i int) axKey { return nodeKey(&platform.AXNode{}, id(parent), i) }
	rows := make([]*platform.AXNode, 10)
	for i := range rows {
		rows[i] = row(i, fmt.Sprint("row ", i), i == 1)
	}
	onMain(t, func() {
		t1 := tree(rows)
		publishAXNow(w, t1)
		checkAXElements(t, w, t1)
		gen1 := w.ax.gen
		els := map[axKey]objc.ID{}
		for k, info := range w.ax.nodes {
			els[k] = info.el
		}

		// One row changes: only the path to it is processed.
		rows = slices.Clone(rows)
		rows[5] = row(5, "changed", false)
		t2 := tree(rows)
		publishAXNow(w, t2)
		checkAXElements(t, w, t2)
		for k, info := range w.ax.nodes {
			if info.el != els[k] {
				t.Errorf("%v: element replaced", k)
			}
			processed := k == id("items") || k == id("items/5") || k == anon("items/5", 0) || k == id("items/5/b")
			if (info.gen != gen1) != processed {
				t.Errorf("%v: processed %v", k, info.gen != gen1)
			}
		}
		if w.ax.focusKey != id("items/1/b") {
			t.Errorf("focus key %v after a change elsewhere", w.ax.focusKey)
		}

		// Row 2 goes, row 7's button moves to row 9, and a row comes.
		rows = slices.Clone(rows)
		moved := rows[7].Children[1]
		r7, r9 := *rows[7], *rows[9]
		r7.Children = r7.Children[:1]
		r9.Children = append(slices.Clone(r9.Children), moved)
		rows[7], rows[9] = &r7, &r9
		rows = append(slices.Delete(rows, 2, 3), row(10, "new", false))
		t3 := tree(rows)
		publishAXNow(w, t3)
		checkAXElements(t, w, t3)
		for _, k := range []axKey{id("items/2"), anon("items/2", 0), id("items/2/b")} {
			if w.ax.nodes[k] != nil {
				t.Errorf("%v: removed node kept", k)
			}
		}
		if info := w.ax.nodes[id("items/7/b")]; info == nil || info.el != els[id("items/7/b")] || info.parentKey != id("items/9") {
			t.Errorf("moved button: %+v", info)
		}

		// An anonymous child inserted first shifts the keys of the
		// anonymous ones after it; the button keeps its element. An ID
		// spelled like an anonymous key is another node.
		rows = slices.Clone(rows)
		r4 := *rows[3] // items/4
		r4.Children = append([]*platform.AXNode{{Role: "statictext", Label: "lead", Y: 80, W: 20, H: 20, Checked: -1}}, r4.Children...)
		like := &platform.AXNode{ID: "items/4/#0", Role: "button", Label: "like", X: 240, Y: 80, W: 20, H: 20, Checked: -1,
			Actions: []string{"press"}}
		r4like := r4
		r4like.Children = append(slices.Clone(r4.Children), like)
		rows[3] = &r4like
		t35 := tree(rows)
		publishAXNow(w, t35)
		checkAXElements(t, w, t35)
		if w.ax.nodes[id("items/4/b")].el != els[id("items/4/b")] {
			t.Error("shifted button element replaced")
		}
		rows = slices.Clone(rows)
		rows[3] = &r4
		t36 := tree(rows)
		publishAXNow(w, t36)
		checkAXElements(t, w, t36)

		// A role change replaces the element; its unchanged children
		// follow it.
		rows = slices.Clone(rows)
		r0 := *rows[0]
		r0.Role = "group"
		rows[0] = &r0
		t4 := tree(rows)
		publishAXNow(w, t4)
		checkAXElements(t, w, t4)
		if role := goString(send(w.ax.nodes[id("items/0")].el, "accessibilityRole")); role != "AXGroup" {
			t.Errorf("role change: row role %q", role)
		}
		if w.ax.nodes[id("items/0/b")].el != els[id("items/0/b")] {
			t.Error("role change: button element replaced")
		}
		if w.ax.focusKey != id("items/1/b") {
			t.Errorf("focus key %v", w.ax.focusKey)
		}

		// The same tree again processes nothing.
		gen := w.ax.gen
		publishAXNow(w, t4)
		for k, info := range w.ax.nodes {
			if info.gen > gen {
				t.Errorf("%v processed again", k)
			}
		}
	})
}

// A text field element answers NSAccessibility's text attributes through
// the methods the accessibility server calls for assistive technologies
// (ADR-022): the focused Drawn field from its live document, another field
// from its published value. It posts AXSelectedTextChanged when the
// selection moves, once the pointer lets go of a selection it is making,
// and answers the selection it last posted until then. Like an editable
// NSTextView's, an editable field's value, selected text and selection are
// settable: whole-value writes (setAccessibilityValue:) route through
// AXValueHandler.AXSetValue without requiring focus (while guarding active
// IME composition on the same target), whereas selection and selected-text
// writes edit the focused Drawn field only. A read-only field's class has
// no setters; password fields stay plain secure elements.
func openDrawnWithAXValue(t *testing.T, title, text string) (*window, *axValueRecorder) {
	t.Helper()
	loadTextInputTest()
	rec := &axValueRecorder{}
	rec.doc = &fakeDoc{text: text, caret: len(text), x: 20, y: 40}
	w := openAXValueWindow(t, title, 360, 200, rec)
	onMain(t, func() { w.SetTextInput(drawnInput("query")) })
	rec.takeLog()
	return w, rec
}

func TestGUITextFieldAXText(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawnWithAXValue(t, "ambi text field AX", "ab\ncd")
	rec.get(func() { rec.doc.caret = 1 })
	field := func(id, value string, y float32, focused, secure bool) *platform.AXNode {
		return &platform.AXNode{ID: id, Role: "textfield", Label: id, Value: value, X: 20, Y: y, W: 300, H: 20,
			Checked: -1, Focused: focused, Secure: secure, Actions: []string{"focus", "set_value"}}
	}
	tree := &platform.AXNode{ID: "root", Role: "window", Children: []*platform.AXNode{
		field("query", "ab\ncd", 40, true, false), field("other", "xyz", 80, false, false), field("pw", "", 120, false, true),
		field("ro", "kept", 160, false, false), // read-only: no set_value
	}}
	tree.Children[0].Multiline = true // an AXTextArea, like NSTextView
	tree.Children[3].Actions = []string{"focus"}
	attr := func(el objc.ID, name string) objc.ID {
		return send(el, "accessibilityAttributeValue:", nsString(name))
	}
	span := func(loc, n uint64) objc.ID {
		return send(class("NSValue"), "valueWithRange:", nsRange{Location: loc, Length: n})
	}
	text := func(v objc.ID) string {
		if v != 0 && sendBool(v, "isKindOfClass:", class("NSAttributedString")) {
			v = send(v, "string")
		}
		return goString(v)
	}
	rangeOf := func(v objc.ID) nsRange {
		if v == 0 {
			return noRange
		}
		return tiRange(v, sel("rangeValue"))
	}
	names := func(arr objc.ID) []string {
		var out []string
		for _, n := range axArray(arr) {
			out = append(out, goString(n))
		}
		return out
	}
	type answers struct {
		class, role           string
		attrs                 []string
		value, selected       string
		count, line           int64
		selRange, visible     nsRange
		lineOf4               int64
		line0, line1          nsRange
		cd, ab, y             string
		bounds, frame, wantAt nsRect
		atPoint               nsRange
	}
	var q, other, moved answers
	// The focused field's selection while the pointer selects and after it
	// lets go, and that of a field the press focused.
	var selecting, released, otherSelecting nsRange
	// changes are the elements AXSelectedTextChanged was posted for, by
	// identifier.
	var changes []string
	var pwClass, pwValue, roClass string
	var qSettable []string
	var qRanges []nsRange
	var legacyRanges bool
	var focusedEl, appFocusedEl, qEl objc.ID
	var contentH float64
	ask := func(el objc.ID) (a answers) {
		a.class = goString(send(send(el, "class"), "className"))
		a.role = goString(send(el, "accessibilityRole"))
		// Only logged: called in process on macOS 27, the legacy
		// accessibilityAttributeNames lists fewer attributes than the
		// accessibility server lists to other processes, and
		// accessibilityAttributeValue: does not answer the text attributes
		// (D1103, D1113, D1117). The server calls the methods below.
		a.attrs = names(send(el, "accessibilityAttributeNames"))
		a.value, a.selected = text(send(el, "accessibilityValue")), text(send(el, "accessibilitySelectedText"))
		a.count = int64(send(el, "accessibilityNumberOfCharacters"))
		a.line = int64(send(el, "accessibilityInsertionPointLineNumber"))
		a.selRange = msgRange(el, sel("accessibilitySelectedTextRange"))
		a.visible = msgRange(el, sel("accessibilityVisibleCharacterRange"))
		a.lineOf4 = int64(send(el, "accessibilityLineForIndex:", int64(4)))
		a.line0 = msgRangeAt(el, sel("accessibilityRangeForLine:"), 0)
		a.line1 = msgRangeAt(el, sel("accessibilityRangeForLine:"), 1)
		a.cd = text(send(el, "accessibilityStringForRange:", nsRange{Location: 3, Length: 2}))
		a.ab = text(send(el, "accessibilityAttributedStringForRange:", nsRange{Length: 2}))
		a.y = text(send(el, "accessibilityStringForRange:", nsRange{Location: 1, Length: 1}))
		a.bounds = tiFrameForRange(el, sel("accessibilityFrameForRange:"), nsRange{Location: 1, Length: 1})
		a.frame = msgRect(el, sel("accessibilityFrame"))
		// The middle of the second character, in screen coordinates.
		a.wantAt = w.screenRect(32, 50, 0, 0, contentH)
		a.atPoint = tiRangeAtPoint(el, sel("accessibilityRangeForPosition:"), a.wantAt.Origin)
		return a
	}
	exerciseAccessKitFocus(t, w)
	onMain(t, func() {
		contentH = msgRect(w.view, sel("bounds")).Size.H
		w.SetAccessibility(tree)
		kids := axArray(send(w.view, "accessibilityChildren"))
		q, other = ask(kids[0]), ask(kids[1])
		pwClass = goString(send(send(kids[2], "class"), "className"))
		pwValue = text(send(kids[2], "accessibilityValue"))
		roClass = goString(send(send(kids[3], "class"), "className"))
		post := nsAccessibilityPostNotification
		defer func() { nsAccessibilityPostNotification = post }()
		nsAccessibilityPostNotification = func(el, name objc.ID) {
			if goString(name) == "AXSelectedTextChanged" {
				changes = append(changes, goString(send(el, "accessibilityIdentifier")))
			}
			post(el, name)
		}
		rec.get(func() { rec.doc.caret = 4 })
		input := func(id string, start, end int, text string, selecting bool) {
			ti := drawnInput(id)
			ti.Text, ti.SelStart, ti.SelEnd, ti.Selecting = text, start, end, selecting
			w.SetTextInput(ti)
		}
		input("query", 4, 4, "", false) // a key's move
		moved = ask(kids[0])
		input("query", 2, 2, "", false)
		// The pointer selects 0-4 and lets go: told once. Until then the
		// element answers the selection it told (2), not the document's (4).
		input("query", 2, 2, "", true)
		input("query", 0, 2, "", true)
		input("query", 0, 4, "", true)
		selecting = msgRange(kids[0], sel("accessibilitySelectedTextRange"))
		input("query", 0, 4, "", false)
		released = msgRange(kids[0], sel("accessibilitySelectedTextRange"))
		// A click: told when released.
		input("query", 1, 1, "", true)
		input("query", 1, 1, "", false)
		input("query", 2, 2, "x", false) // an edit
		// Another field takes focus with its selection, then the pointer
		// selects in it.
		input("other", 1, 1, "", true)
		input("other", 1, 3, "", true)
		otherSelecting = msgRange(kids[1], sel("accessibilitySelectedTextRange"))
		input("other", 1, 3, "", false)
		input("query", 2, 2, "x", false)

		// The legacy settable query is unrecognized in process on macOS
		// 27; other processes get it from the accessibility server.
		for _, n := range []string{"AXValue", "AXSelectedText", "AXSelectedTextRange", "AXSelectedTextRanges"} {
			if sendBool(kids[0], "respondsToSelector:", sel("accessibilityIsAttributeSettable:")) &&
				sendBool(kids[0], "accessibilityIsAttributeSettable:", nsString(n)) {
				qSettable = append(qSettable, n)
			}
		}
		for _, v := range axArray(send(kids[0], "accessibilitySelectedTextRanges")) {
			qRanges = append(qRanges, rangeOf(v))
		}
		legacyRanges = attr(kids[0], "AXSelectedTextRanges") != 0
		qEl, focusedEl = kids[0], send(w.view, "accessibilityFocusedUIElement")
		appFocusedEl = send(w.app.nsApp, "accessibilityFocusedUIElement")

		// Ignored: an unfocused selection edit and a non-string value.
		// Publishing stored the values without setting them either.
		send(kids[1], "setAccessibilitySelectedTextRange:", nsRange{Location: 1})
		send(kids[0], "setAccessibilityValue:", send(class("NSNumber"), "numberWithInteger:", int64(5)))
		// The document is "ab\ncd" with the caret at 4.
		send(kids[0], "setAccessibilitySelectedTextRange:", nsRange{Location: 1, Length: 3})
		send(kids[0], "setAccessibilitySelectedTextRanges:", send(class("NSArray"), "arrayWithObject:", span(0, 2)))
		send(kids[0], "setAccessibilitySelectedText:", nsString("Z"))
		send(kids[0], "setAccessibilityValue:", nsString("new"))
		// Whole-value writes no longer require focus (D4640).
		send(kids[1], "setAccessibilityValue:", nsString("unfocused-new"))
	})
	edits := func() (out []string) {
		rec.get(func() {
			for _, l := range rec.log {
				if strings.HasPrefix(l, "select:") || strings.HasPrefix(l, "replace:") {
					out = append(out, l)
				}
			}
		})
		return out
	}
	values := func() (out []string) {
		rec.get(func() { out = slices.Clone(rec.values) })
		return out
	}
	waitFor(t, "the text field element's edits", 5*time.Second, func() bool { return len(edits()) >= 3 })
	waitFor(t, "the text field element's AXSetValue calls", 5*time.Second, func() bool { return len(values()) >= 2 })
	onMain(t, func() {}) // after any other posted edit
	if got, want := edits(), []string{"select:1-4", "select:0-2", "replace:0-2:Z"}; !slices.Equal(got, want) {
		t.Errorf("setting the text attributes edited %q, want %q", got, want)
	}
	if got, want := values(), []string{"query=new", "other=unfocused-new"}; !slices.Equal(got, want) {
		t.Errorf("setting AXValue delivered %q, want %q", got, want)
	}
	if want := []nsRange{{Location: 4}}; !slices.Equal(qRanges, want) {
		t.Errorf("AXSelectedTextRanges %v, want %v", qRanges, want)
	}
	if focusedEl != qEl {
		t.Errorf("the view's focused UI element %#x, want the focused field's %#x", focusedEl, qEl)
	}
	// Only logged: NSApp answers for the key window, which a test window
	// need not be.
	t.Logf("in process: settable %v; AXSelectedTextRanges answered: %v; NSApp's focused UI element is the field's: %v",
		qSettable, legacyRanges, appFocusedEl == qEl)
	if want := []string{"query", "query", "query", "query", "query", "other"}; !slices.Equal(changes, want) {
		t.Errorf("AXSelectedTextChanged posted for %q, want %q", changes, want)
	}
	if selecting != (nsRange{Location: 2}) || released != (nsRange{Location: 4}) || otherSelecting != (nsRange{Location: 1}) {
		t.Errorf("selection while the pointer selects %+v, once it lets go %+v; in the field it focused %+v",
			selecting, released, otherSelecting)
	}
	if q.role != "AXTextArea" || other.role != "AXTextField" {
		t.Errorf("text field element roles %s, %s", q.role, other.role)
	}
	for _, a := range []answers{q, other} {
		if a.class != "AmbiPlatformAXEditableTextField" {
			t.Errorf("editable text field element class %s", a.class)
		}
		for _, n := range []string{"AXValue", "AXNumberOfCharacters", "AXSelectedText", "AXSelectedTextRange", "AXVisibleCharacterRange", "AXInsertionPointLineNumber"} {
			if !slices.Contains(a.attrs, n) {
				t.Logf("in process, %s not listed in %v", n, a.attrs)
			}
		}
	}
	wantBounds := w.screenRect(30, 40, 10, 20, contentH)
	if q.value != "ab\ncd" || q.count != 5 || q.selected != "" || q.selRange != (nsRange{Location: 1}) || q.line != 0 ||
		q.visible != (nsRange{Length: 5}) || q.lineOf4 != 1 || q.line0 != (nsRange{Length: 3}) || q.line1 != (nsRange{Location: 3, Length: 2}) ||
		q.cd != "cd" || q.ab != "ab" || q.bounds != wantBounds || q.atPoint != (nsRange{Location: 1, Length: 1}) {
		t.Errorf("focused field answers %+v, bounds want %+v", q, wantBounds)
	}
	if moved.selRange != (nsRange{Location: 4}) || moved.line != 1 {
		t.Errorf("after the caret moved: selection %+v line %d", moved.selRange, moved.line)
	}
	if other.value != "xyz" || other.count != 3 || other.selRange != (nsRange{}) || other.y != "y" || other.bounds != other.frame ||
		other.atPoint != noRange {
		t.Errorf("unfocused field answers %+v", other)
	}
	if roClass != "AmbiPlatformAXTextField" {
		t.Errorf("read-only text field element class %s", roClass)
	}
	if strings.Contains(pwClass, "TextField") || pwValue != "" {
		t.Errorf("password field element %s with value %q", pwClass, pwValue)
	}
}

func TestGUISearchBoxAX(t *testing.T) {
	requireGUI(t)
	w, rec := openDrawnWithAXValue(t, "ambi search field AX", "query")
	search := &platform.AXNode{ID: "query", Role: "searchbox", Label: "Find", Placeholder: "Search records", Value: "query",
		X: 20, Y: 40, W: 300, H: 30, Checked: -1, Focused: true, Actions: []string{"focus", "set_value"},
		Children: []*platform.AXNode{{ID: "query/clear", Role: "button", Label: "Clear search", X: 290, Y: 40, W: 30, H: 30,
			Checked: -1, Actions: []string{"press"}}}}
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{Role: "window", Children: []*platform.AXNode{search}})
		field := axArray(send(w.view, "accessibilityChildren"))[0]
		role, subrole := goString(send(field, "accessibilityRole")), goString(send(field, "accessibilitySubrole"))
		value, placeholder := goString(send(field, "accessibilityValue")), goString(send(field, "accessibilityPlaceholderValue"))
		if role != "AXTextField" || subrole != "AXSearchField" || value != "query" || placeholder != "Search records" ||
			msgRange(field, sel("accessibilitySelectedTextRange")) != (nsRange{Location: 5}) {
			t.Errorf("search role %s/%s, value %q, placeholder %q, selection %+v", role, subrole, value, placeholder,
				msgRange(field, sel("accessibilitySelectedTextRange")))
		}
		send(field, "setAccessibilitySelectedTextRange:", nsRange{Location: 1, Length: 2})
		send(field, "setAccessibilityValue:", nsString("next"))
		clear := axArray(send(field, "accessibilityChildren"))[0]
		if goString(send(clear, "accessibilityRole")) != "AXButton" || goString(send(clear, "accessibilityTitle")) != "Clear search" ||
			!sendBool(clear, "accessibilityPerformPress") {
			t.Error("search clear button has no accessible role, name or press action")
		}
	})
	onMain(t, func() {}) // drain the posted AX actions
	rec.get(func() {
		hasReplace := false
		for _, l := range rec.log {
			if strings.HasPrefix(l, "replace:") {
				hasReplace = true
			}
		}
		if !slices.Contains(rec.log, "select:1-3") || hasReplace ||
			!slices.Equal(rec.values, []string{"query=next"}) ||
			!slices.Contains(rec.axActions, "query/clear:press") {
			t.Errorf("search AX edits %q, values %q, actions %q", rec.log, rec.values, rec.axActions)
		}
	})
}

// The text field methods carry NSAccessibility's own type encodings, which
// the fallback encodings match. The read-only class inherits
// NSAccessibilityElement's setters.
func TestGUITextFieldAXEncodings(t *testing.T) {
	requireGUI(t)
	loadTextInputTest()
	types := map[string]string{}
	if proto := objc.GetProtocol("NSAccessibility"); proto != nil {
		for _, required := range []bool{true, false} {
			for _, d := range proto.CopyMethodDescriptionList(required, true) {
				types[d.Name()] = d.Types()
			}
		}
	}
	type table struct {
		cls     *objc.Class
		methods []axMethod
	}
	tables := []table{{&clsAXTextField, axTextMethods}, {&clsAXEditableText, axEditableTextMethods}}
	var got [][]string
	var overridden []string
	onMain(t, func() {
		if err := registerClasses(); err != nil {
			panic(err)
		}
		for _, tb := range tables {
			var encs []string
			for _, m := range tb.methods {
				encs = append(encs, tiTypeEncoding(tiGetMethod(*tb.cls, sel(m.name))))
			}
			got = append(got, encs)
		}
		base := objc.GetClass("NSAccessibilityElement")
		for _, m := range axEditableTextMethods {
			if tiGetMethod(clsAXTextField, sel(m.name)) != tiGetMethod(base, sel(m.name)) {
				overridden = append(overridden, m.name)
			}
		}
	})
	for i, tb := range tables {
		for j, m := range tb.methods {
			protocol, listed := types[m.name]
			if !listed {
				t.Logf("NSAccessibility does not list %s", m.name)
			}
			if got[i][j] != m.enc || listed && protocol != m.enc {
				t.Errorf("%s: encoding %q, protocol %q, fallback %q", m.name, got[i][j], protocol, m.enc)
			}
		}
	}
	if len(overridden) > 0 {
		t.Errorf("AmbiPlatformAXTextField implements %v", overridden)
	}
}

func TestGUIAccessibilityCommonControls(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax controls", Width: 320, Height: 300, Hidden: true}, &recorder{})
	low, high := -0.25, 10.75
	nodes := []*platform.AXNode{
		{ID: "dialog", Role: "dialog", Modal: true, Description: "Edit the details", Checked: -1},
		{ID: "alert", Role: "alertdialog", Modal: true, Checked: -1},
		{ID: "mixed", Role: "checkbox", Checked: 2, Actions: []string{"toggle"}},
		{ID: "radios", Role: "radiogroup", Checked: -1},
		{ID: "name", Role: "textfield", Label: "Name", Required: true, Placeholder: "Ada Lovelace", Checked: -1,
			Actions: []string{"focus", "set_value"}},
		{ID: "toggle", Role: "button", Checked: 1, Actions: []string{"toggle"}},
		{ID: "quantity", Role: "spinbutton", Checked: -1, Value: "2.5", Min: &low, Max: &high,
			Actions: []string{"increment", "decrement"}},
		{ID: "city", Role: "combobox", Editable: true, Checked: -1, Actions: []string{"focus", "set_value"}},
	}
	for i, n := range nodes {
		n.X, n.Y, n.W, n.H = 10, float32(10+30*i), 260, 26
	}
	onMain(t, func() {
		w.SetAccessibility(&platform.AXNode{Role: "window", Children: nodes})
		elements := axArray(send(w.view, "accessibilityChildren"))
		if len(elements) != len(nodes) {
			t.Errorf("published %d controls, want %d", len(elements), len(nodes))
			return
		}
		want := [][2]string{
			{"AXGroup", "AXApplicationDialog"}, {"AXGroup", "AXApplicationAlertDialog"},
			{"AXCheckBox", ""}, {"AXRadioGroup", ""}, {"AXTextField", ""},
			{"AXCheckBox", "AXToggle"}, {"AXIncrementor", ""}, {"AXComboBox", ""},
		}
		for i, el := range elements {
			got := [2]string{goString(send(el, "accessibilityRole")), goString(send(el, "accessibilitySubrole"))}
			if got != want[i] {
				t.Errorf("%s role/subrole = %q, want %q", nodes[i].ID, got, want[i])
			}
		}
		for _, el := range elements[:2] {
			if !sendBool(el, "isAccessibilityModal") {
				t.Error("dialog is not modal")
			}
		}
		if got := goString(send(elements[0], "accessibilityHelp")); got != nodes[0].Description {
			t.Errorf("dialog help = %q", got)
		}
		if got := send(send(elements[2], "accessibilityValue"), "integerValue"); got != 2 {
			t.Errorf("mixed checkbox value = %d, want 2", got)
		}
		if got := send(send(elements[5], "accessibilityValue"), "integerValue"); got != 1 {
			t.Errorf("toggle button value = %d, want 1", got)
		}
		name := elements[4]
		if !sendBool(name, "isAccessibilityRequired") {
			t.Error("name is not required")
		}
		if got := goString(send(name, "accessibilityPlaceholderValue")); got != nodes[4].Placeholder {
			t.Errorf("name placeholder = %q", got)
		}
		for _, attribute := range []struct{ selector, want string }{
			{"accessibilityValue", "2.5"}, {"accessibilityMinValue", "-0.25"}, {"accessibilityMaxValue", "10.75"},
		} {
			number := send(elements[6], attribute.selector)
			if !sendBool(number, "isKindOfClass:", class("NSNumber")) {
				t.Errorf("quantity %s is not an NSNumber", attribute.selector)
			} else if got := goString(send(number, "stringValue")); got != attribute.want {
				t.Errorf("quantity %s = %q, want %q", attribute.selector, got, attribute.want)
			}
		}
	})
}

func TestGUIAccessibilityCollections(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi ax collections", Width: 320, Height: 240, Hidden: true}, &recorder{})
	closed, open := false, true
	second, third, five, six := 1, 2, 5, 6
	tree := platform.AXNode{ID: "tree", Role: "tree", Label: "Outline", W: 260, H: 160, Checked: -1, Count: &five}
	row := platform.AXNode{ID: "folder", Role: "treeitem", Label: "Folder", Y: 30, W: 260, H: 26, Checked: -1,
		Level: 2, Index: &second, Expanded: &closed, Selected: true}
	other := platform.AXNode{ID: "other", Role: "treeitem", Label: "Other", Y: 60, W: 260, H: 26, Checked: -1,
		Level: 2, Index: &third, Selected: true}
	menu := platform.AXNode{ID: "menu", Role: "button", Label: "Menu", Y: 175, W: 80, H: 26, Checked: -1,
		Expanded: &closed, Actions: []string{"press"}}
	publish := func() {
		outline, item, sibling, button := tree, row, other, menu
		outline.Children = []*platform.AXNode{&item, &sibling}
		publishAXNow(w, &platform.AXNode{Role: "window", Children: []*platform.AXNode{&outline, &button}})
	}
	onMain(t, func() {
		publish()
		top := axArray(send(w.view, "accessibilityChildren"))
		if len(top) != 2 {
			t.Errorf("published %d top-level elements, want 2", len(top))
			return
		}
		outline, button := top[0], top[1]
		rows := axArray(send(outline, "accessibilityChildren"))
		if len(rows) != 2 {
			t.Errorf("published %d outline rows, want 2", len(rows))
			return
		}
		item := rows[0]
		for _, attribute := range []struct {
			el             objc.ID
			selector, want string
		}{
			{outline, "accessibilityRole", "AXOutline"},
			{item, "accessibilityRole", "AXRow"},
			{item, "accessibilitySubrole", "AXOutlineRow"},
		} {
			if got := goString(send(attribute.el, attribute.selector)); got != attribute.want {
				t.Errorf("%s = %q, want %q", attribute.selector, got, attribute.want)
			}
		}
		check := func(level, index, count int, disclosed, expanded bool, selected []objc.ID) {
			t.Helper()
			for _, attribute := range []struct {
				el       objc.ID
				selector string
				want     int
			}{
				{item, "accessibilityDisclosureLevel", level},
				{item, "accessibilityIndex", index},
				{outline, "accessibilityRowCount", count},
			} {
				if got := int(send(attribute.el, attribute.selector)); got != attribute.want {
					t.Errorf("%s = %d, want %d", attribute.selector, got, attribute.want)
				}
			}
			if got := sendBool(item, "isAccessibilityDisclosed"); got != disclosed {
				t.Errorf("disclosed = %v, want %v", got, disclosed)
			}
			if got := sendBool(button, "isAccessibilityExpanded"); got != expanded {
				t.Errorf("menu expanded = %v, want %v", got, expanded)
			}
			if got := axArray(send(outline, "accessibilitySelectedChildren")); !slices.Equal(got, selected) {
				t.Errorf("selected children = %v, want %v", got, selected)
			}
		}
		check(1, 1, 5, false, false, rows)

		// Disturb the native values, then republish different nodes with
		// identical collection metadata. Any redundant setter overwrites
		// the corresponding sentinel, even though no element was replaced.
		send(item, "setAccessibilityDisclosureLevel:", int64(8))
		send(item, "setAccessibilityIndex:", int64(9))
		send(outline, "setAccessibilityRowCount:", int64(10))
		send(item, "setAccessibilityDisclosed:", true)
		send(button, "setAccessibilityExpanded:", true)
		row.Label = "Renamed folder"
		publish()
		check(8, 9, 10, true, true, rows)
		if got := goString(send(item, "accessibilityLabel")); got != row.Label {
			t.Errorf("republished label = %q, want %q", got, row.Label)
		}

		row.Level = 3
		publish()
		check(2, 9, 10, true, true, rows)

		row.Index = &third
		publish()
		check(2, 2, 10, true, true, rows)

		tree.Count, other.Selected = &six, false
		publish()
		check(2, 2, 6, true, true, rows[:1])

		send(item, "setAccessibilityDisclosed:", false)
		row.Expanded = &open
		publish()
		check(2, 2, 6, true, true, rows[:1])

		send(button, "setAccessibilityExpanded:", false)
		menu.Expanded = &open
		publish()
		check(2, 2, 6, true, true, rows[:1])

		published := axArray(send(w.view, "accessibilityChildren"))
		if !slices.Equal(published, top) || !slices.Equal(axArray(send(outline, "accessibilityChildren")), rows) {
			t.Error("collection elements were replaced")
		}
	})
}

func TestGUIGridViewAccessibility(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi gallery grid AX", Width: 320, Height: 240, Hidden: true}, rec)
	a := &platform.AXNode{ID: "photos/a", Role: "gridcell", GridView: true, Label: "Alpine lake", Index: new(0),
		X: 0, Y: 0, W: 100, H: 80, Selected: true, Focused: true, Actions: []string{"press", "focus"}}
	b := &platform.AXNode{ID: "photos/b", Role: "gridcell", GridView: true, Label: "Birch forest", Index: new(1),
		X: 100, Y: 0, W: 100, H: 80, Actions: []string{"press", "focus"}, Children: []*platform.AXNode{
			{ID: "photos/b/save", Role: "button", Label: "Save", Checked: -1, Actions: []string{"press"}},
		}}
	row := func(cells ...*platform.AXNode) *platform.AXNode {
		return &platform.AXNode{Role: "row", Children: cells}
	}
	publish := func(focused bool, rows ...*platform.AXNode) objc.ID {
		grid := &platform.AXNode{ID: "photos", Role: "grid", GridView: true, Multiselectable: true, Count: new(2000),
			Label: "Photos", Focused: focused, Actions: []string{"focus"}, Children: rows}
		w.SetAccessibility(&platform.AXNode{Role: "window", Children: []*platform.AXNode{grid}})
		return axArray(send(w.view, "accessibilityChildren"))[0]
	}
	onMain(t, func() {
		grid := publish(false, row(a, b))
		cells := axArray(send(grid, "accessibilityChildren"))
		if len(cells) != 2 || goString(send(grid, "accessibilityRole")) != "AXList" ||
			goString(send(grid, "accessibilitySubrole")) != "AXCollectionList" {
			t.Errorf("grid role %q/%q, children %v", goString(send(grid, "accessibilityRole")), goString(send(grid, "accessibilitySubrole")), cells)
			return
		}
		for i, cell := range cells {
			if goString(send(cell, "accessibilityRole")) != "AXGroup" || goString(send(cell, "accessibilitySubrole")) != "" ||
				goString(send(cell, "accessibilityLabel")) != []string{a.Label, b.Label}[i] ||
				int(send(cell, "accessibilityIndex")) != i || send(cell, "accessibilityParent") != grid {
				t.Errorf("cell %d role, label, parent or index mismatch", i)
			}
		}
		if !slices.Equal(axArray(send(grid, "accessibilitySelectedChildren")), cells[:1]) ||
			!sendBool(cells[0], "isAccessibilitySelected") || !sendBool(cells[0], "isAccessibilityFocused") ||
			w.ax.focusKey.id != a.ID || !sendBool(cells[1], "accessibilityPerformPress") {
			t.Error("initial selected/focused cell or default action mismatch")
		}
	})
	onMain(t, func() {})
	rec.get(func() {
		if !slices.Contains(rec.axActions, b.ID+":press") {
			t.Errorf("gridcell AXPress delivered %v", rec.axActions)
		}
		rec.axActions = nil
	})
	onMain(t, func() {
		grid := w.ax.nodes[axKey{id: "photos"}].el
		cells := axArray(send(grid, "accessibilityChildren"))
		save := axArray(send(cells[1], "accessibilityChildren"))
		if len(save) != 1 || goString(send(save[0], "accessibilityTitle")) != "Save" {
			t.Errorf("nested cell controls %v", save)
		}
		// Resize to one column. Move selection and focus independently of
		// the displaced items' native identities.
		nextA, nextB := *a, *b
		nextA.Selected, nextA.Focused = false, false
		nextB.Selected, nextB.Focused, nextB.X, nextB.Y = true, true, 0, 80
		publish(false, row(&nextA), row(&nextB))
		if !slices.Equal(axArray(send(grid, "accessibilityChildren")), cells) ||
			!slices.Equal(axArray(send(grid, "accessibilitySelectedChildren")), cells[1:]) ||
			w.ax.focusKey.id != b.ID || sendBool(cells[0], "isAccessibilityFocused") || !sendBool(cells[1], "isAccessibilityFocused") {
			t.Error("resized grid lost cell identities, selection or focus")
		}
		// Queue a press on cell B and scroll it out before the queue drains;
		// deferred TOCTOU revalidation must discard the stale action.
		if !sendBool(cells[1], "accessibilityPerformPress") {
			t.Error("cell B press rejected before scroll-out")
		}
		// The focused model item was scrolled out of the published range.
		publish(true, row(&nextA))
		if !slices.Equal(axArray(send(grid, "accessibilityChildren")), cells[:1]) ||
			len(axArray(send(grid, "accessibilitySelectedChildren"))) != 0 || w.ax.focusKey.id != "photos" {
			t.Error("scrolled-out cell retained native selection or focus")
		}
	})
	onMain(t, func() {})
	rec.get(func() {
		if len(rec.axActions) != 0 {
			t.Errorf("stale scrolled-out gridcell AXPress delivered %v", rec.axActions)
		}
	})
}

func TestGUIAccessibilityMenuItemKinds(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi menu AX", Width: 320, Height: 240, Hidden: true}, &recorder{})
	plain := &platform.AXNode{ID: "m/plain", Role: "menuitem", Label: "Plain", Checked: -1, Actions: []string{"press"}}
	boxOff := &platform.AXNode{ID: "m/box-off", Role: "menuitemcheckbox", Label: "Wrap", Checked: 0, Actions: []string{"press", "toggle"}}
	boxOn := &platform.AXNode{ID: "m/box-on", Role: "menuitemcheckbox", Label: "Numbers", Checked: 1, Actions: []string{"press", "toggle"}}
	radioOff := &platform.AXNode{ID: "m/g/a", Role: "menuitemradio", Label: "All", Checked: 0, Index: new(0), Actions: []string{"press", "toggle"}}
	radioOn := &platform.AXNode{ID: "m/g/b", Role: "menuitemradio", Label: "Active", Checked: 1, Index: new(1), Actions: []string{"press", "toggle"}}
	group := &platform.AXNode{ID: "m/g", Role: "group", Checked: -1, Count: new(2), Children: []*platform.AXNode{radioOff, radioOn}}
	menu := &platform.AXNode{ID: "m", Role: "menu", Checked: -1, Children: []*platform.AXNode{plain, boxOff, boxOn, group}}
	onMain(t, func() {
		publishAXNow(w, &platform.AXNode{Role: "window", Children: []*platform.AXNode{menu}})
		menuEl := w.ax.nodes[axKey{id: "m"}].el
		if got := goString(send(menuEl, "accessibilityRole")); got != "AXMenu" {
			t.Errorf("menu role = %q, want AXMenu", got)
		}
		groupEl := w.ax.nodes[axKey{id: "m/g"}].el
		if got := goString(send(groupEl, "accessibilityRole")); got != "AXGroup" {
			t.Errorf("group role = %q, want AXGroup", got)
		}
		// Group node and menu items must not get AXRowCount from Count.
		send(groupEl, "setAccessibilityRowCount:", int64(99))
		group2 := *group
		group2.Count = new(3)
		menu2 := *menu
		menu2.Children = []*platform.AXNode{plain, boxOff, boxOn, &group2}
		publishAXNow(w, &platform.AXNode{Role: "window", Children: []*platform.AXNode{&menu2}})
		if got := int(send(groupEl, "accessibilityRowCount")); got != 99 {
			t.Errorf("group received setAccessibilityRowCount: %d (sentinel 99 overwritten)", got)
		}

		for _, tc := range []struct {
			id      string
			wantVal *int64
			wantIdx int
		}{
			{"m/plain", nil, 0},
			{"m/box-off", new(int64(0)), 0},
			{"m/box-on", new(int64(1)), 0},
			{"m/g/a", new(int64(0)), 0},
			{"m/g/b", new(int64(1)), 1},
		} {
			el := w.ax.nodes[axKey{id: tc.id}].el
			if got := goString(send(el, "accessibilityRole")); got != "AXMenuItem" {
				t.Errorf("%s role = %q, want AXMenuItem", tc.id, got)
			}
			val := send(el, "accessibilityValue")
			if tc.wantVal == nil {
				if val != 0 {
					t.Errorf("%s unexpected AXValue %#x", tc.id, val)
				}
			} else if val == 0 || int64(send(val, "integerValue")) != *tc.wantVal {
				t.Errorf("%s AXValue = %#x, want %d", tc.id, val, *tc.wantVal)
			}
			if got := int(send(el, "accessibilityIndex")); got != tc.wantIdx {
				t.Errorf("%s AXIndex = %d, want %d", tc.id, got, tc.wantIdx)
			}
		}
	})
}

func TestGUIAccessibilitySectionHeaders(t *testing.T) {
	requireGUI(t)
	w := openWindow(t, platform.WindowOptions{Title: "ambi section headers AX", Width: 320, Height: 240, Hidden: true}, &recorder{})
	formSec := &platform.AXNode{ID: "form/sec", Role: "heading", Label: "Profile", Checked: -1}
	h1 := &platform.AXNode{ID: "list/h1", Role: "heading", Label: "Group A", Checked: -1}
	r1 := &platform.AXNode{ID: "list/r1", Role: "row", Label: "Alpha", Index: new(0), Selected: true, Checked: -1, Actions: []string{"press"}}
	h2 := &platform.AXNode{ID: "list/h2", Role: "heading", Label: "Group B", Checked: -1}
	r2 := &platform.AXNode{ID: "list/r2", Role: "row", Label: "Beta", Index: new(1), Checked: -1, Actions: []string{"press"}}
	list := &platform.AXNode{ID: "list", Role: "list", Count: new(2), Checked: -1, Children: []*platform.AXNode{h1, r1, h2, r2}}
	onMain(t, func() {
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{formSec, list}})

		secEl := w.ax.nodes[axKey{id: "form/sec"}].el
		if got := goString(send(secEl, "accessibilityRole")); got != "AXHeading" {
			t.Errorf("form/sec role = %q, want AXHeading", got)
		}
		if got := goString(send(secEl, "accessibilityTitle")); got != "Profile" {
			t.Errorf("form/sec label = %q, want Profile", got)
		}
		if send(secEl, "isAccessibilitySelected")&1 != 0 {
			t.Error("form/sec reported selected")
		}

		h1El := w.ax.nodes[axKey{id: "list/h1"}].el
		h2El := w.ax.nodes[axKey{id: "list/h2"}].el
		r1El := w.ax.nodes[axKey{id: "list/r1"}].el
		r2El := w.ax.nodes[axKey{id: "list/r2"}].el
		listEl := w.ax.nodes[axKey{id: "list"}].el

		// Sentinel confirms heading rows never get AXIndex overwritten by Count/Index updates.
		send(h1El, "setAccessibilityIndex:", int64(99))
		list2 := *list
		list2.Children = []*platform.AXNode{h1, r1, h2, r2}
		publishAXNow(w, &platform.AXNode{Role: "window", Checked: -1, Children: []*platform.AXNode{formSec, &list2}})
		if got := int(send(h1El, "accessibilityIndex")); got != 99 {
			t.Errorf("list/h1 AXIndex = %d, sentinel 99 overwritten", got)
		}

		for id, el := range map[string]objc.ID{"list/h1": h1El, "list/h2": h2El} {
			if got := goString(send(el, "accessibilityRole")); got != "AXHeading" {
				t.Errorf("%s role = %q, want AXHeading", id, got)
			}
			if send(el, "isAccessibilitySelected")&1 != 0 {
				t.Errorf("%s reported selected", id)
			}
		}
		if got := goString(send(listEl, "accessibilityRole")); got != "AXList" {
			t.Errorf("list role = %q, want AXList", got)
		}
		if got := int(send(listEl, "accessibilityRowCount")); got != 2 {
			t.Errorf("list AXRowCount = %d, want 2", got)
		}
		if got := axArray(send(listEl, "accessibilitySelectedChildren")); len(got) != 1 || got[0] != r1El {
			t.Errorf("list AXSelectedChildren = %v, want [%#x]", got, r1El)
		}
		for _, tc := range []struct {
			id      string
			el      objc.ID
			wantIdx int
			wantSel bool
		}{
			{"list/r1", r1El, 0, true},
			{"list/r2", r2El, 1, false},
		} {
			if got := goString(send(tc.el, "accessibilityRole")); got != "AXRow" {
				t.Errorf("%s role = %q, want AXRow", tc.id, got)
			}
			if got := int(send(tc.el, "accessibilityIndex")); got != tc.wantIdx {
				t.Errorf("%s AXIndex = %d, want %d", tc.id, got, tc.wantIdx)
			}
			if got := send(tc.el, "isAccessibilitySelected")&1 != 0; got != tc.wantSel {
				t.Errorf("%s AXSelected = %v, want %v", tc.id, got, tc.wantSel)
			}
		}
	})
}

func TestGUIAccessibilityDisclosure(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi disclosure AX", Width: 320, Height: 240, Hidden: true}, rec)

	makeTree := func(expanded bool) *platform.AXNode {
		children := []*platform.AXNode{
			{
				ID: "details/title", Role: "button", Label: "More details",
				Expanded: new(expanded), Checked: -1,
				X: 16, Y: 16, W: 240, H: 32,
				Actions: []string{"focus", "press", "expand", "collapse"},
			},
			{
				ID: "disabled/title", Role: "button", Label: "Disabled details",
				Expanded: new(false), Disabled: true, Checked: -1,
				X: 16, Y: 60, W: 240, H: 32,
			},
		}
		if expanded {
			children = append(children[:1],
				&platform.AXNode{
					ID: "details/content/note", Role: "text",
					Label:   "Collapsible section content appears when expanded.",
					Checked: -1, X: 16, Y: 52, W: 240, H: 20,
				},
				children[1],
			)
		}
		return &platform.AXNode{Role: "window", Checked: -1, Children: children}
	}

	onMain(t, func() {
		publishAXNow(w, makeTree(false))
		titleEl := w.ax.nodes[axKey{id: "details/title"}].el
		disabledEl := w.ax.nodes[axKey{id: "disabled/title"}].el

		if got := goString(send(titleEl, "accessibilityRole")); got != "AXButton" {
			t.Errorf("title role = %q, want AXButton", got)
		}
		if got := goString(send(titleEl, "accessibilityTitle")); got != "More details" {
			t.Errorf("title label = %q, want More details", got)
		}
		if !sendBool(titleEl, "isAccessibilityEnabled") {
			t.Error("title isAccessibilityEnabled = false, want true")
		}
		if sendBool(titleEl, "isAccessibilityExpanded") {
			t.Error("collapsed title isAccessibilityExpanded = true, want false")
		}
		if sendBool(disabledEl, "isAccessibilityEnabled") {
			t.Error("disabled title isAccessibilityEnabled = true, want false")
		}
		if sendBool(disabledEl, "isAccessibilityExpanded") {
			t.Error("disabled collapsed title isAccessibilityExpanded = true, want false")
		}
		if !sendBool(titleEl, "accessibilityPerformPress") {
			t.Error("title accessibilityPerformPress returned false")
		}
	})

	onMain(t, func() {}) // drain the posted AX actions
	rec.get(func() {
		if !slices.Equal(rec.axActions, []string{"details/title:press"}) {
			t.Errorf("posted actions after press = %v, want [details/title:press]", rec.axActions)
		}
	})

	onMain(t, func() {
		publishAXNow(w, makeTree(true))
		titleEl := w.ax.nodes[axKey{id: "details/title"}].el
		if !sendBool(titleEl, "isAccessibilityExpanded") {
			t.Error("expanded title isAccessibilityExpanded = false, want true")
		}
		noteInfo := w.ax.nodes[axKey{id: "details/content/note"}]
		if noteInfo == nil || !slices.Contains(axArray(send(w.view, "accessibilityChildren")), noteInfo.el) {
			t.Errorf("expanded content node missing from view accessibilityChildren: %+v", noteInfo)
		}

		publishAXNow(w, makeTree(false))
		titleEl = w.ax.nodes[axKey{id: "details/title"}].el
		if sendBool(titleEl, "isAccessibilityExpanded") {
			t.Error("recollapsed title isAccessibilityExpanded = true, want false")
		}
		if noteInfo := w.ax.nodes[axKey{id: "details/content/note"}]; noteInfo != nil {
			t.Errorf("recollapsed content node remained in ax nodes: %+v", noteInfo)
		}
		for _, child := range axArray(send(w.view, "accessibilityChildren")) {
			if got := goString(send(child, "accessibilityValue")); got == "Collapsible section content appears when expanded." {
				t.Error("recollapsed content remained in view accessibilityChildren")
			}
		}
	})
}

func TestGUIAccessibilityPopover(t *testing.T) {
	requireGUI(t)
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{Title: "ambi popover AX", Width: 360, Height: 260, Hidden: true}, rec)

	makeTree := func(open, textOnly, focusPop, focusTrig bool) *platform.AXNode {
		children := []*platform.AXNode{
			{
				ID: "pop-trigger", Role: "button", Label: "Quick filter",
				Focused: focusTrig, Checked: -1,
				X: 16, Y: 16, W: 140, H: 32,
				Actions: []string{"focus", "press"},
			},
		}
		if open {
			pop := &platform.AXNode{
				ID: "pop", Role: "dialog", Modal: false, Label: "Filter options",
				Checked: -1, X: 16, Y: 54, W: 220, H: 96,
			}
			if textOnly {
				pop.Actions = []string{"focus"}
				pop.Children = []*platform.AXNode{
					{
						ID: "pop/note", Role: "text", Label: "Read-only summary",
						Checked: -1, X: 28, Y: 66, W: 196, H: 22,
					},
				}
			} else {
				pop.Children = []*platform.AXNode{
					{
						ID: "pop/enabled", Role: "checkbox", Label: "Only active",
						Focused: focusPop, Checked: 0,
						X: 28, Y: 66, W: 180, H: 24,
						Actions: []string{"focus", "toggle"},
					},
					{
						ID: "pop/keyword", Role: "textfield", Label: "Keyword",
						Checked: -1, X: 28, Y: 96, W: 180, H: 28,
						Actions: []string{"focus", "set_value"},
					},
				}
			}
			children = append(children, pop)
		}
		return &platform.AXNode{Role: "window", Checked: -1, Children: children}
	}

	onMain(t, func() {
		publishAXNow(w, makeTree(false, false, false, false))
		if info := w.ax.nodes[axKey{id: "pop"}]; info != nil {
			mainFatalf("closed popover unexpectedly in ax nodes: %+v", info)
		}
		publishAXNow(w, makeTree(true, false, true, false))
		popInfo := w.ax.nodes[axKey{id: "pop"}]
		if popInfo == nil {
			mainFail("open popover missing from ax nodes")
		}
		if got := goString(send(popInfo.el, "accessibilityRole")); got != "AXGroup" {
			t.Errorf("popover role = %q, want AXGroup", got)
		}
		if got := goString(send(popInfo.el, "accessibilitySubrole")); got != "AXApplicationDialog" {
			t.Errorf("popover subrole = %q, want AXApplicationDialog", got)
		}
		if got := goString(send(popInfo.el, "accessibilityTitle")); got != "Filter options" {
			t.Errorf("popover label = %q, want Filter options", got)
		}
		if sendBool(popInfo.el, "isAccessibilityModal") {
			t.Error("non-modal popover isAccessibilityModal = true, want false")
		}
		enabledEl := w.ax.nodes[axKey{id: "pop/enabled"}].el
		keywordEl := w.ax.nodes[axKey{id: "pop/keyword"}].el
		if got := goString(send(enabledEl, "accessibilityRole")); got != "AXCheckBox" {
			t.Errorf("enabled role = %q, want AXCheckBox", got)
		}
		if got := goString(send(keywordEl, "accessibilityRole")); got != "AXTextField" {
			t.Errorf("keyword role = %q, want AXTextField", got)
		}
		if !sendBool(enabledEl, "isAccessibilityFocused") {
			t.Error("FocusOnOpen target pop/enabled is not focused")
		}
		if !sendBool(enabledEl, "accessibilityPerformPress") {
			t.Error("pop/enabled accessibilityPerformPress returned false")
		}
	})

	onMain(t, func() {}) // drain posted actions
	rec.get(func() {
		if !slices.Equal(rec.axActions, []string{"pop/enabled:toggle"}) {
			t.Errorf("posted actions = %v, want [pop/enabled:toggle]", rec.axActions)
		}
	})

	onMain(t, func() {
		// Text-only variant: non-modal dialog itself takes focus.
		publishAXNow(w, makeTree(true, true, false, false))
		popEl := w.ax.nodes[axKey{id: "pop"}].el
		if sendBool(popEl, "isAccessibilityModal") {
			t.Error("text-only popover isAccessibilityModal = true, want false")
		}
		if got := goString(send(popEl, "accessibilitySubrole")); got != "AXApplicationDialog" {
			t.Errorf("text-only subrole = %q, want AXApplicationDialog", got)
		}

		// Dismiss popover and return focus to trigger button.
		publishAXNow(w, makeTree(false, false, false, true))
		if info := w.ax.nodes[axKey{id: "pop"}]; info != nil {
			t.Errorf("dismissed popover remained in ax nodes: %+v", info)
		}
		if info := w.ax.nodes[axKey{id: "pop/enabled"}]; info != nil {
			t.Errorf("dismissed popover child remained in ax nodes: %+v", info)
		}
		trigEl := w.ax.nodes[axKey{id: "pop-trigger"}].el
		if !sendBool(trigEl, "isAccessibilityFocused") {
			t.Error("trigger button did not regain focus after popover dismiss")
		}
	})
}
