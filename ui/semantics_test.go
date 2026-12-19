package ui

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

// semRows is a column of row views; rows[i] shows label(i).
func semRows(n int, label func(i int) string) (*viewFunc, []*viewFunc) {
	rows := make([]*viewFunc, n)
	for i := range rows {
		rows[i] = newView(func(cx *Cx) Element {
			return Div().ID(fmt.Sprint("r", i)).Row().Child(Text(label(i))).Child(Button("b", "x"))
		})
	}
	root := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column()
		for _, r := range rows {
			col.Child(Embed(r))
		}
		return Div().Column().Child(col)
	})
	return root, rows
}

// toAX is the reference accessibility conversion of a semantic tree.
func toAX(n *SemNode) *platform.AXNode {
	if n == nil {
		return nil
	}
	ax := &platform.AXNode{
		ID: n.ID, Role: n.Role, Label: n.Label, Value: n.Value, ValueText: n.ValueText, Min: n.Min, Max: n.Max,
		Invalid: n.Invalid, Orientation: n.Orientation, Live: effectiveLive(n.Role, n.Live), LiveAtomic: n.LiveAtomic,
		X: n.Bounds[0], Y: n.Bounds[1], W: n.Bounds[2], H: n.Bounds[3],
		Checked: -1, Disabled: n.Disabled, Busy: n.Busy, Focused: n.Focused, Selected: n.Selected, Secure: n.Secure,
		Expanded: n.Expanded, Level: n.Level, Index: n.Index, Count: n.Count,
		RowCount: n.RowCount, ColumnCount: n.ColumnCount, RowIndex: n.RowIndex, ColumnIndex: n.ColumnIndex,
		Multiselectable: n.Multiselectable,
	}
	if n.Checked != nil {
		ax.Checked = 0
		if *n.Checked {
			ax.Checked = 1
		}
	}
	for _, a := range n.Actions {
		switch a {
		case "activate":
			ax.Actions = append(ax.Actions, "press")
		case "focus", "toggle", "set_value", "select", "deselect":
			ax.Actions = append(ax.Actions, a)
		}
	}
	if (n.Min != nil || n.Max != nil) && n.Role != string(RoleProgressBar) && slices.Contains(n.Actions, "set_value") {
		ax.Actions = append(ax.Actions, "increment", "decrement")
	}
	for _, c := range n.Children {
		ax.Children = append(ax.Children, toAX(c))
	}
	return ax
}

// checkSemantics compares the entry e of f's semantic tree with a build that
// reads and keeps no outputs, and its accessibility tree, if any, with the
// reference conversion.
func checkSemantics(t *testing.T, f *frame, focus string, e semEntry) {
	t.Helper()
	want := (&semBuilder{uncached: true}).build(f, focus)
	if !reflect.DeepEqual(e.n, want.n) {
		got, _ := json.Marshal(e.n)
		exp, _ := json.Marshal(want.n)
		t.Errorf("focus %q: tree\n%s\nwant\n%s", focus, got, exp)
	}
	if e.sem != want.sem || e.ax != want.ax {
		t.Errorf("focus %q: hashes %x %x, want %x %x", focus, e.sem, e.ax, want.sem, want.ax)
	}
	if e.p != nil && !reflect.DeepEqual(e.p, toAX(e.n)) {
		got, _ := json.Marshal(e.p)
		exp, _ := json.Marshal(toAX(e.n))
		t.Errorf("focus %q: accessibility tree\n%s\nwant\n%s", focus, got, exp)
	}
}

// presentedEntry returns the entry of f's semantic tree.
func presentedEntry(f *frame) semEntry {
	return semEntry{n: f.sem, p: f.ax, sem: f.semHash, ax: f.axHash}
}

