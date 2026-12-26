package core

import (
	"math"
	"slices"
	"testing"
)

func (p DragPhase) String() string {
	switch p {
	case DragStart:
		return "dragStart"
	case DragMove:
		return "dragMove"
	case DragEnd:
		return "dragEnd"
	case DragCancel:
		return "dragCancel"
	default:
		return "unknown"
	}
}

func assertPointNear(t *testing.T, label string, got, want Point, eps float32) {
	t.Helper()
	if math.Abs(float64(got.X-want.X)) > float64(eps) || math.Abs(float64(got.Y-want.Y)) > float64(eps) {
		t.Fatalf("%s = %+v, want %+v (eps=%g)", label, got, want, eps)
	}
}

func TestInsertPostEventsAt(t *testing.T) {
	hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(50).Height(50).Build()), 50, 50)
	p := hc.win.pipeline

	// Nil pipeline and empty/all-nil calls are safe no-ops.
	var nilPipe *framePipeline
	nilPipe.insertPostEventsAt(0, func() {})
	p.insertPostEventsAt(0)
	p.insertPostEventsAt(0, nil, nil)
	if len(p.lifecycle.postEvents) != 0 {
		t.Fatalf("expected empty postEvents after nil-only insert, got %d", len(p.lifecycle.postEvents))
	}

	var order []string
	p.enqueuePostEvent(func() { order = append(order, "consumed") })
	p.enqueuePostEvent(func() { order = append(order, "tail0") })
	p.enqueuePostEvent(func() { order = append(order, "tail1") })
	p.lifecycle.postHead = 1

	// mark < postHead clamps to postHead; nil entries are skipped.
	p.insertPostEventsAt(0, nil, func() { order = append(order, "headA") }, nil, func() { order = append(order, "headB") })
	// Mid insert at postHead+3 places items between headB/tail0 and tail1.
	p.insertPostEventsAt(4, func() { order = append(order, "mid") })
	// mark past len clamps to tail append.
	p.insertPostEventsAt(99, nil, func() { order = append(order, "end") })

	p.drainPostEvents()
	want := []string{"headA", "headB", "tail0", "mid", "tail1", "end"}
	if !slices.Equal(order, want) {
		t.Fatalf("insertPostEventsAt order = %v, want %v", order, want)
	}
}

func TestOnDragThresholdGeometryAndMutualExclusion(t *testing.T) {
	var dragLog []DragEvent
	var childClicks, parentClicks, parentDbls int
	childRef := NewRef()
	parentRef := NewRef()

	root := Div(
		Div().Ref(childRef).
			Style(NewStyle().Absolute().Left(10).Top(10).Width(60).Height(40).Active(NewStyle().Background(RGB(0x111111)).Build()).Build()).
			OnClick(func(*Cx) { childClicks++ }),
	).Ref(parentRef).
		Style(NewStyle().Width(200).Height(120).Active(NewStyle().Background(RGB(0x222222)).Build()).Build()).
		OnClick(func(*Cx) { parentClicks++ }).
		OnDoubleClick(func(*Cx) { parentDbls++ }).
		OnDrag(func(_ *Cx, ev DragEvent) {
			dragLog = append(dragLog, ev)
		})

	hc := newPointerTestHeadless(t, root, 200, 120)
	w := hc.win
	childNode := w.pipeline.tree.arena.resolve(childRef.NodeID())
	parentNode := w.pipeline.tree.arena.resolve(parentRef.NodeID())

	// Dead-zone movement (distSq = 2^2 + 3^2 = 13 < 16) clicks child with zero Drag events.
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 22, Y: 23}})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 22, Y: 23}})
	if len(dragLog) != 0 || childClicks != 1 || parentClicks != 0 {
		t.Fatalf("dead-zone: drag=%d childClicks=%d parentClicks=%d, want 0/1/0", len(dragLog), childClicks, parentClicks)
	}

	// Dead-zone interruption (Cancel, deactivate, unmount) silently clears dragPending with zero DragCancel.
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 22, Y: 22}})
	w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonNone})
	if len(dragLog) != 0 {
		t.Fatalf("dead-zone cancel emitted drag events: %+v", dragLog)
	}

	// Exact 4.0 px boundary (dx=4, dy=0) transitions to dragActive, clears child :active, lights parent :active, and blocks click/double-click even when released at start.
	childClicks = 0
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	if childNode.flags&flagHasActive == 0 || parentNode.flags&flagHasActive != 0 {
		t.Fatalf("before threshold: childActive=%v parentActive=%v", childNode.flags&flagHasActive != 0, parentNode.flags&flagHasActive != 0)
	}
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierShift, Position: Point{X: 24, Y: 20}})
	if childNode.flags&flagHasActive != 0 || parentNode.flags&flagHasActive == 0 {
		t.Fatalf("after threshold: childActive=%v parentActive=%v", childNode.flags&flagHasActive != 0, parentNode.flags&flagHasActive != 0)
	}
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierShift, Position: Point{X: 35, Y: 28}})
	// Release back over start point: click and double-click must remain permanently suppressed.
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierShift, Position: Point{X: 20, Y: 20}})
	if childClicks != 0 || parentClicks != 0 || parentDbls != 0 {
		t.Fatalf("drag leaked clicks: child=%d parent=%d dbl=%d", childClicks, parentClicks, parentDbls)
	}
	if len(dragLog) != 4 || dragLog[0].Phase != DragStart || dragLog[1].Phase != DragMove || dragLog[2].Phase != DragMove || dragLog[3].Phase != DragEnd {
		t.Fatalf("unexpected drag sequence: %+v", dragLog)
	}
	start := Point{X: 20, Y: 20}
	if dragLog[0].Position != start || dragLog[0].LocalPosition != start || dragLog[0].Delta != (Point{}) || dragLog[0].Translation != (Point{}) || dragLog[0].TargetSize != (Size{Width: 200, Height: 120}) {
		t.Fatalf("DragStart payload mismatch: %+v", dragLog[0])
	}
	var sumDelta Point
	for i, ev := range dragLog {
		sumDelta = sumDelta.Add(ev.Delta)
		wantTrans := ev.Position.Sub(start)
		if ev.Translation != wantTrans {
			t.Fatalf("ev[%d].Translation = %+v, want %+v", i, ev.Translation, wantTrans)
		}
		if sumDelta != ev.Translation {
			t.Fatalf("ev[%d] sumDelta = %+v != Translation = %+v", i, sumDelta, ev.Translation)
		}
	}

	// Diagonal boundary (dx=3, dy=3 => distSq=18 >= 16) also triggers drag.
	dragLog = nil
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 100, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 103, Y: 53}})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 103, Y: 53}})
	if len(dragLog) != 3 || dragLog[0].Phase != DragStart || dragLog[1].Phase != DragMove || dragLog[2].Phase != DragEnd {
		t.Fatalf("diagonal threshold sequence = %+v", dragLog)
	}

	// Pen and Touch drags also run full DragStart -> DragMove -> DragEnd cycles.
	for _, tc := range []struct {
		name string
		typ  PointerType
		id   PointerID
	}{
		{"touch", PointerTouch, 1},
		{"pen", PointerPen, 2},
	} {
		dragLog = nil
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: tc.typ, PointerID: tc.id, Button: PointerButtonPrimary, Position: Point{X: 100, Y: 50}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: tc.typ, PointerID: tc.id, Position: Point{X: 110, Y: 50}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: tc.typ, PointerID: tc.id, Button: PointerButtonPrimary, Position: Point{X: 115, Y: 55}})
		if len(dragLog) != 3 || dragLog[0].PointerType != tc.typ || dragLog[0].Phase != DragStart || dragLog[2].Phase != DragEnd {
			t.Fatalf("%s drag = %+v", tc.name, dragLog)
		}
	}

	// PointerCancel in dragActive uses ev.Modifiers.
	dragLog = nil
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 100, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierAlt, Position: Point{X: 110, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl})
	if len(dragLog) != 3 || dragLog[2].Phase != DragCancel || dragLog[2].Modifiers != ModifierControl || dragLog[2].Delta != (Point{}) || dragLog[2].Translation != (Point{X: 10, Y: 0}) {
		t.Fatalf("single-button cancel drag = %+v", dragLog)
	}
	// Duplicate Down(Primary) cancels prior active drag safely before starting a new one.
	dragLog = nil
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 100, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 110, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 100, Y: 50}})
	if len(dragLog) != 3 || dragLog[2].Phase != DragCancel {
		t.Fatalf("duplicate primary Down did not cancel active drag: %+v", dragLog)
	}
	// Chord Secondary Down/Cancel does not disrupt active Primary drag.
	dragLog = nil
	w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 112, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 112, Y: 50}})
	w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary})
	w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 50}})
	if len(dragLog) != 3 || dragLog[0].Phase != DragStart || dragLog[1].Phase != DragMove || dragLog[2].Phase != DragEnd {
		t.Fatalf("secondary chord disrupted primary drag: %+v", dragLog)
	}

	hc.Frame()
	assertOracleClean(t, hc)
}

