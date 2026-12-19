package ui

import (
	"maps"
	"runtime"
	"slices"
	"strconv"
)

const (
	defaultNavStackMaxCachedPages = 16
	defaultNavStackSlideWidth     = float32(320)
	minNavStackSlideWidth         = float32(48)
	navStackHeaderMinHeight       = float32(44)
	navStackBackMaxWidth          = float32(160)
)

// NavigationRetention selects how NavigationStack keeps inactive ancestor pages.
type NavigationRetention uint8

const (
	// NavigationRetentionKeepStack keeps inactive ancestor pages mounted with
	// Hidden(true) up to MaxCachedPages, preserving scroll offsets, text field
	// edit/undo state, and child view caches until popped or evicted.
	NavigationRetentionKeepStack NavigationRetention = iota
	// NavigationRetentionUnmount unmounts inactive pages immediately, keeping
	// only a lightweight snapshot of focus and primary scroll offset for
	// restoration when returning.
	NavigationRetentionUnmount
)

// NavigationHeaderMode controls visibility of the built-in NavigationStack header.
type NavigationHeaderMode uint8

const (
	// NavigationHeaderAuto shows the built-in header when the active page
	// provides a Title or HeaderActions.
	NavigationHeaderAuto NavigationHeaderMode = iota
	// NavigationHeaderAlways always renders the built-in header bar.
	NavigationHeaderAlways
	// NavigationHeaderNever suppresses the built-in header bar.
	NavigationHeaderNever
)

// NavigationPage describes a single rendered route inside a NavigationStack.
type NavigationPage struct {
	// Title is shown in the built-in navigation header (RoleHeading) and cached
	// as the back-button hint for the following page.
	Title string
	// Content is the page body element rendered inside the page's isolated ID
	// scope (<stackID>/p<entryID>).
	Content Element
	// HeaderActions is an optional trailing element placed in the built-in header.
	HeaderActions Element
	// CanPop controls whether built-in back UI and shortcuts may pop this page.
	// A nil pointer defaults to true.
	CanPop *bool
	// KeepAlive overrides the stack's Retention policy for this page while it
	// is an inactive ancestor. A nil pointer inherits the stack's Retention policy.
	KeepAlive *bool
}

// NavigationStackElement renders a drill-down navigation stack backed by a
// NavigationHistory[T], providing per-entry isolated ID scopes, ancestor page
// retention, focus saving and restoration, directional slide transitions,
// keyboard navigation, and an optional header bar. Create it with NavigationStack.
type NavigationStackElement[T any] struct {
	base
	history            *NavigationHistory[T]
	render             func(cx *Cx, route T) NavigationPage
	retention          NavigationRetention
	maxCachedPages     int
	hasMaxCachedPages  bool
	headerMode         NavigationHeaderMode
	animateTransitions bool
	popOnEscape        bool
	onNavigate         func(cx *Cx, route T)
	onSystemBack       func(cx *Cx) bool
}

func (*NavigationStackElement[T]) isElement() {}

// NavigationStack returns a drill-down stack container bound to history.
// Each history entry receives a stable isolated ID scope <id>/p<entryID>, so
// pushing equal route values multiple times never collides on descendant IDs.
//
// When the built-in header is shown, it has ID <id>/header, its back button
// has ID <id>/header/back, its heading has ID <id>/header/title, and optional
// HeaderActions are placed under <id>/header/actions.
//
// NavigationStack subscribes automatically to history.CurrentSource(), so
// mutations on history refresh the stack even inside an Observed view without
// manual Cx.Notify calls.
func NavigationStack[T any](id string, history *NavigationHistory[T], render func(cx *Cx, route T) NavigationPage) *NavigationStackElement[T] {
	e := &NavigationStackElement[T]{
		history:            history,
		render:             render,
		animateTransitions: true,
	}
	e.id = id
	return e
}

// Retention selects how inactive ancestor pages are kept (default
// NavigationRetentionKeepStack). Individual pages can override this policy
// with NavigationPage.KeepAlive.
func (e *NavigationStackElement[T]) Retention(policy NavigationRetention) *NavigationStackElement[T] {
	e.retention = policy
	return e
}