func TestSemanticsShareUnchangedSubtrees(t *testing.T) {
	tick := 0
	root, rows := semRows(20, func(i int) string {
		if i == 5 {
			return fmt.Sprint("tick ", tick)
		}
		return fmt.Sprint("row ", i)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 900})
	defer h.Close()
	noErrors(t, h)
	var old *frame
	var oldSem []byte
	h.do(func() {
		old = h.w.presented
		oldSem, _ = json.Marshal(old.sem)
	})
	update(h, rows[5], func() { tick++ })
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		checkSemantics(t, f, h.w.focus, presentedEntry(f))
		if f.semHash == old.semHash {
			t.Error("semantic hash did not change")
		}
		was, now := old.sem.Find("col").Children, f.sem.Find("col").Children
		for i := range now {
			if (now[i] == was[i]) != (i != 5) {
				t.Errorf("row %d shared %v", i, now[i] == was[i])
			}
		}
	})
	if got, _ := json.Marshal(old.sem); string(got) != string(oldSem) {
		t.Error("old semantics were mutated")
	}
}

func TestSemanticCellLabelBoundaries(t *testing.T) {
	body := "Pending"
	mode := LiveRegion(0)
	v := newView(func(*Cx) Element {
		return Div().ID("cell").Role(RoleCell).Column().Child(
			Text("Order").ID("name"),
			Div().Live(LivePolite).Child(Text("status")), // anonymous, no live host
			Div().Role(RoleParagraph).Live(LivePolite).Child(
				Div().Child(Text(body).ID("body")),
				Button("details", "Details"),
			),
			Div().ID("region").Live(mode).Child(Div().ID("inner").Child(Text("New").ID("text"))),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 240, verifyIncremental: true})
	defer h.Close()
	check := func(label string, independent bool) {
		t.Helper()
		noErrors(t, h)
		cell := h.Find("cell")
		if cell == nil || cell.Label != label || h.Find("cell/name") != nil {
			t.Fatalf("cell = %+v, want label %q without duplicate text", cell, label)
		}
		if len(cell.Children) != 2 || cell.Children[0].Role != "paragraph" || cell.Children[0].Live != "polite" {
			t.Fatalf("cell children = %+v", cell.Children)
		}
		p := cell.Children[0]
		if len(p.Children) != 2 || p.Children[0].Label != body || p.Children[1].Label != "Details" || len(p.Children[1].Children) != 0 {
			t.Fatalf("paragraph children = %+v", p.Children)
		}
		if text := h.Find("cell/region/inner/text"); (text != nil) != independent {
			t.Fatalf("region text = %+v, want independent = %t", text, independent)
		}
		ax := findAX(presentAX(t, h), "cell")
		if ax == nil || ax.Label != label || len(ax.Children) != 2 || ax.Children[0].Live != "polite" ||
			len(ax.Children[0].Children) != 2 || ax.Children[0].Children[0].Label != body {
			t.Fatalf("AX cell = %+v", ax)
		}
	}
	check("Order status New", false)
	update(h, v, func() { body, mode = "Done", LiveAssertive })
	check("Order status", true)
	update(h, v, func() { mode = 0 })
	check("Order status New", false)
}

func TestSemanticDocumentAndImplicitLiveLabels(t *testing.T) {
	roles := []Role{RoleDocument, RoleArticle, RoleParagraph, RoleBlockquote, RoleList, RoleListItem, RoleCode, RoleStatus, RoleAlert}
	h := headless(t, newView(func(*Cx) Element {
		cell := Div().ID("cell").Role(RoleCell).Column().Child(Text("Label"))
		for _, role := range roles {
			cell.Child(Div().Role(role).Child(Text("Body")))
		}
		return cell
	}))
	cell := h.Find("cell")
	if cell == nil || cell.Label != "Label" || len(cell.Children) != len(roles) {
		t.Fatalf("cell = %+v", cell)
	}
	for i, c := range cell.Children {
		if c.Role != string(roles[i]) || len(c.Children) != 1 || c.Children[0].Label != "Body" {
			t.Errorf("lost independent body in %s: %+v", roles[i], c)
		}
	}
}

func TestSemanticSpinButtonReadOnlyActions(t *testing.T) {
	readOnly := false
	v := newView(func(*Cx) Element {
		return Column(
			NumberField("number", 12.5).Locale(Locale{RegionalFormat: "de-DE"}).ReadOnly(readOnly),
			DateField("date", DateOf(2024, 5, 10)).ReadOnly(readOnly),
		)
	})
	h := headless(t, v)
	for _, ro := range []bool{false, true} {
		update(h, v, func() { readOnly = ro })
		ax := presentAX(t, h)
		for _, id := range []string{"number", "date/year"} {
			sn, an := h.Find(id), findAX(ax, id)
			if sn == nil || sn.ReadOnly != ro || an == nil || an.Role != string(RoleSpinButton) {
				t.Fatalf("%s: semantics = %+v, AX = %+v", id, sn, an)
			}
			for _, action := range []string{"set_value", "increment", "decrement"} {
				if slices.Contains(an.Actions, action) == ro {
					t.Errorf("%s: readOnly=%t, actions = %v", id, ro, an.Actions)
				}
			}
		}
	}
	noErrors(t, h)
}

// Moving focus rebuilds the elements it leaves and enters, which renews their
// outputs; a build over shared nodes must still mark the focus.
func TestSemanticsFocusOnSharedNodes(t *testing.T) {
	root, _ := semRows(10, func(i int) string { return fmt.Sprint("row ", i) })
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 600})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		outs := map[*node]*semOut{}
		for _, n := range frameNodes(f) {
			outs[n] = n.sem
		}
		if f.sem.Find("col/r3/b") == nil {
			t.Error("no col/r3/b")
			return
		}
		for _, focus := range []string{"col/r3/b", "col/r3", "col/r7/b", "", "missing"} {
			var s semBuilder
			e := s.build(f, focus)
			checkSemantics(t, f, focus, e)
			if n := e.n.Find(focus); focus != "" && n != nil && !n.Focused {
				t.Errorf("%q not focused", focus)
			}
		}
		for _, n := range frameNodes(f) {
			if n.sem != outs[n] {
				t.Errorf("presented node %q output changed", n.id)
			}
		}
	})
}

