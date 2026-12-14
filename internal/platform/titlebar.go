package platform

// TitleBarStyle selects whether the content extends into the title bar.
type TitleBarStyle uint8

const (
	TitleBarStandard TitleBarStyle = iota
	TitleBarOverlay
)

// TitleBarHeightOption selects a platform-defined overlay height.
type TitleBarHeightOption uint8

const (
	TitleBarHeightStandard TitleBarHeightOption = iota
	TitleBarHeightTall
)

// TitleBarArea describes the band shared with the content in logical pixels.
// Insets are the space at each physical end reserved for controls whose
// placement the application does not manage.
type TitleBarArea struct {
	Height, LeftInset, RightInset float32
}

// WindowsCaptionButtonWidth is the logical width shared by Win32 title
// bar insets and the UI's Windows caption button layout.
const WindowsCaptionButtonWidth = 46

// WindowRegion identifies the window action at a logical content point.
type WindowRegion uint8

const (
	WindowRegionClient WindowRegion = iota
	WindowRegionMove
	WindowRegionMinimize
	WindowRegionMaximize
	WindowRegionClose
)

// WindowControl identifies a button drawn by the UI runtime.
type WindowControl uint8

const (
	WindowControlMinimize WindowControl = iota + 1
	WindowControlMaximize
	WindowControlClose
)

// WindowControlStyle selects the appearance of UI-drawn window controls.
// Its zero value is the Windows 11 style, also the default for headless windows.
type WindowControlStyle uint8

const (
	WindowControlStyleWindows11 WindowControlStyle = iota
	WindowControlStyleWindows10
	WindowControlStyleGNOME
)

// GNOME caption metrics follow libadwaita's widgets/_header-bar.scss.
const (
	GNOMECaptionButtonDiameter  = 24
	gnomeCaptionButtonPadding   = 5
	gnomeCaptionButtonSpacing   = 3
	LinuxTitleBarStandardHeight = 47
	LinuxTitleBarTallHeight     = 70
)

// ButtonWidth is the logical slot width used for hit targets and title bar insets.
func (s WindowControlStyle) ButtonWidth() float32 {
	if s == WindowControlStyleGNOME {
		return GNOMECaptionButtonDiameter + 2*gnomeCaptionButtonPadding + gnomeCaptionButtonSpacing
	}
	return WindowsCaptionButtonWidth
}

// WindowDecoration describes which decoration the UI paints over the content.
type WindowDecoration struct {
	Border bool // A one-device-pixel border inside the drawable.
}

// WindowDecorationWindow is optionally implemented by windows that delegate
// decoration painting to the UI. TitleBarChanged reports decoration changes.
type WindowDecorationWindow interface {
	WindowDecoration() WindowDecoration
}

// TitleBarGesture identifies a title bar click handled by the platform.
type TitleBarGesture uint8

const (
	TitleBarDoubleClick TitleBarGesture = iota + 1
	TitleBarSecondaryClick
	TitleBarMiddleClick
)

// TitleBarWindow is optionally implemented by windows with overlay or
// client-drawn standard decorations.
type TitleBarWindow interface {
	// TitleBarArea returns the shared band, or zero when the title bar does
	// not overlap the content.
	TitleBarArea() TitleBarArea
	// DrawnControls lists the buttons the UI draws at each physical end, in
	// window direction order, and their shared style. The slices are read-only.
	// Standard title bars use the style even when both ends are empty.
	DrawnControls() (left, right []WindowControl, style WindowControlStyle)
	Maximized() bool
	// NativeControlBounds reports the natural bounds of each native control
	// group in content coordinates, independent of application placement.
	// Both are empty on platforms that do not move native controls.
	NativeControlBounds() (left, right Rect)
	// BeginMove starts a system move for the primary press in progress.
	BeginMove()
	// TitleBarGesture performs the system action for a click in a drag region.
	TitleBarGesture(gesture TitleBarGesture, x, y float32)
	// PlaceControls reports the app-placed control groups in the presented
	// frame. An empty rectangle requests the default native position.
	PlaceControls(left, right Rect)
}

// TitleBarDirectionWindow lets the UI set the resolved direction of
// client-drawn controls. The caller refreshes the title bar report
// synchronously before laying out the frame.
type TitleBarDirectionWindow interface {
	TitleBarWindow
	SetTitleBarDirection(rightToLeft bool)
}

// StandardTitleBarWindow lets a compositor delegate the standard title bar
// to the client. Height is part of the drawable and excluded from content.
// A server-decorated window reports zero. TitleBarArea stays zero in both
// modes; TitleBarChanged reports renegotiation.
type StandardTitleBarWindow interface {
	TitleBarWindow
	StandardTitleBarHeight() float32
}
