package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func assertTextStyle(t *testing.T, label string, ts textStyle, wantSize float32, wantWeight Weight, wantLH float32) {
	t.Helper()
	if absDiff(ts.size, wantSize) > 0.01 || ts.weight != wantWeight || absDiff(ts.lineHeight, wantLH) > 0.001 {
		t.Fatalf("%s textStyle = (size=%v weight=%v lineHeight=%v), want (%v, %v, %v)",
			label, ts.size, ts.weight, ts.lineHeight, wantSize, wantWeight, wantLH)
	}
}

func findNodeDFS(n *node, match func(*node) bool) *node {
	if n == nil {
		return nil
	}
	if match(n) {
		return n
	}
	for _, c := range n.children {
		if got := findNodeDFS(c, match); got != nil {
			return got
		}
	}
	return nil
}

func findTextExact(root *node, text string) *node {
	return findNodeDFS(root, func(n *node) bool {
		return n.kind == kindText && n.text == text
	})
}

func findKindDFS(root *node, k nodeKind) *node {
	return findNodeDFS(root, func(n *node) bool {
		return n.kind == k
	})
}

func collectKindDFS(root *node, k nodeKind, out *[]*node) {
	if root == nil {
		return
	}
	if root.kind == k {
		*out = append(*out, root)
	}
	for _, c := range root.children {
		collectKindDFS(c, k, out)
	}
}

func findPopoverLayerNode(f *frame, idPrefix string) *node {
	if f == nil || f.root == nil {
		return nil
	}
	return findNodeDFS(f.root, func(n *node) bool {
		return strings.HasPrefix(n.id, idPrefix) && n.layer != nil
	})
}