// An anonymous node shares the output of its only child with semantic nodes,
// also when the focus path leaves it through a child without any.
func TestSemanticsAnonymousSharesOnlyChild(t *testing.T) {
	root := newView(func(cx *Cx) Element {
		col := Div().ID("col").Column()
		for i := range 6 {
			col.Child(Div().Column().
				Child(Div().ID(fmt.Sprint("r", i)).Row().Child(Text(fmt.Sprint("row ", i))).Child(Button("b", "x"))).
				Child(Button(fmt.Sprint("h", i), "hidden").Opacity(0)))
		}
		return Div().Column().Child(col)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 600})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		f := h.w.presented
		row := f.byID.get("col/r3")
		if row == nil || f.byID.get("col/h3") == nil {
			t.Error("missing nodes")
			return
		}
		if wrap := f.parent(row); wrap.sem != row.sem {
			t.Error("the wrapper does not share its row's output")
		}
		for _, focus := range []string{"col/h3", "col/r3/b", "col/r3", ""} {
			for range 2 {
				var s semBuilder
				checkSemantics(t, f, focus, s.build(f, focus))
			}
		}
	})
}

// axWindow records the accessibility trees it is given; off reports a
// platform without an accessibility bridge.
type axWindow struct {
	fakeWindow
	off   bool
	trees []*platform.AXNode
}

func (p *axWindow) PublishesAccessibility() bool           { return !p.off }
func (p *axWindow) SetAccessibility(root *platform.AXNode) { p.trees = append(p.trees, root) }

