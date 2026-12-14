package ui

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/linuxsong/ambi/internal/paint"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/svg"
	"github.com/linuxsong/ambi/internal/text"
)

//go:embed testdata/icons/*.svg
var testIconEmbedFS embed.FS

func TestIconBuiltInLimitAndStaticBoxingBounds(t *testing.T) {
	plain := []IconName{
		IconCheck, IconChevronDown, IconChevronUp, IconChevronLeft, IconChevronRight,
		IconClose, IconPlus, IconMinus, IconSearch, IconTrash, IconEdit, IconGrip,
		IconMore, IconMenu, IconFolder, IconFile, IconCalendar, IconInfo, IconWarning,
		IconError, IconArrowLeft, IconArrowRight, IconArrowUp, IconArrowDown,
		IconChevronsLeft, IconChevronsRight, IconHome, IconExternalLink,
		IconMoreVertical, IconSidebar, IconFolderOpen, IconSave, IconCopy, IconCut,
		IconPaste, IconUndo, IconRedo, IconDownload, IconUpload, IconRefresh,
		IconFilter, IconSort, IconShare, IconLink, IconPaperclip, IconSettings,
		IconUser, IconBell, IconLock, IconUnlock, IconEye, IconEyeOff, IconStar,
		IconPin, IconBookmark, IconClock, IconHelp, IconCheckCircle, IconZoomIn,
		IconZoomOut, IconMaximize, IconMinimize, IconPlay, IconPause, IconVolume,
		IconVolumeMute, IconBold, IconItalic, IconUnderline, IconCode,
		IconHeart, IconMail, IconPhone, IconThumbsUp, IconSend, IconCamera,
		IconMicrophone, IconReply, IconStop, IconRotateClockwise, IconShoppingCart,
		IconLogOut, IconDocument, IconLocation, IconGlobe, IconCloseCircle, IconEmoji,
		IconList, IconImage, IconUserAdd, IconGridView, IconBook, IconWrench,
		IconVideo, IconPrint, IconMap, IconSun, IconMoon, IconFlag, IconBan,
		IconPalette, IconSkipNext, IconThumbsDown, IconSkipPrevious, IconFastForward,
		IconForwardMessage, IconFolderAdd, IconKeyboard, IconText, IconRepeat,
		IconShuffle, IconPhoneOff, IconRewind, IconTextAlignStart, IconReplyAll,
		IconSidebarEnd, IconTextAlignCenter, IconTextAlignEnd, IconPanelBottom,
		IconUsers, IconPlusCircle, IconDashboard, IconMessage, IconHistory,
		IconShield, IconSliders,
	}
	aliases := []struct {
		name  IconName
		shape IconName
	}{
		{IconChevronForward, IconChevronRight},
		{IconChevronBackward, IconChevronLeft},
		{IconArrowForward, IconArrowRight},
		{IconArrowBackward, IconArrowLeft},
	}
	shapeCount := IconName(text.BuiltInIconCount()) // shapes occupy 1..shapeCount-1
	if want := int(shapeCount) - 1; len(plain) != want {
		t.Fatalf("plain constants = %d, want one per shape (%d)", len(plain), want)
	}
	if len(iconInfos) != 256 {
		t.Fatalf("len(iconInfos) = %d, want 256 (Go runtime staticuint64s covers 0..255)", len(iconInfos))
	}

	registered := make(map[IconName]bool, len(plain)+len(aliases))
	register := func(name IconName) {
		t.Helper()
		// 1. Every constant fits in 1..255 so boxing into IconSource never allocates.
		if name == 0 || name > 255 {
			t.Fatalf("built-in IconName %d outside 1..255", name)
		}
		if registered[name] {
			t.Fatalf("built-in IconName %d registered twice", name)
		}
		registered[name] = true
	}

	// 2. Plain constants equal their shape index and mirror automatically
	// exactly when ADR-068 §15.5.5 lists them.
	for _, name := range plain {
		register(name)
		if name >= shapeCount {
			t.Fatalf("plain IconName %d is not a shape index (shapes are 1..%d)", name, shapeCount-1)
		}
		want := iconInfo{shape: text.Icon(name), autoMirror: autoMirrorIcons[name]}
		if got := iconInfos[name]; got != want {
			t.Fatalf("iconInfos[%d] = %+v, want %+v", name, got, want)
		}
	}

	minAlias := IconName(256)
	for _, alias := range aliases {
		register(alias.name)
		minAlias = min(minAlias, alias.name)
		// 4. Each alias points to the shape of a plain constant.
		info := iconInfos[alias.name]
		if info.shape != text.Icon(alias.shape) || !info.autoMirror {
			t.Fatalf("iconInfos[%d] = %+v, want shape %d with autoMirror", alias.name, info, alias.shape)
		}
		if iconInfos[info.shape] != (iconInfo{shape: info.shape}) {
			t.Fatalf("alias %d shape %d is not a plain constant", alias.name, info.shape)
		}
	}
	// 3. Aliases are allocated downward from 255 and stay above the shape range.
	if minAlias < shapeCount {
		t.Fatalf("alias range starts at %d, overlapping shapes 1..%d", minAlias, shapeCount-1)
	}
	for v := minAlias; v <= 255; v++ {
		if !registered[v] {
			t.Fatalf("alias range %d..255 has a gap at %d", minAlias, v)
		}
	}

	// 5. Unregistered values look up the zero iconInfo and draw nothing.
	for v := range IconName(len(iconInfos)) {
		if !registered[v] && iconInfos[v] != (iconInfo{}) {
			t.Fatalf("unregistered IconName %d has iconInfo %+v, want zero", v, iconInfos[v])
		}
	}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Row().Child(
			Icon(IconName(200)).ID("unassigned").FontSize(24),
			Icon(IconName(256)).ID("past-table").FontSize(24),
			Icon(IconName(1<<20)).ID("far").FontSize(24).MirrorInRightToLeft(),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
	defer h.Close()
	for _, id := range []string{"root/unassigned", "root/past-table", "root/far"} {
		n := presentedNode(h, id)
		if n == nil || n.icon != 0 || n.iconFlags&iconFlagCustom != 0 {
			t.Fatalf("%s = %+v, want built-in icon node with no shape", id, n)
		}
	}
	noErrors(t, h)
}

// autoMirrorIcons is the ADR-068 §15.5.5 list of built-in icons that mirror in
// RTL without MirrorInRightToLeft. It is spelled out so a manifest edit that
// changes the set fails TestIconAutoMirrorSet.
var autoMirrorIcons = map[IconName]bool{
	IconUndo: true, IconRedo: true, IconExternalLink: true, IconSidebar: true,
	IconSend: true, IconReply: true, IconReplyAll: true, IconForwardMessage: true,
	IconList: true, IconLogOut: true, IconTextAlignStart: true, IconTextAlignEnd: true,
	IconSidebarEnd: true, IconChevronForward: true, IconChevronBackward: true,
	IconArrowForward: true, IconArrowBackward: true,
}

func TestIconAutoMirrorSet(t *testing.T) {
	got := map[IconName]bool{}
	for v, info := range iconInfos {
		if info.autoMirror {
			got[IconName(v)] = true
		}
	}
	if len(autoMirrorIcons) != 17 {
		t.Fatalf("autoMirrorIcons lists %d names, want 13 plain constants and 4 aliases", len(autoMirrorIcons))
	}
	for name := range autoMirrorIcons {
		if !got[name] {
			t.Errorf("IconName %d: autoMirror = false, want true", name)
		}
	}
	for name := range got {
		if !autoMirrorIcons[name] {
			t.Errorf("IconName %d (shape %d): autoMirror = true, want false", name, iconInfos[name].shape)
		}
	}
}

// TestIconAutoMirrorTable draws every registered IconName and checks that it
// mirrors in an RTL window exactly when iconInfos marks it autoMirror, and
// never in LTR.
func TestIconAutoMirrorTable(t *testing.T) {
	var names []IconName
	for v, info := range iconInfos {
		if info.shape != 0 {
			names = append(names, IconName(v))
		}
	}
	if want := text.BuiltInIconCount() - 1 + 4; len(names) != want {
		t.Fatalf("registered icon names = %d, want %d", len(names), want)
	}
	const cols = 16
	root := newView(func(*Cx) Element {
		grid := Div().ID("icons").Column().Gap(2)
		for start := 0; start < len(names); start += cols {
			row := Div().Row().Gap(2)
			for _, name := range names[start:min(start+cols, len(names))] {
				row.Child(Icon(name).ID(fmt.Sprintf("i%d", name)))
			}
			grid.Child(row)
		}
		return grid
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 240, verifyIncremental: true})
	defer h.Close()
	check := func(rtl bool) {
		t.Helper()
		for _, name := range names {
			info := iconInfos[name]
			n := presentedNode(h, fmt.Sprintf("icons/i%d", name))
			if n == nil || n.icon != uint32(info.shape) {
				t.Fatalf("rtl=%v IconName %d: node %+v, want shape %d", rtl, name, n, info.shape)
			}
			if got, want := n.iconFlags&iconFlagMirrored != 0, rtl && info.autoMirror; got != want {
				t.Errorf("rtl=%v IconName %d (shape %d): mirrored = %v, want %v", rtl, name, info.shape, got, want)
			}
		}
		h.do(func() {
			sz := LightTheme().FontSize
			var keys []scene.GlyphKey
			for _, g := range h.w.presented.scene.Glyphs {
				if g.Key.Face == text.IconFace {
					keys = append(keys, g.Key)
				}
			}
			if len(keys) != len(names) {
				t.Errorf("rtl=%v: %d icon glyphs, want %d", rtl, len(keys), len(names))
				return
			}
			for i, name := range names {
				info := iconInfos[name]
				if want := text.IconGlyphKey(info.shape, sz, rtl && info.autoMirror); keys[i] != want {
					t.Errorf("rtl=%v IconName %d: glyph key %+v, want %+v", rtl, name, keys[i], want)
				}
			}
		})
	}
	check(false)
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionRightToLeft) })
	h.Settle()
	check(true)
	h.Run(func(*App) { h.Window().SetLayoutDirection(LayoutDirectionLeftToRight) })
	h.Settle()
	check(false)
	noErrors(t, h)
}

