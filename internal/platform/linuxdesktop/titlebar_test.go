package linuxdesktop

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTitleBarControls(t *testing.T) {
	const (
		minimize = platform.WindowControlMinimize
		maximize = platform.WindowControlMaximize
		close    = platform.WindowControlClose
	)
	for _, tt := range []struct {
		name      string
		settings  TitleBarSettings
		resizable bool
		left      []platform.WindowControl
		right     []platform.WindowControl
		rtlLeft   []platform.WindowControl
		rtlRight  []platform.WindowControl
	}{
		{"GTK default", TitleBarSettings{}, true, nil, []platform.WindowControl{minimize, maximize, close}, []platform.WindowControl{minimize, maximize, close}, nil},
		{"GTK explicit", TitleBarSettings{Layout: "menu:minimize,maximize,close", HasLayout: true}, true, nil, []platform.WindowControl{minimize, maximize, close}, []platform.WindowControl{minimize, maximize, close}, nil},
		{"GNOME default", TitleBarSettings{Layout: "appmenu:close", HasLayout: true}, true, nil, []platform.WindowControl{close}, []platform.WindowControl{close}, nil},
		{"start", TitleBarSettings{Layout: "close,minimize,maximize:", HasLayout: true}, true, []platform.WindowControl{close, minimize, maximize}, nil, nil, []platform.WindowControl{close, minimize, maximize}},
		{"end", TitleBarSettings{Layout: ":close", HasLayout: true}, true, nil, []platform.WindowControl{close}, []platform.WindowControl{close}, nil},
		{"no separator", TitleBarSettings{Layout: "minimize,close", HasLayout: true}, true, []platform.WindowControl{minimize, close}, nil, nil, []platform.WindowControl{minimize, close}},
		{"empty", TitleBarSettings{HasLayout: true}, true, nil, nil, nil, nil},
		{"unknown tokens", TitleBarSettings{Layout: "icon,menu,appmenu,spacer,nope,MINIMIZE,close:foo", HasLayout: true}, true, []platform.WindowControl{close}, nil, nil, []platform.WindowControl{close}},
		{"whitespace and extra separator", TitleBarSettings{Layout: " close,minimize :close:maximize,close,", HasLayout: true}, true, nil, []platform.WindowControl{close}, []platform.WindowControl{close}, nil},
		{"duplicate across groups", TitleBarSettings{Layout: "close:minimize,maximize,close", HasLayout: true}, true, []platform.WindowControl{close}, []platform.WindowControl{minimize, maximize, close}, []platform.WindowControl{minimize, maximize, close}, []platform.WindowControl{close}},
		{"duplicate within group", TitleBarSettings{Layout: "close,close,minimize:close,maximize", HasLayout: true}, true, []platform.WindowControl{close, close, minimize}, []platform.WindowControl{close, maximize}, []platform.WindowControl{close, maximize}, []platform.WindowControl{close, close, minimize}},
		{"fixed-size", TitleBarSettings{Layout: "close,maximize,minimize:maximize,close", HasLayout: true}, false, []platform.WindowControl{close, minimize}, []platform.WindowControl{close}, []platform.WindowControl{close}, []platform.WindowControl{close, minimize}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, dir := range []struct {
				name        string
				rtl         bool
				left, right []platform.WindowControl
			}{
				{"LTR", false, tt.left, tt.right},
				{"RTL", true, tt.rtlLeft, tt.rtlRight},
			} {
				t.Run(dir.name, func(t *testing.T) {
					left, right := tt.settings.Controls(tt.resizable, dir.rtl)
					if !slices.Equal(left, dir.left) || !slices.Equal(right, dir.right) {
						t.Fatalf("controls = (%v, %v), want (%v, %v)", left, right, dir.left, dir.right)
					}
				})
			}
		})
	}
}