// axRows runs semRows(20) with p attached: all changes every row and
// returns the presented frame, tick changes row 5.
func axRows(t *testing.T, p *axWindow, test func(w *windowRuntime, all, tick func() *frame)) {
	epoch, ticks := 0, 0
	root, rows := semRows(20, func(i int) string {
		if i == 5 {
			return fmt.Sprint("tick ", ticks)
		}
		return fmt.Sprint("row ", i, " ", epoch)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 900})
	defer h.Close()
	noErrors(t, h)
	h.do(func() {
		w := h.w
		w.plat, w.surface = p, &countingSurface{}
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		produce := func(views ...*viewFunc) *frame {
			for _, v := range views {
				w.invalidate(v)
			}
			w.produceFrame(true)
			return w.presented
		}
		test(w, func() *frame { epoch++; return produce(rows...) }, func() *frame { ticks++; return produce(rows[5]) })
	})
}

// A window that publishes accessibility gets each changed tree, made with the
// semantic tree: unchanged rows keep their accessibility nodes.
func TestAccessibilitySharesUnchangedSubtrees(t *testing.T) {
	p := &axWindow{}
	axRows(t, p, func(w *windowRuntime, all, tick func() *frame) {
		a := all()
		b := tick()
		if len(p.trees) != 2 || p.trees[0] != a.ax || p.trees[1] != b.ax {
			t.Fatalf("published %d trees, want the 2 frames'", len(p.trees))
		}
		checkSemantics(t, a, w.focus, presentedEntry(a))
		checkSemantics(t, b, w.focus, presentedEntry(b))
		col := func(f *frame) []*platform.AXNode { return f.ax.Children[0].Children }
		was, now := col(a), col(b)
		if len(now) != 20 || len(was) != 20 {
			t.Fatalf("rows %d %d", len(was), len(now))
		}
		for i := range now {
			if (now[i] == was[i]) != (i != 5) {
				t.Errorf("row %d shared %v", i, now[i] == was[i])
			}
		}
		if c := tick(); len(p.trees) != 3 || c.ax == b.ax {
			t.Errorf("published %d trees after a change", len(p.trees))
		}
		before := len(p.trees)
		w.invalidate(w.root) // same content
		w.produceFrame(true)
		if len(p.trees) != before {
			t.Error("an unchanged tree was published")
		}
	})
}

// A bridge attached after the first frame gets a tree with the next frame,
// even one that only changes a color: the presented frame has no tree to
// share, so the frame is built instead of painted again.
func TestAccessibilityAttachedLater(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().Padding(10).Child(Div().ID("box").Size(80).Background(RGB(0x112233)).
			HoverStyle(func(s *Style) { s.Background(RGB(0x445566)) }))
	})
	h := headless(t, v)
	p := &axWindow{}
	pos, err := h.center("box")
	if err != nil {
		t.Fatal(err)
	}
	h.do(func() { h.w.plat, h.w.surface = p, &countingSurface{} })
	h.do(func() { h.w.pointer(pe(pMove, pos)) })
	var ax *platform.AXNode
	var hovered bool
	h.do(func() {
		w := h.w
		st := w.states["box"]
		ax, hovered = w.presented.ax, st != nil && st.hovered
		w.plat, w.surface, w.needsFrame = nil, nil, false
	})
	if !hovered {
		t.Fatal("box not hovered")
	}
	if ax == nil || len(p.trees) != 1 || p.trees[0] != ax {
		t.Errorf("published %d trees, frame tree %v", len(p.trees), ax != nil)
	}
	noErrors(t, h)
}

// A window without an accessibility bridge gets no tree, and none is built.
func TestAccessibilityOffBuildsNothing(t *testing.T) {
	p := &axWindow{off: true}
	axRows(t, p, func(w *windowRuntime, all, tick func() *frame) {
		for _, f := range []*frame{all(), tick()} {
			if f.ax != nil {
				t.Error("frame has an accessibility tree")
			}
			for _, n := range frameNodes(f) {
				if n.sem != nil && n.sem.ax {
					t.Errorf("node %q has accessibility nodes", n.id)
				}
			}
		}
		if len(p.trees) != 0 {
			t.Errorf("published %d trees", len(p.trees))
		}
	})
}

