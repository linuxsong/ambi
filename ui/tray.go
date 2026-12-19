package ui

import (
	"errors"
	"fmt"
	"image"
	"slices"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// ErrTrayUnsupported is returned by NewTray on platforms without trays.
var ErrTrayUnsupported = fmt.Errorf("ui: trays are not supported on this platform: %w", ErrUnsupported)

// TrayOptions describe a status item (tray icon): in the macOS menu bar,
// the Windows notification area, or a Linux StatusNotifierItem shown by
// KDE, GNOME with the AppIndicator extension and most other desktops (see
// App.TrayAvailable).
type TrayOptions struct {
	// Icon is required. macOS draws it 18 pt high, so give at least 36 px;
	// Windows scales it into a square of the small icon size (16 px at
	// 100 % scaling, 32 px at 200 %).
	Icon image.Image
	// Template marks a template image (black and alpha), which macOS tints
	// to the menu bar and Windows to the taskbar (white on a dark one).
	Template bool
	Title    string // macOS: text beside the icon; Linux: the item's title (default: the program name)
	Tooltip  string // Windows shows at most 127 UTF-16 code units
	// Menu is the tray menu. Items dispatch their Action to the
	// application-level handlers (App.On), not to a window. Title, Keys,
	// Action, Separator, Disabled, Items (submenus nested up to 8 levels),
	// ID, MenuCheckboxItem, MenuRadioGroup (with Action) and MenuSection
	// (mapped as a disabled heading item in native tray menus) are used;
	// OnSelect, Role, Subtitle, Icon and Destructive are not used. Keys displays a shortcut hint on leaf items and populates
	// native tray menu shortcut attributes (macOS key equivalents, Windows
	// shortcut labels, Linux dbusmenu shortcut); it does not register an
	// application-wide or global key binding and does not intercept keys
	// while the tray menu is closed. When a tray menu is open, native
	// menu key handling applies (on macOS, pressing the matching chord
	// while the tray menu is open activates that item even if another app
	// is frontmost). Separators and parent items with submenus ignore
	// Keys; an invalid Keys on a leaf item rejects the menu. Submenu item
	// IDs are "<item>/<subitem>" and radio group choices are
	// "<group>/<item>" (default IDs "item<N>"). The menu is the only
	// interaction every tray host offers: give it an item for whatever
	// OnActivate does.
	Menu []MenuItem
	// OnActivate runs on the primary click, best effort: some Linux tray
	// hosts only open the menu. Without it, a primary click toggles Panel if
	// set or opens Menu otherwise.
	OnActivate func()
	// Panel optionally attaches a popup panel toggled by primary clicks when
	// OnActivate is nil.
	Panel *TrayPanelOptions
}

// Tray is a status item added by App.NewTray. Its methods must be called
// on the UI thread.
type Tray struct {
	app          *App
	id           string
	plat         platform.Tray // nil when headless
	opts         TrayOptions
	menuRevision uint64
	platMenu     []platform.MenuItem    // expanded platform menu snapshot
	calls        map[string]ActionCall  // actions by platform item ID
	actions      map[string]*actionMeta // unique action descriptors exported by this tray
	panel        *trayPanel
	activeAnchor *platform.TrayAnchor
	closed       bool
}

// NewTray adds a status item. It fails when opts are invalid (no Icon, an
// item or radio group with OnSelect, invalid checkbox/radio group options,
// invalid Keys on a leaf item, duplicate item IDs; also reported to
// OnError), on platforms without trays (ErrTrayUnsupported) and on Linux without a
// D-Bus session bus. On Linux it succeeds without a tray host and shows
// the item once one appears: check TrayAvailable before relying on it,
// for example before hiding the last window. On Windows it succeeds
// without a taskbar and adds the icon when Explorer starts.
func (a *App) NewTray(opts TrayOptions) (*Tray, error) {
	if a.closingOrFatal() {
		err := errors.New("ui: NewTray: application is quitting")
		a.reportError(err)
		return nil, err
	}
	if opts.Icon == nil {
		err := errors.New("ui: NewTray: no Icon")
		a.reportError(err)
		return nil, err
	}
	t := &Tray{app: a}
	acts := map[string]*actionMeta{}
	menu, calls, err := a.trayMenuFiltered(opts.Menu, "", t, acts)
	if err != nil {
		err = fmt.Errorf("ui: NewTray: %w", err)
		a.reportError(err)
		return nil, err
	}
	var panelOpts *TrayPanelOptions
	if opts.Panel != nil {
		normalized, err := normalizeTrayPanelOptions(*opts.Panel)
		if err != nil {
			err = fmt.Errorf("ui: NewTray: %w", err)
			a.reportError(err)
			return nil, err
		}
		panelOpts = &normalized
	}
	a.nextTray++
	id := fmt.Sprintf("tray%d", a.nextTray)
	savedOpts := opts
	savedOpts.Panel = panelOpts
	t.id, t.opts, t.platMenu, t.calls = id, savedOpts, menu, calls
	if panelOpts != nil {
		t.panel = &trayPanel{
			tray: t,
			id:   id + "/panel",
			opts: *panelOpts,
		}
	}
	if a.plat != nil {
		ts, ok := a.plat.(platform.TraySupport)
		if !ok {
			return nil, ErrTrayUnsupported
		}
		pt, err := ts.NewTray(t.spec(menu), (*trayEvents)(t))
		if err != nil {
			return nil, fmt.Errorf("ui: NewTray: %w", err)
		}
		t.plat = pt
	}
	a.trays = append(a.trays, t)
	a.syncTrayActions(t, acts)
	return t, nil
}

// TrayAvailable reports whether a tray host shows status items now: always
// on macOS and Windows; on Linux when a StatusNotifierWatcher with a host runs (GNOME
// needs the AppIndicator extension). An application that hides its last
// window into the tray should hide it only then, and minimize or close it
// otherwise, or the user cannot get it back.
func (a *App) TrayAvailable() bool {
	if a.plat == nil {
		return !a.trayUnavailable
	}
	ts, ok := a.plat.(platform.TraySupport)
	return ok && ts.TrayAvailable()
}

// OnTrayAvailableChange sets the function run when TrayAvailable changes
// (a tray host started or stopped).
func (a *App) OnTrayAvailableChange(fn func(available bool)) {
	a.onTrayAvailable = fn
	if ts, ok := a.plat.(platform.TraySupport); ok {
		ts.TrayAvailable() // Linux: start watching for tray hosts
	}
}

func (a *App) trayAvailableChanged(available bool) {
	if a.onTrayAvailable != nil {
		a.onTrayAvailable(available)
		a.invalidateRoots()
	}
}

// SetIcon replaces the icon (see TrayOptions.Icon and Template).
func (t *Tray) SetIcon(img image.Image, template bool) {
	if img == nil {
		t.app.reportError(errors.New("ui: Tray.SetIcon: no image"))
		return
	}
	t.opts.Icon, t.opts.Template = img, template
	t.update()
}

// SetTitle replaces the title (see TrayOptions.Title).
func (t *Tray) SetTitle(title string) {
	t.opts.Title = title
	t.update()
}

// SetTooltip replaces the tooltip.
func (t *Tray) SetTooltip(tip string) {
	t.opts.Tooltip = tip
	t.update()
}

// SetMenu replaces the menu (see TrayOptions.Menu), for example to update
// a check item or radio group's selection. Invalid items leave the menu
// unchanged: the error is returned and also reported to OnError.
func (t *Tray) SetMenu(items []MenuItem) error {
	if t.closed {
		return nil
	}
	acts := map[string]*actionMeta{}
	menu, calls, err := t.app.trayMenuFiltered(items, "", t, acts)
	if err != nil {
		err = fmt.Errorf("ui: Tray.SetMenu: %w", err)
		t.app.reportError(err)
		return err
	}
	t.opts.Menu, t.platMenu, t.calls = items, menu, calls
	t.app.syncTrayActions(t, acts)
	t.update()
	return nil
}

// Close removes the status item. It is safe to call more than once.
func (t *Tray) Close() {
	if t == nil {
		return
	}
	if !t.app.checkCanMutateLifecycle("Tray.Close") {
		return
	}
	t.closeInternal()
}

func (t *Tray) closeInternal() {
	if t == nil || t.closed {
		return
	}
	t.closed = true
	t.app.trays = slices.DeleteFunc(t.app.trays, func(o *Tray) bool { return o == t })
	t.app.syncTrayActions(t, nil)
	old := t.panel
	t.panel = nil
	t.opts.Panel = nil
	if old != nil {
		old.destroy()
	}
	if t.plat != nil {
		t.plat.Close()
	}
}

func (t *Tray) update() {
	if t.closed || t.plat == nil {
		return
	}
	t.plat.Update(t.spec(t.platMenu))
}

func (t *Tray) spec(menu []platform.MenuItem) platform.TraySpec {
	return platform.TraySpec{Icon: t.opts.Icon, Template: t.opts.Template, Title: t.opts.Title,
		Tooltip: t.opts.Tooltip, Menu: menu, Activate: t.opts.OnActivate != nil || t.panel != nil}
}

// trayMenu converts tray menu items for the platform: item IDs become
// paths ("<item>/<subitem>" or "<group>/<item>") and the actions are returned
// by path. Any construction error rejects the menu.
func (a *App) trayMenu(items []MenuItem, prefix string) ([]platform.MenuItem, map[string]ActionCall, error) {
	return a.trayMenuFiltered(items, prefix, nil, map[string]*actionMeta{})
}

// Native menus can outlive a rebuild, even if only the action changed.
// Give every successful installation its own namespace for callbacks.
func trayMenuPrefix(revision uint64) string {
	return strconv.FormatUint(revision, 10) + "/"
}

type trayMenuBuilder struct {
	app     *App
	tray    *Tray
	prefix  string
	actions map[string]*actionMeta
	seen    map[string]bool
	calls   map[string]ActionCall
}

func (a *App) trayMenuFiltered(items []MenuItem, prefix string, t *Tray, seenMeta map[string]*actionMeta) ([]platform.MenuItem, map[string]ActionCall, error) {
	b := trayMenuBuilder{app: a, tray: t, actions: seenMeta, seen: map[string]bool{}, calls: map[string]ActionCall{}}
	if t != nil {
		b.prefix = trayMenuPrefix(t.menuRevision + 1)
	}
	menu, err := b.level(items, prefix, false, 0)
	if err != nil {
		return nil, nil, err
	}
	if t != nil {
		t.menuRevision++
	}
	return menu, b.calls, nil
}

func (b *trayMenuBuilder) level(items []MenuItem, prefix string, disabled bool, depth int) ([]platform.MenuItem, error) {
	var expandErr error
	expanded := expandMenuItems(items, prefix, menuExpandTray, false, func(err error) {
		if expandErr == nil {
			expandErr = err
		}
	})
	if expandErr != nil {
		return nil, expandErr
	}
	out := make([]platform.MenuItem, len(expanded))
	for i, it := range expanded {
		id := joinID(prefix, menuItemID(expanded, i))
		if b.seen[id] {
			return nil, fmt.Errorf("duplicate menu item ID %q", id)
		}
		b.seen[id] = true
		if it.OnSelect != nil {
			return nil, fmt.Errorf("menu item %q: OnSelect is not supported in tray menus (use Action with App.On)", id)
		}
		entry := platform.MenuItem{
			ID:        b.prefix + id,
			Title:     it.Title,
			Kind:      it.platformKind(),
			Separator: it.Separator,
			Disabled:  disabled || it.Disabled || it.section,
			Checked:   it.checked,
		}
		if it.Separator || it.section {
			out[i] = entry
			continue
		}
		if it.Items != nil {
			if depth+1 >= maxMenuDepth {
				return nil, fmt.Errorf("menu item %q: submenu nesting exceeds maximum depth of %d", id, maxMenuDepth)
			}
			out[i] = entry
			sub, err := b.level(it.Items, id, entry.Disabled, depth+1)
			if err != nil {
				return nil, err
			}
			out[i].Items = sub
			if len(sub) == 0 {
				out[i].Disabled = true
			}
			continue
		}
		if !it.Separator && it.Keys != "" {
			k, err := parseKeystroke(it.Keys)
			if err != nil {
				return nil, fmt.Errorf("menu item %q: %w", id, err)
			}
			entry.Key = k.String()
			entry.KeyLabel = b.app.KeystrokeLabel(k)
		}
		out[i] = entry
		if it.Action != nil && !it.Separator && !entry.Disabled {
			if err := b.app.checkScopedAction(actionMetaOfCall(it.Action), b.tray, b.actions); err != nil {
				return nil, err
			}
			b.calls[entry.ID] = it.Action
		}
	}
	return out, nil
}

// trayEvents adapts a Tray to platform.TrayHandler and optional anchor/menu hooks.
type trayEvents Tray

func (h *trayEvents) Activated() {
	h.ActivatedAt(platform.TrayAnchor{})
}

func (h *trayEvents) ActivatedAt(anchor platform.TrayAnchor) {
	t := (*Tray)(h)
	if t.app != nil {
		defer t.app.leaveUIThread(t.app.enterUIThread())
	}
	if t.closed {
		return
	}
	if appModal := t.app.activeAppModal(); appModal != nil {
		if t.PanelOpen() {
			t.ClosePanel()
		}
		if top := t.app.topmostModalTarget(appModal); top != nil && !top.closed && !top.hidden && top.handle != nil {
			top.handle.Activate()
		}
		return
	}
	var anchorPtr *platform.TrayAnchor
	if !anchor.Rect.Empty() || anchor.HasPoint || anchor.Gap > 0 || anchor.FallbackEdge != 0 {
		ac := anchor
		anchorPtr = &ac
	}
	prev := t.activeAnchor
	t.activeAnchor = anchorPtr
	defer func() { t.activeAnchor = prev }()

	if t.opts.OnActivate != nil {
		t.opts.OnActivate()
		t.app.invalidateRoots()
		return
	}
	if t.panel != nil {
		t.togglePanelAt(anchorPtr)
	}
}

func (h *trayEvents) MenuOpening() {
	t := (*Tray)(h)
	if t.app != nil {
		defer t.app.leaveUIThread(t.app.enterUIThread())
	}
	if t.closed || !t.PanelOpen() {
		return
	}
	t.ClosePanel()
}

// MenuSelected dispatches the item's action to the application-level
// handlers, with the active window's context (none while no window is
// open).
func (h *trayEvents) MenuSelected(id string) {
	t := (*Tray)(h)
	if t.app != nil {
		defer t.app.leaveUIThread(t.app.enterUIThread())
	}
	it, ok := findTrayItem(t.platMenu, id)
	if t.closed || !ok || it.Separator || it.Disabled || it.Items != nil {
		return
	}
	if t.PanelOpen() {
		t.ClosePanel()
	}
	if appModal := t.app.activeAppModal(); appModal != nil {
		if top := t.app.topmostModalTarget(appModal); top != nil && !top.closed && !top.hidden && top.handle != nil {
			top.handle.Activate()
		}
		return
	}
	// Closing the panel may have closed the tray or replaced the menu.
	call := t.calls[id]
	if t.closed || call == nil {
		return
	}
	rt := t.app.dispatchWindow()
	if rt == nil {
		if t.app.isAppDispatchBlocked() {
			return
		}
		rt = t.app.appContext()
	}
	t.app.reportError(rt.dispatch(nil, call))
}

// TrayState is a snapshot of a tray for tests (Headless.Trays).
type TrayState struct {
	Icon        image.Image
	Template    bool
	Title       string
	Tooltip     string
	Menu        []MenuItem
	HasActivate bool // OnActivate is set
	HasPanel    bool // Panel is configured
	PanelOpen   bool // Panel is currently open
}

// Trays returns the open trays, in creation order.
func (h *Headless) Trays() []TrayState {
	var out []TrayState
	h.do(func() {
		for _, t := range h.app.trays {
			o := t.opts
			out = append(out, TrayState{Icon: o.Icon, Template: o.Template, Title: o.Title, Tooltip: o.Tooltip,
				Menu: slices.Clone(o.Menu), HasActivate: o.OnActivate != nil, HasPanel: t.panel != nil, PanelOpen: t.PanelOpen()})
		}
	})
	return out
}

// ActivateTray clicks tray i (in Trays order) as the primary click would.
func (h *Headless) ActivateTray(i int) error {
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		if t.opts.OnActivate == nil && t.panel == nil {
			err = errors.New("ui: ActivateTray: the tray has no OnActivate or Panel (its primary click opens the menu)")
			return
		}
		(*trayEvents)(t).Activated()
	})
	return err
}

