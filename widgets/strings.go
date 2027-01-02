package widgets

import (
	"fmt"
	"strconv"

	"github.com/linuxsong/ambi/core"
)

// Strings configures localized fallback labels and formatters for widgets.
// Empty string fields and nil function fields fall back to the English defaults
// when compiled via NewStrings.
type Strings struct {
	// Loading is the fallback accessible label used by Button.Loading(true) when
	// Content is present without an explicit Label or text; defaults to "Loading".
	Loading string
	// CountOverflow formats overflow badge counts above Max. A nil formatter uses
	// "%d+" (value-equal across frames); a non-nil formatter should be constructed
	// once and reused via NewStrings to preserve environment stability.
	CountOverflow func(limit int) string

	// Text editing menu labels.
	Undo, Redo, Cut, Copy, Paste, SelectAll string

	// Form, slider, input, and feedback labels.
	ClearSearch      string
	DismissToast     string
	RangeSliderStart func(label string) string
	RangeSliderEnd   func(label string) string
	Clear            string
	Suggestions      string
	ShowPassword     string
	HidePassword     string
	Increment        string
	Decrement        string

	// Overlay, dialog, panel, toolbar, split, and tab labels.
	Close                 string
	Done                  string
	OK                    string
	Cancel                string
	MoreOptions           string
	TooltipShortcut       func(label, shortcut string) string
	AllTabs               string
	MoreTabs              string
	CloseTab              func(title string) string
	ResizePane            func(label string) string
	MovedItemAnnouncement func(label string, position, total int) string

	// Color picker and field labels.
	ColorPicker               string
	ChooseColor               string
	ClearColor                string
	ColorNone                 string
	ColorArea                 string
	ColorRestorePrevious      string
	ColorHex                  string
	ColorSwatches             string
	ColorRed                  string
	ColorGreen                string
	ColorBlue                 string
	ColorHue                  string
	ColorSaturation           string
	ColorLightness            string
	ColorBrightness           string
	ColorAlpha                string
	ColorFormat               func(format string) string
	ColorSaturationBrightness func(saturationPercent, brightnessPercent int, hex string) string
	Degrees                   func(degrees int) string

	// Select, table, collection, and chip labels.
	SearchPlaceholder string
	NoMatches         string
	MoreCount         func(remaining int) string
	SelectSummary     func(preview string, remaining int) string
	RemoveItem        func(label string) string
	PinToStart        string
	PinToEnd          string
	Unpin             string
	MoveLeft          string
	MoveRight         string
	ResetColumns      string
	SortAscending     string
	SortDescending    string
	ResizeColumn      func(title string) string
	SortPriority      func(directionLabel string, priority int) string
	DragItemsCount    func(count int) string
}

const (
	customFuncCountOverflow uint32 = 1 << iota
	customFuncRangeSliderStart
	customFuncRangeSliderEnd
	customFuncTooltipShortcut
	customFuncCloseTab
	customFuncResizePane
	customFuncMovedItemAnnouncement
	customFuncColorFormat
	customFuncColorSaturationBrightness
	customFuncDegrees
	customFuncMoreCount
	customFuncSelectSummary
	customFuncRemoveItem
	customFuncResizeColumn
	customFuncSortPriority
	customFuncDragItemsCount
)

type stringSetData struct {
	loading       string
	countOverflow func(limit int) string

	undo      string
	redo      string
	cut       string
	copy      string
	paste     string
	selectAll string

	clearSearch      string
	dismissToast     string
	rangeSliderStart func(label string) string
	rangeSliderEnd   func(label string) string
	clear            string
	suggestions      string
	showPassword     string
	hidePassword     string
	increment        string
	decrement        string

	close                 string
	done                  string
	ok                    string
	cancel                string
	moreOptions           string
	tooltipShortcut       func(label, shortcut string) string
	allTabs               string
	moreTabs              string
	closeTab              func(title string) string
	resizePane            func(label string) string
	movedItemAnnouncement func(label string, position, total int) string

	colorPicker               string
	chooseColor               string
	clearColor                string
	colorNone                 string
	colorArea                 string
	colorRestorePrevious      string
	colorHex                  string
	colorSwatches             string
	colorRed                  string
	colorGreen                string
	colorBlue                 string
	colorHue                  string
	colorSaturation           string
	colorLightness            string
	colorBrightness           string
	colorAlpha                string
	colorFormat               func(format string) string
	colorSaturationBrightness func(saturationPercent, brightnessPercent int, hex string) string
	degrees                   func(degrees int) string

	searchPlaceholder string
	noMatches         string
	moreCount         func(remaining int) string
	selectSummary     func(preview string, remaining int) string
	removeItem        func(label string) string
	pinToStart        string
	pinToEnd          string
	unpin             string
	moveLeft          string
	moveRight         string
	resetColumns      string
	sortAscending     string
	sortDescending    string
	resizeColumn      func(title string) string
	sortPriority      func(directionLabel string, priority int) string
	dragItemsCount    func(count int) string

	customFuncs uint32
}