func TestOnDragCaptureCoexistenceAndPendingSuppression(t *testing.T) {
	t.Run("capture_in_dragStart_coexists_with_dragActive", func(t *testing.T) {
		var log []string
		var capHandle CaptureHandle
		dragRef := NewRef()
		capRef := NewRef()
		var win *Window
		root := Div(
			Div().Ref(dragRef).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Active(NewStyle().Background(RGB(0x111111)).Build()).Build()).
				OnDrag(func(cx *Cx, ev DragEvent) {
					log = append(log, ev.Phase.String())
					if ev.Phase == DragStart {
						capHandle = cx.CapturePointer(capRef.NodeID(), ev.PointerID, func(*Cx) {
							log = append(log, "onLost")
						})
					}
				}),
			Div().Ref(capRef).Style(NewStyle().Absolute().Left(100).Top(0).Width(80).Height(80).Active(NewStyle().Background(RGB(0x222222)).Build()).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					switch ev.Phase {
					case PointerMove:
						log = append(log, "cap:move")
						return true
					case PointerUp:
						log = append(log, "cap:up")
						return true
					case PointerCancel:
						log = append(log, "cap:cancel")
						return true
					default:
					}
					return false
				}),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		win = hc.win
		dragNode := win.pipeline.tree.arena.resolve(dragRef.NodeID())
		capNode := win.pipeline.tree.arena.resolve(capRef.NodeID())

		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		if !capHandle.Valid() {
			t.Fatal("CapturePointer in DragStart must succeed")
		}
		if dragNode.flags&flagHasActive == 0 || capNode.flags&flagHasActive == 0 {
			t.Fatalf("both targets must hold :active: drag=%v cap=%v", dragNode.flags&flagHasActive != 0, capNode.flags&flagHasActive != 0)
		}
		log = nil
		// Consuming Move in captured target does not block coexisting dragActive Move.
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 40, Y: 20}})
		if !slices.Equal(log, []string{"cap:move", "dragMove"}) {
			t.Fatalf("coexisting move log = %v, want [cap:move dragMove]", log)
		}
		// Releasing explicit capture must not abort active drag.
		log = nil
		win.releasePointer(capHandle)
		if dragNode.flags&flagHasActive == 0 || capNode.flags&flagHasActive != 0 {
			t.Fatalf("after ReleasePointer: drag=%v cap=%v", dragNode.flags&flagHasActive != 0, capNode.flags&flagHasActive != 0)
		}
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 20}})
		if !slices.Equal(log, []string{"onLost", "dragEnd"}) {
			t.Fatalf("after release Up log = %v, want [onLost dragEnd]", log)
		}

		// Full Up ordering with active capture: OnPointer(Up) -> DragEnd -> onLost.
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 40, Y: 20}})
		if !slices.Equal(log, []string{"cap:up", "dragEnd", "onLost"}) {
			t.Fatalf("captured Up coexistence log = %v, want [cap:up dragEnd onLost]", log)
		}

		// Deactivation ordering: OnPointerCancel -> DragCancel -> onLost -> Leave.
		var leaveLog []string
		dragRef2 := NewRef()
		hc2 := newPointerTestHeadless(t, Div().Ref(dragRef2).Style(NewStyle().Width(100).Height(80).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerCancel:
					leaveLog = append(leaveLog, "cancel")
				case PointerLeave:
					leaveLog = append(leaveLog, "leave")
				default:
				}
				return false
			}).
			OnDrag(func(cx *Cx, ev DragEvent) {
				leaveLog = append(leaveLog, ev.Phase.String())
				if ev.Phase == DragStart {
					cx.CapturePointer(dragRef2.NodeID(), ev.PointerID, func(*Cx) { leaveLog = append(leaveLog, "onLost") })
				}
			}), 100, 80)
		hc2.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hc2.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierAlt, Position: Point{X: 35, Y: 20}})
		leaveLog = nil
		hc2.win.setActive(false)
		if !slices.Equal(leaveLog, []string{"cancel", "dragCancel", "onLost", "leave"}) {
			t.Fatalf("deactivate order = %v, want [cancel dragCancel onLost leave]", leaveLog)
		}

		// Duplicate Down(Primary) inside handleCapturedDown cancels coexisting dragActive without releasing capture.
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		if !capHandle.Valid() || dragNode.flags&flagHasActive == 0 || capNode.flags&flagHasActive == 0 {
			t.Fatalf("before captured duplicate Down: capValid=%v dragActive=%v capActive=%v", capHandle.Valid(), dragNode.flags&flagHasActive != 0, capNode.flags&flagHasActive != 0)
		}
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		if !slices.Equal(log, []string{"dragCancel"}) {
			t.Fatalf("captured duplicate Down(Primary) log = %v, want [dragCancel]", log)
		}
		if dragNode.flags&flagHasActive != 0 || capNode.flags&flagHasActive == 0 {
			t.Fatalf("after captured duplicate Down(Primary): dragActive=%v capActive=%v, want false/true", dragNode.flags&flagHasActive != 0, capNode.flags&flagHasActive != 0)
		}
		log = nil
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 45, Y: 20}})
		if slices.Contains(log, "dragMove") {
			t.Fatalf("old drag emitted DragMove after captured duplicate Down: %v", log)
		}
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 45, Y: 20}})

		hc.Frame()
		assertOracleClean(t, hc)
		hc2.Frame()
		assertOracleClean(t, hc2)
	})

	t.Run("secondary_capture_clears_pending_drag_and_non_owning_up_ends_drag", func(t *testing.T) {
		var dragLog []DragPhase
		var capHandle CaptureHandle
		capLost := 0
		ref := NewRef()
		var win *Window
		root := Div().Ref(ref).Style(NewStyle().Width(200).Height(100).Build()).
			OnPointer(func(cx *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerDown && ev.Button == PointerButtonSecondary {
					capHandle = cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { capLost++ })
				}
				return false
			}).
			OnDrag(func(_ *Cx, ev DragEvent) {
				dragLog = append(dragLog, ev.Phase)
			})
		hc := newPointerTestHeadless(t, root, 200, 100)
		win = hc.win
		// Use contextMenuOnUp solely to avoid contextMenuOnDown takeover interfering with verifying that secondary capture clears dragPending.
		win.input.contextMenuPolicy = contextMenuOnUp

		// Primary dragPending, then Secondary acquires capture, drags 100px, releases capture, micro-moves 1px: 0 DragStart.
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if !capHandle.Valid() {
			t.Fatal("expected Secondary capture handle")
		}
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 120, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 120, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 121, Y: 20}})
		if len(dragLog) != 0 {
			t.Fatalf("cleared dragPending resurrected: %v", dragLog)
		}
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 121, Y: 20}})

		// Active Primary drag while Secondary holds capture: releasing non-owning Primary ends drag without releasing capture.
		dragLog = nil
		capLost = 0
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 30, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 40, Y: 20}})
		if !slices.Equal(dragLog, []DragPhase{DragStart, DragMove, DragEnd}) || capLost != 0 {
			t.Fatalf("non-owning Up drag=%v capLost=%d, want [start move end]/0", dragLog, capLost)
		}
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 40, Y: 20}})
		if capLost != 1 {
			t.Fatalf("expected capture lost on secondary Up, got %d", capLost)
		}
		// Down consumed by OnPointer skips OnDrag.
		hcConsumed := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool { return ev.Phase == PointerDown }).
			OnDrag(func(_ *Cx, ev DragEvent) { dragLog = append(dragLog, ev.Phase) }), 100, 80)
		dragLog = nil
		hcConsumed.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hcConsumed.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 40, Y: 20}})
		if len(dragLog) != 0 {
			t.Fatalf("consumed Down leaked drag events: %v", dragLog)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})
}