func TestAccessibilityPublicationChanges(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return Button("button", "Hello") }))
	h.do(func() {
		w := h.w
		p := &axWindow{off: true}
		w.plat = p
		defer func() { w.plat = nil }()
		handler := (*platformHandler)(w)
		change := func(enabled bool) {
			p.off = !enabled
			handler.AccessibilityPublicationChanged()
		}
		frame := func() { handler.Frame(platform.FrameInfo{}) }
		checkOff := func(published int) {
			t.Helper()
			if w.presented.ax != nil || len(p.trees) != published {
				t.Errorf("disabled bridge: got AX %v and %d publications", w.presented.ax != nil, len(p.trees))
			}
			for _, n := range frameNodes(w.presented) {
				if n.sem != nil && n.sem.ax {
					t.Errorf("disabled bridge: node %q has AX output", n.id)
				}
			}
		}
		if w.needsFrame {
			t.Error("expected the window to be idle")
		}
		change(true)
		frame()
		if len(p.trees) != 1 || w.presented.ax == nil || w.republishAX {
			t.Errorf("idle activation published %d trees", len(p.trees))
		}
		previous := w.presented
		change(false)
		change(true)
		frame()
		if len(p.trees) != 2 || w.presented.axHash != previous.axHash || w.republishAX {
			t.Errorf("same-frame reactivation published %d trees, hash changed=%v", len(p.trees), w.presented.axHash != previous.axHash)
		}
		w.markDirty()
		frame()
		if len(p.trees) != 2 {
			t.Errorf("an unchanged frame published another tree: %d", len(p.trees))
		}
		change(false)
		frame()
		checkOff(2)
		w.markDirty()
		frame()
		checkOff(2)
		if previous.ax == nil {
			t.Error("a gate transition changed the previous frame")
		}
	})
	noErrors(t, h)
}

func TestAccessibilitySynchronousOnDemandActivation(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return Button("button", "Activate") }))
	h.do(func() {
		w := h.w
		p := &axWindow{off: true}
		w.plat = p
		defer func() { w.plat = nil }()
		handler := (*platformHandler)(w)

		// While unpublished, idle and dirty frames avoid allocating any AX nodes.
		w.markDirty()
		handler.Frame(platform.FrameInfo{})
		if len(p.trees) != 0 || w.presented == nil || w.presented.ax != nil {
			t.Fatalf("expected no AX output before activation: trees=%d ax=%v", len(p.trees), w.presented.ax)
		}

		// Mirror Darwin first client query: flip publication on, notify handler, and run synchronous Frame.
		p.off = false
		handler.AccessibilityPublicationChanged()
		if !w.needsFrame || !w.republishAX {
			t.Fatalf("expected dirty/republishAX after AccessibilityPublicationChanged: needsFrame=%v republishAX=%v",
				w.needsFrame, w.republishAX)
		}
		handler.Frame(platform.FrameInfo{})
		if len(p.trees) != 1 || w.presented.ax == nil || w.republishAX {
			t.Fatalf("expected immediate AX publication after activation frame: trees=%d ax=%v republishAX=%v",
				len(p.trees), w.presented.ax != nil, w.republishAX)
		}
	})
	noErrors(t, h)
}