// SelectTrayItem chooses the item with the given ID path (see
// TrayOptions.Menu) from the menu of tray i, as a click on it would.
// Separators, disabled items and submenus cannot be chosen.
func (h *Headless) SelectTrayItem(i int, id string) error {
	var err error
	h.do(func() {
		var t *Tray
		if t, err = h.tray(i); err != nil {
			return
		}
		it, ok := findTrayItem(t.platMenu, trayMenuPrefix(t.menuRevision)+id)
		switch {
		case !ok:
			err = fmt.Errorf("ui: SelectTrayItem: no menu item %q", id)
		case it.Separator || it.Disabled || it.Items != nil:
			err = fmt.Errorf("ui: SelectTrayItem: menu item %q cannot be chosen", id)
		default:
			(*trayEvents)(t).MenuSelected(it.ID)
		}
	})
	return err
}

// SetTrayAvailable simulates a tray host appearing or going away
// (TrayAvailable, OnTrayAvailableChange).
func (h *Headless) SetTrayAvailable(available bool) {
	h.do(func() {
		if h.app.trayUnavailable == !available {
			return
		}
		h.app.trayUnavailable = !available
		h.app.trayAvailableChanged(available)
	})
}

func (h *Headless) tray(i int) (*Tray, error) {
	if i < 0 || i >= len(h.app.trays) {
		return nil, fmt.Errorf("ui: no tray %d (%d open)", i, len(h.app.trays))
	}
	return h.app.trays[i], nil
}

func findTrayItem(items []platform.MenuItem, path string) (platform.MenuItem, bool) {
	for _, it := range items {
		if it.ID == path {
			return it, true
		}
		if len(it.Items) > 0 && strings.HasPrefix(path, it.ID+"/") {
			if found, ok := findTrayItem(it.Items, path); ok {
				return found, true
			}
		}
	}
	return platform.MenuItem{}, false
}