func TestOnDragRetireMutationsAndOfflineSnapshot(t *testing.T) {
	t.Run("drop_OnDrag_keeps_Active_clears_flag_and_wakes", func(t *testing.T) {
		keepDrag := NewState(true)
		var events []DragEvent
		wakes := 0
		ref := NewRef()
		root := Func(func(cx *Cx) Element {
			d := Div().Ref(ref).Style(NewStyle().Width(100).Height(60).Active(NewStyle().Background(RGB(0x334455)).Build()).Build())
			if keepDrag.Get(cx) {
				d = d.OnDrag(func(_ *Cx, ev DragEvent) {
					events = append(events, ev)
				})
			}
			return d
		})
		hc := newPointerTestHeadless(t, root, 100, 60)
		hc.win.setOnNeedsFrame(func() { wakes++ })
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierShift, Position: Point{X: 25, Y: 10}})
		node := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
		if node.flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive during dragActive")
		}
		wakes = 0
		hc.Frame() // Resolve :active style so lastStateFlags records flagHasActive.
		keepDrag.Set(false)
		hc.Frame()
		if len(events) != 3 || events[2].Phase != DragCancel || events[2].Modifiers != ModifierShift {
			t.Fatalf("drop OnDrag events = %+v", events)
		}
		if node.flags&flagHasActive != 0 || wakes == 0 {
			t.Fatalf("after drop OnDrag: active=%v wakes=%d, want false/>0", node.flags&flagHasActive != 0, wakes)
		}
		hc.Frame()
		assertOracleClean(t, hc)
	})

	t.Run("unmount_with_ancestor_env_theme_mutation_and_hidden_disabled", func(t *testing.T) {
		ek := NewEnvironmentKey("drag-env")
		for _, nextMode := range []string{"unmount", "hidden", "disabled", "activeHidden"} {
			t.Run(nextMode, func(t *testing.T) {
				mode := NewState("live")
				var gotEnv string
				var gotBg Color
				var gotEvents []DragEvent
				root := Func(func(cx *Cx) Element {
					m := mode.Get(cx)
					th := LightTheme()
					envVal := "old"
					if m != "live" {
						th = DarkTheme()
						envVal = "new"
					}
					if m == "unmount" {
						return WithTheme(th, WithEnvironment(ek, envVal, Div().Style(NewStyle().Width(100).Height(60).Build())))
					}
					st := NewStyle().Width(100).Height(60)
					if m == "hidden" {
						st = st.Hidden(true)
					}
					if m == "activeHidden" {
						st = st.Active(NewStyle().Hidden(true).Build())
					}
					d := Div().Style(st.Build()).OnDrag(func(cx *Cx, ev DragEvent) {
						gotEvents = append(gotEvents, ev)
						if ev.Phase == DragCancel {
							gotEnv = ReadEnvironment(cx, ek)
							gotBg = cx.Theme().Background
						}
					})
					if m == "disabled" {
						d = d.Disabled(true)
					}
					return WithTheme(th, WithEnvironment(ek, envVal, d))
				})
				hc := newPointerTestHeadless(t, root, 100, 60)
				hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
				hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierAlt, Position: Point{X: 30, Y: 10}})
				mode.Set(nextMode)
				hc.Frame()
				if len(gotEvents) != 3 || gotEvents[2].Phase != DragCancel || gotEvents[2].Modifiers != ModifierAlt {
					t.Fatalf("%s events = %+v", nextMode, gotEvents)
				}
				if gotEnv != "old" || gotBg != LightTheme().Background {
					t.Fatalf("%s snapshot env=%q bg=%+v, want old/Light", nextMode, gotEnv, gotBg)
				}
				hc.Frame()
				assertOracleClean(t, hc)
			})
		}
	})

	t.Run("same_slot_replacement_and_same_node_closure_swap", func(t *testing.T) {
		version := NewState(0)
		var v0Log, v1Log, v2Log []DragPhase
		root := Func(func(cx *Cx) Element {
			v := version.Get(cx)
			if v == 0 {
				return Div().Key("a").Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(_ *Cx, ev DragEvent) {
					v0Log = append(v0Log, ev.Phase)
				})
			}
			if v == 1 {
				// Same NodeID, new closure: drag must continue uninterrupted.
				return Div().Key("a").Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(_ *Cx, ev DragEvent) {
					v1Log = append(v1Log, ev.Phase)
				})
			}
			// Different key replaces slot with a new NodeID: old drag cancels with zero event to new node.
			return Div().Key("b").Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(_ *Cx, ev DragEvent) {
				v2Log = append(v2Log, ev.Phase)
			})
		})
		hc := newPointerTestHeadless(t, root, 100, 60)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 10}})
		version.Set(1)
		hc.Frame()
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 10}})
		if !slices.Equal(v0Log, []DragPhase{DragStart, DragMove}) || !slices.Equal(v1Log, []DragPhase{DragMove}) {
			t.Fatalf("same-NodeID swap: v0=%v v1=%v", v0Log, v1Log)
		}
		version.Set(2)
		hc.Frame()
		if !slices.Equal(v1Log, []DragPhase{DragMove, DragCancel}) || len(v2Log) != 0 {
			t.Fatalf("slot replacement: v1=%v v2=%v", v1Log, v2Log)
		}
		assertOracleClean(t, hc)
	})

	t.Run("pending_drag_unmount_silently_clears", func(t *testing.T) {
		show := NewState(true)
		var dragLog []DragPhase
		hc := newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			if !show.Get(cx) {
				return Div().Style(NewStyle().Width(100).Height(60).Build())
			}
			return Div().Key("pend").Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(_ *Cx, ev DragEvent) {
				dragLog = append(dragLog, ev.Phase)
			})
		}), 100, 60)
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		show.Set(false)
		hc.Frame()
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 40, Y: 10}})
		if len(dragLog) != 0 {
			t.Fatalf("pending drag unmount emitted events: %v", dragLog)
		}
		assertOracleClean(t, hc)
	})
}