// TestTextRoleBaselineIsolationAndPresets verifies that built-in interactive widgets
// and enclosed containers isolate their body baseline from both ancestor TextRole
// and raw FontSize/Bold/LineHeight cascades, while allowed bold presets keep their
// typography contracts and hover TextRoleInherit falls back to widget defaults.
func TestTextRoleBaselineIsolationAndPresets(t *testing.T) {
	type parentCase struct {
		name      string
		wrap      func(*DivElement)
		probeSize float32
		probeWt   Weight
		probeLH   float32
	}
	cases := []parentCase{
		{
			name:      "TextRoleDisplay",
			wrap:      func(d *DivElement) { d.TextRole(TextRoleDisplay) },
			probeSize: 28,
			probeWt:   Bold,
			probeLH:   1.2,
		},
		{
			name:      "RawParentStyle",
			wrap:      func(d *DivElement) { d.FontSize(28).Bold().LineHeight(1.2) },
			probeSize: 28,
			probeWt:   Bold,
			probeLH:   1.2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			openPop := true
			popTrig := &Ref{}
			rows := Slice([]string{"ListSec", "RowOne"}, func(s string) string { return s })
			v := newView(func(cx *Cx) Element {
				host := Div().ID("host").Column().Gap(4).Padding(8)
				tc.wrap(host)
				host.Child(
					Div().ID("mbWrap").Row().Child(MenuBar()),
					Text("Probe").ID("probe"),
					Text("Reg").ID("resetRegular").FontSize(14).FontWeight(Regular).LineHeight(0),
					Button("btn", "Btn"),
					Button("clearBtn", "Clear").TextRole(TextRoleTitle).HoverStyle(func(s *Style) {
						s.TextRole(TextRoleInherit)
					}),
					Checkbox("chk", true).Text("Chk"),
					Checkbox("sw", false).Switch().Text("Sw"),
					TextField("tf", "Val"),
					SearchField("sf", "Find"),
					TextArea("ta", "Area").Height(48),
					Segmented("seg", "a").Option("a", "SegA").Option("b", "SegB"),
					Tabs("tabs", "t1").Tab("t1", "TabOne").Tab("t2", "TabTwo"),
					Button("popTrig", "PopTrig").Ref(popTrig),
					Button("menuBtn", "MenuBtn").Menu(MenuItem{ID: "mi1", Title: "MenuAct"}),
					Toolbar("tb").Child(
						Button("tbBtn", "TBBtn"),
						ToolbarItem(Div().Child(Text("TBCust"))).Pin(),
					),
					SectionHeader("FormSec").ID("formSec"),
					List("list", rows, func(cx *Cx, s string, i int) Element {
						if i == 0 {
							return SectionHeader(s)
						}
						return Text(s)
					}).SectionHeaders(func(i int) bool { return i == 0 }).Height(64),
					Calendar("cal", DateOf(2026, 3, 15)),
				)
				if openPop {
					host.Child(Popover("pop").Trigger(popTrig).Label("Pop").Content(Text("PopBody")).OnDismiss(func(*Cx) {
						openPop = false
					}))
				}
				return Div().ID("root").SizeFull().Child(host)
			})

			h := NewHeadless(v, HeadlessOptions{
				Width:               900,
				Height:              900,
				TitleBar:            TitleBarOverlay,
				PlaceWindowControls: true,
				verifyIncremental:   true,
			})
			defer h.Close()

			var menuErr error
			h.Run(func(a *App) {
				menuErr = a.SetMenus(Menu{Title: "File", Items: []MenuItem{{Title: "New"}}})
			})
			must(t, menuErr)

			probe := &standardTitleBarProbe{
				height: platform.LinuxTitleBarStandardHeight,
				headlessTitleBar: headlessTitleBar{
					controlStyle:    platform.WindowControlStyleGNOME,
					mirrorDirection: true,
					left:            []platform.WindowControl{platform.WindowControlMinimize},
					right:           []platform.WindowControl{platform.WindowControlClose},
				},
			}
			h.do(func() {
				h.Window().SetTitle("WinTitle")
				h.w.setTitleBar(probe)
			})

			h.do(func() {
				f := h.w.presented
				assertTextStyle(t, "probe", f.byID.get("root/host/probe").ts, tc.probeSize, tc.probeWt, tc.probeLH)
				assertTextStyle(t, "explicit resetRegular", f.byID.get("root/host/resetRegular").ts, 14, Regular, 0)

				// Enclosed controls & interactive widgets remain on Body baseline (14 Regular 0).
				assertTextStyle(t, "Button", findTextExact(f.byID.get("root/host/btn"), "Btn").ts, 14, Regular, 0)
				assertTextStyle(t, "Checkbox", findTextExact(f.byID.get("root/host/chk"), "Chk").ts, 14, Regular, 0)
				assertTextStyle(t, "Switch", findTextExact(f.byID.get("root/host/sw"), "Sw").ts, 14, Regular, 0)
				assertTextStyle(t, "TextField", f.byID.get("root/host/tf").ts, 14, Regular, 0)
				assertTextStyle(t, "SearchField", findKindDFS(f.byID.get("root/host/sf"), kindTextField).ts, 14, Regular, 0)
				assertTextStyle(t, "TextArea", findKindDFS(f.byID.get("root/host/ta"), kindTextField).ts, 14, Regular, 0)
				assertTextStyle(t, "Segmented", findTextExact(f.byID.get("root/host/seg"), "SegA").ts, 14, Regular, 0)
				assertTextStyle(t, "Tabs", findTextExact(f.byID.get("root/host/tabs"), "TabOne").ts, 14, Regular, 0)
				assertTextStyle(t, "MenuBar", findTextExact(f.byID.get("root/host/mbWrap"), "File").ts, 14, Regular, 0)
				assertTextStyle(t, "Popover content", findTextExact(f.root, "PopBody").ts, 14, Regular, 0)

				// Toolbar: Button stays isolated while custom ToolbarItem inherits parent typography.
				assertTextStyle(t, "Toolbar Button", findTextExact(f.byID.get("root/host/tb"), "TBBtn").ts, 14, Regular, 0)
				assertTextStyle(t, "Toolbar Custom", findTextExact(f.byID.get("root/host/tb"), "TBCust").ts, tc.probeSize, tc.probeWt, tc.probeLH)

				// Calendar stays isolated on Body baseline without blowing up day labels to 28 px.
				assertTextStyle(t, "Calendar day", findTextExact(f.byID.get("root/host/cal"), "15").ts, 14, Regular, 0)

				// Presets and GNOME title bar keep Bold contract even under parent display/raw style.
				assertTextStyle(t, "SectionHeader", findTextExact(f.byID.get("root/host/formSec"), "FormSec").ts, 14, Bold, 0)
				assertTextStyle(t, "ListSectionHeader", findTextExact(f.byID.get("root/host/list"), "ListSec").ts, 14, Bold, 0)
				assertTextStyle(t, "GNOME TitleBar", findTextExact(f.byID.get("window-controls/title-bar"), "WinTitle").ts, 14, Bold, 0)

				// Initial TextRoleTitle on clearBtn before hover.
				assertTextStyle(t, "clearBtn static", findTextExact(f.byID.get("root/host/clearBtn"), "Clear").ts, 18, Bold, 1.3)
			})

			// Enter and leave hover on clearBtn: must fall back to Button default (14 Regular 0) rather than Display(28), then restore Title(18).
			cb := windowBoundsOf(h, "root/host/clearBtn")
			h.MoveAt(cb.X+cb.Width/2, cb.Y+cb.Height/2)
			noErrors(t, h)
			h.do(func() {
				assertTextStyle(t, "clearBtn hovered", findTextExact(h.w.presented.byID.get("root/host/clearBtn"), "Clear").ts, 14, Regular, 0)
			})
			h.MoveAt(1, 1)
			noErrors(t, h)
			h.do(func() {
				assertTextStyle(t, "clearBtn unhovered", findTextExact(h.w.presented.byID.get("root/host/clearBtn"), "Clear").ts, 18, Bold, 1.3)
			})

			// Open Button.Menu and verify menu item text sits on Body baseline (14 Regular 0).
			must(t, h.Click("root/host/menuBtn"))
			h.do(func() {
				mi := findTextExact(h.w.presented.root, "MenuAct")
				if mi == nil {
					t.Fatal("menu item MenuAct not mounted")
				}
				assertTextStyle(t, "Menu item", mi.ts, 14, Regular, 0)
			})
		})
	}
}