// TestIconAutoMirrorOptOut checks that an icon's own LayoutDirection decides
// automatic mirroring and that MirrorInRightToLeft on an icon that already
// mirrors flips it only once.
func TestIconAutoMirrorOptOut(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Row().Gap(4).Child(
			Icon(IconUndo).ID("auto"),
			Icon(IconUndo).ID("opt-out").LayoutDirection(LayoutDirectionLeftToRight),
			Div().ID("ltr").LayoutDirection(LayoutDirectionLeftToRight).Child(Icon(IconUndo).ID("inherited")),
			Icon(IconUndo).ID("once").MirrorInRightToLeft(),
			Icon(IconHistory).ID("unlisted"),
			Icon(IconHistory).ID("explicit").MirrorInRightToLeft(),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 60, verifyIncremental: true})
	defer h.Close()
	for _, tc := range []struct {
		id     string
		mirror bool
	}{
		{"root/auto", true},
		{"root/opt-out", false},
		{"root/ltr/inherited", false},
		{"root/once", true},
		{"root/unlisted", false},
		{"root/explicit", true},
	} {
		n := presentedNode(h, tc.id)
		if n == nil {
			t.Fatalf("%s not presented", tc.id)
		}
		if got := n.iconFlags&iconFlagMirrored != 0; got != tc.mirror {
			t.Errorf("%s mirrored = %v, want %v", tc.id, got, tc.mirror)
		}
	}
	h.do(func() {
		sz := LightTheme().FontSize
		want := []scene.GlyphKey{
			text.IconGlyphKey(text.IconUndo2, sz, true),
			text.IconGlyphKey(text.IconUndo2, sz, false),
			text.IconGlyphKey(text.IconUndo2, sz, false),
			text.IconGlyphKey(text.IconUndo2, sz, true),
			text.IconGlyphKey(text.IconRotateCcwClock, sz, false),
			text.IconGlyphKey(text.IconRotateCcwClock, sz, true),
		}
		var keys []scene.GlyphKey
		for _, g := range h.w.presented.scene.Glyphs {
			if g.Key.Face == text.IconFace {
				keys = append(keys, g.Key)
			}
		}
		if !slices.Equal(keys, want) {
			t.Errorf("glyph keys %+v, want %+v", keys, want)
		}
	})
	noErrors(t, h)
}

var iconBoxingSink IconSource

// runtimeIconName prevents constant folding during allocation verification.
var runtimePlainIcon = IconSave
var runtimeDirIcon = IconChevronForward

func TestIconSourceZeroAllocBoxing(t *testing.T) {
	preBtn := &ButtonElement{}
	preTab := &TabElement{}
	preIcon := &IconElement{}
	preBoxed := IconSource(IconArrowForward)

	if allocs := testing.AllocsPerRun(1000, func() {
		iconBoxingSink = runtimePlainIcon
	}); allocs != 0 {
		t.Fatalf("boxing runtime plain IconName allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		iconBoxingSink = runtimeDirIcon
	}); allocs != 0 {
		t.Fatalf("boxing runtime directional IconName allocs = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		preBtn.Icon(runtimeDirIcon)
		preTab.Icon(runtimePlainIcon)
		preIcon.source = normalizeIconSource(runtimeDirIcon)
		preBtn.Icon(preBoxed)
	}); allocs != 0 {
		t.Fatalf("passing runtime IconName through IconSource slots allocs = %v, want 0", allocs)
	}
}

func BenchmarkIconSourceBoxing(b *testing.B) {
	btn := &ButtonElement{}
	b.ReportAllocs()
	for b.Loop() {
		iconBoxingSink = runtimeDirIcon
		btn.Icon(runtimePlainIcon)
		btn.Icon(runtimeDirIcon)
	}
}

func TestIconSourceComparableAndMemo(t *testing.T) {
	dash := []float32{2, 2}
	rawPath := NewPath().MoveTo(2, 12).LineTo(22, 12).MoveTo(12, 2).LineTo(12, 22)
	p1 := IconFromPath(rawPath, 24, 24).WithStroke(Stroke{Width: 2, Cap: CapRound, Join: JoinRound, Dash: dash})
	p2 := p1
	// Mutating caller path and dash slice must not mutate PathIcon or affect equality.
	rawPath.LineTo(0, 0)
	dash[0] = 99
	pWithOriginal := p1.WithRenderingMode(IconRenderingOriginal)

	svgBytesRaw := []byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8" fill="black"/></svg>`)
	b1 := IconFromSVGBytes(svgBytesRaw)
	svgBytesRaw[0] = 'X' // mutate caller slice after construction
	b2 := b1

	res1 := IconFromSVGResource(testIconEmbedFS, "testdata/icons/badge.svg")
	res2 := IconFromSVGResource(testIconEmbedFS, "testdata/icons/badge.svg")

	// Non-comparable custom fs.FS (holds a slice) must stay comparable inside SVGIcon.
	mapFS := fstest.MapFS{"icon.svg": &fstest.MapFile{Data: []byte(`<svg viewBox="0 0 24 24"><rect x="4" y="4" width="16" height="16"/></svg>`)}}
	ns1 := IconFromSVGResource(mapFS, "icon.svg")
	ns2 := ns1

	// Interface equality must never panic (even with Stroke.Dash or slice-backed fs.FS).
	var i1, i2 IconSource = p1, p2
	var i3 IconSource = pWithOriginal
	var ib1, ib2 IconSource = b1, b2
	var ir1, ir2 IconSource = res1, res2
	var ins1, ins2 IconSource = ns1, ns2
	var idir1, idir2 IconSource = IconChevronForward, IconChevronForward
	if i1 != i2 || i1 == i3 {
		t.Fatal("PathIcon interface equality failed")
	}
	if ib1 != ib2 || ir1 != ir2 || ins1 != ins2 || idir1 != idir2 {
		t.Fatal("IconSource value equality failed")
	}

	// Zero-value normalization must make nil, IconName(0), SVGIcon{}, PathIcon{} equivalent.
	for _, z := range []IconSource{nil, IconName(0), SVGIcon{}, PathIcon{}} {
		if got := normalizeIconSource(z); got != nil {
			t.Fatalf("normalizeIconSource(%#v) = %#v, want nil", z, got)
		}
		if !sameElement(Icon(z), Icon(nil)) {
			t.Fatalf("sameElement(Icon(%#v), Icon(nil)) = false, want true", z)
		}
		if Button("b", "x").Icon(z).icon != nil {
			t.Fatalf("Button.Icon(%#v) did not normalize to nil", z)
		}
		if Tab("t", "x").Icon(z).icon != nil {
			t.Fatalf("Tab.Icon(%#v) did not normalize to nil", z)
		}
	}

	// Erroneous constructed sources retain non-zero status and trigger OnError.
	var gotErrs []error
	renders := 0
	var memoKey IconSource = p1
	var overBytesErr error
	tooBigBytes := []byte(`<svg><!--` + strings.Repeat("a", svg.DefaultMaxBytes) + `--></svg>`)
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(4).Child(
			Memo(memoKey, func(cx *Cx) Element {
				if !cx.w.rechecking {
					renders++
				}
				return Icon(memoKey).ID("memoed").FontSize(24)
			}),
			Icon(IconFromSVGFile("")).OnError(func(_ *Cx, err error) { gotErrs = append(gotErrs, err) }),
			Icon(IconFromSVGBytes(nil)).OnError(func(_ *Cx, err error) { gotErrs = append(gotErrs, err) }),
			Icon(IconFromSVGBytes([]byte(`<svg><broken`))).OnError(func(_ *Cx, err error) { gotErrs = append(gotErrs, err) }),
			Icon(IconFromSVGBytes(tooBigBytes)).OnError(func(_ *Cx, err error) { overBytesErr = err }),
			Icon(IconFromPath(nil, 24, 24)).OnError(func(_ *Cx, err error) { gotErrs = append(gotErrs, err) }),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200})
	defer h.Close()
	h.Settle()

	if len(gotErrs) != 4 || !errors.Is(overBytesErr, svg.ErrTooLarge) {
		t.Fatalf("erroneous sources reported %d errors (over=%v), want 4 + ErrTooLarge: %v", len(gotErrs), overBytesErr, gotErrs)
	}
	if renders != 1 {
		t.Fatalf("initial Memo renders = %d, want 1", renders)
	}
	// Re-rendering with same IconSource key (PathIcon with Dash) reuses Memo subtree without rebuild.
	update(h, v, func() {})
	if renders != 1 {
		t.Fatalf("Memo re-rendered on equal PathIcon (renders=%d), want 1", renders)
	}
	// Changing rendering mode / key invalidates Memo cleanly.
	update(h, v, func() { memoKey = pWithOriginal })
	if renders != 2 {
		t.Fatalf("Memo failed to rebuild on modified PathIcon (renders=%d), want 2", renders)
	}
	// Invalid empty source produces empty node without panicking or erroring.
	update(h, v, func() { memoKey = IconName(0) })
	if n := presentedNode(h, "memoed"); n == nil || n.icon != 0 {
		t.Fatalf("zero IconName rendered non-zero handle: %+v", n)
	}

	// Also verify Memo + IconSource under incremental reference comparison.
	hVerify := NewHeadless(newView(func(cx *Cx) Element {
		return Memo(p1, func(cx *Cx) Element { return Icon(p1).FontSize(24) })
	}), HeadlessOptions{Width: 100, Height: 100, verifyIncremental: true})
	defer hVerify.Close()
	if errs := hVerify.Errors(); len(errs) != 0 {
		t.Fatalf("incremental verification errors: %v", errs)
	}
}