// Each field of a semantic node changes the ax hash (except InlineSemantics,
// which is Agent-only), and each but Bounds changes the sem hash; accessibility
// publishing (axHash) and the semantic revision compare them. Verification
// cannot find a field the hash leaves out, since the reference hashes alike: a
// new field must be hashed, and set here.
func TestSemanticHashCoversNodeFields(t *testing.T) {
	var s semBuilder
	kid := s.hash(&SemNode{Role: "text"}, nil, "", 0, nil)
	// set gives v its value number k (1 or 2); the zero value is number 0.
	set := func(name string, v reflect.Value, k int) bool {
		vt := v.Type()
		switch {
		case vt.Kind() == reflect.String:
			v.SetString([]string{"", "x", "y"}[k])
		case vt.Kind() == reflect.Bool:
			v.SetBool(true)
			return k == 1
		case vt.Kind() == reflect.Array && vt.Elem().Kind() == reflect.Float32:
			v.Index(v.Len() - 1).SetFloat(float64(k))
		case vt.Kind() == reflect.Pointer && vt.Elem().Kind() == reflect.Bool:
			b := k == 2
			v.Set(reflect.ValueOf(&b))
		case vt.Kind() == reflect.Pointer && vt.Elem().Kind() == reflect.Float64:
			f := float64(k - 1) // 0 differs from nil
			v.Set(reflect.ValueOf(&f))
		case vt.Kind() == reflect.Int:
			v.SetInt(int64(k))
		case vt.Kind() == reflect.Pointer && vt.Elem().Kind() == reflect.Int:
			i := k - 1 // 0 differs from nil
			v.Set(reflect.ValueOf(&i))
		case vt.Kind() == reflect.Slice && vt.Elem().Kind() == reflect.String:
			v.Set(reflect.ValueOf([]string{[]string{"", "x", "y"}[k]}))
		case vt == reflect.TypeFor[[]agent.InlineSemanticSpan]():
			spans := [][]agent.InlineSemanticSpan{
				nil,
				{{Start: 0, End: 1, Role: "code"}},
				{{Start: 1, End: 2, Role: "emphasis"}},
			}
			v.Set(reflect.ValueOf(spans[k]))
		default:
			t.Fatalf("field %s of type %v: hash it in semBuilder.hash and give it values here", name, vt)
		}
		return true
	}
	typ := reflect.TypeFor[SemNode]()
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		prev := s.hash(&SemNode{}, nil, "", 0, nil)
		for k := 1; k <= 2; k++ {
			var n SemNode
			var kids []semEntry
			if name == "Children" {
				if k == 2 {
					break
				}
				n.Children, kids = []*SemNode{kid.n}, []semEntry{kid}
			} else if !set(name, reflect.ValueOf(&n).Elem().Field(i), k) {
				break
			}
			e := s.hash(&n, kids, "", 0, nil)
			wantSemSame := name == "Bounds"
			wantAXSame := name == "InlineSemantics"
			if (e.sem == prev.sem) != wantSemSame || (e.ax == prev.ax) != wantAXSame {
				t.Errorf("%s value %d: sem %x → %x (wantSame=%v), ax %x → %x (wantSame=%v)",
					name, k, prev.sem, e.sem, wantSemSame, prev.ax, e.ax, wantAXSame)
			}
			prev = e
		}
	}
	// Verify every field of agent.InlineSemanticSpan (Start, End, Role) updates
	// e.sem while leaving e.ax strictly unchanged.
	spanTyp := reflect.TypeFor[agent.InlineSemanticSpan]()
	for i := range spanTyp.NumField() {
		fname := spanTyp.Field(i).Name
		prev := s.hash(&SemNode{InlineSemantics: []agent.InlineSemanticSpan{{}}}, nil, "", 0, nil)
		for k := 1; k <= 2; k++ {
			var span agent.InlineSemanticSpan
			set("InlineSemanticSpan."+fname, reflect.ValueOf(&span).Elem().Field(i), k)
			e := s.hash(&SemNode{InlineSemantics: []agent.InlineSemanticSpan{span}}, nil, "", 0, nil)
			if e.sem == prev.sem || e.ax != prev.ax {
				t.Errorf("InlineSemanticSpan.%s value %d: sem %x → %x, ax %x → %x (want sem change, ax unchanged)",
					fname, k, prev.sem, e.sem, prev.ax, e.ax)
			}
			prev = e
		}
	}
}

