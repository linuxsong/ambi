package ui

import (
	"reflect"
	"sync"
	"unsafe"
)

// observablePropPtr marks pointer types (*Value, *Derived, *KeySelector) whose
// identity equality suffices for prop-based skipping because reads track their
// changing contents automatically.
type observablePropPtr interface {
	observablePropPtr()
}

// observableStateType marks types permitted in KeyedState inside an Observed
// component without disqualifying prop-based skipping.
type observableStateType interface {
	observableStateType()
}

var (
	observablePropPtrType   = reflect.TypeFor[observablePropPtr]()
	observableStateIfaceTyp = reflect.TypeFor[observableStateType]()
	componentBaseType       = reflect.TypeFor[ComponentBase]()
	observedMarkerStructTyp = reflect.TypeFor[Observed]()
	observableKeyedCache    sync.Map // reflect.Type -> bool
	observedPlanCache       sync.Map // reflect.Type (pointer to struct) -> *observedPropPlan
)

func isObservableKeyedStateType(t reflect.Type) bool {
	if cached, ok := observableKeyedCache.Load(t); ok {
		return cached.(bool)
	}
	res := computeObservableKeyedStateType(t)
	observableKeyedCache.Store(t, res)
	return res
}

// The framework's observable types have no embedded fields. An outer struct
// may promote their marker methods without tracking its own mutable fields.
func hasDirectObservableMarker(t, marker reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || !reflect.PointerTo(t).Implements(marker) {
		return false
	}
	for i := range t.NumField() {
		if t.Field(i).Anonymous {
			return false
		}
	}
	return true
}

func computeObservableKeyedStateType(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if hasDirectObservableMarker(t, observableStateIfaceTyp) {
		return true
	}
	switch t.Kind() {
	case reflect.Array:
		return isObservableKeyedStateType(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if f.Type.Size() == 0 {
				continue
			}
			if !isObservableKeyedStateType(f.Type) {
				return false
			}
		}
		return true
	}
	return false
}

type propCompareKind uint8

const (
	propOpBool propCompareKind = iota
	propOpUint8
	propOpUint16
	propOpUint32
	propOpUint64
	propOpUintptr
	propOpFloat32
	propOpFloat64
	propOpComplex64
	propOpComplex128
	propOpString
	propOpPtr
	propOpNilFunc
)

type propCompareOp struct {
	kind   propCompareKind
	offset uintptr
	typ    reflect.Type // populated only for propOpNilFunc
}

type observedPropPlan struct {
	elemType  reflect.Type
	skippable bool
	hasFuncs  bool
	ops       []propCompareOp
}

type observedSnapshot struct {
	ref any // keeps GC tracing the snapshot struct and its string/pointer payloads
	ptr unsafe.Pointer
}

func observedPropPlanFor(ptrType reflect.Type) *observedPropPlan {
	if cached, ok := observedPlanCache.Load(ptrType); ok {
		return cached.(*observedPropPlan)
	}
	plan := buildObservedPropPlan(ptrType.Elem())
	actual, _ := observedPlanCache.LoadOrStore(ptrType, plan)
	return actual.(*observedPropPlan)
}

func buildObservedPropPlan(elemType reflect.Type) *observedPropPlan {
	plan := &observedPropPlan{
		elemType:  elemType,
		skippable: true,
	}
	if !plan.collectStructOps(elemType, 0) {
		plan.skippable = false
		plan.ops = nil
	}
	return plan
}

func (p *observedPropPlan) collectStructOps(t reflect.Type, base uintptr) bool {
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Type == componentBaseType || f.Type == observedMarkerStructTyp || f.Type.Size() == 0 {
			continue
		}
		if !p.collectFieldOps(f.Type, base+f.Offset) {
			return false
		}
	}
	return true
}

func (p *observedPropPlan) collectFieldOps(t reflect.Type, off uintptr) bool {
	if t.Kind() == reflect.Pointer {
		if hasDirectObservableMarker(t, observablePropPtrType) {
			p.ops = append(p.ops, propCompareOp{kind: propOpPtr, offset: off})
			return true
		}
		return false
	}
	switch t.Kind() {
	case reflect.Bool:
		p.ops = append(p.ops, propCompareOp{kind: propOpBool, offset: off})
		return true
	case reflect.Int8, reflect.Uint8:
		p.ops = append(p.ops, propCompareOp{kind: propOpUint8, offset: off})
		return true
	case reflect.Int16, reflect.Uint16:
		p.ops = append(p.ops, propCompareOp{kind: propOpUint16, offset: off})
		return true
	case reflect.Int32, reflect.Uint32:
		p.ops = append(p.ops, propCompareOp{kind: propOpUint32, offset: off})
		return true
	case reflect.Int64, reflect.Uint64:
		p.ops = append(p.ops, propCompareOp{kind: propOpUint64, offset: off})
		return true
	case reflect.Int, reflect.Uint, reflect.Uintptr:
		p.ops = append(p.ops, propCompareOp{kind: propOpUintptr, offset: off})
		return true
	case reflect.Float32:
		p.ops = append(p.ops, propCompareOp{kind: propOpFloat32, offset: off})
		return true
	case reflect.Float64:
		p.ops = append(p.ops, propCompareOp{kind: propOpFloat64, offset: off})
		return true
	case reflect.Complex64:
		p.ops = append(p.ops, propCompareOp{kind: propOpComplex64, offset: off})
		return true
	case reflect.Complex128:
		p.ops = append(p.ops, propCompareOp{kind: propOpComplex128, offset: off})
		return true
	case reflect.String:
		p.ops = append(p.ops, propCompareOp{kind: propOpString, offset: off})
		return true
	case reflect.Func:
		p.hasFuncs = true
		p.ops = append(p.ops, propCompareOp{kind: propOpNilFunc, offset: off, typ: t})
		return true
	case reflect.Array:
		stride := t.Elem().Size()
		if stride == 0 {
			return true
		}
		for i := range t.Len() {
			if !p.collectFieldOps(t.Elem(), off+uintptr(i)*stride) {
				return false
			}
		}
		return true
	case reflect.Struct:
		return p.collectStructOps(t, off)
	default:
		// Ordinary pointers, slices, maps, interfaces, channels, and unsafe.Pointer
		// prevent prop-based skipping (conservatively treated as unskippable).
		return false
	}
}