func TestIconHandleBitIsolation(t *testing.T) {
	// Create 210 distinct asymmetric custom SVG icons so sequential handle IDs
	// span past 128 (1<<7, the bit the pre-table IconName encoding used for
	// directional aliases).
	const total = 210
	sources := make([]IconSource, total)
	for i := range total {
		// Asymmetric shape strictly on the left half [1..8]×[2..22] plus unique notch height.
		notch := 2 + (i % 16)
		doc := fmt.Sprintf(`<svg viewBox="0 0 24 24"><rect x="1" y="2" width="7" height="%d" fill="black"/></svg>`, notch)
		sources[i] = IconFromSVGBytes([]byte(doc))
	}
	mirroredCustom := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><rect x="1" y="4" width="6" height="16" fill="black"/></svg>`))

	v := newView(func(cx *Cx) Element {
		rows := make([]Element, 0, 12)
		const perRow = 20
		for start := 0; start < total; start += perRow {
			end := min(total, start+perRow)
			rowKids := make([]Element, 0, end-start)
			for i := start; i < end; i++ {
				rowKids = append(rowKids, Icon(sources[i]).ID(fmt.Sprintf("custom-%d", i)).FontSize(24))
			}
			rows = append(rows, Div().Row().Child(rowKids...))
		}
		rows = append(rows, Div().Row().Child(
			Icon(mirroredCustom).ID("custom-mirrored").FontSize(24).MirrorInRightToLeft(),
			Icon(IconChevronForward).ID("builtin-dir").FontSize(24),
			captionIcon(text.IconGNOMEClose),
		))
		return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Column().Child(rows...)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 400, verifyIncremental: true})
	defer h.Close()

	// Find any icon whose handle low sequence hits bit 7 (1<<7 == 128).
	var hit128 bool
	for i := range total {
		n := presentedNode(h, fmt.Sprintf("root/custom-%d", i))
		if n == nil {
			t.Fatalf("missing custom-%d node", i)
		}
		if n.iconFlags&iconFlagCustom == 0 {
			t.Fatalf("custom-%d missing iconFlagCustom", i)
		}
		if n.iconFlags&iconFlagMirrored != 0 {
			t.Fatalf("custom-%d accidentally mirrored in RTL (handle=%#x flags=%#x)", n.icon, n.iconFlags, n.iconFlags)
		}
		if n.icon&(1<<7) != 0 {
			hit128 = true
			if n.icon&customIconHandleBit == 0 {
				t.Fatalf("custom-%d bit7 handle %#x lost customIconHandleBit", i, n.icon)
			}
		}
	}
	if !hit128 {
		t.Fatalf("none of %d custom icon handles had bit 7 set", total)
	}

	// Verify explicit MirrorInRightToLeft works for custom icons, and built-in directional works too.
	cm := presentedNode(h, "root/custom-mirrored")
	if cm.iconFlags&iconFlagCustom == 0 || cm.iconFlags&iconFlagMirrored == 0 {
		t.Fatalf("custom-mirrored flags = %#x, want custom+mirrored", cm.iconFlags)
	}
	bd := presentedNode(h, "root/builtin-dir")
	if bd.iconFlags&iconFlagCustom != 0 || bd.iconFlags&iconFlagMirrored == 0 || bd.builtInIcon() != IconChevronRight {
		t.Fatalf("builtin-dir = (%d, flags=%#x), want IconChevronRight + mirrored", bd.builtInIcon(), bd.iconFlags)
	}

	// Verify custom handle masks actually render the left half (un-mirrored) and
	// mirrored custom handle flips ink to the right half.
	sc := sceneOf(h)
	leftMasks := 0
	for _, m := range sc.Masks {
		if m.Src != nil && m.Src.Rect.Dx() == 24 && m.Src.Rect.Dy() == 24 {
			if m.Src.AlphaAt(4, 3).A > 0 && m.Src.AlphaAt(20, 3).A == 0 {
				leftMasks++
			}
		}
	}
	if leftMasks < total {
		t.Fatalf("un-mirrored left-half custom masks = %d, want >= %d", leftMasks, total)
	}
}

type blockingFS struct {
	mu    sync.Mutex
	gate  chan struct{}
	files map[string][]byte
	opens atomic.Int32
}

func (f *blockingFS) Open(name string) (fs.File, error) {
	f.opens.Add(1)
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	data, ok := f.files[name]
	f.mu.Unlock()
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &memFile{name: name, data: data}, nil
}

type memFile struct {
	name string
	data []byte
	pos  int
}

func (m *memFile) Stat() (fs.FileInfo, error) { return nil, errors.New("unused") }
func (m *memFile) Read(p []byte) (int, error) {
	if m.pos >= len(m.data) {
		return 0, io.EOF
	}
	n := copy(p, m.data[m.pos:])
	m.pos += n
	return n, nil
}
func (m *memFile) Close() error { return nil }

type gatedSVGFS struct {
	started chan struct{}
	resume  chan struct{}
	reads   atomic.Int32
}

func (g *gatedSVGFS) Open(name string) (fs.File, error) {
	return &gatedSVGFile{memFile: memFile{name: name, data: []byte("<svg/>")}, gate: g}, nil
}

type gatedSVGFile struct {
	memFile
	gate *gatedSVGFS
}

func (f *gatedSVGFile) Read(p []byte) (int, error) {
	f.gate.reads.Add(1)
	if f.pos == 0 {
		f.gate.started <- struct{}{}
		<-f.gate.resume
	}
	return f.memFile.Read(p)
}

func TestVectorIconCanceledReadsReleaseQuota(t *testing.T) {
	gate := &gatedSVGFS{started: make(chan struct{}, 1), resume: make(chan struct{}, 1)}
	release := sync.OnceFunc(func() { close(gate.resume) })
	defer release()
	slow := IconFromSVGResource(gate, "slow.svg")
	var source SVGIcon
	v := newView(func(*Cx) Element {
		if source.Zero() {
			return Div()
		}
		return Div().Child(Icon(source).FontSize(24))
	})
	h := headless(t, v)

	// Reuse the same key before its previous generation returns. Once all
	// slots are occupied, only a stale completion can start the next read.
	const attempts = 16
	for i := range attempts {
		update(h, v, func() { source = slow })
		if i >= iconReadQuota {
			gate.resume <- struct{}{}
		}
		select {
		case <-gate.started:
		case <-time.After(2 * time.Second):
			t.Fatalf("read %d did not start", i+1)
		}
		update(h, v, func() { source = SVGIcon{} })
		h.Run(func(a *App) {
			l := a.icons
			if l.activeReads != min(i+1, iconReadQuota) || len(l.jobs) != 0 || len(l.handles) != 0 || len(l.byHandle) != 0 || len(l.handleIDs) != 0 {
				t.Errorf("cancel %d: active=%d jobs=%d handles=%d/%d/%d", i+1, l.activeReads, len(l.jobs), len(l.handles), len(l.byHandle), len(l.handleIDs))
			}
		})
	}

	update(h, v, func() { source = IconFromSVGResource(testIconEmbedFS, "testdata/icons/badge.svg") })
	release()
	h.Settle()
	noErrors(t, h)
	if h.w.iconBusy.Load() != 0 || len(sceneOf(h).Masks) == 0 {
		t.Fatal("the next SVG did not render and settle")
	}
	// Unmounted reads do not keep the window busy. Wait for their receipts.
	waitImageTest(t, func() bool {
		var idle bool
		h.Run(func(a *App) { idle = a.icons.activeReads == 0 })
		return idle
	})
	if got := gate.reads.Load(); got != attempts {
		t.Fatalf("slow reads = %d, want one per canceled request (%d)", got, attempts)
	}
}

func TestVectorIconEmptyReads(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := readBoundedSVG(ctx, &emptyReadStallReader{}); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("empty SVG reads returned %v, want io.ErrNoProgress", err)
	}
}

func TestIconAsyncResourceBusyTasksSlotSetAndErrorDedup(t *testing.T) {
	bfs := &blockingFS{
		gate: make(chan struct{}),
		files: map[string][]byte{
			"ok.svg":  []byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="black"/></svg>`),
			"bad.svg": []byte(`<svg><broken`),
		},
	}

	resOK := IconFromSVGResource(bfs, "ok.svg")
	resMissing := IconFromSVGResource(bfs, "missing.svg")
	resBad := IconFromSVGResource(bfs, "bad.svg")

	// Start with 0 async sources so NewHeadless.Settle completes immediately, then
	// activate count=2 (inline cap=2) and bad.svg while gate blocks background I/O.
	count := 0
	showBad := false
	showMissing := false
	useOnError := true
	version := "1"
	var hookErrs []error
	var appErrs []error

	v := newView(func(cx *Cx) Element {
		kids := make([]Element, 0, count+2)
		for i := range count {
			kids = append(kids, Icon(resOK).ID(fmt.Sprintf("ok-%d", i)).FontSize(20))
		}
		if showMissing {
			ic := Icon(resMissing.WithVersion(version)).ID("miss").FontSize(20)
			if useOnError {
				ic.OnError(func(_ *Cx, err error) { hookErrs = append(hookErrs, err) })
			}
			kids = append(kids, ic)
		}
		if showBad {
			kids = append(kids, Icon(resBad).ID("bad").FontSize(20).OnError(func(_ *Cx, err error) { hookErrs = append(hookErrs, err) }))
		}
		return Div().ID("root").Row().Child(kids...)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 100})
	defer h.Close()
	h.Run(func(a *App) {
		a.OnError(func(err error) { appErrs = append(appErrs, err) })
	})
	update(h, v, func() { count = 2; showBad = true })

	// While blocked on gate, window must report busyTasks > 0 and emit no mask for ok.svg yet.
	h.do(func() {
		if h.w.busyTasks() == 0 || h.w.idle() {
			t.Fatalf("expected busy window while async SVG resource loading, got busy=%d", h.w.busyTasks())
		}
	})
	if len(sceneOf(h).Masks) != 0 {
		t.Fatalf("expected 0 masks while loading, got %d", len(sceneOf(h).Masks))
	}

	close(bfs.gate)
	h.Settle()

	h.do(func() {
		if h.w.busyTasks() != 0 {
			t.Fatalf("after Settle busyTasks = %d, want 0", h.w.busyTasks())
		}
	})
	// Inline cap=2 renders 2 distinct mask placements.
	if got := len(sceneOf(h).Masks); got != 2 {
		t.Fatalf("2-slot async SVG rendered %d masks, want 2", got)
	}
	if len(hookErrs) != 1 {
		t.Fatalf("bad.svg OnError calls = %d, want 1", len(hookErrs))
	}

	// Grow to 3 subscribers sharing same key (triggers iconSlotSet inline->map slow path).
	update(h, v, func() { count = 3 })
	if got := len(sceneOf(h).Masks); got != 3 {
		t.Fatalf("3-slot async SVG rendered %d masks, want 3", got)
	}

	// Error deduplication + WithVersion retry + App.OnError fallback.
	hookErrs = nil
	appErrs = nil
	update(h, v, func() { showMissing = true })
	h.Settle()
	if len(hookErrs) != 1 || len(appErrs) != 0 {
		t.Fatalf("missing.svg hook=%d app=%d, want 1/0", len(hookErrs), len(appErrs))
	}
	// Re-render without version change: deduplicated, no new error callback.
	update(h, v, func() {})
	if len(hookErrs) != 1 {
		t.Fatalf("duplicate OnError fired across steady frame: %d", len(hookErrs))
	}
	// Bump WithVersion: triggers fresh load attempt and one new error report.
	update(h, v, func() { version = "2" })
	h.Settle()
	if len(hookErrs) != 2 {
		t.Fatalf("WithVersion bump OnError calls = %d, want 2", len(hookErrs))
	}
	// Unset OnError and bump version: falls back to App.OnError.
	update(h, v, func() { useOnError = false; version = "3" })
	h.Settle()
	if len(appErrs) != 1 || len(hookErrs) != 2 {
		t.Fatalf("App.OnError fallback failed: app=%d hook=%d", len(appErrs), len(hookErrs))
	}

	// Remove slots sequentially down to zero to exercise map deletion path.
	update(h, v, func() { count = 1; showMissing = false; showBad = false })
	update(h, v, func() { count = 0 })
	if errs := h.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected headless/settle errors: %v", errs)
	}

	// Closing a window while a blocked SVG resource is in flight drops busyTasks cleanly.
	gate2 := make(chan struct{})
	defer close(gate2)
	bfs2 := &blockingFS{
		gate:  gate2,
		files: map[string][]byte{"slow.svg": []byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="8"/></svg>`)},
	}
	showSlow := false
	v2 := newView(func(cx *Cx) Element {
		if !showSlow {
			return Div().ID("slow")
		}
		return Div().ID("slow").Child(Icon(IconFromSVGResource(bfs2, "slow.svg")).ID("ic").FontSize(24))
	})
	h2 := NewHeadless(v2, HeadlessOptions{Width: 100, Height: 100})
	update(h2, v2, func() { showSlow = true })
	h2.do(func() {
		if h2.w.busyTasks() != 1 {
			t.Fatalf("in-flight window busyTasks = %d, want 1", h2.w.busyTasks())
		}
	})
	h2.Close()
	time.Sleep(5 * time.Millisecond)
}

func TestIconCacheThresholdsAndSlowPath(t *testing.T) {
	squareSVG := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><rect x="1" y="1" width="22" height="22" fill="black"/></svg>`))
	// 1. Hot-path side 512 px vs slow-path side 513 px (cap vs cap+1).
	side := float32(maxIconRasterCacheSide)
	v := newView(func(cx *Cx) Element {
		return Div().OverflowHidden().Width(200).Height(200).Child(
			Icon(squareSVG).ID("big").Width(side).Height(side),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 600})
	defer h.Close()

	// At 512 px, mask fits cache and breaks cleanly into <=64px tiles (8x8 = 64 tiles).
	var slowBefore, rastersBefore uint64
	wantVerifyMul := uint64(1)
	h.do(func() {
		if h.w.verifyIncremental {
			wantVerifyMul = 2
		}
	})
	h.Run(func(a *App) {
		slowBefore = a.icons.slowPathCount
		rastersBefore = a.icons.rasterCount
		if len(a.icons.maskEntries) != 1 {
			t.Fatalf("512px mask entries = %d, want 1", len(a.icons.maskEntries))
		}
	})
	if slowBefore != 0 || rastersBefore != 1 {
		t.Fatalf("512px slow=%d rasters=%d, want 0/1", slowBefore, rastersBefore)
	}
	if masks := len(sceneOf(h).Masks); masks == 0 {
		t.Fatal("512px emitted zero masks")
	}

	// Transition to 513 px (cap+1): enters slow path, bypasses mask cache, and only
	// rasterizes tiles visible inside the 200x200 clip rather than all 9x9 tiles.
	update(h, v, func() { side = maxIconRasterCacheSide + 1 })
	h.Run(func(a *App) {
		if a.icons.slowPathCount != wantVerifyMul {
			t.Fatalf("513px slowPathCount = %d, want %d", a.icons.slowPathCount, wantVerifyMul)
		}
		if len(a.icons.maskEntries) != 1 {
			t.Fatalf("513px polluted LRU mask cache (entries=%d)", len(a.icons.maskEntries))
		}
	})
	if masks := len(sceneOf(h).Masks); masks == 0 || masks >= 81 {
		t.Fatalf("clipped 513px slow-path emitted %d masks, want clipped subset (<81)", masks)
	}

	// Oversized > paint.MaxSize safely no-ops without crash.
	update(h, v, func() { side = float32(paint.MaxSize + 1) })

	// 2. LRU maskBudget eviction boundary (exact cap vs cap+1 byte overflow).
	h.Run(func(a *App) {
		if a.icons.maskBudget != defaultVectorMaskBudget {
			t.Fatalf("default maskBudget = %d, want %d", a.icons.maskBudget, defaultVectorMaskBudget)
		}
	})
	svgA := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="black"/></svg>`))
	svgB := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="black"/></svg>`))
	which := 0
	vLRU := newView(func(cx *Cx) Element {
		src := svgA
		if which == 1 {
			src = svgB
		}
		return Div().Child(Icon(src).FontSize(32))
	})
	hLRU := NewHeadless(vLRU, HeadlessOptions{Width: 100, Height: 100})
	defer hLRU.Close()
	// Set budget exact to entry A's size (no eviction), then observe eviction when B exceeds it.
	hLRU.Run(func(a *App) {
		if a.icons.maskBytes <= 0 {
			t.Fatal("expected positive cached mask bytes for svgA")
		}
		a.icons.setMaskBudget(a.icons.maskBytes)
	})
	update(hLRU, vLRU, func() { which = 1 })
	hLRU.Run(func(a *App) {
		if len(a.icons.maskEntries) != 1 {
			t.Fatalf("tight LRU budget entries = %d, want 1 (eviction of A)", len(a.icons.maskEntries))
		}
	})

	// 3. idleJobLimit boundary (256 vs 257 released sync sources triggers trimIdleSync).
	batch := 0
	vIdle := newView(func(cx *Cx) Element {
		kids := make([]Element, 0, defaultIdleVectorJobs+1)
		start := batch * (defaultIdleVectorJobs + 1)
		_ = start
		for i := range defaultIdleVectorJobs + 1 {
			src := IconFromSVGBytes([]byte(fmt.Sprintf(`<svg viewBox="0 0 24 24"><rect x="1" y="1" width="%d" height="10"/></svg>`, 1+i%20)))
			kids = append(kids, Icon(src).FontSize(12))
		}
		if batch == 1 {
			kids = kids[:1]
		}
		return Div().Row().Child(kids...)
	})
	hIdle := NewHeadless(vIdle, HeadlessOptions{Width: 400, Height: 400})
	defer hIdle.Close()
	// Release all 257 old sync sources in batch=1 -> trimIdleSync caps idle list to 256.
	update(hIdle, vIdle, func() { batch = 1 })
	hIdle.Run(func(a *App) {
		if got := a.icons.syncIdle.Len(); got > defaultIdleVectorJobs {
			t.Fatalf("syncIdle len = %d, exceeds limit %d", got, defaultIdleVectorJobs)
		}
	})
}