func TestSemanticHasPopup(t *testing.T) {
	value := ""
	items := func(*Cx) []MenuItem { return []MenuItem{{Title: "Inspect"}} }
	h := headless(t, newView(func(*Cx) Element {
		return Div().Column().Child(
			Button("button", "Inspect").Menu(items(nil)...),
			Text("Value").ID("text").Selectable().Menu(items),
			SelectStrings("select", []string{"One", "Two"}).SelectedKey("One"),
			Combobox("editable", value, []string{"One"}).OnChange(func(_ *Cx, s string) { value = s }),
			Div().ID("context").ContextMenu(items),
			Div().ID("expanded").Role(RoleButton).Expanded(false).OnClick(func(*Cx) {}),
			Div().ID("color").Role(RoleColorWell).Expanded(false).OnClick(func(*Cx) {}),
		)
	}))
	check := func() {
		t.Helper()
		ax := presentAX(t, h)
		for _, tc := range []struct {
			id, role, popup string
		}{
			{"button", string(RoleButton), "menu"},
			{"text", string(RoleText), "menu"},
			{"select", string(RoleComboBox), "listbox"},
			{"editable", string(RoleComboBox), ""},
			{"context", "", ""},
			{"expanded", string(RoleButton), ""},
			{"color", string(RoleColorWell), "dialog"},
		} {
			sem, native := h.Find(tc.id), findAX(ax, tc.id)
			if sem == nil || native == nil || sem.HasPopup != tc.popup || native.HasPopup != tc.popup {
				t.Errorf("%s: Agent=%+v, AX=%+v, want HasPopup=%q", tc.id, sem, native, tc.popup)
			} else if tc.role != "" && (sem.Role != tc.role || native.Role != tc.role) {
				t.Errorf("%s: Agent role=%q, AX role=%q, want %q", tc.id, sem.Role, native.Role, tc.role)
			}
		}
	}
	check()
	h.Focus("text")
	must(t, h.Press("enter"))
	if h.Find("text/menu") == nil {
		t.Fatal("Text.Menu did not open")
	}
	check()
}