// MaxCachedPages caps how many inactive ancestor pages stay mounted under
// NavigationRetentionKeepStack (default 16). Ancestors nearest to the active
// entry are kept first; older ancestors beyond the cap are unmounted. Values
// <= 0 keep no inactive ancestors mounted.
func (e *NavigationStackElement[T]) MaxCachedPages(n int) *NavigationStackElement[T] {
	if n < 0 {
		n = 0
	}
	e.maxCachedPages, e.hasMaxCachedPages = n, true
	return e
}

// HeaderMode controls whether the built-in navigation header is rendered
// (default NavigationHeaderAuto).
func (e *NavigationStackElement[T]) HeaderMode(mode NavigationHeaderMode) *NavigationStackElement[T] {
	e.headerMode = mode
	return e
}

// AnimateTransitions enables or disables directional enter/exit page
// transitions (default true). System reduced-motion preferences are still
// honored automatically when enabled.
func (e *NavigationStackElement[T]) AnimateTransitions(animate bool) *NavigationStackElement[T] {
	e.animateTransitions = animate
	return e
}

// PopOnEscape controls whether pressing Escape pops the active page when focus
// is inside the stack and no inner input or popup handles the key (default false).
func (e *NavigationStackElement[T]) PopOnEscape(pop bool) *NavigationStackElement[T] {
	e.popOnEscape = pop
	return e
}

// OnNavigate registers a callback invoked after a frame commits with a new
// active history entry. It is not called on the stack's initial mount.
func (e *NavigationStackElement[T]) OnNavigate(fn func(cx *Cx, route T)) *NavigationStackElement[T] {
	e.onNavigate = fn
	return e
}

// OnSystemBack registers a hook invoked before any back request (built-in
// header back button, back keyboard shortcut, Escape when PopOnEscape is true,
// or future platform back gestures). Return true to consume the request and
// prevent the default Pop.
func (e *NavigationStackElement[T]) OnSystemBack(fn func(cx *Cx) bool) *NavigationStackElement[T] {
	e.onSystemBack = fn
	return e
}

type navStackLowerable interface {
	Element
	buildNavigationStack(b *builder, parent *node, owner View, scope string, ts textStyle, disabled bool) *node
}

type navPageSnapshot struct {
	title                string
	focusID              string
	focusVisible         bool
	scrollID             string
	scroll               Point
	hasScroll            bool
	keepAlive            bool
	hasKeepAliveOverride bool
}

type navStackState struct {
	initialized  bool
	lastNavByKey bool
	lastRev      uint64
	lastEntryID  uint64
	lastDir      navTransitionDir
	lastWidth    float32
	pages        map[uint64]navPageSnapshot
}

func cloneNavStackState(src *navStackState) *navStackState {
	if src == nil {
		return nil
	}
	cp := *src
	cp.pages = maps.Clone(src.pages)
	return &cp
}

type exitMotionOverride struct {
	motion   Motion
	tm       timing
	suppress bool
}

type navStackCommit struct {
	id                    string
	activeEntryID         uint64
	activePageID          string
	activeTitle           string
	activeKeepAlive       bool
	activeHasKeepOverride bool
	rev                   uint64
	dir                   navTransitionDir
	enterDir              navTransitionDir
	liveEntryIDs          []uint64
	rootNode              *node
	onNavigate            func(*Cx)
	owner                 View
	layoutDir             LayoutDirection
	th                    *Theme
}

type navStackFrame struct {
	stacks        []navStackCommit
	exitOverrides map[string]exitMotionOverride
}

func (f *frame) ensureNavStacks() *navStackFrame {
	if f.navStacks == nil {
		f.navStacks = &navStackFrame{}
	}
	return f.navStacks
}

func (f *frame) setExitMotionOverride(anchorID string, ov exitMotionOverride) {
	nf := f.ensureNavStacks()
	if nf.exitOverrides == nil {
		nf.exitOverrides = make(map[string]exitMotionOverride)
	}
	nf.exitOverrides[anchorID] = ov
}

func (f *frame) exitMotionOverride(anchorID string) (exitMotionOverride, bool) {
	if f == nil || f.navStacks == nil || len(f.navStacks.exitOverrides) == 0 {
		return exitMotionOverride{}, false
	}
	ov, ok := f.navStacks.exitOverrides[anchorID]
	return ov, ok
}

type navKeyAction uint8

const (
	navKeyNone navKeyAction = iota
	navKeyBack
	navKeyForward
	navKeyEscape
)