func TestTitleBarActions(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  TitleBarAction
	}{
		{"toggle-maximize", TitleBarActionToggleMaximize},
		{"toggle-maximize-horizontally", TitleBarActionToggleMaximize},
		{"toggle-maximize-vertically", TitleBarActionToggleMaximize},
		{"toggle-maximize-other", TitleBarActionToggleMaximize},
		{"minimize", TitleBarActionMinimize},
		{"lower", TitleBarActionLower},
		{"menu", TitleBarActionMenu},
		{"none", TitleBarActionNone},
		{"", TitleBarActionNone},
		{"unknown", TitleBarActionNone},
		{" menu", TitleBarActionNone},
	} {
		if got := ParseTitleBarAction(tt.value); got != tt.want {
			t.Errorf("ParseTitleBarAction(%q) = %v, want %v", tt.value, got, tt.want)
		}
	}
	for _, tt := range []struct {
		settings TitleBarSettings
		gesture  platform.TitleBarGesture
		want     TitleBarAction
	}{
		{TitleBarSettings{}, platform.TitleBarDoubleClick, TitleBarActionToggleMaximize},
		{TitleBarSettings{}, platform.TitleBarMiddleClick, TitleBarActionNone},
		{TitleBarSettings{}, platform.TitleBarSecondaryClick, TitleBarActionMenu},
		{TitleBarSettings{}, 0, TitleBarActionNone},
		{TitleBarSettings{DoubleClick: TitleBarActionNone}, platform.TitleBarDoubleClick, TitleBarActionNone},
		{TitleBarSettings{MiddleClick: TitleBarActionMenu}, platform.TitleBarMiddleClick, TitleBarActionMenu},
		{TitleBarSettings{RightClick: TitleBarActionLower}, platform.TitleBarSecondaryClick, TitleBarActionLower},
	} {
		if got := tt.settings.Action(tt.gesture); got != tt.want {
			t.Errorf("%+v.Action(%d) = %d, want %d", tt.settings, tt.gesture, got, tt.want)
		}
	}
}

func TestResizeEdgeAt(t *testing.T) {
	for _, tt := range []struct {
		name string
		x, y float32
		want ResizeEdge
	}{
		{"top", 20, 0, ResizeEdgeTop},
		{"right", 76, 20, ResizeEdgeRight},
		{"bottom", 20, 56, ResizeEdgeBottom},
		{"left", 0, 20, ResizeEdgeLeft},
		{"top left", 0, 0, ResizeEdgeTopLeft},
		{"top right", 79.9, 3.9, ResizeEdgeTopRight},
		{"bottom left", 3.9, 59.9, ResizeEdgeBottomLeft},
		{"bottom right", 76, 56, ResizeEdgeBottomRight},
		{"interior at top left", 4, 4, ResizeEdgeNone},
		{"interior at bottom right", 75.9, 55.9, ResizeEdgeNone},
		{"outside left", -.1, 20, ResizeEdgeNone},
		{"outside top", 20, -.1, ResizeEdgeNone},
		{"outside right", 80, 20, ResizeEdgeNone},
		{"outside bottom", 20, 60, ResizeEdgeNone},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResizeEdgeAt(tt.x, tt.y, 80, 60); got != tt.want {
				t.Fatalf("edge at (%v, %v) = %v, want %v", tt.x, tt.y, got, tt.want)
			}
		})
	}
}

func TestFilterControlsForWindow(t *testing.T) {
	all := []platform.WindowControl{
		platform.WindowControlMinimize,
		platform.WindowControlMaximize,
		platform.WindowControlClose,
	}
	if got := FilterControlsForWindow(all, platform.WindowKindRegular, platform.WindowModalityNone); !slices.Equal(got, all) {
		t.Fatalf("Regular+None = %v, want %v", got, all)
	}
	for _, modal := range []platform.WindowModality{platform.WindowModalityWindow, platform.WindowModalityApplication} {
		want := []platform.WindowControl{platform.WindowControlMaximize, platform.WindowControlClose}
		if got := FilterControlsForWindow(all, platform.WindowKindRegular, modal); !slices.Equal(got, want) {
			t.Fatalf("Regular+modal(%d) = %v, want %v", modal, got, want)
		}
	}
	for _, kind := range []platform.WindowKind{platform.WindowKindDialog, platform.WindowKindUtility} {
		for _, modal := range []platform.WindowModality{platform.WindowModalityNone, platform.WindowModalityWindow, platform.WindowModalityApplication} {
			if got := FilterControlsForWindow(all, kind, modal); !slices.Equal(got, []platform.WindowControl{platform.WindowControlClose}) {
				t.Fatalf("kind %d modal %d = %v, want [Close]", kind, modal, got)
			}
		}
	}
	if got := FilterControlsForWindow(nil, platform.WindowKindDialog, platform.WindowModalityNone); got != nil {
		t.Fatalf("empty = %v, want nil", got)
	}
}
