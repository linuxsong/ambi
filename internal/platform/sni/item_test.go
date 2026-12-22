package sni

import (
	"bytes"
	"image"
	"image/color"
	"io"
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestPixmapsEqual(t *testing.T) {
	base := []pixmap{{Width: 2, Height: 1, Data: []byte{0xff, 1, 2, 3, 0xff, 4, 5, 6}}}
	cases := []struct {
		name string
		a, b []pixmap
		want bool
	}{
		{name: "both nil", a: nil, b: nil, want: true},
		{name: "nil vs empty", a: nil, b: []pixmap{}, want: false},
		{name: "empty vs nil", a: []pixmap{}, b: nil, want: false},
		{name: "both empty", a: []pixmap{}, b: []pixmap{}, want: true},
		{name: "equal copies", a: base, b: []pixmap{{Width: 2, Height: 1, Data: bytes.Clone(base[0].Data)}}, want: true},
		{name: "length mismatch", a: base, b: []pixmap{}, want: false},
		{name: "width mismatch", a: base, b: []pixmap{{Width: 1, Height: 1, Data: bytes.Clone(base[0].Data)}}, want: false},
		{name: "height mismatch", a: base, b: []pixmap{{Width: 2, Height: 2, Data: bytes.Clone(base[0].Data)}}, want: false},
		{name: "pixel byte mismatch", a: base, b: []pixmap{{Width: 2, Height: 1, Data: []byte{0xff, 1, 2, 3, 0xff, 4, 5, 7}}}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pixmapsEqual(tc.a, tc.b); got != tc.want {
				t.Fatalf("pixmapsEqual() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestToolTipEqual(t *testing.T) {
	base := toolTip{
		IconName:    "icon",
		IconPixmap:  []pixmap{{Width: 1, Height: 1, Data: []byte{0xff, 1, 2, 3}}},
		Title:       "title",
		Description: "desc",
	}
	cases := []struct {
		name   string
		mutate func(*toolTip)
		want   bool
	}{
		{name: "identical", mutate: func(*toolTip) {}, want: true},
		{name: "IconName", mutate: func(tt *toolTip) { tt.IconName = "other" }, want: false},
		{name: "Title", mutate: func(tt *toolTip) { tt.Title = "other" }, want: false},
		{name: "Description", mutate: func(tt *toolTip) { tt.Description = "other" }, want: false},
		{name: "IconPixmap nil vs slice", mutate: func(tt *toolTip) { tt.IconPixmap = nil }, want: false},
		{name: "IconPixmap pixel", mutate: func(tt *toolTip) {
			tt.IconPixmap = []pixmap{{Width: 1, Height: 1, Data: []byte{0xff, 1, 2, 4}}}
		}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			other := base
			other.IconPixmap = []pixmap{{
				Width:  base.IconPixmap[0].Width,
				Height: base.IconPixmap[0].Height,
				Data:   bytes.Clone(base.IconPixmap[0].Data),
			}}
			tc.mutate(&other)
			if got := toolTipEqual(base, other); got != tc.want {
				t.Fatalf("toolTipEqual() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVariantEqual(t *testing.T) {
	eqString := func(a, b string) bool { return a == b }
	if !variantEqual(dbus.MakeVariant("ok"), dbus.MakeVariant("ok"), eqString) {
		t.Fatal("expected equal string variants")
	}
	if variantEqual(dbus.MakeVariant("a"), dbus.MakeVariant("b"), eqString) {
		t.Fatal("expected unequal string variants")
	}
	if variantEqual(dbus.Variant{}, dbus.MakeVariant("a"), eqString) {
		t.Fatal("expected zero variant and string variant to differ")
	}
	if variantEqual(dbus.MakeVariant(int32(1)), dbus.MakeVariant("a"), eqString) {
		t.Fatal("expected mismatched variant types to differ")
	}
}

func decodeSignals(t *testing.T, wire *bytes.Buffer) []string {
	t.Helper()
	var names []string
	for wire.Len() > 0 {
		msg, err := dbus.DecodeMessage(wire)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Type != dbus.TypeSignal {
			t.Fatalf("unexpected message type: %v", msg.Type)
		}
		names = append(names, msg.Headers[dbus.FieldMember].Value().(string))
	}
	return names
}

func TestUpdateTypedSignalsAndOrder(t *testing.T) {
	var wire bytes.Buffer
	conn, err := dbus.NewConn(struct {
		io.ReadCloser
		io.Writer
	}{io.NopCloser(&wire), &wire})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	spec := platform.TraySpec{
		Icon:    uniform(16, 16, color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xff}),
		Title:   "One",
		Tooltip: "Tip1",
		Menu:    []platform.MenuItem{{ID: "item", Title: "Item"}},
	}
	it := &Item{conn: conn, id: "app"}
	it.props = it.itemProps(spec)
	it.items, it.menu = platform.CloneMenuItems(spec.Menu), it.newMenu(spec.Menu)

	// Equal values with distinct backing slices emit no signals.
	same := spec
	same.Icon = uniform(16, 16, color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xff})
	same.Menu = platform.CloneMenuItems(spec.Menu)
	it.Update(same)
	if got := decodeSignals(t, &wire); len(got) != 0 {
		t.Fatalf("unexpected signals for equal spec: %v", got)
	}

	// Single pixel byte, Title, ToolTip, and action-to-empty-submenu menu change
	// must emit NewIcon -> NewTitle -> NewToolTip -> LayoutUpdated in order.
	nextImg := uniform(16, 16, color.NRGBA{R: 0x10, G: 0x20, B: 0x30, A: 0xff})
	nextImg.(*image.NRGBA).Pix[0] = 0x11
	next := platform.TraySpec{
		Icon:    nextImg,
		Title:   "Two",
		Tooltip: "Tip2",
		Menu:    []platform.MenuItem{{ID: "item", Title: "Item", Items: []platform.MenuItem{}}},
	}
	it.Update(next)
	want := []string{"NewIcon", "NewTitle", "NewToolTip", "LayoutUpdated"}
	if got := decodeSignals(t, &wire); !slices.Equal(got, want) {
		t.Fatalf("signals = %v, want %v", got, want)
	}

	// A nil IconPixmap variant in old props must differ from an empty slice.
	it.mu.Lock()
	it.props["IconPixmap"] = dbus.MakeVariant([]pixmap(nil))
	it.mu.Unlock()
	noIcon := next
	noIcon.Icon = nil
	it.Update(noIcon)
	if got := decodeSignals(t, &wire); !slices.Equal(got, []string{"NewIcon"}) {
		t.Fatalf("nil vs empty IconPixmap signals = %v, want [NewIcon]", got)
	}
	// Updating with identical empty IconPixmap now emits nothing.
	it.Update(noIcon)
	if got := decodeSignals(t, &wire); len(got) != 0 {
		t.Fatalf("unexpected signals for repeated nil icon spec: %v", got)
	}

	// ToolTip IconName and Description changes must emit NewToolTip.
	for _, field := range []string{"IconName", "Description"} {
		it.mu.Lock()
		tt := it.props["ToolTip"].Value().(toolTip)
		if field == "IconName" {
			tt.IconName = "stale-icon"
		} else {
			tt.Description = "stale-desc"
		}
		it.props["ToolTip"] = dbus.MakeVariant(tt)
		it.mu.Unlock()
		it.Update(noIcon)
		if got := decodeSignals(t, &wire); !slices.Equal(got, []string{"NewToolTip"}) {
			t.Fatalf("ToolTip %s signals = %v, want [NewToolTip]", field, got)
		}
	}

	// Top-level nil and empty menu slices are equivalent.
	nilMenu := noIcon
	nilMenu.Menu = nil
	it.Update(nilMenu)
	if got := decodeSignals(t, &wire); !slices.Equal(got, []string{"LayoutUpdated"}) {
		t.Fatalf("non-empty to nil menu signals = %v, want [LayoutUpdated]", got)
	}
	emptyMenu := noIcon
	emptyMenu.Menu = []platform.MenuItem{}
	it.Update(emptyMenu)
	if got := decodeSignals(t, &wire); len(got) != 0 {
		t.Fatalf("nil to empty top-level menu emitted signals: %v", got)
	}
}