func classifyNavStackKey(ev KeyEvent, goos string, rtl, popOnEscape bool) navKeyAction {
	if ev.Mods == 0 && ev.Key == KeyEscape && popOnEscape {
		return navKeyEscape
	}
	if goos == "darwin" {
		return classifyMacNavStackKey(ev, rtl)
	}
	return classifyDesktopNavStackKey(ev, rtl)
}

func classifyMacNavStackKey(ev KeyEvent, rtl bool) navKeyAction {
	if ev.Mods != ModCmd {
		return navKeyNone
	}
	backKey, fwdKey := KeyName("["), KeyName("]")
	if rtl {
		backKey, fwdKey = fwdKey, backKey
	}
	switch ev.Key {
	case backKey:
		return navKeyBack
	case fwdKey:
		return navKeyForward
	}
	return navKeyNone
}

func classifyDesktopNavStackKey(ev KeyEvent, rtl bool) navKeyAction {
	if ev.Mods != ModAlt {
		return navKeyNone
	}
	backKey, fwdKey := KeyLeft, KeyRight
	if rtl {
		backKey, fwdKey = fwdKey, backKey
	}
	switch ev.Key {
	case backKey:
		return navKeyBack
	case fwdKey:
		return navKeyForward
	}
	return navKeyNone
}

func navPageSegment(entryID uint64) string {
	return "p" + strconv.FormatUint(entryID, 10)
}

func pageCanPop(p NavigationPage) bool {
	return p.CanPop == nil || *p.CanPop
}

func resolveNavMotionDirs(ns *navStackState, curID uint64, histDir navTransitionDir) (transDir, enterDir navTransitionDir) {
	if !ns.initialized || ns.lastEntryID == 0 {
		return navDirNone, navDirReplace
	}
	if ns.lastEntryID == curID {
		if ns.lastDir == navDirNone {
			return navDirNone, navDirReplace
		}
		return navDirNone, ns.lastDir
	}
	if histDir == navDirNone {
		return navDirReplace, navDirReplace
	}
	return histDir, histDir
}

func (e *NavigationStackElement[T]) effectiveMaxCachedPages() int {
	if e.hasMaxCachedPages {
		return e.maxCachedPages
	}
	return defaultNavStackMaxCachedPages
}

func (e *NavigationStackElement[T]) shouldKeepAncestor(ns *navStackState, entryID uint64) bool {
	snap, visited := ns.pages[entryID]
	if !visited {
		return false
	}
	if snap.hasKeepAliveOverride {
		return snap.keepAlive
	}
	return e.retention == NavigationRetentionKeepStack
}

type navAncestorPlan struct {
	index   int
	entryID uint64
}

func (e *NavigationStackElement[T]) selectKeptAncestors(ns *navStackState, curIdx int) []navAncestorPlan {
	limit := e.effectiveMaxCachedPages()
	if limit <= 0 || curIdx <= 0 {
		return nil
	}
	kept := make([]navAncestorPlan, 0, min(curIdx, limit))
	for i := curIdx - 1; i >= 0 && len(kept) < limit; i-- {
		id, ok := e.history.EntryID(i)
		if !ok || !e.shouldKeepAncestor(ns, id) {
			continue
		}
		kept = append(kept, navAncestorPlan{index: i, entryID: id})
	}
	slices.Reverse(kept)
	return kept
}

func (e *NavigationStackElement[T]) showHeader(page NavigationPage) bool {
	switch e.headerMode {
	case NavigationHeaderAlways:
		return true
	case NavigationHeaderNever:
		return false
	default:
		return page.Title != "" || page.HeaderActions != nil
	}
}

type navMotionPlan struct {
	hasEnter  bool
	enter     Motion
	enterTime Timing
	hasExit   bool
	exit      Motion
	exitTime  Timing
	hasOv     bool
	exitOv    exitMotionOverride
}