// StringSet is an immutable handle carrying localized widget strings across
// environment scopes. Its zero value behaves identically to NewStrings(DefaultStrings()).
type StringSet struct {
	data *stringSetData
}

var defaultStringSet = &stringSetData{
	loading: "Loading",

	undo:      "Undo",
	redo:      "Redo",
	cut:       "Cut",
	copy:      "Copy",
	paste:     "Paste",
	selectAll: "Select All",

	clearSearch:      "Clear search",
	dismissToast:     "Dismiss",
	rangeSliderStart: defaultRangeSliderStart,
	rangeSliderEnd:   defaultRangeSliderEnd,
	clear:            "Clear",
	suggestions:      "Suggestions",
	showPassword:     "Show password",
	hidePassword:     "Hide password",
	increment:        "Increment",
	decrement:        "Decrement",

	close:                 "Close",
	done:                  "Done",
	ok:                    "OK",
	cancel:                "Cancel",
	moreOptions:           "More options",
	tooltipShortcut:       defaultTooltipShortcut,
	allTabs:               "All tabs",
	moreTabs:              "More tabs",
	closeTab:              defaultCloseTab,
	resizePane:            defaultResizePane,
	movedItemAnnouncement: defaultMovedItemAnnouncement,

	colorPicker:               "Color picker",
	chooseColor:               "Choose color",
	clearColor:                "Clear color",
	colorNone:                 "None",
	colorArea:                 "Color saturation and brightness",
	colorRestorePrevious:      "Restore previous color",
	colorHex:                  "Hex color",
	colorSwatches:             "Color swatches",
	colorRed:                  "Red",
	colorGreen:                "Green",
	colorBlue:                 "Blue",
	colorHue:                  "Hue",
	colorSaturation:           "Saturation",
	colorLightness:            "Lightness",
	colorBrightness:           "Brightness",
	colorAlpha:                "Alpha",
	colorFormat:               defaultColorFormat,
	colorSaturationBrightness: defaultColorSaturationBrightness,
	degrees:                   defaultDegrees,

	searchPlaceholder: "Search",
	noMatches:         "No matches",
	moreCount:         defaultMoreCount,
	selectSummary:     defaultSelectSummary,
	removeItem:        defaultRemoveItem,
	pinToStart:        "Pin to Start",
	pinToEnd:          "Pin to End",
	unpin:             "Unpin",
	moveLeft:          "Move Left",
	moveRight:         "Move Right",
	resetColumns:      "Reset Columns",
	sortAscending:     "Ascending",
	sortDescending:    "Descending",
	resizeColumn:      defaultResizeColumn,
	sortPriority:      defaultSortPriority,
	dragItemsCount:    defaultDragItemsCount,
}

var stringsEnvKey = core.NewCustomEnvironmentKey(
	StringSet{data: defaultStringSet},
	stringSetEqual,
)

func defaultRangeSliderStart(label string) string {
	if label == "" {
		return "Start"
	}
	return label + " start"
}

func defaultRangeSliderEnd(label string) string {
	if label == "" {
		return "End"
	}
	return label + " end"
}

func defaultTooltipShortcut(label, shortcut string) string {
	switch {
	case label == "":
		return shortcut
	case shortcut == "":
		return label
	default:
		return fmt.Sprintf("%s (%s)", label, shortcut)
	}
}

func defaultCloseTab(title string) string { return "Close " + title }

func defaultResizePane(label string) string { return "Resize " + label }

func defaultMovedItemAnnouncement(label string, position, total int) string {
	if label == "" {
		return fmt.Sprintf("Moved to position %d of %d", position, total)
	}
	return fmt.Sprintf("Moved %s to position %d of %d", label, position, total)
}

func defaultColorFormat(format string) string { return "Color format: " + format }

func defaultColorSaturationBrightness(saturationPercent, brightnessPercent int, hex string) string {
	return fmt.Sprintf("Saturation %d%%, Brightness %d%%, %s", saturationPercent, brightnessPercent, hex)
}