func TestButtonTabToolbarAndCustomBoxWithIconSource(t *testing.T) {
	svgA := IconFromSVGResource(testIconEmbedFS, "testdata/icons/badge.svg")
	svgB := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 12"><rect x="0" y="0" width="24" height="12" fill="black"/></svg>`))
	pathC := IconFromPath(NewPath().MoveTo(4, 4).LineTo(20, 4).LineTo(12, 20).Close(), 24, 24)

	tbView := newView(func(cx *Cx) Element {
		return Div().Width(100).Child(
			Toolbar("tb").Label("Icons").Child(
				Button("b1", "A").Icon(svgA),
				Button("b2", "B").Icon(svgB),
				Button("b3", "C").Icon(pathC),
				Button("b4", "D").Icon(IconSave),
			),
		)
	})
	hTB := NewHeadless(tbView, HeadlessOptions{Width: 160, Height: 120})
	defer hTB.Close()
	if errs := hTB.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected toolbar icon errors: %v", errs)
	}
	if hTB.Find("root/tb/overflow") == nil {
		// Find checks path under root/tb if named, else tb/overflow.
		if hTB.Find("tb/overflow") == nil {
			t.Fatal("expected narrow icon toolbar to expose overflow button")
		}
	}

	sel := "t1"
	v := newView(func(cx *Cx) Element {
		return Div().Column().Gap(8).Child(
			Button("btn", "Save").Icon(svgA),
			Tabs("tabs", sel).OnSelect(func(cx *Cx, k string) { sel = k }).Add(
				Tab("t1", "PathTab").Icon(pathC),
				Tab("t2", "SVGTab").Icon(svgB),
			),
			// Non-square explicit contentBox (80x40) with 24x12 SVG (2:1) and ScaleEffect(2).
			Icon(svgB).ID("nonsq").Width(80).Height(40),
			Icon(pathC).ID("scaled").FontSize(20).ScaleEffect(2),
			// Offscreen outside parent clip to verify paint culling skips it.
			Div().Width(50).Height(50).OverflowHidden().Child(
				Div().Height(200),
				Icon(svgB).ID("culled").FontSize(20),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, Scale: 1})
	defer h.Close()
	h.Settle()

	var foundScaled, foundNonSq bool
	var rects []scene.Rect
	for _, m := range sceneOf(h).Masks {
		if m.Src == nil {
			continue
		}
		rects = append(rects, scene.Rect{X: m.X, Y: m.Y, W: float32(m.Src.Rect.Dx()), H: float32(m.Src.Rect.Dy())})
		if m.Src.Rect.Dx() == 64 && m.Src.Rect.Dy() == 40 {
			foundNonSq = true // 80x40 splits into 64x40 + 16x40 tiles
		}
		if m.Src.Rect.Dx() == 40 && m.Src.Rect.Dy() == 40 {
			foundScaled = true // FontSize(20) * ScaleEffect(2) => 40x40 physical pixels
		}
	}
	if !foundNonSq {
		t.Fatalf("missing 80x40 non-square custom icon tiles (rects=%v)", rects)
	}
	if !foundScaled {
		t.Fatalf("missing ScaleEffect(2) 40x40 custom icon mask (rects=%v)", rects)
	}
	if slices.ContainsFunc(rects, func(r scene.Rect) bool { return r.Y > 220 }) {
		t.Fatalf("offscreen culled icon emitted mask below clip: %v", rects)
	}
}

func TestIconViewReuseFrameFailureAndTrimIdleJobs(t *testing.T) {
	gate := make(chan struct{})
	fsys := &blockingFS{
		gate: gate,
		files: map[string][]byte{
			"a.svg": []byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="10" height="10"/></svg>`),
			"b.svg": []byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="6"/></svg>`),
			"c.svg": []byte(`<svg viewBox="0 0 24 24"><polygon points="12,2 22,22 2,22"/></svg>`),
		},
	}

	childRes := IconFromSVGResource(testIconEmbedFS, "testdata/icons/badge.svg").WithRenderingMode(IconRenderingTemplate)
	childView := newView(func(cx *Cx) Element {
		return Icon(childRes).ID("child-ico").Label("Badge icon").RenderingMode(IconRenderingOriginal).FontSize(20)
	})
	dashedPath := IconFromPath(NewPath().MoveTo(2, 12).LineTo(22, 12), 24, 24).
		WithStroke(Stroke{Width: 2, Cap: CapRound, Join: JoinMiter, Dash: []float32{3, 2}})

	label := "one"
	rootBg := White
	asyncName := ""
	broken := false
	outer := newView(func(cx *Cx) Element {
		kids := []Element{
			Div().Background(rootBg).Child(Embed(childView)),
			Text(label).ID("lbl"),
			Icon(dashedPath).ID("p-rtl").FontSize(24).MirrorInRightToLeft(),
		}
		if asyncName != "" {
			kids = append(kids, Icon(IconFromSVGResource(fsys, asyncName)).ID("dyn").FontSize(20))
		}
		if broken {
			kids = append(kids, Div().ID("dup"), Div().ID("dup"))
		}
		return Div().ID("root").LayoutDirection(LayoutDirectionRightToLeft).Column().Child(kids...)
	})
	h := NewHeadless(outer, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true})
	defer h.Close()

	// Semantics check on Icon.Label and IconRenderingOriginal flag.
	if sn := h.Find("root/child-ico"); sn == nil || sn.Label != "Badge icon" {
		t.Fatalf("child icon semantics = %+v", sn)
	}
	if cn := presentedNode(h, "root/child-ico"); cn == nil || cn.iconFlags&iconFlagOriginal == 0 {
		t.Fatalf("RenderingMode(IconRenderingOriginal) did not set iconFlagOriginal: %+v", cn)
	}

	// Sibling wrapper background change forces outer rebuild + shareView (shareVectorIcons).
	update(h, outer, func() { label = "two"; rootBg = RGB(0xeeeeee) })

	// Unblock async loads and exercise frame-failure while async job completes (iconFrameFailed).
	update(h, outer, func() { asyncName = "a.svg"; broken = true })
	close(gate)
	// Allow background completion to be delivered before repairing frame.
	for range 50 {
		ready := false
		h.Run(func(a *App) {
			if a.icons != nil {
				for _, j := range a.icons.jobs {
					if j.result.ready() {
						ready = true
					}
				}
			}
		})
		if ready {
			break
		}
		time.Sleep(time.Millisecond)
	}
	update(h, outer, func() { broken = false })
	h.Settle()

	// Exercise trimIdleJobs threshold (idleJobLimit = 1, releasing 3 async jobs).
	h.Run(func(a *App) { a.icons.idleJobLimit = 1 })
	for _, name := range []string{"b.svg", "c.svg"} {
		update(h, outer, func() { asyncName = name })
		h.Settle()
	}
	update(h, outer, func() { asyncName = "" })
	h.Run(func(a *App) {
		if got := a.icons.idleJobs.Len(); got > 1 {
			t.Fatalf("idleJobs len = %d, want <= 1", got)
		}
	})
}