func planNavStackMotion(animate bool, transDir, enterDir navTransitionDir, rtl bool, width float32, th *Theme) navMotionPlan {
	if !animate {
		return navMotionPlan{
			hasOv:  true,
			exitOv: exitMotionOverride{suppress: true},
		}
	}
	dx := width
	if dx <= 0 {
		dx = defaultNavStackSlideWidth
	}
	dx = max(dx, minNavStackSlideWidth)
	sign := float32(1)
	if rtl {
		sign = -1
	}
	fastExit := Timing{Duration: th.durationFast(), Easing: th.EasingExit}
	medEnter := Timing{Duration: th.durationMedium(), Easing: th.EasingEnter}
	medExit := Timing{Duration: th.durationMedium(), Easing: th.EasingExit}
	fastEnter := Timing{Duration: th.durationFast(), Easing: th.EasingEnter}

	plan := navMotionPlan{
		hasEnter:  true,
		enter:     Fade,
		enterTime: fastEnter,
		hasExit:   true,
		exit:      Motion{Opacity: 0, X: -sign * dx / 3},
		exitTime:  medExit,
	}
	switch enterDir {
	case navDirPush:
		plan.enter = Motion{Opacity: 1, X: sign * dx}
		plan.enterTime = medEnter
	case navDirPop:
		plan.enter = Motion{Opacity: 0.7, X: -sign * dx / 3}
		plan.enterTime = medEnter
	case navDirNone, navDirReplace:
		plan.enter = Fade
		plan.enterTime = fastEnter
	}
	switch transDir {
	case navDirNone:
	case navDirPush:
		plan.hasOv = true
		plan.exitOv = exitMotionOverride{
			motion: Motion{Opacity: 0, X: -sign * dx / 3},
			tm:     medExit.resolve(th),
		}
	case navDirPop:
		plan.hasOv = true
		plan.exitOv = exitMotionOverride{
			motion: Motion{Opacity: 0, X: sign * dx},
			tm:     fastExit.resolve(th),
		}
	case navDirReplace:
		plan.hasOv = true
		plan.exitOv = exitMotionOverride{
			motion: Fade,
			tm:     fastExit.resolve(th),
		}
	}
	return plan
}

func sanitizeNavigationPage(p NavigationPage) NavigationPage {
	if isNilElement(p.Content) {
		p.Content = nil
	}
	if isNilElement(p.HeaderActions) {
		p.HeaderActions = nil
	}
	return p
}

func (e *NavigationStackElement[T]) renderPage(b *builder, owner View, pageFullID string, resolvedDir LayoutDirection, route T) NavigationPage {
	pageCx := &Cx{
		w:         b.w,
		view:      owner,
		scope:     pageFullID,
		scoped:    true,
		trackDeps: true,
		direction: resolvedDir,
		th:        b.th,
	}
	b.rowValueContext(pageCx)
	page := verifyValue(b.w, "NavigationStack page:"+pageFullID, func() NavigationPage {
		return e.render(pageCx, route)
	})
	return sanitizeNavigationPage(page)
}

