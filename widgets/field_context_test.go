package widgets_test

import (
	"reflect"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

// Compile-time API freeze: signatures of the public Field protocol.
var (
	_ func(core.EnvironmentContext) widgets.FieldContext         = widgets.ReadFieldContext
	_ func(core.EnvironmentContext) bool                         = widgets.InheritedReadOnly
	_ func(core.Element) core.Element                            = widgets.ClearFieldContext
	_ func(widgets.FieldContext, *core.SemanticsBuilder, bool)   = widgets.FieldContext.ApplyTo
	_ func(string, core.Element) *widgets.FieldElement           = widgets.Field
	_ func(*widgets.FieldElement, float32) *widgets.FieldElement = (*widgets.FieldElement).LabelWidth
	_ func(*widgets.FieldElement) core.Element                   = (*widgets.FieldElement).Element
	_ func(*core.Ref, *core.Cx) bool                             = (*core.Ref).FocusFirstInvalid
)

// fieldProbeRec records what a probe component observed through the Field
// environment from Build, effects and every input channel.
type fieldProbeRec struct {
	ctx        widgets.FieldContext
	buildRO    bool
	effectRO   bool
	effectRuns int
	pointerRO  bool
	pointers   int
	keyRO      bool
	keys       int
	semRO      bool
	sems       int
}

// fieldProbeComp is a third-party Mounted component that consumes the Field
// protocol exactly like a built-in control would.
type fieldProbeComp struct{ rec *fieldProbeRec }

func newFieldProbe(rec *fieldProbeRec) core.Mounted[*fieldProbeComp] {
	return core.Mount(func(ic *core.InitContext) *fieldProbeComp {
		core.Effect(ic, func(cx *core.Cx) func() {
			rec.effectRO = widgets.InheritedReadOnly(cx)
			rec.effectRuns++
			return nil
		})
		return &fieldProbeComp{rec: rec}
	})
}

func (c *fieldProbeComp) Build(cx *core.Cx) core.Element {
	rec := c.rec
	rec.ctx = widgets.ReadFieldContext(cx)
	rec.buildRO = widgets.InheritedReadOnly(cx)
	sem := core.NewSemantics().Role(core.RoleSlider).Label("probe").
		OnIncrement(func(ecx *core.Cx) {
			rec.semRO = widgets.InheritedReadOnly(ecx)
			rec.sems++
		})
	rec.ctx.ApplyTo(sem, false)
	d := core.Div().ID("probe").Focusable(true).
		Style(core.NewStyle().Width(40).Height(20).Build()).
		OnPointer(func(ecx *core.Cx, ev core.PointerEvent) bool {
			if ev.Phase == core.PointerDown {
				rec.pointerRO = widgets.InheritedReadOnly(ecx)
				rec.pointers++
			}
			return false
		}).
		OnKeyDown(func(ecx *core.Cx, _ core.KeyEvent) bool {
			rec.keyRO = widgets.InheritedReadOnly(ecx)
			rec.keys++
			return false
		})
	return core.WithSemantics(sem.Build(), d)
}

func TestFieldContextApplyToTruthTableAndSize(t *testing.T) {
	t.Parallel()

	// Layout: 24 B (two pointers plus two bools), comparable, exactly four fields.
	typ := reflect.TypeFor[widgets.FieldContext]()
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(widgets.FieldContext{}) != 24 {
		t.Fatalf("sizeof(FieldContext) = %d, want 24", unsafe.Sizeof(widgets.FieldContext{}))
	}
	if !typ.Comparable() {
		t.Fatal("FieldContext must be comparable")
	}
	wantFields := []struct {
		name string
		typ  reflect.Type
	}{
		{"LabelRef", reflect.TypeFor[*core.Ref]()},
		{"NoteRef", reflect.TypeFor[*core.Ref]()},
		{"Invalid", reflect.TypeFor[bool]()},
		{"Required", reflect.TypeFor[bool]()},
	}
	if typ.NumField() != len(wantFields) {
		t.Fatalf("FieldContext has %d fields, want %d", typ.NumField(), len(wantFields))
	}
	for i, w := range wantFields {
		if f := typ.Field(i); f.Name != w.name || f.Type != w.typ {
			t.Fatalf("FieldContext field %d = %s %v, want %s %v", i, f.Name, f.Type, w.name, w.typ)
		}
	}
	widgets.FieldContext{Invalid: true}.ApplyTo(nil, true) // nil builder is ignored

	type applyCase struct {
		name      string
		label     bool
		note      bool
		invalid   bool
		required  bool
		ownLabel  string // explicit label text written by the control itself
		setOwn    bool   // control declares its own label (may be empty)
		preLabel  bool   // control pre-declares LabelledBy(other)
		preDesc   bool   // control pre-declares DescribedBy(other)
		preFlags  bool   // control already declares Invalid and Required
		wantLabel []string
		wantDesc  []string
		wantInv   bool
		wantReq   bool
	}
	cases := []applyCase{
		{name: "empty", wantLabel: nil, wantDesc: nil},
		{name: "label and note without own label", label: true, note: true, wantLabel: []string{"lab"}, wantDesc: []string{"note"}},
		{name: "own label blocks LabelledBy keeps note", label: true, note: true, setOwn: true, ownLabel: "Own", wantDesc: []string{"note"}},
		{name: "explicit empty own label blocks LabelledBy", label: true, setOwn: true, ownLabel: ""},
		{name: "LabelledBy replaces earlier relation", label: true, preLabel: true, wantLabel: []string{"lab"}},
		{name: "nil LabelRef keeps earlier LabelledBy", preLabel: true, wantLabel: []string{"oth"}},
		{name: "DescribedBy replaces earlier relation", note: true, preDesc: true, wantDesc: []string{"note"}},
		{name: "nil NoteRef keeps earlier DescribedBy", preDesc: true, wantDesc: []string{"oth"}},
		{name: "invalid and required written when true", invalid: true, required: true, wantInv: true, wantReq: true},
		{name: "false never overrides own true", preFlags: true, wantInv: true, wantReq: true},
		{name: "false writes nothing", wantInv: false, wantReq: false},
	}

	var elems []core.Element
	for i, c := range cases {
		id := string(rune('a' + i))
		fc := widgets.FieldContext{Invalid: c.invalid, Required: c.required}
		labRef, noteRef, othRef := core.NewRef(), core.NewRef(), core.NewRef()
		targets := []core.Element{
			core.Text("L").Ref(labRef).ID("lab-" + id),
			core.Text("N").Ref(noteRef).ID("note-" + id),
			core.Text("O").Ref(othRef).ID("oth-" + id),
		}
		if c.label {
			fc.LabelRef = labRef
		}
		if c.note {
			fc.NoteRef = noteRef
		}
		sem := core.NewSemantics().Role(core.RoleTextField)
		if c.setOwn {
			sem.Label(c.ownLabel)
		}
		if c.preLabel {
			sem.LabelledBy(othRef)
		}
		if c.preDesc {
			sem.DescribedBy(othRef)
		}
		if c.preFlags {
			sem.Invalid(true).Required(true)
		}
		fc.ApplyTo(sem, c.setOwn)
		ctl := core.WithSemantics(sem.Build(), core.Div().ID("ctl-"+id).Focusable(true).
			Style(core.NewStyle().Width(30).Height(20).Build()))
		elems = append(elems, core.Column(append(targets, ctl)...))
	}
	h := fieldNewHeadless(core.Column(elems...), dev.WithSize(480, 900))
	defer h.Close()

	for i, c := range cases {
		id := string(rune('a' + i))
		n := fieldAX(t, h, "ctl-"+id)
		wantLabel, wantDesc := prefixIDs(c.wantLabel, id), prefixIDs(c.wantDesc, id)
		if !slices.Equal(n.LabelledBy, wantLabel) {
			t.Errorf("%s: LabelledBy = %v, want %v", c.name, n.LabelledBy, wantLabel)
		}
		if !slices.Equal(n.DescribedBy, wantDesc) {
			t.Errorf("%s: DescribedBy = %v, want %v", c.name, n.DescribedBy, wantDesc)
		}
		if n.Invalid != c.wantInv || n.Required != c.wantReq {
			t.Errorf("%s: Invalid/Required = %v/%v, want %v/%v", c.name, n.Invalid, n.Required, c.wantInv, c.wantReq)
		}
		if n.Disabled || n.ReadOnly {
			t.Errorf("%s: ApplyTo must not write Disabled or ReadOnly: %+v", c.name, n)
		}
	}
	fieldAssertOracle(t, h)
}

func prefixIDs(kinds []string, id string) []string {
	var out []string
	for _, k := range kinds {
		out = append(out, k+"-"+id)
	}
	return out
}

func TestFieldContextNearestOverrideClearAndReadOnlyIsolation(t *testing.T) {
	t.Parallel()

	t.Run("nested field replaces all four fields", func(t *testing.T) {
		t.Parallel()
		rec := &fieldProbeRec{}
		inner := widgets.Field("Inner", newFieldProbe(rec)).Element()
		h := fieldNewHeadless(widgets.Field("Outer", inner).Error("bad").Required(true).Element())
		defer h.Close()
		if rec.ctx.Invalid || rec.ctx.Required || rec.ctx.LabelRef == nil || rec.ctx.NoteRef != nil {
			t.Fatalf("inner context = %+v, want own label only without outer Invalid/Required/Note", rec.ctx)
		}
		fieldAssertOracle(t, h)
	})

	t.Run("inner own required is kept", func(t *testing.T) {
		t.Parallel()
		rec := &fieldProbeRec{}
		h := fieldNewHeadless(widgets.Field("Outer", widgets.Field("Inner", newFieldProbe(rec)).Required(true).Element()).Element())
		defer h.Close()
		if !rec.ctx.Required || rec.ctx.Invalid {
			t.Fatalf("inner context = %+v, want Required only", rec.ctx)
		}
	})

	for _, tc := range []struct{ outer, inner bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run("read only OR matrix", func(t *testing.T) {
			t.Parallel()
			rec := &fieldProbeRec{}
			inner := widgets.Field("Inner", newFieldProbe(rec)).ReadOnly(tc.inner).Element()
			h := fieldNewHeadless(widgets.Field("Outer", inner).ReadOnly(tc.outer).Element())
			defer h.Close()
			if want := tc.outer || tc.inner; rec.buildRO != want {
				t.Fatalf("outer=%v inner=%v: InheritedReadOnly = %v, want %v", tc.outer, tc.inner, rec.buildRO, want)
			}
		})
	}

	t.Run("outer toggles reach a component the parent does not rebuild", func(t *testing.T) {
		t.Parallel()
		rec := &fieldProbeRec{}
		inner := widgets.Field("Inner", newFieldProbe(rec)).ReadOnly(false).Element()
		outerRO := core.NewState(true)
		h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.Field("Outer", inner).ReadOnly(outerRO.Get(cx)).Element()
		}))
		defer h.Close()
		for i, want := range []bool{true, false, true} {
			if i > 0 {
				outerRO.Set(want)
				h.Settle()
			}
			if rec.buildRO != want || rec.effectRO != want {
				t.Fatalf("step %d: build/effect read-only = %v/%v, want %v", i, rec.buildRO, rec.effectRO, want)
			}
		}
		fieldAssertOracle(t, h)
	})

	t.Run("clear zeroes the context but keeps read only and disabled", func(t *testing.T) {
		t.Parallel()
		rec := &fieldProbeRec{}
		h := fieldNewHeadless(widgets.Field("Outer", core.Column(
			widgets.ClearFieldContext(newFieldProbe(rec)),
			widgets.ClearFieldContext(widgets.Checkbox(false).ID("cleared-cb").Text("cb").Element()),
		)).Error("bad").Required(true).ReadOnly(true).Disabled(true).Element())
		defer h.Close()
		if rec.ctx != (widgets.FieldContext{}) {
			t.Fatalf("cleared context = %+v, want zero", rec.ctx)
		}
		if !rec.buildRO {
			t.Fatal("ClearFieldContext must not clear InheritedReadOnly")
		}
		cb := fieldAX(t, h, "cleared-cb")
		if !cb.Disabled || !cb.ReadOnly || cb.Invalid || cb.Required || len(cb.DescribedBy) != 0 {
			t.Fatalf("cleared checkbox = disabled %v readonly %v invalid %v required %v describedBy %v",
				cb.Disabled, cb.ReadOnly, cb.Invalid, cb.Required, cb.DescribedBy)
		}
	})

	t.Run("Mounted components read inherited read only in every channel", func(t *testing.T) {
		t.Parallel()
		rec := &fieldProbeRec{}
		probe := newFieldProbe(rec)
		ro := core.NewState(true)
		h := fieldNewHeadless(core.Func(func(cx *core.Cx) core.Element {
			return widgets.Field("F", probe).ReadOnly(ro.Get(cx)).Element()
		}))
		defer h.Close()
		for _, want := range []bool{true, false} {
			ro.Set(want)
			h.Settle()
			if rec.effectRO != want || rec.buildRO != want {
				t.Fatalf("ro=%v: effect/build = %v/%v", want, rec.effectRO, rec.buildRO)
			}
			if err := h.Click("probe"); err != nil {
				t.Fatalf("Click: %v", err)
			}
			h.Press(core.KeyRight)
			if !h.PerformAction("probe", "increment", "") {
				t.Fatal("increment action rejected")
			}
			if rec.pointerRO != want || rec.keyRO != want || rec.semRO != want {
				t.Fatalf("ro=%v: pointer/key/semantic = %v/%v/%v", want, rec.pointerRO, rec.keyRO, rec.semRO)
			}
		}
		if rec.pointers < 2 || rec.keys < 2 || rec.sems < 2 || rec.effectRuns < 2 {
			t.Fatalf("channels not exercised: %+v", rec)
		}
	})
}