// TestTextRoleCompositeControlsAndSlots verifies per-slot typography adoption,
// caller inheritance, popup isolation, and unchanged icon/compact geometry across
// composite built-in controls.
func TestTextRoleCompositeControlsAndSlots(t *testing.T) {
	t.Run("FieldAndInfoBarAndDisclosureAndTable", func(t *testing.T) {
		rows := Slice([]string{"RowVal"}, func(s string) string { return s })
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Padding(8).Gap(6).Child(
				Div().TextRole(TextRoleHeadline).Column().Child(
					Field("HeadField", TextField("fHead", "Alice")).Description("HelpText"),
					Field("ErrField", TextField("fErr", "Eve")).Error("ErrText"),
				),
				Field("PlainField", TextField("fPlain", "Bob")).Description("PlainHelp"),
				Div().TextRole(TextRoleDisplay).Column().Child(
					InfoBar("ibIso", InfoBarInformational).Title("IsoTitle").Message("IsoMsg").Button("IsoBtn", nil),
					InfoBar("ibRole", InfoBarWarning).Title("RoleTitle").Message("RoleMsg").Button("RoleBtn", nil).TextRole(TextRoleTitle),
					Disclosure("discIso", "IsoDisc", true).Content(Text("IsoDiscBody")),
					Disclosure("discRole", "RoleDisc", true).Content(Text("RoleDiscBody")).TextRole(TextRoleHeadline),
					Table("tbl", rows, TextCol("c1", "ColHeader", func(s string) string { return s })).Height(80),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 700, Height: 700, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			f := h.w.presented
			// Field: label inherits parent size/lineHeight + Medium; helper/error use Caption (12 Regular 1.3); child TextField resets to Body defaults.
			assertTextStyle(t, "Field Headline label", findTextExact(f.root, "HeadField").ts, 16, Medium, 1.35)
			assertTextStyle(t, "Field description", findTextExact(f.root, "HelpText").ts, 12, Regular, 1.3)
			assertTextStyle(t, "Field error", findTextExact(f.root, "ErrText").ts, 12, Regular, 1.3)
			assertTextStyle(t, "Field TextField", f.byID.get("root/fHead").ts, 14, Regular, 0)
			assertTextStyle(t, "Field Plain label", findTextExact(f.root, "PlainField").ts, 14, Medium, 0)
			assertTextStyle(t, "Field Plain help", findTextExact(f.root, "PlainHelp").ts, 12, Regular, 1.3)

			// InfoBar: root isolates Display; Title keeps effective font + Bold; caller TextRole propagates to title & message while Button isolates.
			assertTextStyle(t, "InfoBar iso title", findTextExact(f.byID.get("root/ibIso"), "IsoTitle").ts, 14, Bold, 0)
			assertTextStyle(t, "InfoBar iso msg", findTextExact(f.byID.get("root/ibIso"), "IsoMsg").ts, 14, Regular, 0)
			assertTextStyle(t, "InfoBar iso btn", findTextExact(f.byID.get("root/ibIso"), "IsoBtn").ts, 14, Regular, 0)
			assertTextStyle(t, "InfoBar role title", findTextExact(f.byID.get("root/ibRole"), "RoleTitle").ts, 18, Bold, 1.3)
			assertTextStyle(t, "InfoBar role msg", findTextExact(f.byID.get("root/ibRole"), "RoleMsg").ts, 18, Bold, 1.3)
			assertTextStyle(t, "InfoBar role btn", findTextExact(f.byID.get("root/ibRole"), "RoleBtn").ts, 14, Regular, 0)

			// Disclosure: root isolates Display; explicit TextRole propagates to title & content while chevron icon keeps fixed size.
			assertTextStyle(t, "Disclosure iso hdr", findTextExact(f.byID.get("root/discIso"), "IsoDisc").ts, 14, Regular, 0)
			assertTextStyle(t, "Disclosure iso body", findTextExact(f.byID.get("root/discIso"), "IsoDiscBody").ts, 14, Regular, 0)
			discRoleNode := f.byID.get("root/discRole")
			assertTextStyle(t, "Disclosure role hdr", findTextExact(discRoleNode, "RoleDisc").ts, 16, Semibold, 1.35)
			assertTextStyle(t, "Disclosure role body", findTextExact(discRoleNode, "RoleDiscBody").ts, 16, Semibold, 1.35)
			if discIcon := findKindDFS(discRoleNode, kindIcon); discIcon == nil || discIcon.ts.size != 12 {
				t.Fatalf("Disclosure chevron icon size mismatch: %+v", discIcon.ts)
			}

			// Table header: TextRoleCaption + Bold (12 Bold 1.3) even inside Display parent.
			assertTextStyle(t, "Table header", findTextExact(f.byID.get("root/tbl"), "ColHeader").ts, 12, Bold, 1.3)
		})
	})

	t.Run("DialogAndSheetAndToastAndTooltip", func(t *testing.T) {
		showDlg := true
		showSheet := false
		v := newView(func(cx *Cx) Element {
			host := Div().ID("host").TextRole(TextRoleDisplay).Column().Gap(8).Padding(12).Child(
				Button("toastBtn", "MakeToast").OnClick(func(cx *Cx) {
					cx.Toast(Toast{Text: "ToastMsg", Action: "ToastAct", Duration: -1, OnAction: func(*Cx) {}})
				}),
				Button("tipBtn", "HoverTip").Tooltip("TipText"),
			)
			if showDlg {
				host.Child(Dialog("dlg").Title("DlgTitle").Message("DlgMsg").Confirm("DlgOK", nil))
			}
			if showSheet {
				host.Child(Sheet("sht").Open(true).Title("SheetTitle").Child(Text("SheetBody")))
			}
			return Div().ID("root").SizeFull().Child(host)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 480, ManualClock: true, verifyIncremental: true})
		defer h.Close()

		// Dialog open under Display parent.
		h.do(func() {
			f := h.w.presented
			assertTextStyle(t, "Dialog title", findTextExact(f.root, "DlgTitle").ts, 18, Bold, 1.3)
			assertTextStyle(t, "Dialog msg", findTextExact(f.root, "DlgMsg").ts, 14, Regular, 0)
			assertTextStyle(t, "Dialog ok", findTextExact(f.root, "DlgOK").ts, 14, Regular, 0)
		})

		// Switch from Dialog to Sheet under Display parent.
		update(h, v, func() {
			showDlg = false
			showSheet = true
		})
		h.do(func() {
			f := h.w.presented
			assertTextStyle(t, "Sheet title", findTextExact(f.root, "SheetTitle").ts, 18, Bold, 1.3)
			assertTextStyle(t, "Sheet body", findTextExact(f.root, "SheetBody").ts, 14, Regular, 0)
		})

		// Dismiss sheet, trigger Toast and Tooltip under Display parent.
		update(h, v, func() { showSheet = false })
		must(t, h.Click("root/host/toastBtn"))
		h.do(func() {
			f := h.w.presented
			assertTextStyle(t, "Toast msg", findTextExact(f.root, "ToastMsg").ts, 14, Regular, 0)
			assertTextStyle(t, "Toast action", findTextExact(f.root, "ToastAct").ts, 14, Semibold, 0)
		})

		tb := windowBoundsOf(h, "root/host/tipBtn")
		h.MoveAt(tb.X+tb.Width/2, tb.Y+tb.Height/2)
		h.Advance(time.Second)
		h.do(func() {
			tip := findTextExact(h.w.presented.root, "TipText")
			if tip == nil {
				t.Fatal("tooltip TipText never appeared")
			}
			assertTextStyle(t, "Tooltip", tip.ts, 12, Regular, 1.3)
		})
	})

	t.Run("NumberAndDateAndTimeAndDateRange", func(t *testing.T) {
		sampleDate := DateOf(2026, 3, 15)
		sampleRange := DateRangeOf(DateOf(2026, 3, 10), DateOf(2026, 3, 15))
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Padding(10).Gap(6).Child(
				Div().TextRole(TextRoleDisplay).Column().Gap(4).Child(
					NumberField("nfIso", 42),
					DateField("dfIso", sampleDate),
					TimeField("tfIso", TimeOf(9, 30, 0)),
					DateRangeField("drfIso", sampleRange),
				),
				NumberField("nfRole", 42).Step(1).TextRole(TextRoleTitle),
				DateField("dfBody", sampleDate),
				DateField("dfRole", sampleDate).TextRole(TextRoleTitle),
				TimeField("tfRole", TimeOf(9, 30, 0)).TextRole(TextRoleTitle),
				DateRangeField("drfRole", sampleRange).TextRole(TextRoleTitle),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 700, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			f := h.w.presented
			// NumberField: Display parent isolated; explicit TextRole reaches input while +/- icons stay small.
			assertTextStyle(t, "NumberField iso input", findKindDFS(f.byID.get("root/nfIso"), kindTextField).ts, 14, Regular, 0)
			nfRoleNode := f.byID.get("root/nfRole")
			assertTextStyle(t, "NumberField role input", nfRoleNode.ts, 18, Bold, 1.3)
			var nfIcons []*node
			collectKindDFS(f.byID.get("root/nfRole-increment"), kindIcon, &nfIcons)
			collectKindDFS(f.byID.get("root/nfRole-decrement"), kindIcon, &nfIcons)
			if len(nfIcons) != 2 {
				t.Fatalf("NumberField expected 2 stepper icons, got %d", len(nfIcons))
			}
			for _, ic := range nfIcons {
				if ic.ts.size != 10 {
					t.Fatalf("NumberField icon size mismatch (got %v, want 10): %+v", ic.ts.size, ic.ts)
				}
			}

			// DateField: iso stays 14; explicit Title propagates to segments and enlarges segment width via resolveStaticFontSize.
			dfIsoSeg := findKindDFS(f.byID.get("root/dfIso"), kindTextField)
			if dfIsoSeg == nil {
				t.Fatal("DateField iso segment not found")
			}
			assertTextStyle(t, "DateField iso seg", dfIsoSeg.ts, 14, Regular, 0)
			var bodySegs, roleSegs []*node
			collectKindDFS(f.byID.get("root/dfBody"), kindTextField, &bodySegs)
			collectKindDFS(f.byID.get("root/dfRole"), kindTextField, &roleSegs)
			if len(bodySegs) == 0 || len(bodySegs) != len(roleSegs) {
				t.Fatalf("DateField segment count mismatch: body=%d role=%d", len(bodySegs), len(roleSegs))
			}
			for i, seg := range roleSegs {
				assertTextStyle(t, fmt.Sprintf("DateField role seg %d", i), seg.ts, 18, Bold, 1.3)
				if seg.bounds.Width <= bodySegs[i].bounds.Width {
					t.Fatalf("DateField TextRoleTitle seg %d width %v did not expand over body width %v", i, seg.bounds.Width, bodySegs[i].bounds.Width)
				}
			}
			if dfBtn := f.byID.get("root/dfRole/choose-date"); dfBtn != nil {
				if ic := findKindDFS(dfBtn, kindIcon); ic == nil || ic.ts.size != 16 {
					t.Fatalf("DateField calendar icon size = %v, want 16 (not enlarged to 18)", ic.ts.size)
				}
			}

			// TimeField: iso stays 14; explicit Title propagates.
			assertTextStyle(t, "TimeField iso seg", findKindDFS(f.byID.get("root/tfIso"), kindTextField).ts, 14, Regular, 0)
			assertTextStyle(t, "TimeField role seg", findKindDFS(f.byID.get("root/tfRole"), kindTextField).ts, 18, Bold, 1.3)

			// DateRangeField: iso stays 14; explicit Title propagates to start & end segments.
			assertTextStyle(t, "DateRangeField iso seg", findKindDFS(f.byID.get("root/drfIso"), kindTextField).ts, 14, Regular, 0)
			var drfRoleSegs []*node
			collectKindDFS(f.byID.get("root/drfRole"), kindTextField, &drfRoleSegs)
			if len(drfRoleSegs) < 6 {
				t.Fatalf("DateRangeField expected start+end segments, got %d", len(drfRoleSegs))
			}
			for i, seg := range drfRoleSegs {
				assertTextStyle(t, fmt.Sprintf("DateRangeField role seg %d", i), seg.ts, 18, Bold, 1.3)
			}
		})

		// Open DateField calendar popup under TextRoleTitle and verify popup isolates to Body (14).
		must(t, h.Click("root/dfRole/choose-date"))
		h.do(func() {
			dlg := h.w.presented.byID.get("root/dfRole/calendar-dialog")
			if dlg == nil {
				t.Fatal("DateField popup calendar-dialog did not mount")
			}
			day15 := findTextExact(dlg, "15")
			if day15 == nil {
				t.Fatal("DateField popup day 15 not found")
			}
			assertTextStyle(t, "DateField popup day", day15.ts, 14, Regular, 0)
		})
		must(t, h.Press("escape"))

		// Open DateRangeField calendar popup under TextRoleTitle and verify popup isolates to Body (14).
		must(t, h.Click("root/drfRole/choose-range"))
		h.do(func() {
			dlg := h.w.presented.byID.get("root/drfRole/range-dialog")
			if dlg == nil {
				dlg = findPopoverLayerNode(h.w.presented, "root/drfRole")
			}
			if dlg == nil {
				t.Fatal("DateRangeField popup did not mount")
			}
			var texts []*node
			collectKindDFS(dlg, kindText, &texts)
			if len(texts) == 0 {
				t.Fatal("DateRangeField popup had no text nodes")
			}
			for _, tn := range texts {
				if tn.ts.size > 15 {
					t.Fatalf("DateRangeField popup text %q leaked enlarged font: %+v", tn.text, tn.ts)
				}
			}
		})
	})

	t.Run("SelectAndComboboxAndRadioAndColor", func(t *testing.T) {
		cbVal := "H"
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().SizeFull().Padding(10).Gap(6).Child(
				Div().TextRole(TextRoleDisplay).Column().Gap(4).Child(
					SelectStrings("selIso", []string{"OptOne", "OptTwo"}).SelectedKey("OptOne"),
					Combobox("cbIso", "Hi", []string{"Hi", "Hello"}),
					Radio("soloRadio", 1).Text("SoloRadio"),
					RadioGroup("rgIso", 1).Child(Radio("inIso", 1).Text("InIso")),
					ColorPicker("cp", RGB(0xff4020)).Format(ColorFormatRGB),
					ColorField("cf", RGB(0x0080ff)).Format(ColorFormatRGB).TextRole(TextRoleTitle),
				),
				SelectStrings("selRole", []string{"Alpha", "Beta"}).SelectedKey("Beta").TextRole(TextRoleTitle).Searchable(),
				SelectStrings("selCustom", []string{"CustomItem"}).SelectedKey("CustomItem").TextRole(TextRoleTitle).OptionContent(func(cx *Cx, item string, st OptionState) Element {
					return Div().Child(Text("CustomSlot-" + item))
				}),
				Combobox("cbRole", cbVal, []string{"Hi", "Hello"}).OnChange(func(_ *Cx, s string) { cbVal = s }).TextRole(TextRoleTitle),
				RadioGroup("rgRole", 1).TextRole(TextRoleTitle).Child(
					Radio("inInherit", 1).Text("InInherit"),
					Radio("inOverride", 2).Text("InOverride").TextRole(TextRoleCaption),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 900, Height: 900, verifyIncremental: true})
		defer h.Close()

		h.do(func() {
			f := h.w.presented
			// Isolation under Display.
			assertTextStyle(t, "Select iso value", findTextExact(f.byID.get("root/selIso"), "OptOne").ts, 14, Regular, 0)
			assertTextStyle(t, "Combobox iso input", findKindDFS(f.byID.get("root/cbIso"), kindTextField).ts, 14, Regular, 0)
			assertTextStyle(t, "Radio solo", findTextExact(f.byID.get("root/soloRadio"), "SoloRadio").ts, 14, Regular, 0)
			assertTextStyle(t, "RadioGroup iso", findTextExact(f.byID.get("root/rgIso/inIso"), "InIso").ts, 14, Regular, 0)

			// ColorPicker: channel short labels keep 11 px untouched while root isolates Display.
			assertTextStyle(t, "ColorPicker R label", findTextExact(f.byID.get("root/cp"), "R").ts, 11, Regular, 0)
			var cpInputs []*node
			collectKindDFS(f.byID.get("root/cp"), kindTextField, &cpInputs)
			for _, inp := range cpInputs {
				assertTextStyle(t, "ColorPicker input", inp.ts, 14, Regular, 0)
			}

			// RadioGroup explicit role passes through to children unless overridden.
			assertTextStyle(t, "RadioGroup role inherit", findTextExact(f.byID.get("root/rgRole/inInherit"), "InInherit").ts, 18, Bold, 1.3)
			assertTextStyle(t, "RadioGroup role override", findTextExact(f.byID.get("root/rgRole/inOverride"), "InOverride").ts, 12, Regular, 1.3)

			// Select explicit role reaches ValueContent trigger display.
			assertTextStyle(t, "Select role value", findTextExact(f.byID.get("root/selRole"), "Beta").ts, 18, Bold, 1.3)
			assertTextStyle(t, "Combobox role input", findKindDFS(f.byID.get("root/cbRole"), kindTextField).ts, 18, Bold, 1.3)
		})

		// Open searchable Select popup: built-in rows + search box isolate to TextRoleBody (14 Regular/Bold 0).
		must(t, h.Click("root/selRole"))
		var selectPop *node
		h.do(func() {
			selectPop = findNodeDFS(h.w.presented.root, func(n *node) bool {
				return n.layer != nil && findTextExact(n, "Alpha") != nil
			})
			if selectPop == nil {
				t.Fatal("Select popup did not mount")
			}
			assertTextStyle(t, "Select popup unselected", findTextExact(selectPop, "Alpha").ts, 14, Regular, 0)
			assertTextStyle(t, "Select popup selected", findTextExact(selectPop, "Beta").ts, 14, Bold, 0)
		})
		// Type nonexistent query to inspect no-matches row isolation.
		h.Type("zzz-no-match")
		h.do(func() {
			f := h.w.presented
			var searchField *node
			if pop := findNodeDFS(f.root, func(n *node) bool { return n.layer != nil && findKindDFS(n, kindTextField) != nil }); pop != nil {
				searchField = findKindDFS(pop, kindTextField)
			}
			if searchField == nil {
				t.Fatal("Select search input not mounted")
			}
			assertTextStyle(t, "Select popup search", searchField.ts, 14, Regular, 0)
		})
		must(t, h.Press("escape"))

		// Open custom OptionContent Select popup: selected row keeps Bold preference without forcing TextRoleBody onto OptionContent.
		must(t, h.Click("root/selCustom"))
		h.do(func() {
			cust := findTextExact(h.w.presented.root, "CustomSlot-CustomItem")
			if cust == nil {
				t.Fatal("custom Select OptionContent row not mounted")
			}
			if cust.ts.weight != Bold || cust.ts.size != 18 || absDiff(cust.ts.lineHeight, 1.3) > 0.001 {
				t.Fatalf("custom Select selected OptionContent ts = %+v, want size 18 Bold lineHeight 1.3", cust.ts)
			}
		})
		must(t, h.Press("escape"))

		// Open ColorField popover under TextRoleTitle: popover isolates to TextRoleBody while channel R stays 11 px.
		must(t, h.Click("root/cf"))
		h.do(func() {
			pop := findPopoverLayerNode(h.w.presented, "root/cf")
			if pop == nil {
				t.Fatal("ColorField popover did not mount")
			}
			assertTextStyle(t, "ColorField popup R label", findTextExact(pop, "R").ts, 11, Regular, 0)
			var popTexts []*node
			collectKindDFS(pop, kindText, &popTexts)
			for _, pt := range popTexts {
				if pt.ts.size >= 18 {
					t.Fatalf("ColorField popup text %q leaked Title size: %+v", pt.text, pt.ts)
				}
			}
		})
	})

	t.Run("WebViewPlaceholderAndDialogAndOptionMenu", func(t *testing.T) {
		cw := newHeadlessCompositedWindow()
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").TextRole(TextRoleDisplay).Column().Size(420).Padding(8).
				Child(WebView("wv").Width(320).Height(180))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 420, compositedHost: cw, verifyIncremental: true})
		defer h.Close()

		// WebView load-error placeholder renders TextRoleCaption glyph size (12 px at scale 1).
		h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: errors.New("offline")})
		h.do(func() {
			wvNode := h.w.presented.byID.get("root/wv")
			if wvNode == nil {
				t.Fatal("WebView node root/wv not found")
			}
			sc := &scene.Scene{}
			sc.Reset(420, 420, scene.Color{})
			b := builder{w: h.w, th: h.w.app.theme, strings: h.w.app.resolvedStrings(), fonts: h.w.app.fonts, scale: 1}
			b.paintWebView(sc, wvNode, 1)
			if len(sc.Glyphs) == 0 {
				t.Fatal("WebView placeholder emitted zero glyphs")
			}
			if absDiff(sc.Glyphs[0].Key.Size, 12) > 0.01 {
				t.Fatalf("WebView placeholder glyph size = %v, want 12 (TextRoleCaption)", sc.Glyphs[0].Key.Size)
			}
		})
		h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventLoadStart})

		// Open WebViewOptionMenu under Display parent: group header is Caption Semibold, selected option is Body Bold, unselected is Body Regular.
		h.Focus("root/wv")
		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind:  platform.WebViewEventOptionMenu,
			ReqID: 1,
			OptionMenu: &platform.WebViewOptionMenu{
				Anchor: platform.Rect{X: 16, Y: 24, W: 140, H: 30},
				Items: []platform.WebViewOptionItem{
					{Label: "Fruits", Group: true},
					{Label: "Apple", Selected: true},
					{Label: "Cherry"},
				},
			},
		})
		h.nextFrame()
		h.do(func() {
			opts := h.w.presented.byID.get("root/wv/options")
			if opts == nil {
				t.Fatal("WebOptionMenu popup not mounted")
			}
			assertTextStyle(t, "WebOptionMenu group header", findTextExact(opts, "Fruits").ts, 12, Semibold, 1.3)
			assertTextStyle(t, "WebOptionMenu selected option", findTextExact(opts, "Apple").ts, 14, Bold, 0)
			assertTextStyle(t, "WebOptionMenu option", findTextExact(opts, "Cherry").ts, 14, Regular, 0)
		})
		must(t, h.Press("escape"))

		// Open built-in WebViewDialog under Display parent: card is Body, title is BodyStrong (14 Semibold 0).
		v2 := newView(func(cx *Cx) Element {
			return Div().ID("root").TextRole(TextRoleDisplay).Column().Size(420).
				Child(WebView("wv").Size(200).URL("https://example.com"))
		})
		h2 := openDialogHost(t, v2)
		h2.emitHostEvent(dialogHost, webDialogEvent(platform.WebViewDialogAlert, 2))
		h2.do(func() {
			dlg := h2.w.presented.byID.get(dialogHost + "/dialog")
			if dlg == nil {
				t.Fatal("WebViewDialog did not mount")
			}
			wantTitle := webDialogTitleWith("https://example.com", true, h2.w.app.resolvedStrings())
			assertTextStyle(t, "WebViewDialog origin title", findTextExact(dlg, wantTitle).ts, 14, Semibold, 0)
			assertTextStyle(t, "WebViewDialog message", findTextExact(dlg, "Message").ts, 14, Regular, 0)
		})
	})
}