func (e *NavigationStackElement[T]) buildNavigationStack(b *builder, parent *node, owner View, scope string, ts textStyle, disabled bool) *node {
	full := joinID(scope, e.id)
	if !e.validateDeclaration(b, full) {
		return nil
	}
	b.noViewReuse()
	prevDyn := b.setDynamicLower(true)
	defer b.setDynamicLower(prevDyn)
	prevFixedTS := b.fixedTextScale
	b.fixedTextScale = ts.fixedTextScale
	defer func() { b.fixedTextScale = prevFixedTS }()

	resolvedDir := ts.layoutDirection
	if e.style.set[0]&sLayoutDirection != 0 {
		resolvedDir = e.style.layoutDirection.resolve(ts.layoutDirection)
	}
	rtl := resolvedDir == LayoutDirectionRightToLeft

	// Subscribe to history.CurrentSource() so history mutations refresh the
	// stack automatically, including inside Observed views.
	subCx := &Cx{w: b.w, view: owner, scope: full, scoped: true, trackDeps: true, direction: resolvedDir, th: b.th}
	b.rowValueContext(subCx)
	curRoute := e.history.CurrentSource().Get(subCx)

	es := b.state(full)
	ns, _ := es.comp.(*navStackState)
	if ns == nil {
		ns = &navStackState{pages: make(map[uint64]navPageSnapshot)}
		es.comp = ns
	}

	curIdx := e.history.Index()
	curID := e.history.CurrentID()
	transDir, enterDir := resolveNavMotionDirs(ns, curID, e.history.lastDir)
	activeSeg := navPageSegment(curID)
	activeFullID := joinID(full, activeSeg)

	restoreUnmountedScroll(b, ns, curID, activeFullID)

	activePage := e.renderPage(b, owner, activeFullID, resolvedDir, curRoute)
	activeCanPop := pageCanPop(activePage)
	keptAncestors := e.selectKeptAncestors(ns, curIdx)

	slideWidth := ns.lastWidth
	if slideWidth <= 0 && b.w.width > 0 {
		slideWidth = min(b.w.width, defaultNavStackSlideWidth)
	}
	motionPlan := planNavStackMotion(e.animateTransitions, transDir, enterDir, rtl, slideWidth, b.th)
	if motionPlan.hasOv {
		b.f.setExitMotionOverride(full, motionPlan.exitOv)
	}

	tryBack := e.makeBackHandler(activeCanPop)
	tryForward := e.makeForwardHandler()

	rootDiv := &DivElement{
		base:     e.base,
		defaults: (&Style{}).Column().OverflowHidden().MinWidth(0).MinHeight(0),
	}
	// Pointer back/forward buttons will hook into tryBack/tryForward once
	// platform pointer-button support lands.
	rootDiv.onKeyDown = func(cx *Cx, ev KeyEvent) bool {
		if handleNavStackKey(cx, ev, rtl, e.popOnEscape, tryBack, tryForward) {
			ns.lastNavByKey = true
			return true
		}
		return false
	}

	if e.showHeader(activePage) {
		prevTitle := prevNavPageTitle(ns, e.history, curIdx)
		hdr := buildNavStackHeader(b.th, b.appStrings(), activePage, e.history.CanGoBack() && activeCanPop, prevTitle, tryBack)
		rootDiv.Child(hdr)
	}

	viewport := Div().Column().Grow(1).Shrink(1).MinHeight(0).MinWidth(0).OverflowHidden()
	for _, anc := range keptAncestors {
		route, ok := e.history.At(anc.index)
		if !ok {
			continue
		}
		ancSeg := navPageSegment(anc.entryID)
		ancFullID := joinID(full, ancSeg)
		ancPage := e.renderPage(b, owner, ancFullID, resolvedDir, route)
		ancDiv := Div().ID(ancSeg).Column().Grow(1).Shrink(1).MinHeight(0).MinWidth(0).Hidden(true)
		if e.animateTransitions {
			// Keep the enter marker so sampleMotion resets a.enter.init while
			// hidden and replays the return slide when popped back.
			ancDiv.Enter(Fade)
		}
		ancDiv.Child(ancPage.Content)
		viewport.Child(ancDiv)
	}

	activeDiv := Div().ID(activeSeg).Column().Grow(1).Shrink(1).MinHeight(0).MinWidth(0)
	if motionPlan.hasEnter {
		activeDiv.Enter(motionPlan.enter).EnterTiming(motionPlan.enterTime)
	}
	if motionPlan.hasExit {
		activeDiv.Exit(motionPlan.exit).ExitTiming(motionPlan.exitTime)
	}
	activeDiv.Child(activePage.Content)
	viewport.Child(activeDiv)
	rootDiv.Child(viewport)

	n := b.buildDiv(rootDiv, parent, owner, scope, ts, disabled)
	if n == nil {
		return nil
	}
	if activeNode := b.ids[activeFullID]; activeNode != nil && !subtreeHasFocusable(activeNode) {
		activeNode.focusable = true
	}

	commit := navStackCommit{
		id:                    full,
		activeEntryID:         curID,
		activePageID:          activeFullID,
		activeTitle:           activePage.Title,
		activeHasKeepOverride: activePage.KeepAlive != nil,
		rev:                   e.history.rev,
		dir:                   transDir,
		enterDir:              enterDir,
		liveEntryIDs:          collectLiveEntryIDs(e.history),
		rootNode:              n,
		owner:                 owner,
		layoutDir:             resolvedDir,
		th:                    b.th,
	}
	if activePage.KeepAlive != nil {
		commit.activeKeepAlive = *activePage.KeepAlive
	}
	if ns.initialized && ns.lastEntryID != 0 && ns.lastEntryID != curID && e.onNavigate != nil {
		onNav, route := e.onNavigate, curRoute
		commit.onNavigate = func(cx *Cx) { onNav(cx, route) }
	}
	nf := b.f.ensureNavStacks()
	nf.stacks = append(nf.stacks, commit)
	return n
}

func (e *NavigationStackElement[T]) validateDeclaration(b *builder, full string) bool {
	if e.id == "" {
		b.errorf("NavigationStack %q needs an ID", full)
		return false
	}
	if e.history == nil {
		b.errorf("NavigationStack %q needs a non-nil NavigationHistory", full)
		return false
	}
	if e.render == nil {
		b.errorf("NavigationStack %q needs a render function", full)
		return false
	}
	return true
}