func TestIconSVGWithDefsUseClipPathAndStyle(t *testing.T) {
	svgBytes := []byte(`<svg viewBox="0 0 24 24">
  <style>.ink { fill: currentColor; }</style>
  <defs>
    <clipPath id="half"><rect x="0" y="0" width="12" height="24"/></clipPath>
    <symbol id="badge" viewBox="0 0 10 10"><rect x="0" y="0" width="10" height="10"/></symbol>
  </defs>
  <use href="#badge" width="24" height="24" class="ink" clip-path="url(#half)"/>
</svg>`)
	src := IconFromSVGBytes(svgBytes)
	v := newView(func(cx *Cx) Element {
		return Icon(src).FontSize(24)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 64, Height: 64, Scale: 1})
	defer h.Close()
	h.Settle()

	masks := sceneOf(h).Masks
	if len(masks) != 1 || masks[0].Src == nil {
		t.Fatalf("expected 1 rendered icon mask, got %d", len(masks))
	}
	mask := masks[0].Src
	if got := mask.AlphaAt(6, 12).A; got != 255 {
		t.Fatalf("clipped left half alpha = %d, want 255", got)
	}
	if got := mask.AlphaAt(18, 12).A; got != 0 {
		t.Fatalf("clipped right half alpha = %d, want 0", got)
	}
}

