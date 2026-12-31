package widgets_test

import (
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func movePointer(h *dev.Headless, x, y float32) {
	h.SendPointer(core.PointerEvent{
		Phase:     core.PointerMove,
		Type:      core.PointerMouse,
		Primary:   true,
		PointerID: core.MousePointerID,
		Position:  core.Point{X: x, Y: y},
	})
	h.Settle()
}

func TestMenuAimSafeTriangleGraceAndEscape(t *testing.T) {
	t.Parallel()

	t.Run("diagonal_move_holds_submenu_until_grace_expires", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.MenuButton("File",
				widgets.MenuItem{
					ID:    "export",
					Title: "Export",
					Items: []widgets.MenuItem{
						{ID: "pdf", Title: "PDF"},
						{ID: "png", Title: "PNG"},
						{ID: "svg", Title: "SVG"},
					},
				},
				widgets.MenuItem{ID: "print", Title: "Print"},
				widgets.MenuItem{ID: "close", Title: "Close"},
			).ID("file").Element(),
			dev.WithSize(600, 400),
			dev.WithManualClock(),
		)
		defer h.Close()

		if err := h.Click("file"); err != nil {
			t.Fatalf("Click(file): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("file/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()

		expInfo, err := dev.InspectPath(h, "file/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(export): %v", err)
		}
		printInfo, err := dev.InspectPath(h, "file/menu/print")
		if err != nil {
			t.Fatalf("InspectPath(print): %v", err)
		}
		subInfo, err := dev.InspectPath(h, "file/menu/export/menu")
		if err != nil {
			t.Fatalf("InspectPath(sub): %v", err)
		}

		// Start inside the Export trigger row near its left-center, then move
		// diagonally toward the bottom edge of the submenu while passing over Print.
		originX := expInfo.Bounds.X + 40
		originY := expInfo.Bounds.Y + expInfo.Bounds.Height/2
		movePointer(h, originX, originY)

		diagX := printInfo.Bounds.X + printInfo.Bounds.Width - 10
		diagY := printInfo.Bounds.Y + printInfo.Bounds.Height/2
		movePointer(h, diagX, diagY)

		if _, ok := h.SemanticTree().Find("file/menu/export/menu"); !ok {
			t.Fatal("diagonal move inside safe triangle must keep submenu open")
		}
		if printSem, _ := h.SemanticTree().Find("file/menu/print"); printSem.Selected() {
			t.Fatal("diagonal move inside safe triangle must not steal highlight immediately")
		}

		// Moving away from the submenu immediately breaks the aiming cone.
		movePointer(h, printInfo.Bounds.X+20, diagY)
		if _, ok := h.SemanticTree().Find("file/menu/export/menu"); ok {
			t.Fatal("moving away from submenu must close submenu immediately")
		}

		// Re-open submenu and verify grace timeout switches after 250ms when pointer stays on Print.
		if err := h.ClickPath("file/menu/export"); err != nil {
			t.Fatalf("ClickPath(export) #2: %v", err)
		}
		h.Settle()
		movePointer(h, originX, originY)
		movePointer(h, diagX, diagY)
		h.Advance(100 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("file/menu/export/menu"); !ok {
			t.Fatal("submenu must remain open before 250ms aim grace expires")
		}
		h.Advance(200 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("file/menu/export/menu"); ok {
			t.Fatal("submenu must close after 250ms aim grace expires on sibling")
		}
		if printSem, _ := h.SemanticTree().Find("file/menu/print"); !printSem.Selected() {
			t.Fatal("sibling row must receive highlight once aim grace expires")
		}

		// Re-open submenu and enter submenu panel directly to clear aim cone and cancel grace timer.
		if err := h.ClickPath("file/menu/export"); err != nil {
			t.Fatalf("ClickPath(export) #3: %v", err)
		}
		h.Settle()
		movePointer(h, originX, originY)
		movePointer(h, diagX, diagY)
		movePointer(h, subInfo.Bounds.X+20, subInfo.Bounds.Y+20)
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("file/menu/export/menu"); !ok {
			t.Fatal("entering submenu panel must cancel grace timer and keep submenu open")
		}

		// Returning from submenu to sibling row does not re-engage aiming lock.
		movePointer(h, printInfo.Bounds.X+printInfo.Bounds.Width-10, printInfo.Bounds.Y+printInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("file/menu/export/menu"); ok {
			t.Fatal("returning from submenu directly to sibling must switch immediately")
		}
	})

	t.Run("rtl_safe_triangle_holds_left_submenu", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			core.Div(
				widgets.MenuButton("File",
					widgets.MenuItem{
						ID:    "export",
						Title: "Export",
						Items: []widgets.MenuItem{
							{ID: "pdf", Title: "PDF"},
							{ID: "png", Title: "PNG"},
							{ID: "svg", Title: "SVG"},
						},
					},
					widgets.MenuItem{ID: "print", Title: "Print"},
				).ID("rtl-file").Element(),
			).Style(core.NewStyle().WidthPercent(100).Row().JustifyContent(core.Center).Padding(40).Build()),
			dev.WithSize(600, 400),
			dev.WithDirection(core.LayoutDirectionRightToLeft),
			dev.WithManualClock(),
		)
		defer h.Close()

		if err := h.Click("rtl-file"); err != nil {
			t.Fatalf("Click(rtl-file): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("rtl-file/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()

		expInfo, err := dev.InspectPath(h, "rtl-file/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(export): %v", err)
		}
		printInfo, err := dev.InspectPath(h, "rtl-file/menu/print")
		if err != nil {
			t.Fatalf("InspectPath(print): %v", err)
		}

		// Move diagonally toward the left-side submenu over Print.
		originX := expInfo.Bounds.X + expInfo.Bounds.Width - 30
		originY := expInfo.Bounds.Y + expInfo.Bounds.Height/2
		movePointer(h, originX, originY)
		movePointer(h, printInfo.Bounds.X+10, printInfo.Bounds.Y+printInfo.Bounds.Height/2)

		if _, ok := h.SemanticTree().Find("rtl-file/menu/export/menu"); !ok {
			t.Fatal("RTL diagonal move inside safe triangle must keep submenu open")
		}
		// Moving away (rightward) breaks the RTL aiming cone immediately.
		movePointer(h, printInfo.Bounds.X+printInfo.Bounds.Width-15, printInfo.Bounds.Y+printInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("rtl-file/menu/export/menu"); ok {
			t.Fatal("RTL move away from left submenu must close it immediately")
		}
	})

	t.Run("resting_pointer_suppressed_after_keyboard_nav", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.MenuButton("Actions",
				widgets.MenuItem{ID: "a", Title: "Alpha"},
				widgets.MenuItem{ID: "b", Title: "Beta"},
			).ID("act").Element(),
			dev.WithSize(400, 300),
		)
		defer h.Close()

		if err := h.Click("act"); err != nil {
			t.Fatalf("Click(act): %v", err)
		}
		h.Settle()
		aInfo, err := dev.InspectPath(h, "act/menu/a")
		if err != nil {
			t.Fatalf("InspectPath(a): %v", err)
		}
		movePointer(h, aInfo.Bounds.X+10, aInfo.Bounds.Y+aInfo.Bounds.Height/2)

		// Press ArrowDown to move highlight to Beta; a resting pointer event at Alpha must not steal it.
		h.Press(core.KeyDown)
		if bSem, _ := h.SemanticTree().Find("act/menu/b"); !bSem.Selected() {
			t.Fatal("ArrowDown must select Beta")
		}
		movePointer(h, aInfo.Bounds.X+10, aInfo.Bounds.Y+aInfo.Bounds.Height/2)
		if bSem, _ := h.SemanticTree().Find("act/menu/b"); !bSem.Selected() {
			t.Fatal("resting pointer must not steal highlight from keyboard")
		}
		// Moving pointer away releases suppression.
		movePointer(h, aInfo.Bounds.X+15, aInfo.Bounds.Y+aInfo.Bounds.Height/2)
		if aSem, _ := h.SemanticTree().Find("act/menu/a"); !aSem.Selected() {
			t.Fatal("moving pointer must reclaim highlight")
		}
	})

	t.Run("r1_cross_separator_preserves_aim_and_leave_clears_grace_and_dynamic_id", func(t *testing.T) {
		t.Parallel()
		prepend := core.NewState(false)
		var picked string
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				items := []widgets.MenuItem{
					{
						ID:    "export",
						Title: "Export",
						Items: []widgets.MenuItem{
							{ID: "pdf", Title: "PDF", OnSelect: func(*core.Cx) { picked = "pdf" }},
							{ID: "png", Title: "PNG"},
							{ID: "svg", Title: "SVG"},
							{ID: "webp", Title: "WebP"},
						},
					},
					widgets.MenuSeparator,
					widgets.MenuSection("Other"),
					{ID: "print", Title: "Print", OnSelect: func(*core.Cx) { picked = "print" }},
				}
				if prepend.Get(cx) {
					items = append([]widgets.MenuItem{
						{ID: "new-top", Title: "New Top", OnSelect: func(*core.Cx) { picked = "new-top" }},
					}, items...)
				}
				return widgets.MenuButton("File", items...).ID("aimsep").Element()
			}),
			dev.WithSize(600, 400),
			dev.WithManualClock(),
		)
		defer h.Close()

		if err := h.Click("aimsep"); err != nil {
			t.Fatalf("Click(aimsep): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("aimsep/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()

		expInfo, err := dev.InspectPath(h, "aimsep/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(export): %v", err)
		}
		secInfo, err := dev.InspectPath(h, "aimsep/menu/item2")
		if err != nil {
			t.Fatalf("InspectPath(section): %v", err)
		}
		printInfo, err := dev.InspectPath(h, "aimsep/menu/print")
		if err != nil {
			t.Fatalf("InspectPath(print): %v", err)
		}

		// Crossing separator and section header must keep Export's aimOrigin intact.
		movePointer(h, expInfo.Bounds.X+40, expInfo.Bounds.Y+expInfo.Bounds.Height/2)
		movePointer(h, secInfo.Bounds.X+40, secInfo.Bounds.Y+secInfo.Bounds.Height/2)
		movePointer(h, printInfo.Bounds.X+printInfo.Bounds.Width-10, printInfo.Bounds.Y+printInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("aimsep/menu/export/menu"); !ok {
			t.Fatal("crossing separator/section must preserve safe triangle aimOrigin")
		}

		// Leaving the menu panel cancels aim grace so advancing past 250ms does not switch highlight.
		h.LeaveWindow()
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if printSem, _ := h.SemanticTree().Find("aimsep/menu/print"); printSem.Selected() {
			t.Fatal("panel leave must cancel aim grace timer so sibling is not selected later")
		}

		// Clicking already-open submenu then pressing ArrowRight must focus submenu list.
		subMenuInfo, err := dev.InspectPath(h, "aimsep/menu/export/menu")
		if err != nil {
			t.Fatalf("InspectPath(export/menu): %v", err)
		}
		h.Press(core.KeyRight)
		if h.FocusedNode() != subMenuInfo.NodeID {
			t.Fatalf("ArrowRight on open submenu must focus submenu list %d, got %d", subMenuInfo.NodeID, h.FocusedNode())
		}

		// Close submenu, select Print by ArrowDown, prepend a new row dynamically, then press Enter.
		h.Press(core.KeyLeft)
		h.Press(core.KeyDown)
		prepend.Set(true)
		h.Settle()
		h.Press(core.KeyEnter)
		if picked != "print" {
			t.Fatalf("stable item ID tracking after prepend picked %q, want print", picked)
		}
	})

	t.Run("r2_stable_open_timer_survives_epoch_and_leave_cancels_open_timer_and_geom_reset", func(t *testing.T) {
		t.Parallel()
		mode := core.NewState(0)
		h := dev.NewHeadless(
			core.Func(func(cx *core.Cx) core.Element {
				subItem := widgets.MenuItem{
					ID:    "sub",
					Title: "Submenu",
					Items: []widgets.MenuItem{
						{ID: "leaf", Title: "Leaf"},
						{ID: "leaf2", Title: "Leaf 2"},
						{ID: "leaf3", Title: "Leaf 3"},
					},
				}
				sibItem := widgets.MenuItem{ID: "sib", Title: "Sibling"}
				var items []widgets.MenuItem
				switch mode.Get(cx) {
				case 0:
					items = []widgets.MenuItem{subItem, sibItem}
				case 1:
					// Same height reorder (E -> E+1): PanelRect unchanged, stable open timer survives.
					items = []widgets.MenuItem{sibItem, subItem}
				default:
					// Adding a row changes PanelRect height: recordPlaced cancels pending open timer.
					items = []widgets.MenuItem{{ID: "head", Title: "Head"}, sibItem, subItem}
				}
				return widgets.MenuButton("Timer", items...).ID("tm").Element()
			}),
			dev.WithSize(600, 400),
			dev.WithManualClock(),
		)
		defer h.Close()

		if err := h.Click("tm"); err != nil {
			t.Fatalf("Click(tm): %v", err)
		}
		h.Settle()

		// 1. Hover sub to schedule open timer; reorder at constant geometry (E -> E+1); stable token still fires.
		if err := h.HoverPath("tm/menu/sub"); err != nil {
			t.Fatalf("HoverPath(sub): %v", err)
		}
		mode.Set(1)
		h.Settle()
		h.Advance(110 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tm/menu/sub/menu"); !ok {
			t.Fatal("stable open timer token must survive structEpoch E -> E+1 at constant geometry and open submenu")
		}

		// 2. Geometry shift/reopen resets pointer history so moving straight to Sibling does not hold stale aim.
		if err := h.ClickPath("tm/menu/sub"); err != nil {
			t.Fatalf("ClickPath(sub) close: %v", err)
		}
		h.Settle()
		if err := h.ClickPath("tm/menu/sub"); err != nil {
			t.Fatalf("ClickPath(sub) reopen: %v", err)
		}
		h.Settle()
		sibInfo, err := dev.InspectPath(h, "tm/menu/sib")
		if err != nil {
			t.Fatalf("InspectPath(sib): %v", err)
		}
		movePointer(h, sibInfo.Bounds.X+sibInfo.Bounds.Width-10, sibInfo.Bounds.Y+sibInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("tm/menu/sub/menu"); ok {
			t.Fatal("fresh placement reset must prevent stale pointer position from triggering aim lock")
		}

		// 3. PointerLeave immediately cancels pending open timer.
		if err := h.HoverPath("tm/menu/sub"); err != nil {
			t.Fatalf("HoverPath(sub) #2: %v", err)
		}
		h.LeaveWindow()
		h.Advance(200 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tm/menu/sub/menu"); ok {
			t.Fatal("LeaveWindow must cancel pending submenu open timer")
		}

		// 4. Panel geometry change (adding a row) cancels pending open timer via recordPlaced.
		if err := h.HoverPath("tm/menu/sub"); err != nil {
			t.Fatalf("HoverPath(sub) #3: %v", err)
		}
		mode.Set(2)
		h.Settle()
		h.Advance(200 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("tm/menu/sub/menu"); ok {
			t.Fatal("panel geometry change must cancel pending submenu open timer")
		}
	})

	t.Run("r3_row_leave_and_panel_leave_zero_and_nan_cancel_grace", func(t *testing.T) {
		t.Parallel()
		items := []widgets.MenuItem{
			{
				ID:    "export",
				Title: "Export",
				Items: []widgets.MenuItem{
					{ID: "pdf", Title: "PDF"},
					{ID: "png", Title: "PNG"},
					{ID: "svg", Title: "SVG"},
					{ID: "webp", Title: "WebP"},
				},
			},
			widgets.MenuSeparator,
			{ID: "disabled", Title: "Disabled", Disabled: true},
			{ID: "print", Title: "Print"},
		}
		h := dev.NewHeadless(
			core.Column(
				widgets.ContextMenu(
					items,
					core.Div(core.Text("Origin")).ID("ctx-origin").Style(core.NewStyle().Width(120).Height(40).Build()),
				).ID("ctx0").Element(),
				widgets.MenuButton("File", items...).ID("gbtn").Element(),
			),
			dev.WithSize(600, 400),
			dev.WithManualClock(),
		)
		defer h.Close()

		// 1. Diagonal move Export -> Print arms aim grace; moving to separator/disabled
		// cancels the pending grace timer so Print is not selected after 300ms.
		if err := h.Click("gbtn"); err != nil {
			t.Fatalf("Click(gbtn): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("gbtn/menu/export"); err != nil {
			t.Fatalf("ClickPath(gbtn/export): %v", err)
		}
		h.Settle()
		expInfo, err := dev.InspectPath(h, "gbtn/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(gbtn/export): %v", err)
		}
		disInfo, err := dev.InspectPath(h, "gbtn/menu/disabled")
		if err != nil {
			t.Fatalf("InspectPath(gbtn/disabled): %v", err)
		}
		printInfo, err := dev.InspectPath(h, "gbtn/menu/print")
		if err != nil {
			t.Fatalf("InspectPath(gbtn/print): %v", err)
		}
		movePointer(h, expInfo.Bounds.X+40, expInfo.Bounds.Y+expInfo.Bounds.Height/2)
		movePointer(h, printInfo.Bounds.X+printInfo.Bounds.Width-10, printInfo.Bounds.Y+printInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("gbtn/menu/export/menu"); !ok {
			t.Fatal("diagonal move must hold submenu open with aim grace")
		}
		// Crossing onto separator (midpoint above disabled row) and disabled row cancels grace.
		movePointer(h, disInfo.Bounds.X+40, disInfo.Bounds.Y-4)
		movePointer(h, disInfo.Bounds.X+40, disInfo.Bounds.Y+disInfo.Bounds.Height/2)
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("gbtn/menu/export/menu"); !ok {
			t.Fatal("submenu must remain open after grace canceled by leaving row to separator/disabled")
		}
		if printSem, _ := h.SemanticTree().Find("gbtn/menu/print"); printSem.Selected() {
			t.Fatal("print must not be selected after grace canceled by row leave")
		}
		h.ClickAt(core.Point{X: 550, Y: 350})
		h.Settle()

		// 2. ContextMenu anchored at (0,0): LeaveWindow unconditionally resets
		// aim, lastPtrPos, and cancels pending grace on the hovered panel.
		h.RightClickAt(core.Point{X: 0, Y: 0})
		h.Settle()
		ctxMenu, err := dev.InspectPath(h, "ctx0/menu")
		if err != nil {
			t.Fatalf("InspectPath(ctx0/menu): %v", err)
		}
		if ctxMenu.Bounds.X != 0 || ctxMenu.Bounds.Y != 0 {
			t.Fatalf("expected context menu anchored at (0,0), got %+v", ctxMenu.Bounds)
		}
		if err := h.ClickPath("ctx0/menu/export"); err != nil {
			t.Fatalf("ClickPath(ctx0/export): %v", err)
		}
		h.Settle()
		ctxExp, err := dev.InspectPath(h, "ctx0/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(ctx0/export): %v", err)
		}
		ctxPrint, err := dev.InspectPath(h, "ctx0/menu/print")
		if err != nil {
			t.Fatalf("InspectPath(ctx0/print): %v", err)
		}
		movePointer(h, ctxExp.Bounds.X+40, ctxExp.Bounds.Y+ctxExp.Bounds.Height/2)
		movePointer(h, ctxPrint.Bounds.X+ctxPrint.Bounds.Width-10, ctxPrint.Bounds.Y+ctxPrint.Bounds.Height/2)
		h.LeaveWindow()
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ctx0/menu/export/menu"); !ok {
			t.Fatal("context submenu at (0,0) must remain open after LeaveWindow cancels grace")
		}
		if printSem, _ := h.SemanticTree().Find("ctx0/menu/print"); printSem.Selected() {
			t.Fatal("print must not be selected after LeaveWindow at (0,0) cancels grace")
		}

		// 3. PointerLeave unconditionally resets aim and cancels grace regardless
		// of the carried coordinates (including NaN from synthetic events).
		movePointer(h, ctxExp.Bounds.X+40, ctxExp.Bounds.Y+ctxExp.Bounds.Height/2)
		movePointer(h, ctxPrint.Bounds.X+ctxPrint.Bounds.Width-10, ctxPrint.Bounds.Y+ctxPrint.Bounds.Height/2)
		nan := float32(math.NaN())
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerLeave,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Position:  core.Point{X: nan, Y: nan},
		})
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ctx0/menu/export/menu"); !ok {
			t.Fatal("context submenu must remain open after NaN PointerLeave cancels grace")
		}
		if printSem, _ := h.SemanticTree().Find("ctx0/menu/print"); printSem.Selected() {
			t.Fatal("print must not be selected after NaN PointerLeave cancels grace")
		}
	})

	t.Run("r3_panel_move_suppresses_resting_pointer_after_key_right", func(t *testing.T) {
		t.Parallel()
		h := dev.NewHeadless(
			widgets.MenuButton("File",
				widgets.MenuItem{
					ID:    "export",
					Title: "Export",
					Items: []widgets.MenuItem{
						{ID: "pdf", Title: "PDF"},
						{ID: "png", Title: "PNG"},
					},
				},
				widgets.MenuItem{ID: "print", Title: "Print"},
			).ID("p12").Element(),
			dev.WithSize(600, 400),
		)
		defer h.Close()

		if err := h.Click("p12"); err != nil {
			t.Fatalf("Click(p12): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("p12/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()
		expInfo, err := dev.InspectPath(h, "p12/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(export): %v", err)
		}
		pos0 := core.Point{X: expInfo.Bounds.X + 20, Y: expInfo.Bounds.Y + expInfo.Bounds.Height/2}
		movePointer(h, pos0.X, pos0.Y)

		subMenuInfo, err := dev.InspectPath(h, "p12/menu/export/menu")
		if err != nil {
			t.Fatalf("InspectPath(export/menu): %v", err)
		}
		h.Press(core.KeyRight)
		if h.FocusedNode() != subMenuInfo.NodeID {
			t.Fatalf("ArrowRight must focus submenu list %d, got %d", subMenuInfo.NodeID, h.FocusedNode())
		}

		// Resending PointerMove at resting pos0 must not bubble into parent panel focus steal.
		movePointer(h, pos0.X, pos0.Y)
		if h.FocusedNode() != subMenuInfo.NodeID {
			t.Fatalf("resting PointerMove on parent panel stole focus: got %d, want submenu %d", h.FocusedNode(), subMenuInfo.NodeID)
		}
		h.Press(core.KeyDown)
		if _, ok := h.SemanticTree().Find("p12/menu/export/menu"); !ok {
			t.Fatal("ArrowDown after suppressed resting PointerMove must stay inside submenu")
		}
		if pngSem, _ := h.SemanticTree().Find("p12/menu/export/menu/png"); !pngSem.Selected() {
			t.Fatal("ArrowDown must select second submenu item png")
		}
		// Moving away from pos0 releases suppression and returns focus to parent panel.
		movePointer(h, pos0.X+6, pos0.Y)
		rootMenuInfo, err := dev.InspectPath(h, "p12/menu")
		if err != nil {
			t.Fatalf("InspectPath(p12/menu): %v", err)
		}
		if h.FocusedNode() != rootMenuInfo.NodeID {
			t.Fatalf("moving pointer off pos0 should return focus to parent menu %d, got %d", rootMenuInfo.NodeID, h.FocusedNode())
		}
	})

	t.Run("r4_cross_disabled_and_empty_submenu_preserves_aim", func(t *testing.T) {
		t.Parallel()
		emptySub := widgets.MenuSubmenu("Empty Sub")
		emptySub.ID = "empty-sub"
		h := dev.NewHeadless(
			widgets.MenuButton("File",
				widgets.MenuItem{
					ID:    "export",
					Title: "Export",
					Items: []widgets.MenuItem{
						{ID: "pdf", Title: "PDF"},
						{ID: "png", Title: "PNG"},
						{ID: "svg", Title: "SVG"},
						{ID: "webp", Title: "WebP"},
					},
				},
				widgets.MenuItem{ID: "disabled", Title: "Disabled", Disabled: true},
				emptySub,
				widgets.MenuItem{ID: "print", Title: "Print"},
			).ID("ign").Element(),
			dev.WithSize(600, 400),
			dev.WithManualClock(),
		)
		defer h.Close()

		if err := h.Click("ign"); err != nil {
			t.Fatalf("Click(ign): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("ign/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()

		expInfo, err := dev.InspectPath(h, "ign/menu/export")
		if err != nil {
			t.Fatalf("InspectPath(export): %v", err)
		}
		disInfo, err := dev.InspectPath(h, "ign/menu/disabled")
		if err != nil {
			t.Fatalf("InspectPath(disabled): %v", err)
		}
		emptyInfo, err := dev.InspectPath(h, "ign/menu/empty-sub")
		if err != nil {
			t.Fatalf("InspectPath(empty-sub): %v", err)
		}
		printInfo, err := dev.InspectPath(h, "ign/menu/print")
		if err != nil {
			t.Fatalf("InspectPath(print): %v", err)
		}

		// Disabled and empty submenu rows still export Disabled semantics.
		if disSem, ok := h.SemanticTree().Find("ign/menu/disabled"); !ok || !disSem.Disabled() {
			t.Fatalf("disabled row must remain in semantic tree with Disabled=true, got ok=%v dis=%v", ok, disSem.Disabled())
		}
		if emptySem, ok := h.SemanticTree().Find("ign/menu/empty-sub"); !ok || !emptySem.Disabled() {
			t.Fatalf("empty submenu row must remain in semantic tree with Disabled=true, got ok=%v dis=%v", ok, emptySem.Disabled())
		}

		// Diagonal move Export -> Disabled -> Print keeps submenu open (IgnorePointer prevents hover hole).
		movePointer(h, expInfo.Bounds.X+40, expInfo.Bounds.Y+expInfo.Bounds.Height/2)
		movePointer(h, disInfo.Bounds.X+80, disInfo.Bounds.Y+disInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ign/menu/export/menu"); !ok {
			t.Fatal("crossing disabled row must not break panel hoverChain or close submenu")
		}
		movePointer(h, printInfo.Bounds.X+printInfo.Bounds.Width-10, printInfo.Bounds.Y+printInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ign/menu/export/menu"); !ok {
			t.Fatal("diagonal move across disabled row to Print must keep Export submenu open")
		}
		if printSem, ok := h.SemanticTree().Find("ign/menu/print"); !ok || printSem.Selected() {
			t.Fatalf("Print must not be selected immediately inside safe triangle, got ok=%v sel=%v", ok, printSem.Selected())
		}

		// While aim.active == true, grazing EmptySub and Disabled must not reset aim.
		movePointer(h, emptyInfo.Bounds.X+100, emptyInfo.Bounds.Y+emptyInfo.Bounds.Height/2)
		movePointer(h, disInfo.Bounds.X+100, disInfo.Bounds.Y+disInfo.Bounds.Height/2)
		movePointer(h, printInfo.Bounds.X+printInfo.Bounds.Width-10, printInfo.Bounds.Y+printInfo.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ign/menu/export/menu"); !ok {
			t.Fatal("grazing empty submenu and disabled rows while aim is active must preserve submenu")
		}
		if printSem, ok := h.SemanticTree().Find("ign/menu/print"); !ok || printSem.Selected() {
			t.Fatalf("Print must remain unselected after grazing disabled/empty rows, got ok=%v sel=%v", ok, printSem.Selected())
		}

		// Clicking disabled or empty submenu row must not dismiss the root menu.
		if err := h.ClickPath("ign/menu/disabled"); err != nil {
			t.Fatalf("ClickPath(disabled): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("ign/menu/empty-sub"); err != nil {
			t.Fatalf("ClickPath(empty-sub): %v", err)
		}
		h.Settle()
		if _, ok := h.SemanticTree().Find("ign/menu"); !ok {
			t.Fatal("clicking disabled or empty submenu rows must not close root menu")
		}
	})

	t.Run("r4_leave_window_at_origin_resets_aim_and_finite_leave_outside", func(t *testing.T) {
		t.Parallel()
		items := []widgets.MenuItem{
			{
				ID:    "export",
				Title: "Export",
				Items: []widgets.MenuItem{
					{
						ID:    "sub2",
						Title: "Format",
						Items: []widgets.MenuItem{
							{ID: "f1", Title: "PDF"},
							{ID: "f2", Title: "PNG"},
							{ID: "f3", Title: "SVG"},
							{ID: "f4", Title: "WebP"},
						},
					},
					{ID: "alt1", Title: "Quick Save"},
					{ID: "alt2", Title: "Copy Link"},
				},
			},
		}
		h := dev.NewHeadless(
			widgets.ContextMenu(
				items,
				core.Div(core.Text("Origin")).ID("orig-zone").Style(core.NewStyle().Width(200).Height(80).Build()),
			).ID("ctx-r4").Element(),
			dev.WithSize(600, 400),
			dev.WithManualClock(),
		)
		defer h.Close()

		h.RightClickAt(core.Point{X: 0, Y: 0})
		h.Settle()
		ctxMenu, err := dev.InspectPath(h, "ctx-r4/menu")
		if err != nil {
			t.Fatalf("InspectPath(ctx-r4/menu): %v", err)
		}
		if ctxMenu.Bounds.X != 0 || ctxMenu.Bounds.Y != 0 {
			t.Fatalf("expected context menu anchored at (0,0), got %+v", ctxMenu.Bounds)
		}
		if err := h.ClickPath("ctx-r4/menu/export"); err != nil {
			t.Fatalf("ClickPath(export): %v", err)
		}
		h.Settle()
		if err := h.ClickPath("ctx-r4/menu/export/menu/sub2"); err != nil {
			t.Fatalf("ClickPath(sub2): %v", err)
		}
		h.Settle()

		sub2Info, err := dev.InspectPath(h, "ctx-r4/menu/export/menu/sub2")
		if err != nil {
			t.Fatalf("InspectPath(sub2): %v", err)
		}
		alt1Info, err := dev.InspectPath(h, "ctx-r4/menu/export/menu/alt1")
		if err != nil {
			t.Fatalf("InspectPath(alt1): %v", err)
		}

		// 1. Activate aim on depth 1 (sub2 -> alt1), LeaveWindow at (0,0), wait 300ms,
		// then re-enter depth 1 at alt1: old aim lock must already be cleared.
		movePointer(h, sub2Info.Bounds.X+40, sub2Info.Bounds.Y+sub2Info.Bounds.Height/2)
		movePointer(h, alt1Info.Bounds.X+alt1Info.Bounds.Width-10, alt1Info.Bounds.Y+alt1Info.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ctx-r4/menu/export/menu/sub2/menu"); !ok {
			t.Fatal("diagonal move on depth 1 must hold depth-2 submenu open with aim")
		}
		h.LeaveWindow()
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ctx-r4/menu/export/menu/sub2/menu"); !ok {
			t.Fatal("LeaveWindow must cancel depth-1 grace so depth-2 submenu stays open after 300ms")
		}
		movePointer(h, alt1Info.Bounds.X+alt1Info.Bounds.Width-10, alt1Info.Bounds.Y+alt1Info.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ctx-r4/menu/export/menu/sub2/menu"); ok {
			t.Fatal("re-entering depth 1 after LeaveWindow at (0,0) must not inherit stale aim lock")
		}

		// 2. Repeat with finite PointerLeave outside all menu panels.
		if err := h.ClickPath("ctx-r4/menu/export/menu/sub2"); err != nil {
			t.Fatalf("ClickPath(sub2) reopen: %v", err)
		}
		h.Settle()
		movePointer(h, sub2Info.Bounds.X+40, sub2Info.Bounds.Y+sub2Info.Bounds.Height/2)
		movePointer(h, alt1Info.Bounds.X+alt1Info.Bounds.Width-10, alt1Info.Bounds.Y+alt1Info.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ctx-r4/menu/export/menu/sub2/menu"); !ok {
			t.Fatal("expected depth-2 submenu open before finite PointerLeave")
		}
		h.SendPointer(core.PointerEvent{
			Phase:     core.PointerLeave,
			Type:      core.PointerMouse,
			PointerID: core.MousePointerID,
			Position:  core.Point{X: 550, Y: 350},
		})
		h.Advance(300 * time.Millisecond)
		h.Settle()
		if _, ok := h.SemanticTree().Find("ctx-r4/menu/export/menu/sub2/menu"); !ok {
			t.Fatal("finite PointerLeave must cancel pending grace timer")
		}
		movePointer(h, alt1Info.Bounds.X+alt1Info.Bounds.Width-10, alt1Info.Bounds.Y+alt1Info.Bounds.Height/2)
		if _, ok := h.SemanticTree().Find("ctx-r4/menu/export/menu/sub2/menu"); ok {
			t.Fatal("re-entering depth 1 after finite PointerLeave must clear stale aim lock")
		}
	})

	t.Run("r4_resting_pointer_on_separator_disabled_and_padding_after_key_right", func(t *testing.T) {
		t.Parallel()
		checkResting := func(t *testing.T, spot string) {
			t.Helper()
			h := dev.NewHeadless(
				widgets.MenuButton("File",
					widgets.MenuItem{
						ID:    "export",
						Title: "Export",
						Items: []widgets.MenuItem{
							{ID: "pdf", Title: "PDF"},
							{ID: "png", Title: "PNG"},
						},
					},
					widgets.MenuSeparator,
					widgets.MenuItem{ID: "disabled", Title: "Disabled", Disabled: true},
				).ID("rst").Element(),
				dev.WithSize(600, 400),
			)
			defer h.Close()

			if err := h.Click("rst"); err != nil {
				t.Fatalf("Click(rst): %v", err)
			}
			h.Settle()
			menuInfo, err := dev.InspectPath(h, "rst/menu")
			if err != nil {
				t.Fatalf("InspectPath(rst/menu): %v", err)
			}
			disInfo, err := dev.InspectPath(h, "rst/menu/disabled")
			if err != nil {
				t.Fatalf("InspectPath(rst/menu/disabled): %v", err)
			}
			var pos core.Point
			switch spot {
			case "separator":
				pos = core.Point{X: disInfo.Bounds.X + 40, Y: disInfo.Bounds.Y - 4}
			case "disabled":
				pos = core.Point{X: disInfo.Bounds.X + 40, Y: disInfo.Bounds.Y + disInfo.Bounds.Height/2}
			case "padding":
				pos = core.Point{X: menuInfo.Bounds.X + 20, Y: menuInfo.Bounds.Y + 2}
			}

			// Park pointer on separator / disabled row / top padding, open & focus depth 1 via keyboard.
			movePointer(h, pos.X, pos.Y)
			h.Press(core.KeyDown)
			h.Press(core.KeyRight)
			subInfo, err := dev.InspectPath(h, "rst/menu/export/menu")
			if err != nil {
				t.Fatalf("InspectPath(export/menu): %v", err)
			}
			if h.FocusedNode() != subInfo.NodeID {
				t.Fatalf("%s: KeyRight must focus depth 1 (%d), got %d", spot, subInfo.NodeID, h.FocusedNode())
			}

			// Re-sending resting PointerMove at pos must not steal focus back to depth 0.
			movePointer(h, pos.X, pos.Y)
			if h.FocusedNode() != subInfo.NodeID {
				t.Fatalf("%s: resting PointerMove stole focus from depth 1 (%d) to %d", spot, subInfo.NodeID, h.FocusedNode())
			}
			h.Press(core.KeyDown)
			if pngSem, ok := h.SemanticTree().Find("rst/menu/export/menu/png"); !ok || !pngSem.Selected() {
				t.Fatalf("%s: ArrowDown must select second submenu item png, got ok=%v sel=%v", spot, ok, pngSem.Selected())
			}
		}
		for _, spot := range []string{"separator", "disabled", "padding"} {
			t.Run(spot, func(t *testing.T) {
				t.Parallel()
				checkResting(t, spot)
			})
		}
	})
}