func (e *NavigationStackElement[T]) makeBackHandler(activeCanPop bool) func(cx *Cx) bool {
	history := e.history
	onSystemBack := e.onSystemBack
	return func(cx *Cx) bool {
		if onSystemBack != nil && onSystemBack(cx) {
			return true
		}
		if !activeCanPop || !history.CanGoBack() {
			return false
		}
		return history.Pop()
	}
}

func (e *NavigationStackElement[T]) makeForwardHandler() func(cx *Cx) bool {
	history := e.history
	return func(_ *Cx) bool {
		if !history.CanGoForward() {
			return false
		}
		return history.Forward()
	}
}

func handleNavStackKey(cx *Cx, ev KeyEvent, rtl, popOnEscape bool, tryBack, tryForward func(*Cx) bool) bool {
	switch classifyNavStackKey(ev, runtime.GOOS, rtl, popOnEscape) {
	case navKeyBack, navKeyEscape:
		return tryBack(cx)
	case navKeyForward:
		return tryForward(cx)
	default:
		return false
	}
}

func prevNavPageTitle[T any](ns *navStackState, history *NavigationHistory[T], curIdx int) string {
	if curIdx <= 0 || ns == nil {
		return ""
	}
	prevID, ok := history.EntryID(curIdx - 1)
	if !ok {
		return ""
	}
	return ns.pages[prevID].title
}

func buildNavStackHeader(th *Theme, strs *Strings, page NavigationPage, showBack bool, prevTitle string, tryBack func(*Cx) bool) *DivElement {
	// Safe-area top inset padding will plug in here once window safe-area insets land.
	hdr := Div().ID("header").Row().AlignItems(Center).Gap(8).
		PaddingX(12).PaddingY(8).MinHeight(navStackHeaderMinHeight).
		BorderBottomWidth(1).BorderColor(th.Border).Background(th.Surface).Shrink(0)
	if showBack {
		backLabel := strs.Back
		visibleLabel := backLabel
		if prevTitle != "" {
			visibleLabel = prevTitle
		}
		backBtn := Div().ID("back").Role(RoleButton).Label(backLabel).
			Focusable().Row().AlignItems(Center).Gap(4).
			PaddingX(8).PaddingY(4).Radius(th.RadiusSmall).Shrink(0).
			Cursor(CursorPointer).
			HoverStyle(func(s *Style) { s.Background(th.SurfaceHover) }).
			ActiveStyle(func(s *Style) { s.Background(th.SurfaceActive) }).
			OnClick(func(cx *Cx) { tryBack(cx) }).
			Child(
				Icon(IconArrowBackward).FontSize(14).TextColor(th.Text),
				Text(visibleLabel).TextColor(th.Text).MaxWidth(navStackBackMaxWidth).OverflowHidden(),
			)
		hdr.Child(backBtn)
	}
	if page.Title != "" {
		titleNode := Div().ID("title").Role(RoleHeading).HeadingLevel(2).Label(page.Title).
			Grow(1).Shrink(1).MinWidth(0).
			Child(Text(page.Title).TextRole(TextRoleTitle))
		hdr.Child(titleNode)
	} else if page.HeaderActions != nil {
		hdr.Child(Spacer().ID("spacer"))
	}
	if page.HeaderActions != nil {
		hdr.Child(Div().ID("actions").Row().AlignItems(Center).Gap(4).Shrink(0).Child(page.HeaderActions))
	}
	return hdr
}

func collectLiveEntryIDs[T any](h *NavigationHistory[T]) []uint64 {
	n := h.Len()
	ids := make([]uint64, n)
	for i := range n {
		id, _ := h.EntryID(i)
		ids[i] = id
	}
	return ids
}

func restoreUnmountedScroll(b *builder, ns *navStackState, entryID uint64, pageFullID string) {
	if b.w.presented == nil || b.w.presented.byID.get(pageFullID) != nil {
		return
	}
	snap, ok := ns.pages[entryID]
	if !ok || !snap.hasScroll || snap.scrollID == "" || b.w.states[snap.scrollID] != nil {
		return
	}
	scrollSt := b.w.state(snap.scrollID)
	scrollSt.setScroll(snap.scroll)
}