func TestOnDragReentryAndPanicWakeSafety(t *testing.T) {
	t.Run("dragStart_reentry_blocks_same_tick_move_and_dragEnd_close_no_cancel", func(t *testing.T) {
		for _, action := range []string{"hide", "frame", "deactivate", "close"} {
			var log []DragPhase
			show := NewState(true)
			var hc *headlessCore
			hc = newPointerTestHeadless(t, Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().Style(NewStyle().Width(100).Height(60).Build())
				}
				return Div().Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(_ *Cx, ev DragEvent) {
					log = append(log, ev.Phase)
					if ev.Phase == DragStart {
						switch action {
						case "hide":
							hc.win.hide()
						case "frame":
							show.Set(false)
							hc.Frame()
						case "deactivate":
							hc.win.setActive(false)
						case "close":
							hc.Close()
						}
					}
				})
			}), 100, 60)
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 10}})
			want := []DragPhase{DragStart, DragCancel}
			if action == "close" {
				want = []DragPhase{DragStart}
			}
			if !slices.Equal(log, want) {
				t.Fatalf("%s DragStart reentry log = %v, want %v", action, log, want)
			}
		}

		// CapturePointer + ReleasePointer inside DragMove keeps dragActive alive.
		var capInMove CaptureHandle
		var moveLog []DragPhase
		moveRef := NewRef()
		var hcMove *headlessCore
		hcMove = newPointerTestHeadless(t, Div().Ref(moveRef).Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(cx *Cx, ev DragEvent) {
			moveLog = append(moveLog, ev.Phase)
			if ev.Phase == DragMove && !capInMove.Valid() {
				capInMove = cx.CapturePointer(moveRef.NodeID(), ev.PointerID, nil)
				hcMove.win.releasePointer(capInMove)
			}
		}), 100, 60)
		hcMove.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hcMove.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 10}})
		hcMove.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 10}})
		hcMove.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 35, Y: 10}})
		if !capInMove.Valid() || !slices.Equal(moveLog, []DragPhase{DragStart, DragMove, DragMove, DragEnd}) {
			t.Fatalf("DragMove capture+release: capValid=%v log=%v", capInMove.Valid(), moveLog)
		}
		assertOracleClean(t, hcMove)

		// DragEnd Consume-Before-Notify: hide/close inside DragEnd emits zero duplicate DragCancel.
		for _, mode := range []string{"hide", "close"} {
			var log []DragPhase
			var hc *headlessCore
			hc = newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(60).Build()).OnDrag(func(_ *Cx, ev DragEvent) {
				log = append(log, ev.Phase)
				if ev.Phase == DragEnd {
					if mode == "hide" {
						hc.win.hide()
					} else {
						hc.Close()
					}
				}
			}), 100, 60)
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
			hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 10}})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 10}})
			if !slices.Equal(log, []DragPhase{DragStart, DragMove, DragEnd}) {
				t.Fatalf("DragEnd %s log = %v, want [dragStart dragMove dragEnd]", mode, log)
			}
		}
	})

	t.Run("full_cancel_and_silent_retire_with_active_drag", func(t *testing.T) {
		var order []string
		var cancelMods Modifiers
		var cancelDelta Point
		ref := NewRef()
		root := Div().Ref(ref).Style(NewStyle().Width(100).Height(80).Active(NewStyle().Background(RGB(0x445566)).Build()).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				switch ev.Phase {
				case PointerCancel:
					order = append(order, "cancel")
				case PointerLeave:
					order = append(order, "leave")
				default:
				}
				return false
			}).
			OnDrag(func(cx *Cx, ev DragEvent) {
				if ev.Phase == DragStart {
					cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { order = append(order, "onLost") })
				}
				if ev.Phase == DragCancel {
					order = append(order, "dragCancel")
					cancelMods = ev.Modifiers
					cancelDelta = ev.Delta
				}
			})
		hc := newPointerTestHeadless(t, root, 100, 80)
		node := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 10}})
		order = nil
		hc.win.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonNone, Modifiers: ModifierShift | ModifierAlt})
		if !slices.Equal(order, []string{"cancel", "dragCancel", "onLost", "leave"}) {
			t.Fatalf("full cancel order = %v, want [cancel dragCancel onLost leave]", order)
		}
		if cancelMods != (ModifierShift|ModifierAlt) || cancelDelta != (Point{}) || node.flags&flagHasActive != 0 {
			t.Fatalf("full cancel payload: mods=%v delta=%+v active=%v", cancelMods, cancelDelta, node.flags&flagHasActive != 0)
		}
		hc.Frame()
		assertOracleClean(t, hc)

		// Live-tree silent retirement clears dragActive :active flag with zero callbacks or queued post-events.
		silentCallbacks := 0
		silentRef := NewRef()
		hcSilent := newPointerTestHeadless(t, Div().Ref(silentRef).Style(NewStyle().Width(100).Height(80).Active(NewStyle().Background(RGB(0x556677)).Build()).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel || ev.Phase == PointerLeave {
					silentCallbacks++
				}
				return false
			}).
			OnDrag(func(_ *Cx, ev DragEvent) {
				if ev.Phase == DragCancel {
					silentCallbacks++
				}
			}), 100, 80)
		silentNode := hcSilent.win.pipeline.tree.arena.resolve(silentRef.NodeID())
		hcSilent.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hcSilent.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 10}})
		if silentNode.flags&flagHasActive == 0 {
			t.Fatal("expected flagHasActive before retireAll(deliverySilent)")
		}
		silentCallbacks = 0
		hcSilent.win.input.retireAll(deliverySilent)
		if silentNode.flags&flagDead != 0 || silentNode.flags&flagHasActive != 0 || hcSilent.win.pipeline.lifecycle.hasPostEvents() || len(hcSilent.win.input.pointers) != 0 || silentCallbacks != 0 {
			t.Fatalf("retireAll(deliverySilent): dead=%v active=%v hasPost=%v ptrs=%d cbs=%d",
				silentNode.flags&flagDead != 0, silentNode.flags&flagHasActive != 0, hcSilent.win.pipeline.lifecycle.hasPostEvents(), len(hcSilent.win.input.pointers), silentCallbacks)
		}

		// End-to-end Close() while dragActive emits zero callbacks and clears all pointer sessions.
		closeCallbacks := 0
		hcClose := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()).
			OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel || ev.Phase == PointerLeave {
					closeCallbacks++
				}
				return false
			}).
			OnDrag(func(_ *Cx, ev DragEvent) {
				if ev.Phase == DragCancel {
					closeCallbacks++
				}
			}), 100, 80)
		hcClose.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
		hcClose.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 25, Y: 10}})
		closeCallbacks = 0
		hcClose.Close()
		if closeCallbacks != 0 || len(hcClose.win.input.pointers) != 0 {
			t.Fatalf("Close during dragActive: cbs=%d ptrs=%d", closeCallbacks, len(hcClose.win.input.pointers))
		}
	})

	t.Run("handleMove_panics_abort_drag_and_wake_next_frame", func(t *testing.T) {
		for _, site := range []string{"pending_move", "active_noncap_move", "active_cap_move", "active_hover_leave", "active_hover_enter", "drag_start", "drag_move"} {
			t.Run(site, func(t *testing.T) {
				var dragLog []DragPhase
				wakes := 0
				ref := NewRef()
				panicArmed := false
				boxA := Div().Ref(ref).Style(NewStyle().Absolute().Left(0).Top(0).Width(100).Height(80).Active(NewStyle().Background(RGB(0x111111)).Build()).Build()).
					OnPointer(func(cx *Cx, ev PointerEvent) bool {
						if !panicArmed {
							return false
						}
						if site == "pending_move" && ev.Phase == PointerMove {
							panic("pending-move-panic")
						}
						if site == "active_noncap_move" && ev.Phase == PointerMove {
							panic("active-noncap-panic")
						}
						if site == "active_cap_move" && ev.Phase == PointerMove {
							panic("active-cap-panic")
						}
						if site == "active_hover_leave" && ev.Phase == PointerLeave {
							panic("hover-leave-panic")
						}
						return false
					}).
					OnDrag(func(cx *Cx, ev DragEvent) {
						dragLog = append(dragLog, ev.Phase)
						if site == "active_cap_move" && ev.Phase == DragStart {
							cx.CapturePointer(ref.NodeID(), ev.PointerID, nil)
						}
						if site == "drag_start" && ev.Phase == DragStart && panicArmed {
							panic("drag-start-panic")
						}
						if site == "drag_move" && ev.Phase == DragMove && panicArmed {
							panic("drag-move-panic")
						}
					})
				boxB := Div().Style(NewStyle().Absolute().Left(110).Top(0).Width(80).Height(80).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						if panicArmed && site == "active_hover_enter" && ev.Phase == PointerEnter {
							panic("hover-enter-panic")
						}
						return false
					})
				hc := newPointerTestHeadless(t, Div(boxA, boxB).Style(NewStyle().Width(200).Height(100).Build()), 200, 100)
				hc.win.setOnNeedsFrame(func() { wakes++ })
				node := hc.win.pipeline.tree.arena.resolve(ref.NodeID())

				hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
				if site != "pending_move" && site != "drag_start" {
					hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
				}
				wakes = 0
				panicArmed = true
				targetPos := Point{X: 40, Y: 20}
				if site == "active_hover_leave" || site == "active_hover_enter" {
					targetPos = Point{X: 120, Y: 20}
				}
				var recovered any
				func() {
					defer func() { recovered = recover() }()
					hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: targetPos})
				}()
				if recovered == nil {
					t.Fatal("expected panic")
				}
				panicArmed = false
				if site == "pending_move" {
					if node.flags&flagHasActive == 0 {
						t.Fatal("pending_move panic must keep default press :active intact")
					}
					if len(dragLog) != 0 {
						t.Fatalf("pending_move panic emitted drag events: %v", dragLog)
					}
					return
				}
				if site == "active_cap_move" {
					if node.flags&flagHasActive == 0 {
						t.Fatal("active_cap_move panic must keep explicit capture :active intact")
					}
				} else if node.flags&flagHasActive != 0 {
					t.Fatal("expected flagHasActive cleared after handleMove panic")
				}
				if wakes == 0 {
					t.Fatal("expected onNeedsFrame wake after dragActive panic")
				}
				hc.Frame()
				if len(dragLog) == 0 || dragLog[len(dragLog)-1] != DragCancel {
					t.Fatalf("expected DragCancel delivered on next Frame, got %v", dragLog)
				}
				before := len(dragLog)
				hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 50, Y: 20}})
				if len(dragLog) != before {
					t.Fatalf("subsequent Move after panic emitted drag events: %v", dragLog)
				}
			})
		}
	})

	t.Run("up_reentry_panic_and_dragEnd_panic_preserve_order", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			typ    PointerType
			id     PointerID
			cap    bool
			action string
			want   []string
		}{
			{"cap_hide", PointerMouse, MousePointerID, true, "hide", []string{"up", "dragCancel", "onLost", "leave"}},
			{"cap_close", PointerMouse, MousePointerID, true, "close", []string{"up"}},
			{"cap_panic", PointerMouse, MousePointerID, true, "panic", []string{"up", "dragCancel", "onLost"}},
			{"cap_frame_unmount", PointerMouse, MousePointerID, true, "frame_unmount", []string{"up", "dragCancel", "onLost", "leave"}},
			{"touch_hide", PointerTouch, 1, false, "hide", []string{"up", "dragCancel", "leave"}},
			{"touch_close", PointerTouch, 1, false, "close", []string{"up"}},
			{"touch_panic", PointerTouch, 1, false, "panic", []string{"up", "dragCancel", "leave"}},
			{"touch_frame_unmount", PointerTouch, 1, false, "frame_unmount", []string{"up", "dragCancel", "leave"}},
			{"dragEnd_panic_cap", PointerTouch, 2, true, "dragEndPanic", []string{"up", "dragEnd", "onLost", "leave"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var log []string
				wakes := 0
				show := NewState(true)
				ref := NewRef()
				var hc *headlessCore
				target := Div().Ref(ref).Style(NewStyle().Width(100).Height(80).Build()).
					OnPointer(func(_ *Cx, ev PointerEvent) bool {
						switch ev.Phase {
						case PointerUp:
							log = append(log, "up")
							switch tc.action {
							case "hide":
								hc.win.hide()
							case "close":
								hc.Close()
							case "frame_unmount":
								show.Set(false)
								hc.Frame()
							case "panic":
								panic("up-panic")
							}
						case PointerLeave:
							log = append(log, "leave")
						default:
						}
						return false
					}).
					OnDrag(func(cx *Cx, ev DragEvent) {
						if ev.Phase == DragStart && tc.cap {
							cx.CapturePointer(ref.NodeID(), ev.PointerID, func(*Cx) { log = append(log, "onLost") })
						}
						if ev.Phase == DragCancel && tc.action == "frame_unmount" {
							if hc.win.pipeline.tree.arena.resolve(ref.NodeID()) != nil {
								t.Fatal("frame_unmount DragCancel expected unmounted target")
							}
							if ev.TargetSize != (Size{Width: 100, Height: 80}) {
								t.Fatalf("frame_unmount offline TargetSize = %+v, want 100x80", ev.TargetSize)
							}
						}
						if ev.Phase == DragEnd || ev.Phase == DragCancel {
							log = append(log, ev.Phase.String())
						}
						if ev.Phase == DragEnd && tc.action == "dragEndPanic" {
							panic("drag-end-panic")
						}
					})
				hc = newPointerTestHeadless(t, Func(func(cx *Cx) Element {
					return When(show.Get(cx), target)
				}), 100, 80)
				hc.win.setOnNeedsFrame(func() { wakes++ })
				hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: tc.typ, PointerID: tc.id, Button: PointerButtonPrimary, Position: Point{X: 10, Y: 10}})
				hc.win.sendPointer(PointerEvent{Phase: PointerMove, Type: tc.typ, PointerID: tc.id, Position: Point{X: 25, Y: 10}})
				log = nil
				wakes = 0
				if tc.action == "panic" || tc.action == "dragEndPanic" {
					var rec any
					func() {
						defer func() { rec = recover() }()
						hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: tc.typ, PointerID: tc.id, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 10}})
					}()
					if rec == nil {
						t.Fatal("expected panic")
					}
					if wakes == 0 {
						t.Fatal("expected onNeedsFrame wake on Up/DragEnd panic")
					}
					hc.Frame()
				} else {
					hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: tc.typ, PointerID: tc.id, Button: PointerButtonPrimary, Position: Point{X: 30, Y: 10}})
				}
				if !slices.Equal(log, tc.want) {
					t.Fatalf("%s log = %v, want %v", tc.name, log, tc.want)
				}
				if tc.action != "close" {
					assertOracleClean(t, hc)
				}
			})
		}
	})
}

