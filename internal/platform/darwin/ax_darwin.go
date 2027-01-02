//go:build darwin && !ios && arm64

package darwin

import (
	"math"
	"slices"
	"strconv"
	"sync"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/axplan"
)

// axState projects the semantic tree onto NSAccessibilityElement objects
// whose root is the content view. Main-thread only.
//
// A publish visits what changed (stage 4b). Consecutive trees share the nodes
// of unchanged subtrees (platform.Window.SetAccessibility), so a node
// published again under the same key and parent element keeps its element
// and its descendants' untouched, unless the geometry the frames were
// computed for changed or a native view starts or stops standing in for a
// node below it. Each element records its children, so a processed parent
// finds the keys it no longer lists: they are retired with their
// descendants, unless the same publish listed them under another parent (a
// moved node).
type axState struct {
	// active becomes true on the first external accessibility query for this
	// window and stays sticky until teardown; it never gates global
	// ScreenReaderActive or Announce behavior.
	active       bool
	activating   bool
	inQuery      bool
	publishing   bool
	updateNeeded bool
	posted       bool

	installed    bool
	disabled     bool              // creation-time snapshot of AMBI_A11Y=0
	nodes        map[axKey]*axInfo // key -> published element
	titleUIHosts map[axKey]struct{}
	// top and topNodes are the content view's children: the nodes and
	// what they were published as.
	top         []axKid
	topNodes    []*platform.AXNode
	label       string  // content view label
	appFocus    objc.ID // element we set as application focus
	focusKey    axKey   // effective focused element key (after ActiveDescendantID)
	rawFocusKey axKey   // semantic node key with Focused == true
	// standIns are the native views that stood in for nodes at the last
	// publish; placed maps the node IDs they stood in for to their parent
	// key.
	standIns   []axStandIn
	placed     map[string]axKey
	gen        uint64 // publishes
	nextElemID uint64 // monotonic element identity to prevent cross-publish ABA
	// contentH and frame are the content height and window frame the
	// elements' screen frames were computed for.
	contentH float64
	frame    nsRect
	listed   map[axKey]bool // scratch: keys a processed parent lists
	// root is the last published tree, republished when the text island
	// that stands in for one of its textfield nodes changes (the ui
	// publishes the tree before it declares the focused text field).
	root *platform.AXNode
}

type axInfo struct {
	el        objc.ID          // owned, +1
	elemID    uint64           // monotonic identity assigned on creation
	node      *platform.AXNode // published node
	parent    objc.ID          // AX parent element
	parentKey axKey            // zero under the content view
	kids      []axKid          // per child of node
	gen       uint64           // publish that last processed it

	role, subrole    string
	secure           bool // AXSecureTextField subrole
	title, desc      string
	value, valueText string
	help             string // Description
	placeholder      string
	orientation      int64
	sortDirection    int64
	modal, required  bool
	ranged           bool // a range control: the value is a number
	checked          int8
	selected         bool
	focused          bool
	focusActiveID    string
	classKind        axClassKind
	inRegistry       bool
	x, y, w, h       float32
	selectedKeys     []axKey
	collection       axCollection
	table            *axTableState
	tablePos         axplan.CellPos
	ext              axExtAttrs
	titleUI          axTitleUIState

	// dx, dy offset the node's space and kdx, kdy its children's into
	// window coordinates, which x and y are in: the sums of the ancestors'
	// shifts (ADR-096).
	// clip/kclip and ctx/kctx track active scroll clipping and enclosing
	// table/treegrid context (including context forwarded through retained
	// table wrappers) for incremental reuse.
	dx, dy, kdx, kdy float32
	clip, kclip      axClip
	ctx, kctx        axCollectionCtx
}

// axKey identifies a published node: its ID, unique in a tree (the ui
// rejects duplicates), or for a node without one its parent's key and its
// index. The two kinds never compare equal, whatever the IDs; the zero key
// is the content view's.
type axKey struct {
	id   string
	anon bool
}

func nodeKey(n *platform.AXNode, parent axKey, i int) axKey {
	if n.ID != "" {
		return axKey{id: n.ID}
	}
	// The separator records the kind of the parent key, so the string
	// identifies it.
	sep := "/#"
	if parent.anon {
		sep = "/~"
	}
	return axKey{id: parent.id + sep + strconv.Itoa(i), anon: true}
}

// axKid is what a child node was published as: the element of key, a native
// view standing in for the node with ID key, or nothing (el 0: a nil node or
// a duplicate key).
type axKid struct {
	key     axKey
	el      objc.ID
	standIn bool
}

// axStandIn is a native view standing in for the node with the ID id.
type axStandIn struct {
	id   string
	view objc.ID
}

// axActionTarget captures the immutable identity and capability fingerprint of
// a published element when an accessibility callback enqueues work.
type axActionTarget struct {
	key           axKey
	el            objc.ID
	elemID        uint64
	id            string
	role          string
	disabled      bool
	readOnly      bool
	busy          bool
	editable      bool
	secure        bool
	modal         bool
	multiline     bool
	highlightable bool
	actions       []string
}

// axRecord is what native AX callbacks may read. The registry is guarded
// by a mutex because assistive-technology requests are not guaranteed to
// arrive on the main thread; callbacks only enqueue work through Post.
type axRecord struct {
	win                  *window
	id                   string
	target               axActionTarget
	press, toggle, focus bool
	adjust               bool // increment and decrement
	highlightable        bool
	hasSelect            bool
	hasDeselect          bool
	hasSetValue          bool
	disabled, focused    bool
	selected             bool
	expanded             int8       // 0 none, 1 collapsed, 2 expanded
	text                 bool       // a text field element (axtext_darwin.go)
	editable             bool       // its value can be set (set_value)
	value                string     // its published value
	ext                  axExtAttrs // pure-Go ARIA and heading attributes
}

var axRegistry = struct {
	sync.Mutex
	m map[objc.ID]axRecord
}{m: map[objc.ID]axRecord{}}

