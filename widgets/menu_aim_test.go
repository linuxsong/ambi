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

		// 2. ContextMenu anchored at (0,0): LeaveWindow sends PointerLeave at (0,0)
		// (targetDepth == depth) and must reset aim and cancel pending grace.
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

		// 3. PointerLeave carrying NaN coordinates (targetDepth < 0) also resets aim and cancels grace.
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
}