func TestInheritedReadOnlyNilAndArbitraryComponentPenetration(t *testing.T) {
	t.Parallel()

	var typedNil *core.Cx
	if widgets.InheritedReadOnly(nil) || widgets.InheritedReadOnly(typedNil) {
		t.Fatal("InheritedReadOnly must be false for nil contexts")
	}
	if widgets.ReadFieldContext(nil) != (widgets.FieldContext{}) || widgets.ReadFieldContext(typedNil) != (widgets.FieldContext{}) {
		t.Fatal("ReadFieldContext must be zero for nil contexts")
	}

	rec := &fieldProbeRec{}
	var funcCtx widgets.FieldContext
	var funcRO bool
	funcProbe := core.Func(func(cx *core.Cx) core.Element {
		funcCtx = widgets.ReadFieldContext(cx)
		funcRO = widgets.InheritedReadOnly(cx)
		sem := core.NewSemantics().Role(core.RoleGroup).Label("fn")
		funcCtx.ApplyTo(sem, false)
		return core.WithSemantics(sem.Build(), core.Div().ID("fn-probe").Style(core.NewStyle().Width(10).Height(10).Build()))
	})
	h := fieldNewHeadless(widgets.Field("Label", core.Column(funcProbe, newFieldProbe(rec))).
		Note("Note").Required(true).ReadOnly(true).Element())
	defer h.Close()

	if funcCtx.LabelRef == nil || funcCtx.NoteRef == nil || !funcCtx.Required || !funcRO || !rec.buildRO {
		t.Fatalf("func probe ctx=%+v ro=%v mounted ro=%v", funcCtx, funcRO, rec.buildRO)
	}
	for _, id := range []string{"fn-probe", "probe"} {
		n := fieldAX(t, h, id)
		if len(n.LabelledBy) != 1 || len(n.DescribedBy) != 1 || !n.Required {
			t.Fatalf("%s: ApplyTo relations = labelledBy %v describedBy %v required %v", id, n.LabelledBy, n.DescribedBy, n.Required)
		}
	}
	fieldAssertOracle(t, h)
}
