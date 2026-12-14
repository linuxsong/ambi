package ui

import (
	"fmt"
	"maps"
	"runtime"
	"strconv"

	"github.com/linuxsong/ambi/internal/uibridge"
)

func init() {
	uibridge.RegisterRerenderApp(func(app any) {
		if a, ok := app.(*App); ok && a != nil {
			a.stringsVersion++
			a.envGen++
			a.rerenderWindows()
		}
	})
}

// Strings holds the texts the UI framework shows to users or provides to screen
// readers and Agents. Empty string fields, nil function fields, and missing or
// empty entries in KeyNames fall back to the English defaults of DefaultStrings.
type Strings struct {
	// Text editing: text field context menus and the macOS Edit menu.
	Undo, Redo, Cut, Copy, Paste, SelectAll string

	// Shortcut modifier and key labels used outside macOS.
	ModifierControl, ModifierAlt, ModifierShift, ModifierSuper string // "Ctrl", "Alt", "Shift", "Super"
	// KeyNames maps KeyName values (such as KeyEnter or KeyPageUp) to display
	// labels outside macOS. Missing or empty entries use DefaultStrings.
	KeyNames map[KeyName]string

	// Controls: visible labels, placeholders, and screen-reader labels.
	Back                      string                                                            // NavigationStack back button (visible / screen reader)
	Close                     string                                                            // Sheet and panel close button (screen reader / Agent)
	Clear                     string                                                            // Clear action label in ColorField and DateRangeField (screen reader / Agent)
	Now                       string                                                            // TimePicker quick set current time button
	Done                      string                                                            // TimePicker and Sheet confirm button
	ClearSearch               string                                                            // SearchField clear button
	SearchPlaceholder         string                                                            // placeholder in searchable Select
	NoMatches                 string                                                            // empty state in searchable Select
	Suggestions               string                                                            // ComboBox suggestion list (screen reader / Agent)
	Completions               string                                                            // Editor completion list (screen reader / Agent)
	DismissToast              string                                                            // Toast and InfoBar close button (screen reader / Agent)
	MoreOptions               string                                                            // Toolbar overflow menu button (screen reader / Agent)
	SplitButtonDropdownLabel  string                                                            // SplitButton dropdown trigger button (screen reader / Agent)
	CopyLink                  string                                                            // Link default context menu item
	ChooseDate                string                                                            // DateField calendar button and popup dialog (screen reader / Agent)
	EmptyDate                 string                                                            // DateField and TimeField empty segment value (screen reader)
	Calendar                  string                                                            // default Calendar semantic label (screen reader / Agent)
	CalendarYears             string                                                            // Calendar year picker list (screen reader / Agent)
	CalendarUnavailable       string                                                            // Calendar unavailable day description (screen reader)
	Breadcrumb                string                                                            // default Breadcrumb landmark label (screen reader / Agent)
	MorePathItems             string                                                            // Breadcrumb overflow menu trigger (screen reader / Agent)
	AllTabs                   string                                                            // Tabs overflow scroll-menu trigger (screen reader / Agent)
	MoreTabs                  string                                                            // Tabs collapsed overflow menu trigger (screen reader / Agent)
	PinToStart                string                                                            // Table column menu item to pin column to start edge
	PinToEnd                  string                                                            // Table column menu item to pin column to end edge
	Unpin                     string                                                            // Table column menu item to unpin column
	MoveLeft                  string                                                            // Table column menu item to move column left
	MoveRight                 string                                                            // Table column menu item to move column right
	ResetColumns              string                                                            // Table column menu item to reset columns
	SortAscending             string                                                            // Table column ascending sort fallback label (screen reader)
	SortDescending            string                                                            // Table column descending sort fallback label (screen reader)
	ColorPicker               string                                                            // default ColorPicker semantic label (screen reader / Agent)
	ChooseColor               string                                                            // default ColorField popup dialog semantic label (screen reader / Agent)
	ClearColor                string                                                            // ColorField clear button (screen reader / Agent)
	ColorNone                 string                                                            // unset ColorField placeholder and empty ValueText
	ColorArea                 string                                                            // ColorPicker saturation and brightness area (screen reader / Agent)
	ColorRestorePrevious      string                                                            // ColorPicker origin preview button (screen reader / Agent)
	ColorHex                  string                                                            // ColorPicker hex text field (screen reader / Agent)
	ColorSwatches             string                                                            // ColorPicker swatches group (screen reader / Agent)
	ColorRed, ColorGreen      string                                                            // ColorPicker RGB channel labels (screen reader / Agent)
	ColorBlue                 string                                                            // ColorPicker RGB blue channel label (screen reader / Agent)
	ColorHue, ColorSaturation string                                                            // ColorPicker hue and saturation labels (screen reader / Agent)
	ColorLightness            string                                                            // ColorPicker HSL lightness channel label (screen reader / Agent)
	ColorBrightness           string                                                            // ColorPicker HSV brightness channel label (screen reader / Agent)
	ColorAlpha                string                                                            // ColorPicker alpha slider/channel label (screen reader / Agent)
	ColorFormat               func(format string) string                                        // ColorPicker format toggle ("Color format: <format>")
	ColorSaturationBrightness func(saturationPercent, brightnessPercent int, hex string) string // ColorPicker SV ValueText ("Saturation %d%%, Brightness %d%%, %s")
	Degrees                   func(degrees int) string                                          // ColorPicker hue ValueText ("%d°")
	CloseTab                  func(title string) string                                         // close button of a closable tab ("Close <title>")
	ResizeColumn              func(title string) string                                         // Table column resize handle ("Resize <title>")
	ResizePane                func(label string) string                                         // Split divider resize handle ("Resize <label>")
	RangeSliderStart          func(label string) string                                         // RangeSlider start thumb ("Start", "<label> start")
	RangeSliderEnd            func(label string) string                                         // RangeSlider end thumb ("End", "<label> end")
	RemoveItem                func(label string) string                                         // InputChip remove button ("Remove <label>")
	CountOverflow             func(max int) string                                              // BadgeCount overflow cap ("%d+")
	MoreCount                 func(remaining int) string                                        // Select chips/summary overflow ("+%d")
	SelectSummary             func(preview string, remaining int) string                        // SelectDisplaySummary ("%s (+%d)")
	SortPriority              func(directionLabel string, priority int) string                  // Table multi-sort ValueText fallback ("%s (%d)")
	DragItemsCount            func(count int) string                                            // Collection drag ghost badge ("1 item" / "%d items")
	MovedItemAnnouncement     func(label string, position, total int) string                    // Collection reorder live announcement ("Moved %s to position %d of %d")
	TooltipShortcut           func(label, shortcut string) string                               // Tooltip with shortcut suffix ("%s (%s)")

	// Window controls drawn by the ui (screen reader / Agent).
	WindowMinimize, WindowMaximize, WindowRestore, WindowClose string

	// Dialogs and WebView placeholders.
	OK, Cancel                                                              string
	WebDialogTitle                                                          func(host string, mainFrame bool) string // "<host> says", "This page says"…
	WebViewSnapshot, WebViewUnsupported, WebViewStopped, WebViewUnavailable string

	// macOS default menus.
	MenuAbout, MenuHide, MenuQuit             func(appName string) string
	MenuServices, MenuHideOthers, MenuShowAll string
	MenuEdit, MenuWindow                      string
	MenuMinimize, MenuZoom, MenuCloseWindow   string
	MenuBringAllToFront, MenuEnterFullScreen  string

	DateRangePlaceholder string // empty DateRangeField placeholder ("Start date – End date")
}