func TestIconRenderingOriginalMulticolorCurrentColorAndCaching(t *testing.T) {
	// 1. Static multicolor SVG (no external currentColor; internal color attribute resolved statically).
	staticMulti := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="12" height="24" fill="#ff0000"/>
  <g color="#00ff00">
    <rect x="12" y="0" width="12" height="24" fill="currentColor"/>
  </g>
</svg>`)).WithRenderingMode(IconRenderingOriginal)

	// 2. Hybrid SVG using external currentColor + fixed blue shape.
	hybridCur := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="12" height="24" fill="currentColor"/>
  <rect x="12" y="0" width="12" height="24" fill="#0000ff"/>
</svg>`)).WithRenderingMode(IconRenderingOriginal)

	// 3. Blank transparent SVG in original mode (cached blank, emits 0 images).
	blankSVG := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><rect x="0" y="0" width="24" height="24" fill="none"/></svg>`)).
		WithRenderingMode(IconRenderingOriginal)

	// 4. PathIcon with IconRenderingOriginal falls back to template masks tinted by TextColor.
	pathOrig := IconFromPath(NewPath().MoveTo(2, 2).LineTo(22, 2).LineTo(22, 22).LineTo(2, 22).Close(), 24, 24).
		WithRenderingMode(IconRenderingOriginal)

	var textCol Value[Color]
	textCol.Set(RGB(0xff00ff))
	iconOpacity := float32(1)
	dir := LayoutDirectionLeftToRight

	v := newView(func(cx *Cx) Element {
		return Div().ID("root").LayoutDirection(dir).Row().Gap(4).Child(
			Icon(staticMulti).ID("static").FontSize(24).TextColorFrom(&textCol).Opacity(iconOpacity).MirrorInRightToLeft(),
			Icon(hybridCur).ID("hybrid").FontSize(24).TextColorFrom(&textCol).Opacity(iconOpacity),
			Icon(blankSVG).ID("blank").FontSize(24),
			Icon(pathOrig).ID("path-orig").FontSize(24).TextColorFrom(&textCol),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 160, Height: 60, Scale: 1, verifyIncremental: true})
	defer h.Close()

	// Expect exactly 2 scene.Images (static + hybrid; blank emits 0; pathOrig emits mask).
	sc := sceneOf(h)
	if len(sc.Images) != 2 {
		t.Fatalf("initial original-mode scene.Images = %d, want 2", len(sc.Images))
	}
	if len(sc.Masks) == 0 {
		t.Fatal("PathIcon with IconRenderingOriginal emitted zero masks")
	}
	staticImg, hybridImg := sc.Images[0], sc.Images[1]
	if staticImg.Radii != ([4]float32{}) || hybridImg.Radii != ([4]float32{}) {
		t.Fatalf("original-mode scene.Image set non-zero Radii: %v, %v", staticImg.Radii, hybridImg.Radii)
	}
	if got := staticImg.Src.RGBAAt(4, 12); got.R != 255 || got.G != 0 || got.B != 0 || got.A != 255 {
		t.Fatalf("static left pixel = %+v, want red", got)
	}
	if got := staticImg.Src.RGBAAt(18, 12); got.R != 0 || got.G != 255 || got.B != 0 || got.A != 255 {
		t.Fatalf("static right pixel = %+v, want green", got)
	}
	if got := hybridImg.Src.RGBAAt(4, 12); got.R != 255 || got.G != 0 || got.B != 255 || got.A != 255 {
		t.Fatalf("hybrid left currentColor pixel = %+v, want magenta", got)
	}
	if got := hybridImg.Src.RGBAAt(18, 12); got.R != 0 || got.G != 0 || got.B != 255 || got.A != 255 {
		t.Fatalf("hybrid right pixel = %+v, want blue", got)
	}

	// Change TextColor via paint binding (hover/theme switch):
	// - staticMulti (!UsesCurrentColor) MUST keep the exact same Image.Key and incur 0 re-rasters!
	// - hybridCur (UsesCurrentColor) re-rasterizes once with new currentColor!
	var rastersBefore, hitsBefore uint64
	staticKeyBefore := staticImg.Key
	h.Run(func(a *App) {
		rastersBefore = a.icons.rgbaRasterCount
		hitsBefore = a.icons.rgbaCacheHits
	})
	h.do(func() { textCol.Set(RGB(0x00ffff)) })
	h.Settle()

	sc2 := sceneOf(h)
	if len(sc2.Images) != 2 {
		t.Fatalf("after recolor scene.Images = %d, want 2", len(sc2.Images))
	}
	if sc2.Images[0].Key != staticKeyBefore {
		t.Fatalf("non-currentColor icon changed cache key on TextColor change: %#x -> %#x", staticKeyBefore, sc2.Images[0].Key)
	}
	if got := sc2.Images[1].Src.RGBAAt(4, 12); got.R != 0 || got.G != 255 || got.B != 255 || got.A != 255 {
		t.Fatalf("hybrid left after recolor = %+v, want cyan", got)
	}
	var rastersAfter, hitsAfter uint64
	h.Run(func(a *App) {
		rastersAfter = a.icons.rgbaRasterCount
		hitsAfter = a.icons.rgbaCacheHits
	})
	// Exactly 1 new RGBA raster (only hybridCur); staticMulti + blankSVG hit cache.
	if got := rastersAfter - rastersBefore; got != 1 {
		t.Fatalf("TextColor change triggered %d RGBA rasters, want 1 (only hybridCur)", got)
	}
	if hitsAfter <= hitsBefore {
		t.Fatalf("expected RGBA cache hits to advance on TextColor change: %d -> %d", hitsBefore, hitsAfter)
	}

	// Switch TextColor to fully transparent: non-currentColor staticMulti must STILL render!
	h.do(func() { textCol.Set(Transparent) })
	h.Settle()
	scTrans := sceneOf(h)
	if len(scTrans.Images) != 2 {
		t.Fatalf("transparent TextColor dropped original-mode icons: got %d images, want 2", len(scTrans.Images))
	}
	if scTrans.Images[0].Key != staticKeyBefore {
		t.Fatalf("staticMulti key changed under transparent TextColor")
	}
	if got := scTrans.Images[1].Src.RGBAAt(4, 12); got.A != 0 {
		t.Fatalf("hybrid currentColor half should be transparent, got %+v", got)
	}
	if got := scTrans.Images[1].Src.RGBAAt(18, 12); got.B != 255 || got.A != 255 {
		t.Fatalf("hybrid fixed blue half disappeared under transparent TextColor: %+v", got)
	}

	// Switch back to first color (magenta) and change element Opacity to 0.5:
	// both must hit RGBA cache (0 new rasters) and carry Opacity=0.5 on scene.Image.
	h.do(func() { textCol.Set(RGB(0xff00ff)) })
	h.Settle()
	h.Run(func(a *App) { rastersBefore = a.icons.rgbaRasterCount })
	update(h, v, func() { iconOpacity = 0.5 })
	scOp := sceneOf(h)
	if len(scOp.Images) != 2 || scOp.Images[0].Opacity != 0.5 || scOp.Images[1].Opacity != 0.5 {
		t.Fatalf("opacity 0.5 original-mode images = %+v", scOp.Images)
	}
	var rastersAfterOpacity uint64
	h.Run(func(a *App) {
		rastersAfterOpacity = a.icons.rgbaRasterCount
	})
	if got := rastersAfterOpacity - rastersBefore; got != 0 {
		t.Fatalf("Opacity change triggered %d RGBA rasters, want 0", got)
	}

	// Opacity(0) emits no images for static/hybrid.
	update(h, v, func() { iconOpacity = 0 })
	if len(sceneOf(h).Images) != 0 {
		t.Fatalf("Opacity(0) emitted %d images, want 0", len(sceneOf(h).Images))
	}

	// RTL mirroring flips staticMulti left red <-> right green.
	update(h, v, func() { iconOpacity = 1; dir = LayoutDirectionRightToLeft })
	scRTL := sceneOf(h)
	if len(scRTL.Images) != 2 {
		t.Fatalf("RTL scene.Images = %d, want 2", len(scRTL.Images))
	}
	if got := scRTL.Images[0].Src.RGBAAt(4, 12); got.G != 255 || got.R != 0 {
		t.Fatalf("RTL mirrored static left pixel = %+v, want green", got)
	}
	if got := scRTL.Images[0].Src.RGBAAt(18, 12); got.R != 255 || got.G != 0 {
		t.Fatalf("RTL mirrored static right pixel = %+v, want red", got)
	}
}

func TestIconRGBACacheThresholdsAndSlowPath(t *testing.T) {
	multiSVG := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24">
  <rect x="0" y="0" width="12" height="24" fill="#ff0000"/>
  <rect x="12" y="0" width="12" height="24" fill="#0000ff"/>
</svg>`)).WithRenderingMode(IconRenderingOriginal)

	// 1. Single-side 512 px (cap) vs 513 px (cap+1) bypass slow path.
	side := float32(maxIconRasterCacheSide)
	v := newView(func(cx *Cx) Element {
		return Div().Column().AlignItems(Start).Child(
			Div().OverflowHidden().AlignItems(Start).Width(200).Height(200).Child(
				Icon(multiSVG).ID("big-rgba").Shrink(0).Width(side).Height(side),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 600, Scale: 1})
	defer h.Close()

	wantVerifyMul := uint64(1)
	h.do(func() {
		if h.w.verifyIncremental {
			wantVerifyMul = 2
		}
	})

	var gotBudget, gotEntries, gotBytes int
	var gotSlow, gotRasters uint64
	h.Run(func(a *App) {
		gotBudget = a.icons.rgbaBudget
		gotSlow = a.icons.rgbaSlowPathCount
		gotRasters = a.icons.rgbaRasterCount
		gotEntries = len(a.icons.rgbaEntries)
		gotBytes = a.icons.rgbaBytes
	})
	if gotBudget != defaultVectorRGBABudget {
		t.Fatalf("default rgbaBudget = %d, want %d", gotBudget, defaultVectorRGBABudget)
	}
	if gotSlow != 0 || gotRasters != 1 || gotEntries != 1 {
		t.Fatalf("512px RGBA cache state: slow=%d rasters=%d entries=%d, want 0/1/1", gotSlow, gotRasters, gotEntries)
	}
	wantBytes := maxIconRasterCacheSide*maxIconRasterCacheSide*4 + iconRGBAHeader
	if gotBytes != wantBytes {
		t.Fatalf("512px rgbaBytes = %d, want %d", gotBytes, wantBytes)
	}
	if imgs := sceneOf(h).Images; len(imgs) != 1 || imgs[0].Src == nil || imgs[0].Src.Rect.Dx() != maxIconRasterCacheSide || imgs[0].Src.Rect.Dy() != maxIconRasterCacheSide {
		t.Fatalf("512px emitted unexpected images: %+v", imgs)
	}

	// Cap+1 (513 px): bypasses RGBA LRU cache and rasterizes only the 200×200 clipped region.
	update(h, v, func() { side = maxIconRasterCacheSide + 1 })
	h.Run(func(a *App) {
		gotSlow = a.icons.rgbaSlowPathCount
		gotEntries = len(a.icons.rgbaEntries)
	})
	if gotSlow != wantVerifyMul {
		t.Fatalf("513px rgbaSlowPathCount = %d, want %d", gotSlow, wantVerifyMul)
	}
	if gotEntries != 1 {
		t.Fatalf("513px polluted RGBA LRU cache (entries=%d)", gotEntries)
	}
	imgs := sceneOf(h).Images
	if len(imgs) != 1 || imgs[0].Src == nil {
		t.Fatalf("513px slow path images = %d, want 1", len(imgs))
	}
	if imgs[0].Src.Rect.Dx() > 200 || imgs[0].Src.Rect.Dy() > 200 {
		t.Fatalf("513px slow path did not clip raster to viewport: %v", imgs[0].Src.Rect)
	}
	if got := imgs[0].Src.RGBAAt(10, 10); got.R != 255 || got.G != 0 || got.B != 0 || got.A != 255 {
		t.Fatalf("513px slow path pixel = %+v, want opaque red", got)
	}

	// Oversized > paint.MaxSize safely no-ops without crashing.
	update(h, v, func() { side = float32(paint.MaxSize + 1) })
	if len(sceneOf(h).Images) != 0 {
		t.Fatalf("oversized original icon emitted %d images, want 0", len(sceneOf(h).Images))
	}

	// 2. RGBA LRU budget eviction boundary: exact cap holds entry A; cap+1 evicts A when B arrives;
	// an entry larger than the budget does not evict existing neighbors.
	svgA := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><rect x="2" y="2" width="20" height="20" fill="#ff0000"/></svg>`)).
		WithRenderingMode(IconRenderingOriginal)
	svgB := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="#00ff00"/></svg>`)).
		WithRenderingMode(IconRenderingOriginal)
	svgC := IconFromSVGBytes([]byte(`<svg viewBox="0 0 24 24"><polygon points="12,2 22,22 2,22" fill="#0000ff"/></svg>`)).
		WithRenderingMode(IconRenderingOriginal)

	which := 0
	var iconSize float32 = 32
	vLRU := newView(func(cx *Cx) Element {
		src := svgA
		switch which {
		case 1:
			src = svgB
		case 2:
			src = svgC
		}
		return Div().Child(Icon(src).FontSize(iconSize))
	})
	hLRU := NewHeadless(vLRU, HeadlessOptions{Width: 100, Height: 100, Scale: 1})
	defer hLRU.Close()

	var entryBytes int
	hLRU.Run(func(a *App) {
		entryBytes = a.icons.rgbaBytes
		// Exact cap: A stays cached with 0 evictions.
		a.icons.setRGBABudget(entryBytes)
		gotEntries = len(a.icons.rgbaEntries)
		gotBytes = a.icons.rgbaBytes
	})
	if entryBytes != 32*32*4+iconRGBAHeader {
		t.Fatalf("entryA rgbaBytes = %d, want %d", entryBytes, 32*32*4+iconRGBAHeader)
	}
	if gotEntries != 1 || gotBytes != entryBytes {
		t.Fatalf("exact cap evicted entryA: entries=%d bytes=%d", gotEntries, gotBytes)
	}

	// Insert B (2 * entryBytes > cap): triggers LRU eviction of A.
	update(hLRU, vLRU, func() { which = 1 })
	hLRU.Run(func(a *App) {
		gotEntries = len(a.icons.rgbaEntries)
		gotBytes = a.icons.rgbaBytes
	})
	if gotEntries != 1 || gotBytes != entryBytes {
		t.Fatalf("cap+1 overflow did not evict A: entries=%d bytes=%d", gotEntries, gotBytes)
	}

	// Insert C at 64×64 (> rgbaBudget): must NOT evict B or enter cache.
	update(hLRU, vLRU, func() { which = 2; iconSize = 64 })
	hLRU.Run(func(a *App) {
		gotEntries = len(a.icons.rgbaEntries)
		gotBytes = a.icons.rgbaBytes
	})
	if gotEntries != 1 || gotBytes != entryBytes {
		t.Fatalf("oversized single entry evicted neighbor B: entries=%d bytes=%d", gotEntries, gotBytes)
	}

	// Verify releaseHandle evicts associated RGBA entries when idle sync sources are trimmed.
	// First bring B back as the active cached entry, set idleJobLimit=0, then switch away so
	// B's handle is immediately released and evictHandleRGBA removes its cached RGBA entry.
	update(hLRU, vLRU, func() { which = 1; iconSize = 32 })
	hLRU.Run(func(a *App) {
		a.icons.idleJobLimit = 0
	})
	update(hLRU, vLRU, func() { which = 2; iconSize = 64 })
	hLRU.Run(func(a *App) {
		gotEntries = len(a.icons.rgbaEntries)
		gotBytes = a.icons.rgbaBytes
	})
	if gotEntries != 0 || gotBytes != 0 {
		t.Fatalf("after releasing B handle rgbaEntries=%d rgbaBytes=%d, want 0/0", gotEntries, gotBytes)
	}
	noErrors(t, hLRU)
}