func isValidNavFocusTarget(f *frame, n *node) bool {
	return n != nil && n.takesFocus() && !n.isHidden() && !f.blocked(n)
}

func subtreeHasFocusable(n *node) bool {
	if n == nil || n.isHidden() {
		return false
	}
	for _, c := range n.children {
		if c.takesFocus() && !c.isHidden() {
			return true
		}
		if subtreeHasFocusable(c) {
			return true
		}
	}
	return false
}

func findFirstNavFocusable(f *frame, root *node) *node {
	if root == nil || root.isHidden() {
		return nil
	}
	for _, c := range root.children {
		if isValidNavFocusTarget(f, c) {
			return c
		}
		if hit := findFirstNavFocusable(f, c); hit != nil {
			return hit
		}
	}
	if isValidNavFocusTarget(f, root) {
		return root
	}
	return nil
}

func findPrimaryScroller(root *node) *node {
	if root == nil {
		return nil
	}
	if root.scrollable && root.id != "" {
		return root
	}
	for _, c := range root.children {
		if hit := findPrimaryScroller(c); hit != nil {
			return hit
		}
	}
	return nil
}

func containsEntryID(ids []uint64, target uint64) bool {
	return slices.Contains(ids, target)
}

func pruneNavStackPages(pages map[uint64]navPageSnapshot, liveIDs []uint64) {
	if len(pages) == 0 {
		return
	}
	if len(liveIDs) <= defaultNavStackMaxCachedPages {
		for id := range pages {
			if !containsEntryID(liveIDs, id) {
				delete(pages, id)
			}
		}
		return
	}
	liveSet := make(map[uint64]struct{}, len(liveIDs))
	for _, id := range liveIDs {
		liveSet[id] = struct{}{}
	}
	for id := range pages {
		if _, ok := liveSet[id]; !ok {
			delete(pages, id)
		}
	}
}

func (f *frame) navStackCommits() []navStackCommit {
	if f == nil || f.navStacks == nil {
		return nil
	}
	return f.navStacks.stacks
}

// snapshotNavStacksBeforeLiveness captures leaving-page focus and unmounted
// scroll offsets before commitLiveness prunes unmounted element states, then
// updates per-stack committed metadata and prunes popped entry snapshots.
func (w *windowRuntime) snapshotNavStacksBeforeLiveness(prev, f *frame, startFocus focusState) {
	stacks := f.navStackCommits()
	for i := range stacks {
		w.commitNavStackState(prev, f, &stacks[i], startFocus)
	}
}

func (w *windowRuntime) commitNavStackState(prev, f *frame, sc *navStackCommit, startFocus focusState) {
	es := w.states[sc.id]
	if es == nil {
		return
	}
	ns, _ := es.comp.(*navStackState)
	if ns == nil {
		return
	}
	if ns.pages == nil {
		ns.pages = make(map[uint64]navPageSnapshot)
	}

	if ns.initialized && ns.lastEntryID != 0 && ns.lastEntryID != sc.activeEntryID {
		w.snapshotLeavingNavPage(prev, f, ns, sc, startFocus)
	}
	w.snapshotEvictedNavAncestors(prev, f, ns, sc)

	activeSnap := ns.pages[sc.activeEntryID]
	activeSnap.title = sc.activeTitle
	activeSnap.hasKeepAliveOverride = sc.activeHasKeepOverride
	activeSnap.keepAlive = sc.activeKeepAlive
	if prev != nil && prev.byID.get(sc.activePageID) == nil {
		activeSnap.hasScroll = false
	}
	ns.pages[sc.activeEntryID] = activeSnap

	pruneNavStackPages(ns.pages, sc.liveEntryIDs)

	if sc.rootNode != nil && sc.rootNode.bounds.Width > 0 {
		ns.lastWidth = sc.rootNode.bounds.Width
	}
	if sc.onNavigate != nil {
		w.postCommit = append(w.postCommit, postCommitEvent{
			kind:     postCommitNavNavigate,
			id:       sc.id,
			owner:    sc.owner,
			dir:      sc.layoutDir,
			th:       sc.th,
			onSimple: sc.onNavigate,
		})
	}
}