var defaultStringsValue = makeDefaultStrings()

func defaultKeyNames() map[KeyName]string {
	m := make(map[KeyName]string, len(namedKeys))
	for k, v := range namedKeys {
		m[k] = v[1]
	}
	return m
}

func makeDefaultStrings() Strings {
	return Strings{
		Undo:      "Undo",
		Redo:      "Redo",
		Cut:       "Cut",
		Copy:      "Copy",
		Paste:     "Paste",
		SelectAll: "Select All",

		ModifierControl: "Ctrl",
		ModifierAlt:     "Alt",
		ModifierShift:   "Shift",
		ModifierSuper:   "Super",
		KeyNames:        defaultKeyNames(),

		Back:                     "Back",
		Close:                    "Close",
		Clear:                    "Clear",
		Now:                      "Now",
		Done:                     "Done",
		ClearSearch:              "Clear search",
		SearchPlaceholder:        "Search",
		NoMatches:                "No matches",
		Suggestions:              "Suggestions",
		Completions:              "Completions",
		DismissToast:             "Dismiss",
		MoreOptions:              "More options",
		SplitButtonDropdownLabel: "More options",
		CopyLink:                 "Copy Link",
		ChooseDate:               "Choose date",
		EmptyDate:                "Empty",
		Calendar:                 "Calendar",
		CalendarYears:            "Years",
		CalendarUnavailable:      "Unavailable",
		Breadcrumb:               "Breadcrumb",
		MorePathItems:            "More path items",
		AllTabs:                  "All tabs",
		MoreTabs:                 "More tabs",
		PinToStart:               "Pin to Start",
		PinToEnd:                 "Pin to End",
		Unpin:                    "Unpin",
		MoveLeft:                 "Move Left",
		MoveRight:                "Move Right",
		ResetColumns:             "Reset Columns",
		SortAscending:            "Ascending",
		SortDescending:           "Descending",
		ColorPicker:              "Color picker",
		ChooseColor:              "Choose color",
		ClearColor:               "Clear color",
		ColorNone:                "None",
		ColorArea:                "Color saturation and brightness",
		ColorRestorePrevious:     "Restore previous color",
		ColorHex:                 "Hex color",
		ColorSwatches:            "Color swatches",
		ColorRed:                 "Red",
		ColorGreen:               "Green",
		ColorBlue:                "Blue",
		ColorHue:                 "Hue",
		ColorSaturation:          "Saturation",
		ColorLightness:           "Lightness",
		ColorBrightness:          "Brightness",
		ColorAlpha:               "Alpha",
		ColorFormat:              func(format string) string { return "Color format: " + format },
		ColorSaturationBrightness: func(saturationPercent, brightnessPercent int, hex string) string {
			return fmt.Sprintf("Saturation %d%%, Brightness %d%%, %s", saturationPercent, brightnessPercent, hex)
		},
		Degrees:      func(degrees int) string { return strconv.Itoa(degrees) + "°" },
		CloseTab:     func(title string) string { return "Close " + title },
		ResizeColumn: func(title string) string { return "Resize " + title },
		ResizePane:   func(label string) string { return "Resize " + label },
		RangeSliderStart: func(label string) string {
			if label == "" {
				return "Start"
			}
			return label + " start"
		},
		RangeSliderEnd: func(label string) string {
			if label == "" {
				return "End"
			}
			return label + " end"
		},
		RemoveItem: func(label string) string {
			if label == "" {
				return "Remove"
			}
			return "Remove " + label
		},
		CountOverflow: func(max int) string { return strconv.Itoa(max) + "+" },
		MoreCount:     func(remaining int) string { return "+" + strconv.Itoa(remaining) },
		SelectSummary: func(preview string, remaining int) string {
			if remaining <= 0 {
				return preview
			}
			if preview == "" {
				return "+" + strconv.Itoa(remaining)
			}
			return fmt.Sprintf("%s (+%d)", preview, remaining)
		},
		SortPriority: func(directionLabel string, priority int) string {
			if priority <= 0 {
				return directionLabel
			}
			if directionLabel == "" {
				return strconv.Itoa(priority)
			}
			return fmt.Sprintf("%s (%d)", directionLabel, priority)
		},
		DragItemsCount: func(count int) string {
			if count == 1 {
				return "1 item"
			}
			return strconv.Itoa(count) + " items"
		},
		MovedItemAnnouncement: func(label string, position, total int) string {
			if label == "" {
				return fmt.Sprintf("Moved to position %d of %d", position, total)
			}
			return fmt.Sprintf("Moved %s to position %d of %d", label, position, total)
		},
		TooltipShortcut: func(label, shortcut string) string {
			switch {
			case label == "":
				return shortcut
			case shortcut == "":
				return label
			default:
				return fmt.Sprintf("%s (%s)", label, shortcut)
			}
		},

		WindowMinimize: "Minimize",
		WindowMaximize: "Maximize",
		WindowRestore:  "Restore",
		WindowClose:    "Close",

		OK:     "OK",
		Cancel: "Cancel",
		WebDialogTitle: func(host string, mainFrame bool) string {
			switch {
			case host != "" && mainFrame:
				return host + " says"
			case host != "":
				return "An embedded page at " + host + " says"
			case mainFrame:
				return "This page says"
			default:
				return "An embedded page on this page says"
			}
		},
		WebViewSnapshot:    "WebView snapshot",
		WebViewUnsupported: "WebView is not supported on this platform",
		WebViewStopped:     "WebView stopped",
		WebViewUnavailable: "WebView unavailable",

		MenuAbout: func(appName string) string {
			if appName == "" {
				return "About"
			}
			return "About " + appName
		},
		MenuHide: func(appName string) string {
			if appName == "" {
				return "Hide"
			}
			return "Hide " + appName
		},
		MenuQuit: func(appName string) string {
			if appName == "" {
				return "Quit"
			}
			return "Quit " + appName
		},
		MenuServices:        "Services",
		MenuHideOthers:      "Hide Others",
		MenuShowAll:         "Show All",
		MenuEdit:            "Edit",
		MenuWindow:          "Window",
		MenuMinimize:        "Minimize",
		MenuZoom:            "Zoom",
		MenuCloseWindow:     "Close Window",
		MenuBringAllToFront: "Bring All to Front",
		MenuEnterFullScreen: "Enter Full Screen",

		DateRangePlaceholder: "Start date – End date",
	}
}

