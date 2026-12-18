package linuxdesktop

import (
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// GTK's gtksettings.c defines the fallback used when the desktop has no setting.
const defaultDecorationLayout = "menu:minimize,maximize,close"

// TitleBarSettings holds the desktop overrides. Its zero value uses GTK's defaults.
type TitleBarSettings struct {
	Layout    string
	HasLayout bool

	DoubleClick, MiddleClick, RightClick TitleBarAction
}

// Controls selects the physical end of each group and keeps its logical order.
// An explicitly empty layout hides every button. Like GTK's
// gtkwindowcontrols.c, group tokens
// match exactly (including case and whitespace), unknown tokens are ignored,
// and duplicate buttons are retained.
func (s TitleBarSettings) Controls(resizable, rightToLeft bool) (left, right []platform.WindowControl) {
	layout := defaultDecorationLayout
	if s.HasLayout {
		layout = s.Layout
	}
	start, end, _ := strings.Cut(layout, ":")
	left, right = parseControlGroup(start, resizable), parseControlGroup(end, resizable)
	if rightToLeft {
		left, right = right, left
	}
	return left, right
}

// FilterControlsForWindow omits minimize and maximize controls for Dialog and
// Utility windows, and omits minimize for modal windows, while preserving
// close controls.
func FilterControlsForWindow(controls []platform.WindowControl, kind platform.WindowKind, modal platform.WindowModality) []platform.WindowControl {
	hideMaximize := kind != platform.WindowKindRegular
	hideMinimize := kind != platform.WindowKindRegular || modal != platform.WindowModalityNone
	if (!hideMaximize && !hideMinimize) || len(controls) == 0 {
		return controls
	}
	out := make([]platform.WindowControl, 0, len(controls))
	for _, c := range controls {
		if (hideMinimize && c == platform.WindowControlMinimize) || (hideMaximize && c == platform.WindowControlMaximize) {
			continue
		}
		out = append(out, c)
	}
	return out
}

func parseControlGroup(group string, resizable bool) []platform.WindowControl {
	var controls []platform.WindowControl
	for name := range strings.SplitSeq(group, ",") {
		switch name {
		case "minimize":
			controls = append(controls, platform.WindowControlMinimize)
		case "maximize":
			if resizable {
				controls = append(controls, platform.WindowControlMaximize)
			}
		case "close":
			controls = append(controls, platform.WindowControlClose)
		}
	}
	return controls
}

// TitleBarAction identifies the desktop action for a title bar click.
type TitleBarAction uint8

const (
	titleBarActionDefault TitleBarAction = iota
	TitleBarActionNone
	TitleBarActionToggleMaximize
	TitleBarActionMinimize
	TitleBarActionLower
	TitleBarActionMenu
)

// ParseTitleBarAction follows GTK's gtkwindowhandle.c, which treats every
// toggle-maximize prefix alike. Unknown settings (including the empty string)
// explicitly disable the action.
func ParseTitleBarAction(value string) TitleBarAction {
	switch {
	case strings.HasPrefix(value, "toggle-maximize"):
		return TitleBarActionToggleMaximize
	case value == "minimize":
		return TitleBarActionMinimize
	case value == "lower":
		return TitleBarActionLower
	case value == "menu":
		return TitleBarActionMenu
	default:
		return TitleBarActionNone
	}
}

// Action resolves a gesture against the overrides and the defaults in
// GTK's gtksettings.c.
func (s TitleBarSettings) Action(gesture platform.TitleBarGesture) TitleBarAction {
	switch gesture {
	case platform.TitleBarDoubleClick:
		if s.DoubleClick != titleBarActionDefault {
			return s.DoubleClick
		}
		return TitleBarActionToggleMaximize
	case platform.TitleBarMiddleClick:
		if s.MiddleClick != titleBarActionDefault {
			return s.MiddleClick
		}
		return TitleBarActionNone
	case platform.TitleBarSecondaryClick:
		if s.RightClick != titleBarActionDefault {
			return s.RightClick
		}
		return TitleBarActionMenu
	default:
		return TitleBarActionNone
	}
}

// ResizeEdge is an edge or corner of the window, with values matching the
// xdg_toplevel.resize_edge bit flags.
type ResizeEdge uint8

const (
	ResizeEdgeNone        ResizeEdge = 0
	ResizeEdgeTop         ResizeEdge = 1
	ResizeEdgeBottom      ResizeEdge = 2
	ResizeEdgeLeft        ResizeEdge = 4
	ResizeEdgeRight       ResizeEdge = 8
	ResizeEdgeTopLeft                = ResizeEdgeTop | ResizeEdgeLeft
	ResizeEdgeTopRight               = ResizeEdgeTop | ResizeEdgeRight
	ResizeEdgeBottomLeft             = ResizeEdgeBottom | ResizeEdgeLeft
	ResizeEdgeBottomRight            = ResizeEdgeBottom | ResizeEdgeRight
)

// ResizeEdgeAt uses a four-logical-pixel inset band. The two Linux backends
// combine this geometry with the window state and the UI's hit region.
func ResizeEdgeAt(x, y, width, height float32) ResizeEdge {
	const border = 4
	if x < 0 || y < 0 || x >= width || y >= height {
		return ResizeEdgeNone
	}
	var edge ResizeEdge
	if y < border {
		edge = ResizeEdgeTop
	} else if y >= height-border {
		edge = ResizeEdgeBottom
	}
	if x < border {
		edge |= ResizeEdgeLeft
	} else if x >= width-border {
		edge |= ResizeEdgeRight
	}
	return edge
}