// PublishesAccessibility reports whether the semantic tree is currently
// published. Both AccessKit and built-in NSAccessibility stay inactive until
// an accessibility client first queries the window view.
func (w *window) PublishesAccessibility() bool {
	assertMain("Window.PublishesAccessibility")
	if w.closed || w.ax.disabled {
		return false
	}
	if w.accessKit != nil {
		return w.accessKit.adapter.Publishes()
	}
	return w.ax.active
}

// SetAccessibility saves root (typically role "window") for the content view.
// Both backends publish lazily from a safe point after the frame handler.
func (w *window) SetAccessibility(root *platform.AXNode) {
	assertMain("Window.SetAccessibility")
	if w.closed || w.ax.disabled {
		return
	}
	if kit := w.accessKit; kit != nil {
		kit.root, kit.rootChanged = root, true
		w.scheduleAccessKitUpdate()
		return
	}
	w.ax.root = root
	w.ax.updateNeeded = true
	if w.ax.active {
		w.scheduleAXFlush()
	}
}

func (w *window) scheduleAXFlush() {
	ax := &w.ax
	if ax.disabled {
		return
	}
	ax.updateNeeded = true
	if !ax.active || ax.posted || ax.activating || ax.inQuery || w.inFrame || !w.live() || w.app == nil {
		return
	}
	ax.posted = true
	w.app.Post(w.flushAX)
}

func (w *window) flushAX() {
	ax := &w.ax
	ax.posted = false
	if !w.live() || ax.disabled || w.accessKit != nil || !ax.active || ax.publishing || w.inFrame || !ax.updateNeeded {
		return
	}
	ax.updateNeeded = false
	ax.publishing = true
	root := ax.root
	withPool(func() { w.publishAX(root) })
	ax.publishing = false
	if ax.updateNeeded && w.live() {
		w.scheduleAXFlush()
	}
}

func (w *window) ensureAXActive() {
	if !w.live() || w.ax.disabled || w.accessKit != nil {
		return
	}
	ax := &w.ax
	if ax.active {
		if !w.inFrame && !ax.publishing && !ax.activating && ax.updateNeeded {
			w.flushAX()
		}
		return
	}
	ax.active = true
	ax.activating = true
	w.notifyAXPublicationChanged()
	ax.activating = false
	if !w.live() || w.accessKit != nil || !ax.active {
		return
	}
	if !w.inFrame && ax.updateNeeded && !ax.publishing {
		w.flushAX()
	} else if ax.updateNeeded {
		w.scheduleAXFlush()
	}
}

func (w *window) notifyAXPublicationChanged() {
	notifier, ok := w.h.(interface{ AccessibilityPublicationChanged() })
	if !ok {
		return
	}
	notifier.AccessibilityPublicationChanged()
	w.tryDeliverSyncFrame(platform.FrameInfo{}, true)
}

func (w *window) beginAXQuery() bool {
	if w.ax.inQuery {
		return false
	}
	w.ax.inQuery = true
	return true
}

func (w *window) endAXQuery(owned bool) {
	if !owned {
		return
	}
	w.ax.inQuery = false
	if w.live() && w.ax.active && w.ax.updateNeeded && !w.ax.publishing && !w.ax.activating && !w.inFrame {
		w.scheduleAXFlush()
	}
}

func nativeAXViewWindow(self objc.ID) *window {
	w := viewWindow(self)
	if w == nil || !w.live() || w.ax.disabled || w.accessKit != nil {
		return nil
	}
	return w
}

func (w *window) nativeAXLive() bool {
	return w.live() && !w.ax.disabled && w.accessKit == nil
}