// DefaultStrings returns the built-in English strings with every field and key
// name populated.
func DefaultStrings() Strings {
	s := defaultStringsValue
	s.KeyNames = defaultKeyNames()
	return s
}

func resolveStrings(s Strings) Strings {
	def := defaultStringsValue
	fillStr := func(dst *string, fallback string) {
		if *dst == "" {
			*dst = fallback
		}
	}
	fillFn1 := func(dst *func(string) string, fallback func(string) string) {
		if *dst == nil {
			*dst = fallback
		}
	}
	fillIntFn := func(dst *func(int) string, fallback func(int) string) {
		if *dst == nil {
			*dst = fallback
		}
	}
	fillStr(&s.Undo, def.Undo)
	fillStr(&s.Redo, def.Redo)
	fillStr(&s.Cut, def.Cut)
	fillStr(&s.Copy, def.Copy)
	fillStr(&s.Paste, def.Paste)
	fillStr(&s.SelectAll, def.SelectAll)

	fillStr(&s.ModifierControl, def.ModifierControl)
	fillStr(&s.ModifierAlt, def.ModifierAlt)
	fillStr(&s.ModifierShift, def.ModifierShift)
	fillStr(&s.ModifierSuper, def.ModifierSuper)
	keyNames := defaultKeyNames()
	for k, v := range s.KeyNames {
		if v != "" {
			keyNames[k] = v
		}
	}
	s.KeyNames = keyNames

	fillStr(&s.Back, def.Back)
	fillStr(&s.Close, def.Close)
	fillStr(&s.Clear, def.Clear)
	fillStr(&s.Now, def.Now)
	fillStr(&s.Done, def.Done)
	fillStr(&s.ClearSearch, def.ClearSearch)
	fillStr(&s.SearchPlaceholder, def.SearchPlaceholder)
	fillStr(&s.NoMatches, def.NoMatches)
	fillStr(&s.Suggestions, def.Suggestions)
	fillStr(&s.Completions, def.Completions)
	fillStr(&s.DismissToast, def.DismissToast)
	fillStr(&s.MoreOptions, def.MoreOptions)
	fillStr(&s.SplitButtonDropdownLabel, def.SplitButtonDropdownLabel)
	fillStr(&s.CopyLink, def.CopyLink)
	fillStr(&s.ChooseDate, def.ChooseDate)
	fillStr(&s.EmptyDate, def.EmptyDate)
	fillStr(&s.Calendar, def.Calendar)
	fillStr(&s.CalendarYears, def.CalendarYears)
	fillStr(&s.CalendarUnavailable, def.CalendarUnavailable)
	fillStr(&s.Breadcrumb, def.Breadcrumb)
	fillStr(&s.MorePathItems, def.MorePathItems)
	fillStr(&s.AllTabs, def.AllTabs)
	fillStr(&s.MoreTabs, def.MoreTabs)
	fillStr(&s.PinToStart, def.PinToStart)
	fillStr(&s.PinToEnd, def.PinToEnd)
	fillStr(&s.Unpin, def.Unpin)
	fillStr(&s.MoveLeft, def.MoveLeft)
	fillStr(&s.MoveRight, def.MoveRight)
	fillStr(&s.ResetColumns, def.ResetColumns)
	fillStr(&s.SortAscending, def.SortAscending)
	fillStr(&s.SortDescending, def.SortDescending)
	fillStr(&s.ColorPicker, def.ColorPicker)
	fillStr(&s.ChooseColor, def.ChooseColor)
	fillStr(&s.ClearColor, def.ClearColor)
	fillStr(&s.ColorNone, def.ColorNone)
	fillStr(&s.ColorArea, def.ColorArea)
	fillStr(&s.ColorRestorePrevious, def.ColorRestorePrevious)
	fillStr(&s.ColorHex, def.ColorHex)
	fillStr(&s.ColorSwatches, def.ColorSwatches)
	fillStr(&s.ColorRed, def.ColorRed)
	fillStr(&s.ColorGreen, def.ColorGreen)
	fillStr(&s.ColorBlue, def.ColorBlue)
	fillStr(&s.ColorHue, def.ColorHue)
	fillStr(&s.ColorSaturation, def.ColorSaturation)
	fillStr(&s.ColorLightness, def.ColorLightness)
	fillStr(&s.ColorBrightness, def.ColorBrightness)
	fillStr(&s.ColorAlpha, def.ColorAlpha)
	fillFn1(&s.ColorFormat, def.ColorFormat)
	if s.ColorSaturationBrightness == nil {
		s.ColorSaturationBrightness = def.ColorSaturationBrightness
	}
	fillIntFn(&s.Degrees, def.Degrees)
	fillFn1(&s.CloseTab, def.CloseTab)
	fillFn1(&s.ResizeColumn, def.ResizeColumn)
	fillFn1(&s.ResizePane, def.ResizePane)
	fillFn1(&s.RangeSliderStart, def.RangeSliderStart)
	fillFn1(&s.RangeSliderEnd, def.RangeSliderEnd)
	fillFn1(&s.RemoveItem, def.RemoveItem)
	fillIntFn(&s.CountOverflow, def.CountOverflow)
	fillIntFn(&s.MoreCount, def.MoreCount)
	if s.SelectSummary == nil {
		s.SelectSummary = def.SelectSummary
	}
	if s.SortPriority == nil {
		s.SortPriority = def.SortPriority
	}
	fillIntFn(&s.DragItemsCount, def.DragItemsCount)
	if s.MovedItemAnnouncement == nil {
		s.MovedItemAnnouncement = def.MovedItemAnnouncement
	}
	if s.TooltipShortcut == nil {
		s.TooltipShortcut = def.TooltipShortcut
	}

	fillStr(&s.WindowMinimize, def.WindowMinimize)
	fillStr(&s.WindowMaximize, def.WindowMaximize)
	fillStr(&s.WindowRestore, def.WindowRestore)
	fillStr(&s.WindowClose, def.WindowClose)

	fillStr(&s.OK, def.OK)
	fillStr(&s.Cancel, def.Cancel)
	if s.WebDialogTitle == nil {
		s.WebDialogTitle = def.WebDialogTitle
	}
	fillStr(&s.WebViewSnapshot, def.WebViewSnapshot)
	fillStr(&s.WebViewUnsupported, def.WebViewUnsupported)
	fillStr(&s.WebViewStopped, def.WebViewStopped)
	fillStr(&s.WebViewUnavailable, def.WebViewUnavailable)

	fillFn1(&s.MenuAbout, def.MenuAbout)
	fillFn1(&s.MenuHide, def.MenuHide)
	fillFn1(&s.MenuQuit, def.MenuQuit)
	fillStr(&s.MenuServices, def.MenuServices)
	fillStr(&s.MenuHideOthers, def.MenuHideOthers)
	fillStr(&s.MenuShowAll, def.MenuShowAll)
	fillStr(&s.MenuEdit, def.MenuEdit)
	fillStr(&s.MenuWindow, def.MenuWindow)
	fillStr(&s.MenuMinimize, def.MenuMinimize)
	fillStr(&s.MenuZoom, def.MenuZoom)
	fillStr(&s.MenuCloseWindow, def.MenuCloseWindow)
	fillStr(&s.MenuBringAllToFront, def.MenuBringAllToFront)
	fillStr(&s.MenuEnterFullScreen, def.MenuEnterFullScreen)
	fillStr(&s.DateRangePlaceholder, def.DateRangePlaceholder)

	return s
}