func TestVectorIconDeterministicKeysNoCollisions(t *testing.T) {
	// Previously overlapping bit-shifts in transientRGBAKey caused exact collisions
	// such as sub1=(0,0,1000,100) vs sub2=(0,0,1001,4196) (1<<12 == 4096) and
	// h<<16 ^ sub.Min.Y<<24. Verify chained per-field mixing separates all pairs.
	subPairs := [][2]image.Rectangle{
		{image.Rect(0, 0, 1000, 100), image.Rect(0, 0, 1001, 4196)},
		{image.Rect(0, 0, 513, 256), image.Rect(0, 0, 512, 256^4096)},
		{image.Rect(0, 1, 600, 600), image.Rect(0, 0, 600, 600)},
		{image.Rect(1, 0, 600, 600), image.Rect(0, 0, 600, 600)},
	}
	for _, pair := range subPairs {
		k1 := transientRGBAKey(1, 7, 1024, 1024, false, 0xff00ff00, pair[0])
		k2 := transientRGBAKey(1, 7, 1024, 1024, false, 0xff00ff00, pair[1])
		if k1 == k2 {
			t.Fatalf("transientRGBAKey collided for %v vs %v: %#x", pair[0], pair[1], k1)
		}
		if k1>>48 != iconRGBASlowKeyNamespace>>48 || k2>>48 != iconRGBASlowKeyNamespace>>48 {
			t.Fatalf("unexpected transientRGBAKey namespace: %#x / %#x", k1, k2)
		}
	}
	// Verify previously overlapping (h, sub.Min.Y) and (w, sub.Min.X) shifts do not collide.
	if k1, k2 := transientRGBAKey(1, 7, 600, 100, false, 0, image.Rect(0, 0, 600, 100)),
		transientRGBAKey(1, 7, 600, 100^256, false, 0, image.Rect(0, 1, 600, 100)); k1 == k2 {
		t.Fatalf("transientRGBAKey collided across h vs sub.Min.Y: %#x", k1)
	}
	if k1, k2 := transientRGBAKey(1, 7, 600, 600, false, 0, image.Rect(0, 0, 600, 600)),
		transientRGBAKey(1, 7, 600^256, 600, false, 0, image.Rect(1, 0, 600, 600)); k1 == k2 {
		t.Fatalf("transientRGBAKey collided across w vs sub.Min.X: %#x", k1)
	}
	if k1, k2 := transientRGBAKey(1, 7, 600, 600, false, 0, image.Rect(0, 0, 600, 600)),
		transientRGBAKey(1, 7, 600, 600, true, 0, image.Rect(0, 0, 600, 600)); k1 == k2 {
		t.Fatalf("transientRGBAKey collided across mirrored bit: %#x", k1)
	}

	// Verify iconRGBAImageKey separates every input field and never sets reserved high bits 62/63.
	baseRGBA := iconRGBAImageKey(1, 7, 64, 64, false, 0x11223344)
	if baseRGBA>>48 != iconRGBAKeyNamespace>>48 {
		t.Fatalf("unexpected iconRGBAImageKey namespace: %#x", baseRGBA)
	}
	if baseRGBA&(uint64(1)<<62|uint64(1)<<63) != 0 {
		t.Fatalf("iconRGBAImageKey touched reserved bits 62/63: %#x", baseRGBA)
	}
	for name, other := range map[string]uint64{
		"loaderID": iconRGBAImageKey(2, 7, 64, 64, false, 0x11223344),
		"handleID": iconRGBAImageKey(1, 8, 64, 64, false, 0x11223344),
		"width":    iconRGBAImageKey(1, 7, 65, 64, false, 0x11223344),
		"height":   iconRGBAImageKey(1, 7, 64, 65, false, 0x11223344),
		"mirrored": iconRGBAImageKey(1, 7, 64, 64, true, 0x11223344),
		"color":    iconRGBAImageKey(1, 7, 64, 64, false, 0x11223345),
		"w-h-swap": iconRGBAImageKey(1, 7, 64^1, 64^65536, false, 0x11223344),
	} {
		if other == baseRGBA {
			t.Fatalf("iconRGBAImageKey collided on %s: %#x", name, other)
		}
	}

	// Verify transientMaskKey separates handle, dimensions, mirrored, and tileIdx.
	baseMask := transientMaskKey(1, 600, 600, false, 0)
	if baseMask>>48 != iconSlowKeyNamespace>>48 {
		t.Fatalf("unexpected transientMaskKey namespace: %#x", baseMask)
	}
	for name, other := range map[string]uint64{
		"handle":   transientMaskKey(2, 600, 600, false, 0),
		"width":    transientMaskKey(1, 601, 600, false, 0),
		"height":   transientMaskKey(1, 600, 601, false, 0),
		"mirrored": transientMaskKey(1, 600, 600, true, 0),
		"tileIdx":  transientMaskKey(1, 600, 600, false, 1),
		"w-h-xor":  transientMaskKey(1, 600^1, 600^65536, false, 0),
	} {
		if other == baseMask {
			t.Fatalf("transientMaskKey collided on %s: %#x", name, other)
		}
	}
}