type contextMenuWrapComp struct{ child Element }

func (w *contextMenuWrapComp) Build(*Cx) Element { return w.child }

func TestOnContextMenuPoliciesWrappersAndSuppression(t *testing.T) {
	t.Run("pure_onContextMenu_touch_ignored_wrappers_clip_and_disabled", func(t *testing.T) {
		var order []string
		var gotEv ContextMenuEvent
		var captureResult CaptureHandle
		childRef := NewRef()
		innerChild := Mount(func(*InitContext) *contextMenuWrapComp {
			return &contextMenuWrapComp{
				child: ErrorBoundary(func(*Cx) Element {
					return Func(func(*Cx) Element {
						return Div().Ref(childRef).Style(NewStyle().Absolute().Left(10).Top(10).Width(80).Height(60).Build()).
							OnContextMenu(func(_ *Cx, ev ContextMenuEvent) bool {
								order = append(order, "self")
								return false
							})
					})
				}, func(error, func()) Element { return nil }),
			}
		})
		root := Div(
			Div(
				OnContextMenu(func(_ *Cx, ev ContextMenuEvent) bool {
					order = append(order, "outer")
					gotEv = ev
					return true
				}, OnContextMenu(func(cx *Cx, ev ContextMenuEvent) bool {
					order = append(order, "inner")
					captureResult = cx.CapturePointer(childRef.NodeID(), MousePointerID, nil)
					return false
				}, innerChild)),
				Div().Style(NewStyle().Absolute().Left(10).Top(80).Width(60).Height(30).Build()).Disabled(true),
			).Style(NewStyle().Absolute().Left(10).Top(10).Width(60).Height(50).OverflowHidden().Build()).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
					order = append(order, "parent")
					return true
				}),
		).Style(NewStyle().Width(200).Height(150).Build())
		hc := newPointerTestHeadless(t, root, 200, 150)

		// Touch Secondary does not trigger OnContextMenu.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerTouch, PointerID: 1, Button: PointerButtonSecondary, Position: Point{X: 30, Y: 30}})
		if len(order) != 0 {
			t.Fatalf("touch triggered OnContextMenu: %v", order)
		}

		// Mouse Secondary bubbles self -> inner -> outer, blocks CapturePointer, and reports clipped AnchorRect.
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Modifiers: ModifierShift | ModifierAlt, Position: Point{X: 30, Y: 30}})
		if !slices.Equal(order, []string{"self", "inner", "outer"}) {
			t.Fatalf("wrapper bubble order = %v, want [self inner outer]", order)
		}
		if captureResult.Valid() {
			t.Fatal("CapturePointer must fail inside OnContextMenu")
		}
		if gotEv.Source != ContextMenuPointer || gotEv.AnchorNode != childRef.NodeID() || !gotEv.Modifiers.Contains(ModifierShift|ModifierAlt) {
			t.Fatalf("unexpected ContextMenuEvent: %+v", gotEv)
		}
		// Clipped AnchorRect = child(20,20,80,60) ∩ parent(10,10,60,50) = (20,20,50,40).
		wantRect := Rect{X: 20, Y: 20, Width: 50, Height: 40}
		if gotEv.AnchorRect != wantRect {
			t.Fatalf("AnchorRect = %+v, want %+v", gotEv.AnchorRect, wantRect)
		}
		assertPointNear(t, "LocalPosition", gotEv.LocalPosition, Point{X: 10, Y: 10}, 0)

		// Disabled child blocks bubbling to parent.
		order = nil
		hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 30, Y: 30}})
		hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 25, Y: 95}})
		if len(order) != 0 {
			t.Fatalf("disabled child bubbled context menu: %v", order)
		}
		assertOracleClean(t, hc)
	})

	t.Run("onDown_cancel_pairing_cross_frame_ghost_up_and_panic_wake", func(t *testing.T) {
		for _, mode := range []string{"consume", "frame_true", "frame_false", "frame_panic"} {
			t.Run(mode, func(t *testing.T) {
				menuOpen := NewState(false)
				var aLog, mLog []PointerPhase
				var aCancelBtn PointerButton
				var aCancelBtns PointerButtons
				wakes := 0
				aRef := NewRef()
				var hc *headlessCore
				root := Func(func(cx *Cx) Element {
					if menuOpen.Get(cx) {
						return Div().Key("menu").Style(NewStyle().Width(100).Height(80).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
							mLog = append(mLog, ev.Phase)
							return false
						})
					}
					return Div().Key("anchor").Ref(aRef).Style(NewStyle().Width(100).Height(80).Build()).
						OnPointer(func(_ *Cx, ev PointerEvent) bool {
							aLog = append(aLog, ev.Phase)
							if ev.Phase == PointerCancel {
								aCancelBtn = ev.Button
								aCancelBtns = ev.Buttons
							}
							return false
						}).
						OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
							switch mode {
							case "consume":
								return true
							case "frame_true":
								menuOpen.Set(true)
								hc.Frame()
								return true
							case "frame_false":
								menuOpen.Set(true)
								hc.Frame()
								return false
							case "frame_panic":
								panic("menu-panic")
							}
							return false
						})
				})
				hc = newPointerTestHeadless(t, root, 100, 80)
				hc.win.setOnNeedsFrame(func() { wakes++ })

				if mode == "frame_panic" {
					var rec any
					func() {
						defer func() { rec = recover() }()
						hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
					}()
					if rec == nil || wakes == 0 {
						t.Fatalf("frame_panic: rec=%v wakes=%d", rec, wakes)
					}
					hc.Frame()
				} else {
					hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
				}

				wantALog := []PointerPhase{PointerEnter, PointerDown, PointerCancel}
				if mode == "frame_true" || mode == "frame_false" {
					wantALog = []PointerPhase{PointerEnter, PointerDown, PointerCancel, PointerLeave}
				}
				if !slices.Equal(aLog, wantALog) {
					t.Fatalf("%s aLog = %v, want %v", mode, aLog, wantALog)
				}
				if mode == "consume" || mode == "frame_panic" {
					if aCancelBtn != PointerButtonSecondary || aCancelBtns != PointerButtonsNone {
						t.Fatalf("%s cancel btn=%v btns=%#x", mode, aCancelBtn, aCancelBtns)
					}
				}
				// Following Up is swallowed (no ghost Up on A or newly mounted menu M).
				hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
				if slices.Contains(mLog, PointerUp) || slices.Contains(mLog, PointerDown) || slices.Contains(aLog, PointerUp) {
					t.Fatalf("%s leaked ghost Up: aLog=%v mLog=%v", mode, aLog, mLog)
				}
				// Control group: verify M receives normal pointer events at the same coordinate.
				if mode == "frame_true" || mode == "frame_false" {
					hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
					hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
					if !slices.Contains(mLog, PointerUp) {
						t.Fatalf("%s control group missed Up on M: %v", mode, mLog)
					}
				}
			})
		}

		// Wrapper closure check: if self OnContextMenu commits a Frame() returning false, stale wrapper does not run.
		staleRan := false
		dirtyTick := NewState(0)
		var hcWrap *headlessCore
		hcWrap = newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			_ = dirtyTick.Get(cx)
			return OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
				staleRan = true
				return true
			}, Div().Style(NewStyle().Width(100).Height(80).Build()).OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
				dirtyTick.Set(1)
				hcWrap.Frame()
				return false
			}))
		}), 100, 80)
		hcWrap.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if staleRan {
			t.Fatal("stale wrapper ran after self OnContextMenu committed Frame()")
		}

		// Window exit reentry (hide / close) inside OnContextMenu must exit finalizeContextMenuTakeover early.
		for _, mode := range []string{"hide", "close"} {
			cancelCount := 0
			var hcExit *headlessCore
			hcExit = newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerCancel {
						cancelCount++
					}
					return false
				}).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
					if mode == "hide" {
						hcExit.win.hide()
					} else {
						hcExit.Close()
					}
					return true
				}), 100, 80)
			hcExit.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
			wantCancels := 1
			if mode == "close" {
				wantCancels = 0
			}
			if cancelCount != wantCancels || len(hcExit.win.input.pointers) != 0 {
				t.Fatalf("onContextMenu %s reentry: cancels=%d ptrs=%d, want %d/0", mode, cancelCount, len(hcExit.win.input.pointers), wantCancels)
			}
		}
	})

	t.Run("suppressed_button_capture_exit_and_chord_pressure", func(t *testing.T) {
		var capOK bool
		var cancelCount, upCount int
		var leavePressures []float32
		ref := NewRef()
		root := Div(
			Div().Ref(ref).Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool { return true }).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerCancel {
						cancelCount++
					}
					if ev.Phase == PointerUp {
						upCount++
					}
					if ev.Phase == PointerMove && ev.Modifiers == ModifierShift {
						capOK = cx.CapturePointer(ref.NodeID(), ev.PointerID, nil).Valid()
					}
					if ev.Phase == PointerLeave && ev.Buttons != 0 {
						leavePressures = append(leavePressures, ev.Pressure)
					}
					return false
				}),
		).Style(NewStyle().Width(200).Height(100).Build())
		hc := newPointerTestHeadless(t, root, 200, 100)
		w := hc.win
		w.input.ctrlPrimaryContextMenu = true

		// CapturePointer on suppressed Secondary returns zero handle.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		capOK = true
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierShift, Position: Point{X: 25, Y: 20}})
		if capOK {
			t.Fatal("CapturePointer must reject suppressedUpButtons")
		}

		// Exit paths for suppressedUpButtons: single-button Cancel, full Cancel, and new Down on same button.
		for _, exit := range []string{"single_cancel", "full_cancel", "new_down"} {
			if exit != "single_cancel" {
				w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
			}
			if got := w.input.pointers[0].secondary.suppressedUpButtons; got != PointerButtonsSecondary {
				t.Fatalf("%s precondition: suppressedUpButtons = %#x, want %#x", exit, got, PointerButtonsSecondary)
			}
			cancelBefore := cancelCount
			switch exit {
			case "single_cancel":
				w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary})
			case "full_cancel":
				w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonNone})
			case "new_down":
				w.input.contextMenuPolicy = contextMenuOnUp
				w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
				w.input.contextMenuPolicy = contextMenuOnDown
			}
			if got := w.input.pointers[0].secondary.suppressedUpButtons; got != PointerButtonsNone {
				t.Fatalf("%s: suppressedUpButtons not cleared immediately: %#x", exit, got)
			}
			if cancelCount != cancelBefore {
				t.Fatalf("%s: unexpected duplicate OnPointerCancel (%d -> %d)", exit, cancelBefore, cancelCount)
			}
			if exit != "new_down" {
				w.input.contextMenuPolicy = contextMenuOnUp
				w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
			}
			capOK = false
			w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Modifiers: ModifierShift, Position: Point{X: 25, Y: 20}})
			if !capOK {
				t.Fatalf("%s: expected CapturePointer to succeed after clearing suppression", exit)
			}
			w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
			if exit != "new_down" {
				w.input.contextMenuPolicy = contextMenuOnDown
			}
			if w.input.pointers[0].secondary.suppressedUpButtons != PointerButtonsNone {
				t.Fatalf("%s: suppressedUpButtons not cleared after Up: %#x", exit, w.input.pointers[0].secondary.suppressedUpButtons)
			}
		}

		// Releasing suppressed Secondary while Primary is held sends hover Leave with Pressure == 0.5.
		leavePressures = nil
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 150, Y: 50}})
		if !slices.Equal(leavePressures, []float32{0.5}) {
			t.Fatalf("suppressed chord Up leave pressures = %v, want [0.5]", leavePressures)
		}
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 150, Y: 50}})

		// Dual suppression (Secondary + Ctrl+Primary) in both release orders swallows both ghost Ups.
		for _, first := range []PointerButton{PointerButtonSecondary, PointerButtonPrimary} {
			second := PointerButtonPrimary
			if first == PointerButtonPrimary {
				second = PointerButtonSecondary
			}
			w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
			w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
			wantMask := PointerButtonsSecondary | PointerButtonsPrimary
			if got := w.input.pointers[0].secondary.suppressedUpButtons; got != wantMask {
				t.Fatalf("dual suppression precondition first=%v: mask=%#x, want %#x", first, got, wantMask)
			}
			upCount = 0
			w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: first, Position: Point{X: 20, Y: 20}})
			w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: second, Position: Point{X: 20, Y: 20}})
			if upCount != 0 || w.input.pointers[0].secondary.suppressedUpButtons != PointerButtonsNone {
				t.Fatalf("dual suppression failed for first=%v: upCount=%d mask=%#x", first, upCount, w.input.pointers[0].secondary.suppressedUpButtons)
			}
		}

		// Releasing suppressed Secondary while Primary holds capture does not disturb capture or hoverChain.
		var capLostChord int
		hcCap := newPointerTestHeadless(t, Div(
			Div().Style(NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build()).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool { return true }).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if ev.Phase == PointerDown && ev.Button == PointerButtonPrimary {
						cx.CapturePointer(ev.Target, ev.PointerID, func(*Cx) { capLostChord++ })
					}
					return false
				}),
		).Style(NewStyle().Width(200).Height(100).Build()), 200, 100)
		hcCap.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		hcCap.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		hoverBefore := slices.Clone(hcCap.win.input.hoverChain)
		hcCap.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 150, Y: 50}})
		if capLostChord != 0 || !slices.Equal(hcCap.win.input.hoverChain, hoverBefore) {
			t.Fatalf("suppressed Up broke capture/hover: capLost=%d hover=%v->%v", capLostChord, hoverBefore, hcCap.win.input.hoverChain)
		}

		// M1.3a-2a P2-1: handleLeave while button is held supplies Pressure == 0.5.
		leavePressures = nil
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerLeave, Type: PointerMouse, PointerID: MousePointerID, Pressure: 0})
		if !slices.Equal(leavePressures, []float32{0.5}) {
			t.Fatalf("handleLeave with held button pressures = %v, want [0.5]", leavePressures)
		}
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
	})

	t.Run("onUp_policy_anchor_stability_cancellation_and_ctrl_primary", func(t *testing.T) {
		var menuEvents []ContextMenuEvent
		var bTriggered bool
		var clicks, dbls int
		var drags []DragPhase
		var onLeaveRevoke, consumeUpOnly bool
		showA := NewState(true)
		leaveTick := NewState(0)
		aRef := NewRef()
		var hc *headlessCore
		root := Func(func(cx *Cx) Element {
			_ = leaveTick.Get(cx)
			var aEl Element
			if showA.Get(cx) {
				aEl = Div().Ref(aRef).Style(NewStyle().Absolute().Left(0).Top(0).Width(60).Height(60).Build()).
					OnClick(func(*Cx) { clicks++ }).
					OnDoubleClick(func(*Cx) { dbls++ }).
					OnDrag(func(_ *Cx, ev DragEvent) { drags = append(drags, ev.Phase) }).
					OnPointer(func(cx *Cx, ev PointerEvent) bool {
						if onLeaveRevoke && ev.Phase == PointerLeave {
							leaveTick.Set(leaveTick.Get(cx) + 1)
							hc.Frame()
						}
						return consumeUpOnly && ev.Phase == PointerUp
					})
			}
			bEl := Div().Style(NewStyle().Absolute().Left(60).Top(0).Width(60).Height(60).Build()).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
					bTriggered = true
					return true
				})
			return Div(aEl, bEl).Style(NewStyle().Width(200).Height(100).Build()).
				OnContextMenu(func(_ *Cx, ev ContextMenuEvent) bool {
					menuEvents = append(menuEvents, ev)
					return true
				})
		})
		hc = newPointerTestHeadless(t, root, 200, 100)
		w := hc.win
		w.input.contextMenuPolicy = contextMenuOnUp
		w.input.ctrlPrimaryContextMenu = true

		// Down on A, slide 2 px onto sibling B, Up: common parent P fires with AnchorNode==A and AnchorRect==rect(A); B does not fire.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 59, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatal("onUp policy must not fire on Down")
		}
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 61, Y: 20}})
		if bTriggered || len(menuEvents) != 1 || menuEvents[0].AnchorNode != aRef.NodeID() || menuEvents[0].AnchorRect != (Rect{X: 0, Y: 0, Width: 60, Height: 60}) {
			t.Fatalf("onUp sibling slide: b=%v events=%+v", bTriggered, menuEvents)
		}

		// Move >= 4 px then return to start before Up proves handleMoveBody cancels pending menu early.
		menuEvents = nil
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 24, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatalf("move >= 4px then return failed to cancel pending menu: %+v", menuEvents)
		}

		// OnPointerLeave committing Frame() during Move >= 4 px still leaves pending menu cancelled on return Up.
		menuEvents = nil
		onLeaveRevoke = true
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		genBefore := w.input.commitGen
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 70, Y: 20}})
		onLeaveRevoke = false
		if w.input.commitGen <= genBefore {
			t.Fatalf("expected commitGen to advance during OnPointerLeave Frame(): %d -> %d", genBefore, w.input.commitGen)
		}
		w.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatalf("leave-revoked move >= 4px failed to cancel pending menu: %+v", menuEvents)
		}

		// Consuming only PointerUp (< 4 px) blocks contextMenuOnUp.
		menuEvents = nil
		consumeUpOnly = true
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		consumeUpOnly = false
		if len(menuEvents) != 0 {
			t.Fatalf("consumed Up leaked contextMenuOnUp: %+v", menuEvents)
		}

		// Jump >= 4 px directly on Up (zero Move) also cancels pending menu.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 24, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatalf("direct jump >= 4px Up failed to cancel pending menu: %+v", menuEvents)
		}

		// Up outside viewport with distSq < 16 hits dispatchPendingContextMenuOnUp upHit == nil guard.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 2, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: -1, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatalf("out-of-viewport Up fired pending menu: %+v", menuEvents)
		}

		// Single-button cancel clears pending menu.
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerCancel, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatalf("single-button cancel failed to clear pending menu: %+v", menuEvents)
		}

		// Ctrl+Primary consumes menu and blocks click/double-click/drag.
		clicks, dbls, drags = 0, 0, nil
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
		if len(menuEvents) != 1 || clicks != 0 || dbls != 0 || len(drags) != 0 {
			t.Fatalf("ctrl+primary onUp: menus=%d clicks=%d dbls=%d drags=%v", len(menuEvents), clicks, dbls, drags)
		}

		// Intermediate Frame() unmounting anchor silently clears pending slot.
		menuEvents = nil
		w.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		showA.Set(false)
		hc.Frame()
		w.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if len(menuEvents) != 0 {
			t.Fatalf("unmounted anchor fired pending menu: %+v", menuEvents)
		}

		// Ctrl+Primary under contextMenuOnDown returning false falls through to normal click/drag.
		showA.Set(true)
		hc.Frame()
		w.input.contextMenuPolicy = contextMenuOnDown
		hcPass := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(60).Build()).
			OnClick(func(*Cx) { clicks++ }).
			OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool { return false }), 100, 60)
		hcPass.win.input.ctrlPrimaryContextMenu = true
		clicks = 0
		hcPass.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
		hcPass.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
		if clicks != 1 {
			t.Fatalf("unconsumed ctrl+primary onDown clicks = %d, want 1", clicks)
		}

		// OnContextMenu under contextMenuOnUp that commits Frame() and returns false must not fire OnClick.
		revokedClicks := 0
		revokedTick := NewState(0)
		var hcRevoked *headlessCore
		hcRevoked = newPointerTestHeadless(t, Func(func(cx *Cx) Element {
			_ = revokedTick.Get(cx)
			return Div().Style(NewStyle().Width(100).Height(60).Build()).
				OnClick(func(*Cx) { revokedClicks++ }).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
					revokedTick.Set(1)
					hcRevoked.Frame()
					return false
				})
		}), 100, 60)
		hcRevoked.win.input.contextMenuPolicy = contextMenuOnUp
		hcRevoked.win.input.ctrlPrimaryContextMenu = true
		hcRevoked.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
		hcRevoked.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Modifiers: ModifierControl, Position: Point{X: 20, Y: 20}})
		if revokedClicks != 0 {
			t.Fatalf("revoked onUp ctrl+primary leaked click: %d", revokedClicks)
		}
		assertOracleClean(t, hc)
	})
}