func (a *App) resolvedStrings() *Strings {
	if a == nil || a.strings == nil {
		return &defaultStringsValue
	}
	return a.strings
}

func (b *builder) appStrings() *Strings {
	if b.strings != nil {
		return b.strings
	}
	if b.w != nil && b.w.app != nil {
		return b.w.app.resolvedStrings()
	}
	return &defaultStringsValue
}

// Strings returns a copy of the strings currently in effect, with any missing
// fields filled from DefaultStrings.
func (a *App) Strings() Strings {
	s := *a.resolvedStrings()
	s.KeyNames = maps.Clone(s.KeyNames)
	return s
}

// SetStrings replaces the framework strings, re-renders all windows, and
// reinstalls native menus and tray menu shortcut labels. Empty fields, nil
// functions, and missing KeyNames entries fall back to DefaultStrings.
func (a *App) SetStrings(s Strings) {
	resolved := resolveStrings(s)
	a.strings = &resolved
	a.stringsVersion++
	a.stringsCtx = newBuildContextSet(a.stringsVersion)
	a.envGen++
	if len(a.menus) > 0 || a.menusInstalled || hasApplicationMenu(a.plat) {
		_ = a.SetMenus(a.menus...)
	}
	for _, t := range a.trays {
		acts := map[string]*actionMeta{}
		if menu, calls, err := a.trayMenuFiltered(t.opts.Menu, "", t, acts); err == nil {
			t.platMenu, t.calls = menu, calls
			a.syncTrayActions(t, acts)
			t.update()
		}
	}
	a.rerenderWindows()
}

// KeystrokeLabel formats k for display using the app's current Strings outside
// macOS (for example "Ctrl+Shift+K" or localized modifiers and key names) and
// standard symbols ("⇧⌘K") on macOS.
func (a *App) KeystrokeLabel(k Keystroke) string {
	return formatKeystrokeLabel(k, a.resolvedStrings(), runtime.GOOS == "darwin")
}