func TestSemanticsLandmarkRoles(t *testing.T) {
	landmarks := []struct {
		role  Role
		want  string
		label string
	}{
		{RoleBanner, "banner", "Top bar"},
		{RoleNavigation, "navigation", "Primary"},
		{RoleMain, "main", ""},
		{RoleComplementary, "complementary", "Inspector"},
		{RoleContentInfo, "contentinfo", ""},
		{RoleRegion, "region", "Filters"},
		{RoleForm, "form", "Sign in"},
		{RoleSearch, "search", "Site search"},
	}

	// All 8 landmark roles enter the semantic tree even without an ID,
	// do not concatenate descendant text into Label, and unnamed region/form
	// preserve their declared role in Agent semantics and platform.AXNode.
	regionLabel := ""
	formLabel := ""
	v := newView(func(*Cx) Element {
		col := Div().Column()
		for _, lm := range landmarks {
			d := Div().Role(lm.role).Child(Text("Descendant text of " + lm.want))
			if lm.label != "" {
				d.Label(lm.label)
			}
			col.Child(d)
		}
		unnamedRegion := Div().ID("unnamed-region").Role(RoleRegion).Child(Text("Should not become label"))
		if regionLabel != "" {
			unnamedRegion.Label(regionLabel)
		}
		unnamedForm := Div().ID("unnamed-form").Role(RoleForm).Child(Text("Field caption"))
		if formLabel != "" {
			unnamedForm.Label(formLabel)
		}
		col.Child(unnamedRegion, unnamedForm)
		return col
	})
	h := NewHeadless(v, HeadlessOptions{Width: 500, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	tree := h.Tree()
	ax := presentAX(t, h)
	if len(tree.Children) != len(landmarks)+2 {
		t.Fatalf("root children = %d, want %d", len(tree.Children), len(landmarks)+2)
	}
	for i, lm := range landmarks {
		sn, an := tree.Children[i], ax.Children[i]
		if sn.ID != "" || sn.Role != lm.want || sn.Label != lm.label {
			t.Errorf("landmark[%d] Agent = %+v, want id=\"\" role=%q label=%q", i, sn, lm.want, lm.label)
		}
		if an.ID != "" || an.Role != lm.want || an.Label != lm.label {
			t.Errorf("landmark[%d] AX = %+v, want id=\"\" role=%q label=%q", i, an, lm.want, lm.label)
		}
	}
	for _, tc := range []struct {
		id, wantRole string
	}{
		{"unnamed-region", "region"},
		{"unnamed-form", "form"},
	} {
		sn, an := h.Find(tc.id), findAX(ax, tc.id)
		if sn == nil || sn.Role != tc.wantRole || sn.Label != "" {
			t.Errorf("%s Agent = %+v, want role=%q label=\"\"", tc.id, sn, tc.wantRole)
		}
		if an == nil || an.Role != tc.wantRole || an.Label != "" {
			t.Errorf("%s AX = %+v, want role=%q label=\"\"", tc.id, an, tc.wantRole)
		}
	}

	// Updating labels updates the semantic revision and preserves incremental parity.
	prevRev := h.Rev()
	update(h, v, func() {
		regionLabel = "Summary"
		formLabel = "Profile"
	})
	if h.Rev() == prevRev {
		t.Fatal("adding labels to region/form did not advance semantic rev")
	}
	if n := h.Find("unnamed-region"); n == nil || n.Role != "region" || n.Label != "Summary" {
		t.Fatalf("labeled region = %+v", n)
	}
	if n := h.Find("unnamed-form"); n == nil || n.Role != "form" || n.Label != "Profile" {
		t.Fatalf("labeled form = %+v", n)
	}
	noErrors(t, h)
}

func TestDivCheckedSemantics(t *testing.T) {
	on := true
	v := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Div().ID("toggle").Role(RoleButton).Label("Series A").Checked(on).Focusable().
				OnClick(func(*Cx) { on = !on }),
			Div().ID("plain").Role(RoleButton).Label("Plain").Focusable().
				OnClick(func(*Cx) {}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()

	btn := h.Find("root/toggle")
	if btn == nil || btn.Role != string(RoleButton) || btn.Value != "" || btn.Checked == nil || !*btn.Checked || !slices.Contains(btn.Actions, agent.OpToggle) {
		t.Fatalf("checked div = %+v", btn)
	}
	if ax := findAX(presentAX(t, h), "root/toggle"); ax == nil || ax.Checked != 1 || ax.Value != "" {
		t.Fatalf("checked div AX = %+v", ax)
	}
	plain := h.Find("root/plain")
	if plain == nil || plain.Checked != nil || slices.Contains(plain.Actions, agent.OpToggle) {
		t.Fatalf("plain div = %+v", plain)
	}

	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t", Capabilities: []string{agent.CapMutate}}); err != nil {
		t.Fatal(err)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(agent.ActParams{Rev: obs.Rev, Target: "root/toggle", Op: agent.OpToggle}); err != nil {
		t.Fatal(err)
	}
	if on {
		t.Fatal("OpToggle did not invoke toggle div")
	}
	btn = h.Find("root/toggle")
	if btn == nil || btn.Checked == nil || *btn.Checked || btn.Value != "" {
		t.Fatalf("unchecked div = %+v", btn)
	}
	if ax := findAX(presentAX(t, h), "root/toggle"); ax == nil || ax.Checked != 0 {
		t.Fatalf("unchecked div AX = %+v", ax)
	}
	noErrors(t, h)
}
