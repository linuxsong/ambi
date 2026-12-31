package widgets_test

import (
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
}