func (w *windowRuntime) snapshotLeavingNavPage(prev, f *frame, ns *navStackState, sc *navStackCommit, startFocus focusState) {
	prevID := ns.lastEntryID
	if !containsEntryID(sc.liveEntryIDs, prevID) {
		return
	}
	prevPageID := joinID(sc.id, navPageSegment(prevID))
	snap := ns.pages[prevID]
	if startFocus.focus != "" && onOrIn(startFocus.focus, prevPageID) {
		snap.focusID = startFocus.focus
		snap.focusVisible = startFocus.visible
	}
	if f.byID.get(prevPageID) == nil && prev != nil {
		w.captureNavPageScroll(prev.byID.get(prevPageID), &snap)
	}
	ns.pages[prevID] = snap
}

func (w *windowRuntime) snapshotEvictedNavAncestors(prev, f *frame, ns *navStackState, sc *navStackCommit) {
	if prev == nil {
		return
	}
	for _, entryID := range sc.liveEntryIDs {
		if entryID == sc.activeEntryID || entryID == ns.lastEntryID {
			continue
		}
		pageID := joinID(sc.id, navPageSegment(entryID))
		if f.byID.get(pageID) != nil {
			continue
		}
		prevNode := prev.byID.get(pageID)
		if prevNode == nil {
			continue
		}
		snap := ns.pages[entryID]
		w.captureNavPageScroll(prevNode, &snap)
		ns.pages[entryID] = snap
	}
}

func (w *windowRuntime) captureNavPageScroll(pageNode *node, snap *navPageSnapshot) {
	scroller := findPrimaryScroller(pageNode)
	if scroller == nil {
		return
	}
	scrollSt := w.states[scroller.id]
	if scrollSt == nil {
		return
	}
	snap.scrollID = scroller.id
	snap.scroll = scrollSt.scroll
	snap.hasScroll = true
}

// commitNavStackFocus saves and restores or migrates focus across active page
// transitions inside each NavigationStack in f, and finalizes committed stack
// revision/entry tracking.
func (w *windowRuntime) commitNavStackFocus(f *frame, startFocus focusState) {
	stacks := f.navStackCommits()
	for i := range stacks {
		w.reconcileNavStackFocus(f, &stacks[i], startFocus)
	}
}

func (w *windowRuntime) reconcileNavStackFocus(f *frame, sc *navStackCommit, startFocus focusState) {
	es := w.states[sc.id]
	if es == nil {
		return
	}
	ns, _ := es.comp.(*navStackState)
	if ns == nil {
		return
	}
	changed := ns.initialized && ns.lastEntryID != 0 && ns.lastEntryID != sc.activeEntryID
	navByKey := ns.lastNavByKey
	defer func() {
		ns.initialized = true
		ns.lastNavByKey = false
		ns.lastRev = sc.rev
		ns.lastEntryID = sc.activeEntryID
		ns.lastDir = sc.enterDir
	}()
	if !changed {
		return
	}
	// Preserve explicit focus moves that already landed inside the active page,
	// or focus owned outside this stack.
	if w.focus != "" && onOrIn(w.focus, sc.activePageID) && isValidNavFocusTarget(f, f.byID.get(w.focus)) {
		return
	}
	if startFocus.focus == "" || !onOrIn(startFocus.focus, sc.id) {
		return
	}
	activePage := f.byID.get(sc.activePageID)
	if activePage == nil || f.blocked(activePage) {
		return
	}

	target, visible := pickNavStackFocusTarget(f, ns, sc, activePage, startFocus, navByKey)
	if target == nil {
		return
	}
	w.endHostComposition(w.focus)
	w.clearComposition()
	w.setFocusID(target.id)
	w.focusVisible = visible
	w.scrollIntoView(target)
	w.markDirty()
}

func pickNavStackFocusTarget(f *frame, ns *navStackState, sc *navStackCommit, activePage *node, startFocus focusState, navByKey bool) (*node, bool) {
	showRing := startFocus.visible || navByKey
	if snap, ok := ns.pages[sc.activeEntryID]; ok && snap.focusID != "" {
		if saved := f.byID.get(snap.focusID); isValidNavFocusTarget(f, saved) {
			return saved, snap.focusVisible || showRing
		}
	}
	if first := findFirstNavFocusable(f, activePage); first != nil {
		return first, showRing
	}
	if backBtn := f.byID.get(joinID(sc.id, "header/back")); isValidNavFocusTarget(f, backBtn) {
		return backBtn, showRing
	}
	return nil, false
}