func axViewChildren(self objc.ID, cmd objc.SEL) objc.ID {
	w := nativeAXViewWindow(self)
	if w == nil {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if a := w.app; a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	owned := w.beginAXQuery()
	defer w.endAXQuery(owned)
	w.ensureAXActive()
	if !w.nativeAXLive() {
		return 0
	}
	return msgSuperRetID(&objcSuper{receiver: self, class: clsView}, cmd)
}

func axViewFocused(self objc.ID, cmd objc.SEL) objc.ID {
	w := nativeAXViewWindow(self)
	if w == nil {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if a := w.app; a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	owned := w.beginAXQuery()
	defer w.endAXQuery(owned)
	if !w.focusReported {
		return 0
	}
	if len(w.webHosts) != 0 {
		if host := w.webResponder(); host != nil && host.webAXVisible() {
			return host.view
		}
	}
	if !w.viewFocused() {
		return 0
	}
	w.ensureAXActive()
	if !w.nativeAXLive() {
		return 0
	}
	if el := w.axFocused(); el != 0 {
		return el
	}
	return msgSuperRetID(&objcSuper{receiver: self, class: clsView}, cmd)
}

func axViewHitTest(self objc.ID, cmd objc.SEL, screen nsPoint) objc.ID {
	w := nativeAXViewWindow(self)
	if w == nil {
		return 0
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if a := w.app; a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	owned := w.beginAXQuery()
	defer w.endAXQuery(owned)
	if hit := w.webAXHitTest(cmd, screen); hit != 0 {
		return hit
	}
	w.ensureAXActive()
	if !w.nativeAXLive() {
		return 0
	}
	return w.axHitTest(screen)
}

// axHitTest resolves a screen-space hit-test by reverse depth-first traversal
// of published children because NSAccessibilityElement does not recurse into
// descendants on its own.
func (w *window) axHitTest(screen nsPoint) objc.ID {
	if !w.ax.installed {
		return 0
	}
	winPt := msgPointToPt(w.nsWindow, sel("convertPointFromScreen:"), screen)
	viewPt := msgConvPoint(w.view, sel("convertPoint:fromView:"), winPt, 0)
	vb := msgRect(w.view, sel("bounds"))
	if viewPt.X < vb.Origin.X || viewPt.X >= vb.Origin.X+vb.Size.W ||
		viewPt.Y < vb.Origin.Y || viewPt.Y >= vb.Origin.Y+vb.Size.H {
		return 0
	}
	if hit := w.axHitTestKids(w.ax.top, viewPt); hit != 0 {
		return hit
	}
	return w.view
}

func (w *window) axHitTestKids(kids []axKid, viewPt nsPoint) objc.ID {
	for _, k := range slices.Backward(kids) {
		if k.el == 0 || k.standIn {
			continue
		}
		info := w.ax.nodes[k.key]
		if info == nil {
			continue
		}
		// Descend first so later/deeper descendants (e.g. popovers or
		// overlays drawn outside their parent's bounds) win hit-testing.
		if hit := w.axHitTestKids(info.kids, viewPt); hit != 0 {
			return hit
		}
		if info.w > 0 && info.h > 0 &&
			viewPt.X >= float64(info.x) && viewPt.X < float64(info.x+info.w) &&
			viewPt.Y >= float64(info.y) && viewPt.Y < float64(info.y+info.h) {
			return info.el
		}
	}
	return 0
}

type axNote struct {
	element objc.ID
	name    string
}

// axRemoval is a key a processed parent no longer lists.
type axRemoval struct{ key, parentKey axKey }

type axPublish struct {
	gen uint64
	// full processes every node: the screen frames are stale.
	full bool
	// dirty holds the keys to process although published unchanged: the
	// paths to the nodes whose stand-in changed.
	dirty      map[axKey]bool
	standIns   []axStandIn
	removed    []axRemoval
	retired    []objc.ID // deferred releases to prevent same-publish pointer reuse
	notes      []axNote
	changed    bool
	contentRev uint64 // bumped on node creation/rebuild, value change, or child-list change
	focused    objc.ID
	focusKey   axKey
	contentH   float64 // content view height for top-left -> window flips
}

func (pub *axPublish) drainRetired() {
	for _, el := range pub.retired {
		send(el, "release")
	}
	pub.retired = nil
}

func (w *window) publishAX(root *platform.AXNode) {
	if !w.live() || w.ax.disabled {
		return
	}
	ax := &w.ax
	if ax.nodes == nil {
		ax.nodes = map[axKey]*axInfo{}
	}
	ax.gen++
	pub := &axPublish{gen: ax.gen, contentH: msgRect(w.view, sel("bounds")).Size.H}
	defer pub.drainRetired()
	if !ax.installed {
		send(w.view, "setAccessibilityElement:", true)
		send(w.view, "setAccessibilityRole:", nsString("AXGroup"))
		send(w.view, "setAccessibilityLabel:", nsString(""))
		ax.installed = true
	}
	if frame := msgRect(w.nsWindow, sel("frame")); pub.contentH != ax.contentH || frame != ax.frame {
		// Not refreshed by refreshAXFrames: recompute every frame.
		pub.full = true
		ax.contentH, ax.frame = pub.contentH, frame
	}
	var top []*platform.AXNode
	label := ""
	if root != nil {
		if root.Role == "window" || root.Role == "" {
			top, label = root.Children, root.Label
		} else {
			top = []*platform.AXNode{root}
		}
	}
	if label != ax.label {
		send(w.view, "setAccessibilityLabel:", nsNullableString(label))
		ax.label = label
	}
	prevFocusKey := ax.focusKey
	prevFocusEl := w.axFocused()
	w.markStandIns(pub)
	kids, changed := w.axChildren(top, ax.topNodes, ax.top, axKey{}, w.view, 0, 0, axClip{}, axCtxNone, axplan.CellPos{}, true, pub)
	if changed {
		send(w.view, "setAccessibilityChildren:", axKidsArray(kids))
	}
	ax.top, ax.topNodes = kids, top
	for _, r := range pub.removed {
		w.retireAXTree(r.key, r.parentKey, pub)
	}
	w.resolveAXTitleUIElements(pub)
	effectiveEl := w.resolveAXFocus(pub, prevFocusKey, prevFocusEl)
	w.syncAXAppFocus(effectiveEl)
	if effectiveEl != 0 && effectiveEl != prevFocusEl {
		pub.notes = append(pub.notes, axNote{effectiveEl, "AXFocusedUIElementChanged"})
	}
	if pub.changed && w.live() {
		nsAccessibilityPostNotification(w.view, nsString("AXLayoutChanged"))
	}
	for _, n := range pub.notes {
		if !w.live() {
			return
		}
		nsAccessibilityPostNotification(n.element, nsString(n.name))
	}
}

// resolveAXFocus updates rawFocusKey, resolves any ActiveDescendantID target
// after tree walk and retire, and serves as the sole writer of AXFocused.
func (w *window) resolveAXFocus(pub *axPublish, prevFocusKey axKey, prevFocusEl objc.ID) objc.ID {
	ax := &w.ax
	if pub.focused == 0 && ax.rawFocusKey != (axKey{}) {
		if info := ax.nodes[ax.rawFocusKey]; info != nil && info.focused {
			pub.focused, pub.focusKey = info.el, ax.rawFocusKey
		}
	}
	ax.rawFocusKey = pub.focusKey
	effectiveKey, effectiveEl := pub.focusKey, pub.focused
	if effectiveKey != (axKey{}) {
		if owner := ax.nodes[effectiveKey]; owner != nil && owner.focusActiveID != "" {
			targetKey := axKey{id: owner.focusActiveID}
			if target := ax.nodes[targetKey]; target != nil && target.el != 0 {
				effectiveKey, effectiveEl = targetKey, target.el
			}
		}
	}
	ax.focusKey = effectiveKey
	if prevInfo := ax.nodes[prevFocusKey]; prevInfo != nil && prevInfo.el == prevFocusEl && prevInfo.el != effectiveEl {
		setAXElementFocused(prevInfo, false)
	}
	if curInfo := ax.nodes[effectiveKey]; curInfo != nil && curInfo.el != prevFocusEl {
		setAXElementFocused(curInfo, true)
	}
	return effectiveEl
}

// syncAXAppFocus publishes the application-level focused element without
// overriding focus in another window; nil restores AppKit's own resolution.
func (w *window) syncAXAppFocus(focused objc.ID) {
	app := w.app.nsApp
	if focused != 0 && sendBool(w.nsWindow, "isKeyWindow") {
		send(app, "setAccessibilityApplicationFocusedUIElement:", focused)
		w.ax.appFocus = focused
		return
	}
	if w.ax.appFocus != 0 {
		if send(app, "accessibilityApplicationFocusedUIElement") == w.ax.appFocus {
			send(app, "setAccessibilityApplicationFocusedUIElement:", objc.ID(0))
		}
		w.ax.appFocus = 0
	}
}

// axFocused returns the effective focused element (including ActiveDescendantID
// projection) published last, or 0 when none is (main thread).
func (w *window) axFocused() objc.ID {
	if w.ax.focusKey == (axKey{}) {
		return 0
	}
	if info := w.ax.nodes[w.ax.focusKey]; info != nil {
		return info.el
	}
	return 0
}

// markStandIns finds the native views standing in for nodes: interactive web
// views. The paths to the nodes whose stand-in changed since the last
// publish are marked dirty.
func (w *window) markStandIns(pub *axPublish) {
	ax := &w.ax
	for id, h := range w.webHosts {
		if h.webAXVisible() {
			pub.standIns = append(pub.standIns, axStandIn{id, h.view})
		}
	}
	for _, s := range pub.standIns {
		if !slices.Contains(ax.standIns, s) {
			w.markAX(s.id, pub)
		}
	}
	for _, s := range ax.standIns {
		if !slices.Contains(pub.standIns, s) {
			w.markAX(s.id, pub)
		}
	}
	ax.standIns = pub.standIns
}

// standIn returns the native view standing in for n, or 0.
func (pub *axPublish) standIn(n *platform.AXNode) objc.ID {
	if n.ID == "" {
		return 0
	}
	for _, s := range pub.standIns {
		if s.id == n.ID {
			return s.view
		}
	}
	return 0
}

// markAX marks dirty the node with the ID id, whether published as an element
// or stood in for, and its ancestors.
func (w *window) markAX(id string, pub *axPublish) {
	if p, ok := w.ax.placed[id]; ok {
		pub.mark(w, p)
	}
	pub.mark(w, axKey{id: id})
}

func (pub *axPublish) mark(w *window, key axKey) {
	for key != (axKey{}) && !pub.dirty[key] {
		info := w.ax.nodes[key]
		if info == nil {
			return
		}
		if pub.dirty == nil {
			pub.dirty = map[axKey]bool{}
		}
		pub.dirty[key] = true
		key = info.parentKey
	}
}

func clearPlacedStandIns(ax *axState, kids []axKid, parentKey axKey) {
	if len(ax.placed) == 0 {
		return
	}
	for _, k := range kids {
		if k.standIn && ax.placed[k.key.id] == parentKey {
			delete(ax.placed, k.key.id)
		}
	}
}

func recordPlacedStandIn(ax *axState, id string, parentKey axKey) {
	if ax.placed == nil {
		ax.placed = map[string]axKey{}
	}
	ax.placed[id] = parentKey
}

func (w *window) diffAXKids(out, prev []axKid, parentKey axKey, pub *axPublish) bool {
	if slices.Equal(out, prev) {
		return false
	}
	ax := &w.ax
	// Keys no longer listed here are retired after the walk, unless
	// listed under another parent by then.
	for _, k := range out {
		if k.el != 0 && !k.standIn {
			if ax.listed == nil {
				ax.listed = map[axKey]bool{}
			}
			ax.listed[k.key] = true
		}
	}
	for _, k := range prev {
		if k.el != 0 && !k.standIn && !ax.listed[k.key] {
			pub.removed = append(pub.removed, axRemoval{k.key, parentKey})
		}
	}
	clear(ax.listed)
	return true
}

// axChildren publishes nodes, the children of the node with the key
// parentKey and the element parent, offset by dx, dy into window
// coordinates. prev are the children it was published with and kids what
// they were published as; same tells parent is the element they were
// published under, at the same offset. It returns what nodes are published
// as, and whether that changed.
func (w *window) axChildren(nodes, prev []*platform.AXNode, kids []axKid, parentKey axKey, parent objc.ID, dx, dy float32, clip axClip, ctx axCollectionCtx, parentRowPos axplan.CellPos, same bool, pub *axPublish) ([]axKid, bool) {
	ax := &w.ax
	clearPlacedStandIns(ax, kids, parentKey)
	var out []axKid
	if len(nodes) > 0 {
		out = make([]axKid, len(nodes))
	}
	isTableRow := parentRowPos.HasRow
	colSeq := 0
	for i, n := range nodes {
		if n == nil {
			continue
		}
		var childPos axplan.CellPos
		if isTableRow {
			childPos = axplan.NextCellPos(parentRowPos, n, &colSeq, 1, 1, nil)
		}
		if same && !isTableRow && !pub.full && i < len(prev) && i < len(kids) && prev[i] == n && kids[i].el != 0 && !kids[i].standIn && !pub.dirty[kids[i].key] {
			out[i] = kids[i] // published unchanged at the same key
			continue
		}
		key := nodeKey(n, parentKey, i)
		if v := pub.standIn(n); v != 0 {
			out[i] = axKid{key: key, el: v, standIn: true}
			recordPlacedStandIn(ax, n.ID, parentKey)
			continue
		}
		if el := w.axElement(n, key, parentKey, parent, dx, dy, clip, ctx, childPos, nil, 0, pub); el != 0 {
			out[i] = axKid{key: key, el: el}
		}
	}
	return out, w.diffAXKids(out, kids, parentKey, pub)
}

// axKidsArray returns an autoreleased NSArray of the elements of kids.
func axKidsArray(kids []axKid) objc.ID {
	arr := send(class("NSMutableArray"), "array")
	for _, k := range kids {
		if k.el != 0 {
			send(arr, "addObject:", k.el)
		}
	}
	return arr
}

// axElement publishes n at key under parent, offset by dx, dy into window
// coordinates, and returns its element, or 0 for a key already published
// (a duplicate).
func (w *window) axElement(n *platform.AXNode, key, parentKey axKey, parent objc.ID, dx, dy float32, clip axClip, ctx axCollectionCtx, tablePos axplan.CellPos, tableCtx *axTableCtx, tableDepth int, pub *axPublish) objc.ID {
	ax := &w.ax
	kctx := nextAXCollectionCtx(n)
	if tableCtx != nil {
		kctx = tableCtx.ctx
	}
	info := ax.nodes[key]
	var prev axInfo
	if info != nil {
		if info.gen == pub.gen {
			return 0 // duplicate key: publish the first occurrence only
		}
		if tableCtx == nil && info.node == n && info.parent == parent && info.dx == dx && info.dy == dy &&
			info.clip == clip && info.ctx == ctx && info.kctx == kctx && info.tablePos == tablePos && !pub.full && !pub.dirty[key] {
			return info.el
		}
		prev = *info
	}
	existed := info != nil
	spec := resolveAXSpec(n, ctx)
	prevKidsNode := axElementChildren(prev.node)
	prevKids := prev.kids
	el := prev.el
	elemID := prev.elemID
	isTable := isDarwinTableContainer(n)
	if el != 0 && axNeedsRebuild(prev, spec, n.Secure, isTable, tablePos) {
		w.retireAX(key, pub)
		el, elemID, existed, info = 0, 0, false, nil
		prev = axInfo{}
	}
	if el == 0 {
		el = createAXElement(w, n, spec)
		ax.nextElemID++
		elemID = ax.nextElemID
		pub.changed = true
	}
	if info == nil {
		info = &axInfo{}
		ax.nodes[key] = info
	}
	bx, by, bw, bh := clipNodeBounds(n, dx, dy, clip)
	kdx, kdy, kclip := advanceTableSpace(n, dx, dy, clip)
	var ownTableCtx axTableCtx
	focused, focusActiveID := n.Focused, n.ActiveDescendantID
	if isTable {
		ownTableCtx = newAXTableCtx(n, kctx)
		focused, focusActiveID = ownTableCtx.plan.Focused, ownTableCtx.plan.FocusActiveID
	}
	inRegistry := syncAXRegistry(w, key, el, elemID, n, spec, existed, prev.inRegistry)
	var titleUI axTitleUIState
	if existed && prev.el == el {
		titleUI.el = prev.titleUI.el
		titleUI.appliedTitle = prev.titleUI.appliedTitle
		titleUI.appliedDesc = prev.titleUI.appliedDesc
	}
	titleUI.targetID = singleTitleUITargetID(n)
	titleUI.labelFromRelation = n.LabelFromRelation
	*info = axInfo{
		el: el, elemID: elemID, node: n, parent: parent, parentKey: parentKey, gen: pub.gen,
		role: spec.role, subrole: spec.subrole, secure: n.Secure,
		title: spec.title, desc: spec.desc, value: spec.value, valueText: spec.valueText,
		help: n.Description, placeholder: n.Placeholder,
		orientation: spec.orientation, sortDirection: spec.sortDirection,
		modal: n.Modal, required: n.Required, ranged: spec.ranged,
		checked: n.Checked, selected: n.Selected, focused: focused,
		focusActiveID: focusActiveID,
		classKind:     spec.classKind, inRegistry: inRegistry,
		x: bx, y: by, w: bw, h: bh,
		dx: dx, dy: dy, kdx: kdx, kdy: kdy,
		clip: clip, kclip: kclip, ctx: ctx, kctx: kctx,
		collection: spec.collection, tablePos: tablePos, ext: spec.ext,
		titleUI: titleUI,
	}
	manageTitleUI := info.titleUI.targetID != "" || info.titleUI.el != 0
	if manageTitleUI {
		if ax.titleUIHosts == nil {
			ax.titleUIHosts = make(map[axKey]struct{})
		}
		ax.titleUIHosts[key] = struct{}{}
	}
	syncAXElementAttrs(w, el, n, spec, ctx, prev, existed, info, pub.contentH, manageTitleUI)
	syncAXTablePosAttrs(el, n, ctx, tablePos, prev.tablePos, existed)
	valueChanged := existed && axSemanticValueChanged(prev, n, spec)
	if !existed || valueChanged {
		pub.contentRev++
	}
	revBefore := pub.contentRev
	var kids []axKid
	var changed bool
	var children []*platform.AXNode
	switch {
	case isTable:
		kids, changed = w.axTableChildren(n.Children, prevKids, key, el, kdx, kdy, kclip, &ownTableCtx, 0, pub)
	case tableCtx != nil:
		kids, changed = w.axTableChildren(n.Children, prevKids, key, el, kdx, kdy, kclip, tableCtx, tableDepth, pub)
	default:
		children = axElementChildren(n)
		// A scroll shift, viewport clip change, collection context change, or
		// table position change requires revisiting children even when pointers
		// are shared.
		same := existed && prev.kdx == kdx && prev.kdy == kdy && prev.kclip == kclip && prev.kctx == kctx && prev.tablePos == tablePos
		var parentRowPos axplan.CellPos
		if n.Role == "row" && ctx != axCtxNone {
			parentRowPos = tablePos
		}
		kids, changed = w.axChildren(children, prevKidsNode, prevKids, key, el, kdx, kdy, kclip, kctx, parentRowPos, same, pub)
	}
	if changed {
		pub.contentRev++
	}
	subtreeChanged := changed || pub.contentRev != revBefore
	info.kids = kids
	if changed || (!existed && len(kids) > 0) {
		send(el, "setAccessibilityChildren:", axKidsArray(kids))
	}
	switch {
	case isTable:
		info.table = w.syncAXTableAttrs(el, &ownTableCtx, prev.table, existed, pub)
	case tableCtx != nil:
		if len(prev.selectedKeys) > 0 {
			info.selectedKeys = syncAXSelectedChildren(el, n, nil, nil, prev.selectedKeys, existed, pub)
		}
	default:
		syncAXTabGroupTabs(el, n, children, kids, existed, changed)
		info.selectedKeys = syncAXSelectedChildren(el, n, children, kids, prev.selectedKeys, existed, pub)
	}
	collectAXNotes(pub, el, existed, prev, spec, valueChanged, subtreeChanged)
	if focused && pub.focused == 0 {
		pub.focused, pub.focusKey = el, key
	}
	return el
}

func clipNodeBounds(n *platform.AXNode, dx, dy float32, clip axClip) (x, y, w, h float32) {
	if !clip.active {
		return n.X + dx, n.Y + dy, n.W, n.H
	}
	cx, cy, cw, ch, visible := clip.clipRect(n.X, n.Y, n.W, n.H)
	if !visible {
		return 0, 0, 0, 0
	}
	return cx + dx, cy + dy, cw, ch
}

// retireAXTree retires the element of key with its descendants, unless a
// parent other than the one with the key parentKey lists it now.
func (w *window) retireAXTree(key, parentKey axKey, pub *axPublish) {
	info := w.ax.nodes[key]
	if info == nil || info.parentKey != parentKey {
		return
	}
	kids := info.kids
	w.retireAX(key, pub)
	pub.changed = true
	for _, k := range kids {
		switch {
		case k.standIn:
			if w.ax.placed[k.key.id] == key {
				delete(w.ax.placed, k.key.id)
			}
		case k.el != 0:
			w.retireAXTree(k.key, key, pub)
		}
	}
}

func (w *window) retireAX(key axKey, pub *axPublish) {
	info := w.ax.nodes[key]
	el := info.el
	if info.titleUI.el != 0 {
		send(el, "setAccessibilityTitleUIElement:", objc.ID(0))
		info.titleUI.el = 0
	}
	delete(w.ax.titleUIHosts, key)
	axRegistry.Lock()
	delete(axRegistry.m, el)
	axRegistry.Unlock()
	if w.ax.appFocus == el {
		if send(w.app.nsApp, "accessibilityApplicationFocusedUIElement") == el {
			send(w.app.nsApp, "setAccessibilityApplicationFocusedUIElement:", objc.ID(0))
		}
		w.ax.appFocus = 0
	}
	send(el, "setAccessibilityParent:", objc.ID(0))
	send(el, "setAccessibilityChildren:", objc.ID(0))
	delete(w.ax.nodes, key)
	if pub != nil {
		pub.retired = append(pub.retired, el)
		return
	}
	send(el, "release")
}

// screenRect converts a top-left logical content rect to AppKit screen
// coordinates. The content view sits at the window origin, so the window
// rect is the bottom-left flip within the content height.
func (w *window) screenRect(x, y, width, height float32, contentH float64) nsRect {
	local := nsRect{Origin: nsPoint{X: float64(x), Y: float64(y)}, Size: nsSize{W: float64(width), H: float64(height)}}
	return msgRectToRect(w.nsWindow, sel("convertRectToScreen:"), flipRect(local, contentH))
}

// refreshAXFrames recomputes screen frames after the window moved or
// resized.
func (w *window) refreshAXFrames() {
	if w.closed || w.ax.disabled || !w.ax.active || len(w.ax.nodes) == 0 {
		return
	}
	withPool(func() {
		contentH := msgRect(w.view, sel("bounds")).Size.H
		w.ax.contentH, w.ax.frame = contentH, msgRect(w.nsWindow, sel("frame"))
		for _, n := range w.ax.nodes {
			send(n.el, "setAccessibilityFrame:", w.screenRect(n.x, n.y, n.w, n.h, contentH))
		}
	})
}

func (w *window) clearAX() {
	ax := &w.ax
	ax.root = nil
	ax.active, ax.activating, ax.inQuery, ax.publishing = false, false, false, false
	ax.updateNeeded, ax.posted = false, false
	if !ax.installed {
		return
	}
	withPool(func() {
		// Phase 1: detach all titleUIElement bindings before retiring any element (Neon P2-1).
		for key := range ax.titleUIHosts {
			if info := ax.nodes[key]; info != nil && info.titleUI.el != 0 {
				send(info.el, "setAccessibilityTitleUIElement:", objc.ID(0))
				info.titleUI.el = 0
			}
		}
		ax.titleUIHosts = nil
		// Phase 2: retire and release all elements.
		for key := range ax.nodes {
			w.retireAX(key, nil)
		}
		send(w.view, "setAccessibilityChildren:", objc.ID(0))
	})
	ax.top, ax.topNodes, ax.focusKey, ax.rawFocusKey, ax.standIns, ax.placed = nil, nil, axKey{}, axKey{}, nil, nil
}

// --- native callbacks (AmbiAXElement) ---

func axLookup(self objc.ID) (axRecord, bool) {
	axRegistry.Lock()
	defer axRegistry.Unlock()
	r, ok := axRegistry.m[self]
	return r, ok
}

// axRecordLive checks whether r belongs to a live window without reading
// main-thread-only flags from off-main accessibility calls. On non-main
// threads, registry membership is the liveness signal.
func axRecordLive(r axRecord) bool {
	if r.win == nil {
		return false
	}
	if isMainThread() {
		return r.win.live()
	}
	return true
}

func sameAXActionTarget(fp axActionTarget, n *platform.AXNode, action string) bool {
	snap := platform.AXNode{
		ID:                      fp.id,
		Role:                    fp.role,
		Disabled:                fp.disabled,
		ReadOnly:                fp.readOnly,
		Busy:                    fp.busy,
		Secure:                  fp.secure,
		Editable:                fp.editable,
		Modal:                   fp.modal,
		Multiline:               fp.multiline,
		HighlightableSuggestion: fp.highlightable,
		Actions:                 fp.actions,
	}
	if action == "focus" {
		return axplan.SameFocusTarget(&snap, n)
	}
	return axplan.SameActionTarget(&snap, n)
}

func axActionAllowed(action string, n *platform.AXNode) bool {
	if n == nil {
		return false
	}
	switch action {
	case "press", "toggle", "focus", "increment", "decrement", "select", "deselect":
		return hasAction(n, action)
	case "highlight_suggestion":
		return n.HighlightableSuggestion
	case "expand":
		return n.Expanded != nil && !*n.Expanded && (hasAction(n, "expand") || hasAction(n, "collapse"))
	case "collapse":
		return n.Expanded != nil && *n.Expanded && (hasAction(n, "expand") || hasAction(n, "collapse"))
	case "set_value":
		return n.ID != "" && n.Role != "progressbar" && axplan.CanAXSetValue(n)
	default:
		return false
	}
}

const maxAXLookupDepth = 512

// findAXNodeByID scans the entire tree iteratively and fails closed (returning
// nil) if the tree exceeds maxAXLookupDepth, contains a cycle or duplicated
// *platform.AXNode pointer, or contains more than one node matching id.
func findAXNodeByID(root *platform.AXNode, id string) *platform.AXNode {
	if root == nil || id == "" {
		return nil
	}
	type frame struct {
		node  *platform.AXNode
		depth int
	}
	stack := []frame{{node: root, depth: 1}}
	seen := make(map[*platform.AXNode]struct{}, 16)
	var found *platform.AXNode
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur.depth > maxAXLookupDepth {
			return nil
		}
		if _, dup := seen[cur.node]; dup {
			return nil
		}
		seen[cur.node] = struct{}{}
		if cur.node.ID == id {
			if found != nil {
				return nil
			}
			found = cur.node
		}
		nextDepth := cur.depth + 1
		for _, child := range slices.Backward(cur.node.Children) {
			if child != nil {
				stack = append(stack, frame{node: child, depth: nextDepth})
			}
		}
	}
	return found
}

func isAXRangeValueNode(n *platform.AXNode) bool {
	return n != nil && (n.Role == "slider" || n.Role == "spinbutton" || axplan.IsRangedControl(n))
}

func (w *window) axLiveNode(fp axActionTarget, action string) (*platform.AXNode, bool) {
	if !w.live() || w.ax.disabled || !w.ax.active {
		return nil, false
	}
	info := w.ax.nodes[fp.key]
	if info == nil || info.el != fp.el || fp.elemID == 0 || info.elemID != fp.elemID || !sameAXActionTarget(fp, info.node, action) || !axActionAllowed(action, info.node) {
		return nil, false
	}
	if !w.ax.updateNeeded {
		return info.node, true
	}
	staged := findAXNodeByID(w.ax.root, fp.id)
	if !sameAXActionTarget(fp, staged, action) || !axActionAllowed(action, staged) {
		return nil, false
	}
	return staged, true
}

func (w *window) axActionLive(fp axActionTarget, action string) bool {
	_, ok := w.axLiveNode(fp, action)
	return ok
}

func (w *window) axSetValueTarget(fp axActionTarget, value string) (*platform.AXNode, bool) {
	node, ok := w.axLiveNode(fp, "set_value")
	if !ok {
		return nil, false
	}
	if isAXRangeValueNode(node) {
		if _, ok := axplan.ParseFiniteNumber(value); !ok {
			return nil, false
		}
	}
	return node, true
}

func (w *window) axKnownFocusedFieldID(fp axActionTarget, liveNode *platform.AXNode) string {
	if w.ime.drawn && w.ime.id != "" {
		return w.ime.id
	}
	if liveNode != nil && liveNode.Focused && (axplan.IsTextFieldLike(liveNode) || liveNode.Role == "spinbutton") {
		return fp.id
	}
	return ""
}

// axEnqueue never touches UI state; the action runs later on the UI thread
// after re-validating the target fingerprint against the live and staged trees.
func axEnqueue(r axRecord, action string) {
	w := r.win
	if w == nil || w.app == nil {
		return
	}
	fp := r.target
	w.app.Post(func() {
		if w.axActionLive(fp, action) {
			w.h.AXAction(fp.id, action)
		}
	})
}

func axEnqueueValue(r axRecord, value string) {
	w := r.win
	if w == nil || w.app == nil {
		return
	}
	a := w.app
	fp := r.target
	a.Post(func() {
		a.enterCallback()
		defer a.leaveCallback()
		vh, ok := w.h.(platform.AXValueHandler)
		if !ok {
			return
		}
		liveNode, ok := w.axSetValueTarget(fp, value)
		if !ok {
			return
		}
		if axplan.TargetIsComposing(fp.id, w.h, w.axKnownFocusedFieldID(fp, liveNode)) {
			return
		}
		if _, ok := w.axSetValueTarget(fp, value); !ok {
			return
		}
		vh.AXSetValue(fp.id, value)
	})
}

func resolveAXPressAction(r axRecord) (string, bool) {
	switch {
	case r.highlightable:
		return "highlight_suggestion", true
	case r.hasSelect:
		if !r.selected {
			return "select", true
		}
		if r.hasDeselect {
			return "deselect", true
		}
		return "", false
	case r.toggle:
		return "toggle", true
	case r.press:
		return "press", true
	default:
		return "", false
	}
}

func axPerformPress(self objc.ID, _ objc.SEL) bool {
	r, ok := axLookup(self)
	if !ok || !axRecordLive(r) {
		return false
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if r.disabled {
		return false
	}
	action, ok := resolveAXPressAction(r)
	if !ok {
		return false
	}
	axEnqueue(r, action)
	return true
}

func axSetSelected(self objc.ID, _ objc.SEL, selected bool) {
	r, ok := axLookup(self)
	if !ok || !axRecordLive(r) {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if r.disabled {
		return
	}
	switch {
	case r.highlightable:
		if selected {
			axEnqueue(r, "highlight_suggestion")
		}
	case selected && r.hasSelect && !r.selected:
		axEnqueue(r, "select")
	case !selected && r.hasDeselect && r.selected:
		axEnqueue(r, "deselect")
	}
}

func axSetExpanded(self objc.ID, _ objc.SEL, expanded bool) {
	axSetDisclosureState(self, expanded)
}

func axSetDisclosed(self objc.ID, _ objc.SEL, disclosed bool) {
	axSetDisclosureState(self, disclosed)
}

func axSetDisclosureState(self objc.ID, target bool) {
	r, ok := axLookup(self)
	if !ok || !axRecordLive(r) {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if r.disabled || r.expanded == 0 {
		return
	}
	if (r.expanded == 2) == target {
		return
	}
	action := "collapse"
	if target {
		action = "expand"
	}
	axEnqueue(r, action)
}

func axValueArg(v objc.ID) (string, bool) {
	if v == 0 {
		return "", false
	}
	if sendBool(v, "isKindOfClass:", class("NSNumber")) {
		f := msgF64(v, sel("doubleValue"))
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", false
		}
		if f == 0 {
			f = 0 // normalize -0.0 to "0"
		}
		return strconv.FormatFloat(f, 'g', -1, 64), true
	}
	return axStringArg(v)
}

func axSetValue(self objc.ID, _ objc.SEL, v objc.ID) {
	r, ok := axLookup(self)
	if !ok || !axRecordLive(r) {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if r.id == "" || r.disabled || r.ext.busy || !r.hasSetValue {
		return
	}
	var val string
	if axplan.IsTextFieldLike(&platform.AXNode{Role: r.target.role, Editable: r.target.editable}) {
		val, ok = axStringArg(v)
	} else {
		val, ok = axValueArg(v)
	}
	if !ok {
		return
	}
	axEnqueueValue(r, val)
}

func axPerformIncrement(self objc.ID, _ objc.SEL) bool { return axStep(self, "increment") }

func axPerformDecrement(self objc.ID, _ objc.SEL) bool { return axStep(self, "decrement") }

// axStep enqueues a step of a range control (its arrow key in the ui).
func axStep(self objc.ID, action string) bool {
	r, ok := axLookup(self)
	if !ok || !axRecordLive(r) {
		return false
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if r.disabled || !r.adjust {
		return false
	}
	axEnqueue(r, action)
	return true
}

func axSetFocused(self objc.ID, _ objc.SEL, focused bool) {
	r, ok := axLookup(self)
	if !ok || !axRecordLive(r) {
		return
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if focused && r.focus {
		axEnqueue(r, "focus")
	}
}

func axIsFocused(self objc.ID, _ objc.SEL) bool {
	r, _ := axLookup(self)
	return r.focused
}

type axTitleUIState struct {
	targetID          string
	el                objc.ID
	appliedTitle      string
	appliedDesc       string
	labelFromRelation bool
}

func singleTitleUITargetID(n *platform.AXNode) string {
	if n == nil {
		return ""
	}
	if !n.LabelFromRelation {
		return ""
	}
	if len(n.LabelledByIDs) != 1 {
		return ""
	}
	if n.Role == "statictext" {
		return ""
	}
	if n.Role == "text" {
		return ""
	}
	return n.LabelledByIDs[0]
}

func expectedTitleUILabel(info *axInfo) string {
	if info == nil {
		return ""
	}
	if info.title != "" {
		return info.title
	}
	return info.desc
}

// axInfoCanServeTitleUI enforces AppKit's accessibilityTitleUIElement contract
// via a strict positive allowlist: ONLY an AXStaticText element whose native
// AXValue matches expectedLabel (with no conflicting AXTitle/AXDescription and
// no chained relation) may serve as AXTitleUIElement.
func axInfoCanServeTitleUI(target *axInfo, expectedLabel string) bool {
	if expectedLabel == "" {
		return false
	}
	if target == nil {
		return false
	}
	if target.el == 0 {
		return false
	}
	if target.titleUI.labelFromRelation {
		return false
	}
	if target.titleUI.targetID != "" {
		return false
	}
	if target.role != "AXStaticText" {
		return false
	}
	if target.titleUI.appliedTitle != "" {
		return false
	}
	if target.titleUI.appliedDesc != "" {
		return false
	}
	if target.value == "" {
		return false
	}
	return target.value == expectedLabel
}

func resolveAXTitleUIDecision(info, target *axInfo) (objc.ID, bool) {
	if info == nil {
		return 0, false
	}
	if info.el == 0 {
		return 0, false
	}
	if info.titleUI.targetID == "" {
		return 0, false
	}
	if !axInfoCanServeTitleUI(target, expectedTitleUILabel(info)) {
		return 0, false
	}
	if target.el == info.el {
		return 0, false
	}
	return target.el, true
}

func (w *window) resolveAXTitleUIElements(_ *axPublish) {
	ax := &w.ax
	// Pass 1: clean up retired nodes and hosts whose declaration became empty.
	for key := range ax.titleUIHosts {
		info := ax.nodes[key]
		if info == nil {
			delete(ax.titleUIHosts, key)
			continue
		}
		if info.titleUI.targetID == "" {
			if info.titleUI.el != 0 {
				send(info.el, "setAccessibilityTitleUIElement:", objc.ID(0))
				info.titleUI.el = 0
			}
			syncAXElementName(info, info.title, info.desc)
			delete(ax.titleUIHosts, key)
		}
	}
	// Pass 2: re-evaluate every retained host so targets that recover rebind
	// automatically even when the host took the unchanged fast path.
	for key := range ax.titleUIHosts {
		info := ax.nodes[key]
		target := ax.nodes[axKey{id: info.titleUI.targetID}]
		if wantEl, ok := resolveAXTitleUIDecision(info, target); ok {
			if info.titleUI.el != wantEl {
				send(info.el, "setAccessibilityTitleUIElement:", wantEl)
				info.titleUI.el = wantEl
			}
			syncAXElementName(info, "", "")
			continue
		}
		if info.titleUI.el != 0 {
			send(info.el, "setAccessibilityTitleUIElement:", objc.ID(0))
			info.titleUI.el = 0
		}
		syncAXElementName(info, info.title, info.desc)
	}
}