func defaultDegrees(degrees int) string { return strconv.Itoa(degrees) + "°" }

func defaultMoreCount(remaining int) string { return "+" + strconv.Itoa(remaining) }

func defaultSelectSummary(preview string, remaining int) string {
	if remaining <= 0 {
		return preview
	}
	if preview == "" {
		return "+" + strconv.Itoa(remaining)
	}
	return fmt.Sprintf("%s (+%d)", preview, remaining)
}

func defaultRemoveItem(label string) string {
	if label == "" {
		return "Remove"
	}
	return "Remove " + label
}

func defaultResizeColumn(title string) string { return "Resize " + title }

func defaultSortPriority(directionLabel string, priority int) string {
	if priority <= 0 {
		return directionLabel
	}
	if directionLabel == "" {
		return strconv.Itoa(priority)
	}
	return fmt.Sprintf("%s (%d)", directionLabel, priority)
}

func defaultDragItemsCount(count int) string {
	if count == 1 {
		return "1 item"
	}
	return strconv.Itoa(count) + " items"
}

func fillString(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// DefaultStrings returns a fresh copy of the default English widget Strings
// configuration with all formatter function fields set to nil. It is intended
// only as a configuration template passed to NewStrings; do not invoke its nil
// function fields directly.
func DefaultStrings() Strings {
	d := defaultStringSet
	return Strings{
		Loading: d.loading,

		Undo:      d.undo,
		Redo:      d.redo,
		Cut:       d.cut,
		Copy:      d.copy,
		Paste:     d.paste,
		SelectAll: d.selectAll,

		ClearSearch:  d.clearSearch,
		DismissToast: d.dismissToast,
		Clear:        d.clear,
		Suggestions:  d.suggestions,
		ShowPassword: d.showPassword,
		HidePassword: d.hidePassword,
		Increment:    d.increment,
		Decrement:    d.decrement,

		Close:       d.close,
		Done:        d.done,
		OK:          d.ok,
		Cancel:      d.cancel,
		MoreOptions: d.moreOptions,
		AllTabs:     d.allTabs,
		MoreTabs:    d.moreTabs,

		ColorPicker:          d.colorPicker,
		ChooseColor:          d.chooseColor,
		ClearColor:           d.clearColor,
		ColorNone:            d.colorNone,
		ColorArea:            d.colorArea,
		ColorRestorePrevious: d.colorRestorePrevious,
		ColorHex:             d.colorHex,
		ColorSwatches:        d.colorSwatches,
		ColorRed:             d.colorRed,
		ColorGreen:           d.colorGreen,
		ColorBlue:            d.colorBlue,
		ColorHue:             d.colorHue,
		ColorSaturation:      d.colorSaturation,
		ColorLightness:       d.colorLightness,
		ColorBrightness:      d.colorBrightness,
		ColorAlpha:           d.colorAlpha,

		SearchPlaceholder: d.searchPlaceholder,
		NoMatches:         d.noMatches,
		PinToStart:        d.pinToStart,
		PinToEnd:          d.pinToEnd,
		Unpin:             d.unpin,
		MoveLeft:          d.moveLeft,
		MoveRight:         d.moveRight,
		ResetColumns:      d.resetColumns,
		SortAscending:     d.sortAscending,
		SortDescending:    d.sortDescending,
	}
}

// NewStrings freezes cfg into an immutable StringSet handle. Empty string fields
// and nil function fields fall back to the built-in English defaults.
//
// StringSets containing custom formatter functions should be constructed outside
// render callbacks and reused across frames to preserve environment stability.
func NewStrings(cfg Strings) StringSet {
	d := defaultStringSet
	data := *d

	data.loading = fillString(cfg.Loading, d.loading)

	data.undo = fillString(cfg.Undo, d.undo)
	data.redo = fillString(cfg.Redo, d.redo)
	data.cut = fillString(cfg.Cut, d.cut)
	data.copy = fillString(cfg.Copy, d.copy)
	data.paste = fillString(cfg.Paste, d.paste)
	data.selectAll = fillString(cfg.SelectAll, d.selectAll)

	data.clearSearch = fillString(cfg.ClearSearch, d.clearSearch)
	data.dismissToast = fillString(cfg.DismissToast, d.dismissToast)
	data.clear = fillString(cfg.Clear, d.clear)
	data.suggestions = fillString(cfg.Suggestions, d.suggestions)
	data.showPassword = fillString(cfg.ShowPassword, d.showPassword)
	data.hidePassword = fillString(cfg.HidePassword, d.hidePassword)
	data.increment = fillString(cfg.Increment, d.increment)
	data.decrement = fillString(cfg.Decrement, d.decrement)

	data.close = fillString(cfg.Close, d.close)
	data.done = fillString(cfg.Done, d.done)
	data.ok = fillString(cfg.OK, d.ok)
	data.cancel = fillString(cfg.Cancel, d.cancel)
	data.moreOptions = fillString(cfg.MoreOptions, d.moreOptions)
	data.allTabs = fillString(cfg.AllTabs, d.allTabs)
	data.moreTabs = fillString(cfg.MoreTabs, d.moreTabs)

	data.colorPicker = fillString(cfg.ColorPicker, d.colorPicker)
	data.chooseColor = fillString(cfg.ChooseColor, d.chooseColor)
	data.clearColor = fillString(cfg.ClearColor, d.clearColor)
	data.colorNone = fillString(cfg.ColorNone, d.colorNone)
	data.colorArea = fillString(cfg.ColorArea, d.colorArea)
	data.colorRestorePrevious = fillString(cfg.ColorRestorePrevious, d.colorRestorePrevious)
	data.colorHex = fillString(cfg.ColorHex, d.colorHex)
	data.colorSwatches = fillString(cfg.ColorSwatches, d.colorSwatches)
	data.colorRed = fillString(cfg.ColorRed, d.colorRed)
	data.colorGreen = fillString(cfg.ColorGreen, d.colorGreen)
	data.colorBlue = fillString(cfg.ColorBlue, d.colorBlue)
	data.colorHue = fillString(cfg.ColorHue, d.colorHue)
	data.colorSaturation = fillString(cfg.ColorSaturation, d.colorSaturation)
	data.colorLightness = fillString(cfg.ColorLightness, d.colorLightness)
	data.colorBrightness = fillString(cfg.ColorBrightness, d.colorBrightness)
	data.colorAlpha = fillString(cfg.ColorAlpha, d.colorAlpha)

	data.searchPlaceholder = fillString(cfg.SearchPlaceholder, d.searchPlaceholder)
	data.noMatches = fillString(cfg.NoMatches, d.noMatches)
	data.pinToStart = fillString(cfg.PinToStart, d.pinToStart)
	data.pinToEnd = fillString(cfg.PinToEnd, d.pinToEnd)
	data.unpin = fillString(cfg.Unpin, d.unpin)
	data.moveLeft = fillString(cfg.MoveLeft, d.moveLeft)
	data.moveRight = fillString(cfg.MoveRight, d.moveRight)
	data.resetColumns = fillString(cfg.ResetColumns, d.resetColumns)
	data.sortAscending = fillString(cfg.SortAscending, d.sortAscending)
	data.sortDescending = fillString(cfg.SortDescending, d.sortDescending)

	if cfg.CountOverflow != nil {
		data.countOverflow = cfg.CountOverflow
		data.customFuncs |= customFuncCountOverflow
	}
	if cfg.RangeSliderStart != nil {
		data.rangeSliderStart = cfg.RangeSliderStart
		data.customFuncs |= customFuncRangeSliderStart
	}
	if cfg.RangeSliderEnd != nil {
		data.rangeSliderEnd = cfg.RangeSliderEnd
		data.customFuncs |= customFuncRangeSliderEnd
	}
	if cfg.TooltipShortcut != nil {
		data.tooltipShortcut = cfg.TooltipShortcut
		data.customFuncs |= customFuncTooltipShortcut
	}
	if cfg.CloseTab != nil {
		data.closeTab = cfg.CloseTab
		data.customFuncs |= customFuncCloseTab
	}
	if cfg.ResizePane != nil {
		data.resizePane = cfg.ResizePane
		data.customFuncs |= customFuncResizePane
	}
	if cfg.MovedItemAnnouncement != nil {
		data.movedItemAnnouncement = cfg.MovedItemAnnouncement
		data.customFuncs |= customFuncMovedItemAnnouncement
	}
	if cfg.ColorFormat != nil {
		data.colorFormat = cfg.ColorFormat
		data.customFuncs |= customFuncColorFormat
	}
	if cfg.ColorSaturationBrightness != nil {
		data.colorSaturationBrightness = cfg.ColorSaturationBrightness
		data.customFuncs |= customFuncColorSaturationBrightness
	}
	if cfg.Degrees != nil {
		data.degrees = cfg.Degrees
		data.customFuncs |= customFuncDegrees
	}
	if cfg.MoreCount != nil {
		data.moreCount = cfg.MoreCount
		data.customFuncs |= customFuncMoreCount
	}
	if cfg.SelectSummary != nil {
		data.selectSummary = cfg.SelectSummary
		data.customFuncs |= customFuncSelectSummary
	}
	if cfg.RemoveItem != nil {
		data.removeItem = cfg.RemoveItem
		data.customFuncs |= customFuncRemoveItem
	}
	if cfg.ResizeColumn != nil {
		data.resizeColumn = cfg.ResizeColumn
		data.customFuncs |= customFuncResizeColumn
	}
	if cfg.SortPriority != nil {
		data.sortPriority = cfg.SortPriority
		data.customFuncs |= customFuncSortPriority
	}
	if cfg.DragItemsCount != nil {
		data.dragItemsCount = cfg.DragItemsCount
		data.customFuncs |= customFuncDragItemsCount
	}

	if data.customFuncs == 0 && stringFieldsEqual(&data, d) {
		return StringSet{data: d}
	}
	return StringSet{data: &data}
}

func stringFieldsEqual(a, b *stringSetData) bool {
	return a.loading == b.loading &&
		a.undo == b.undo &&
		a.redo == b.redo &&
		a.cut == b.cut &&
		a.copy == b.copy &&
		a.paste == b.paste &&
		a.selectAll == b.selectAll &&
		a.clearSearch == b.clearSearch &&
		a.dismissToast == b.dismissToast &&
		a.clear == b.clear &&
		a.suggestions == b.suggestions &&
		a.showPassword == b.showPassword &&
		a.hidePassword == b.hidePassword &&
		a.increment == b.increment &&
		a.decrement == b.decrement &&
		a.close == b.close &&
		a.done == b.done &&
		a.ok == b.ok &&
		a.cancel == b.cancel &&
		a.moreOptions == b.moreOptions &&
		a.allTabs == b.allTabs &&
		a.moreTabs == b.moreTabs &&
		a.colorPicker == b.colorPicker &&
		a.chooseColor == b.chooseColor &&
		a.clearColor == b.clearColor &&
		a.colorNone == b.colorNone &&
		a.colorArea == b.colorArea &&
		a.colorRestorePrevious == b.colorRestorePrevious &&
		a.colorHex == b.colorHex &&
		a.colorSwatches == b.colorSwatches &&
		a.colorRed == b.colorRed &&
		a.colorGreen == b.colorGreen &&
		a.colorBlue == b.colorBlue &&
		a.colorHue == b.colorHue &&
		a.colorSaturation == b.colorSaturation &&
		a.colorLightness == b.colorLightness &&
		a.colorBrightness == b.colorBrightness &&
		a.colorAlpha == b.colorAlpha &&
		a.searchPlaceholder == b.searchPlaceholder &&
		a.noMatches == b.noMatches &&
		a.pinToStart == b.pinToStart &&
		a.pinToEnd == b.pinToEnd &&
		a.unpin == b.unpin &&
		a.moveLeft == b.moveLeft &&
		a.moveRight == b.moveRight &&
		a.resetColumns == b.resetColumns &&
		a.sortAscending == b.sortAscending &&
		a.sortDescending == b.sortDescending
}

func stringSetEqual(a, b StringSet) bool {
	ad, bd := a.data, b.data
	if ad == nil {
		ad = defaultStringSet
	}
	if bd == nil {
		bd = defaultStringSet
	}
	if ad == bd {
		return true
	}
	if ad.customFuncs == 0 && bd.customFuncs == 0 {
		return stringFieldsEqual(ad, bd)
	}
	return false
}

// WithStrings overrides the active widget StringSet for descendants of child
// without creating a RenderNode.
func WithStrings(s StringSet, child core.Element) core.Element {
	resolved, ok := core.SingleSlot(child)
	if !ok {
		return resolved
	}
	return core.WithEnvironment(stringsEnvKey, s, resolved)
}

func readStrings(cx *core.Cx) *stringSetData {
	s := core.ReadEnvironment(cx, stringsEnvKey)
	if s.data == nil {
		return defaultStringSet
	}
	return s.data
}

func formatBadgeOverflow(s *stringSetData, limit int) string {
	if s != nil && s.countOverflow != nil {
		if out := s.countOverflow(limit); out != "" {
			return out
		}
	}
	return fmt.Sprintf("%d+", limit)
}