func (p *observedPropPlan) snapshot(cur componentElement) observedSnapshot {
	dst := reflect.New(p.elemType)
	dst.Elem().Set(reflect.ValueOf(cur).Elem())
	return observedSnapshot{ref: dst.Interface(), ptr: dst.UnsafePointer()}
}

func (p *observedPropPlan) hasNonNilFunc(cur componentElement) bool {
	if !p.hasFuncs {
		return false
	}
	curPtr := reflect.ValueOf(cur).UnsafePointer()
	for i := range p.ops {
		op := &p.ops[i]
		if op.kind == propOpNilFunc && !reflect.NewAt(op.typ, unsafe.Add(curPtr, op.offset)).Elem().IsNil() {
			return true
		}
	}
	return false
}

func (p *observedPropPlan) sameProps(prev observedSnapshot, cur componentElement) bool {
	a := prev.ptr
	b := reflect.ValueOf(cur).UnsafePointer()
	for i := range p.ops {
		op := &p.ops[i]
		pa := unsafe.Add(a, op.offset)
		pb := unsafe.Add(b, op.offset)
		switch op.kind {
		case propOpBool:
			if *(*bool)(pa) != *(*bool)(pb) {
				return false
			}
		case propOpUint8:
			if *(*uint8)(pa) != *(*uint8)(pb) {
				return false
			}
		case propOpUint16:
			if *(*uint16)(pa) != *(*uint16)(pb) {
				return false
			}
		case propOpUint32:
			if *(*uint32)(pa) != *(*uint32)(pb) {
				return false
			}
		case propOpUint64:
			if *(*uint64)(pa) != *(*uint64)(pb) {
				return false
			}
		case propOpUintptr:
			if *(*uintptr)(pa) != *(*uintptr)(pb) {
				return false
			}
		case propOpFloat32:
			if *(*float32)(pa) != *(*float32)(pb) {
				return false
			}
		case propOpFloat64:
			if *(*float64)(pa) != *(*float64)(pb) {
				return false
			}
		case propOpComplex64:
			if *(*complex64)(pa) != *(*complex64)(pb) {
				return false
			}
		case propOpComplex128:
			if *(*complex128)(pa) != *(*complex128)(pb) {
				return false
			}
		case propOpString:
			if *(*string)(pa) != *(*string)(pb) {
				return false
			}
		case propOpPtr:
			if *(*unsafe.Pointer)(pa) != *(*unsafe.Pointer)(pb) {
				return false
			}
		case propOpNilFunc:
			if !reflect.NewAt(op.typ, pa).Elem().IsNil() || !reflect.NewAt(op.typ, pb).Elem().IsNil() {
				return false
			}
		}
	}
	return true
}

func (b *builder) buildObservedComponent(c componentElement, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	t := reflect.TypeOf(c)
	if _, ok := c.(componentBuilder); !ok || t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct {
		return b.buildComponent(c, parent, owner, scope, ts, disabled)
	}
	plan := observedPropPlanFor(t)
	if !plan.skippable {
		return b.buildComponent(c, parent, owner, scope, ts, disabled)
	}
	w := b.w
	e := w.views[owner]
	if b.tree != w.tree || parent == nil || e == nil {
		return b.buildComponent(c, parent, owner, scope, ts, disabled)
	}

	key := skipSlotKey{
		owner:     e,
		scope:     scope,
		parentKey: b.slotOf(parent).key,
		typ:       t,
		index:     b.childIndex,
		depth:     uint8(b.compDepth),
	}
	slot := w.skipSlots[key]
	if slot == nil && plan.hasNonNilFunc(c) {
		return b.buildComponent(c, parent, owner, scope, ts, disabled)
	}
	return b.runSkipSlot(slot, key, c, plan, e, parent, owner, scope, ts, disabled)
}
