//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultCallTimeout = 2 * time.Second

	xmlHeader = `<!DOCTYPE node PUBLIC "-//freedesktop//DTD D-BUS Object Introspection 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/introspect.dtd">
<node>`
	xmlFooter = `
</node>`

	xmlAccessibleInterface = `
  <interface name="org.a11y.atspi.Accessible">
    <property name="version" type="u" access="read"/>
    <property name="Name" type="s" access="read"/>
    <property name="Description" type="s" access="read"/>
    <property name="HelpText" type="s" access="read"/>
    <property name="Parent" type="(so)" access="read"/>
    <property name="ChildCount" type="i" access="read"/>
    <property name="Locale" type="s" access="read"/>
    <property name="AccessibleId" type="s" access="read"/>
    <method name="GetChildAtIndex"><arg direction="in" type="i"/><arg direction="out" type="(so)"/></method>
    <method name="GetChildren"><arg direction="out" type="a(so)"/></method>
    <method name="GetIndexInParent"><arg direction="out" type="i"/></method>
    <method name="GetRelationSet"><arg direction="out" type="a(ua(so))"/></method>
    <method name="GetRole"><arg direction="out" type="u"/></method>
    <method name="GetRoleName"><arg direction="out" type="s"/></method>
    <method name="GetLocalizedRoleName"><arg direction="out" type="s"/></method>
    <method name="GetState"><arg direction="out" type="au"/></method>
    <method name="GetAttributes"><arg direction="out" type="a{ss}"/></method>
    <method name="GetApplication"><arg direction="out" type="(so)"/></method>
    <method name="GetInterfaces"><arg direction="out" type="as"/></method>
  </interface>`

	xmlApplicationInterface = `
  <interface name="org.a11y.atspi.Application">
    <property name="ToolkitName" type="s" access="read"/>
    <property name="Version" type="s" access="read"/>
    <property name="ToolkitVersion" type="s" access="read"/>
    <property name="InterfaceVersion" type="u" access="read"/>
    <property name="AtspiVersion" type="s" access="read"/>
    <property name="Id" type="i" access="readwrite"/>
    <method name="GetLocale"><arg direction="in" type="u"/><arg direction="out" type="s"/></method>
    <method name="GetApplicationBusAddress"><arg direction="out" type="s"/></method>
    <method name="RegisterEventListener"><arg direction="in" type="s"/></method>
    <method name="DeregisterEventListener"><arg direction="in" type="s"/></method>
  </interface>`

	xmlComponentInterface = `
  <interface name="org.a11y.atspi.Component">
    <property name="version" type="u" access="read"/>
    <method name="Contains"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="b"/></method>
    <method name="GetAccessibleAtPoint"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="(so)"/></method>
    <method name="GetExtents"><arg direction="in" type="u"/><arg direction="out" type="(iiii)"/></method>
    <method name="GetPosition"><arg direction="in" type="u"/><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetSize"><arg direction="out" type="i"/><arg direction="out" type="i"/></method>
    <method name="GetLayer"><arg direction="out" type="u"/></method>
    <method name="GetMDIZOrder"><arg direction="out" type="n"/></method>
    <method name="GrabFocus"><arg direction="out" type="b"/></method>
    <method name="GetAlpha"><arg direction="out" type="d"/></method>
    <method name="ScrollTo"><arg direction="in" type="u"/><arg direction="out" type="b"/></method>
    <method name="ScrollToPoint"><arg direction="in" type="u"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
    <method name="SetExtents"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="b"/></method>
    <method name="SetPosition"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="in" type="u"/><arg direction="out" type="b"/></method>
    <method name="SetSize"><arg direction="in" type="i"/><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
  </interface>`

	xmlActionInterface = `
  <interface name="org.a11y.atspi.Action">
    <property name="version" type="u" access="read"/>
    <property name="NActions" type="i" access="read"/>
    <method name="GetDescription"><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="GetName"><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="GetLocalizedName"><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="GetKeyBinding"><arg direction="in" type="i"/><arg direction="out" type="s"/></method>
    <method name="GetActions"><arg direction="out" type="a(sss)"/></method>
    <method name="DoAction"><arg direction="in" type="i"/><arg direction="out" type="b"/></method>
  </interface>`

	xmlValueInterface = `
  <interface name="org.a11y.atspi.Value">
    <property name="version" type="u" access="read"/>
    <property name="MinimumValue" type="d" access="read"/>
    <property name="MaximumValue" type="d" access="read"/>
    <property name="MinimumIncrement" type="d" access="read"/>
    <property name="CurrentValue" type="d" access="readwrite"/>
    <property name="Text" type="s" access="read"/>
  </interface>`

	xmlStandardInterfaces = `
  <interface name="org.freedesktop.DBus.Properties">
    <method name="Get"><arg direction="in" type="s"/><arg direction="in" type="s"/><arg direction="out" type="v"/></method>
    <method name="GetAll"><arg direction="in" type="s"/><arg direction="out" type="a{sv}"/></method>
    <method name="Set"><arg direction="in" type="s"/><arg direction="in" type="s"/><arg direction="in" type="v"/></method>
  </interface>
  <interface name="org.freedesktop.DBus.Introspectable">
    <method name="Introspect"><arg direction="out" type="s"/></method>
  </interface>`
)

type pendingWrite struct {
	queue *epochWriteQueue
	seq   uint64
	slot  *writeSlot
}

// connRouter is a 1:1 connection-scoped, reflection-free godbus Handler.
// Lock order: pendingMu -> queue.mu. embedMu is an independent leaf lock.
type connRouter struct {
	connGen     uint64
	snapshot    *atomic.Pointer[busSnapshot]
	postDrain   func(winEpoch uint64, q *epochWriteQueue)
	callTimeout time.Duration
	onExternal  func()

	busName    atomic.Pointer[string]
	terminated atomic.Bool
	done       chan struct{}
	closeDone  sync.Once
	appID      atomic.Int32

	embedMu               sync.Mutex
	expectedRegistryOwner string

	pendingMu sync.Mutex
	pending   map[*dbus.Message]pendingWrite
	queues    map[*epochWriteQueue]struct{}
}

func newConnRouter(
	connGen uint64,
	snapshot *atomic.Pointer[busSnapshot],
	postDrain func(winEpoch uint64, q *epochWriteQueue),
	callTimeout time.Duration,
	onExternal func(),
) *connRouter {
	if callTimeout <= 0 {
		callTimeout = defaultCallTimeout
	}
	if onExternal == nil {
		onExternal = func() {
			platform.NoteExternalEvent(platform.ExternalEventAccessibility)
		}
	}
	return &connRouter{
		connGen:     connGen,
		snapshot:    snapshot,
		postDrain:   postDrain,
		callTimeout: callTimeout,
		onExternal:  onExternal,
		done:        make(chan struct{}),
		pending:     make(map[*dbus.Message]pendingWrite),
		queues:      make(map[*epochWriteQueue]struct{}),
	}
}

func (r *connRouter) busNameString() string {
	p := r.busName.Load()
	if p == nil {
		return ""
	}
	return *p
}

func (r *connRouter) setBusName(name string) {
	s := name
	r.busName.Store(&s)
}

func (r *connRouter) setExpectedRegistryOwner(owner string) {
	r.embedMu.Lock()
	r.expectedRegistryOwner = owner
	r.embedMu.Unlock()
}

func (r *connRouter) Terminate() {
	r.pendingMu.Lock()
	r.terminated.Store(true)
	for q := range r.queues {
		q.retire()
	}
	for _, pw := range r.pending {
		pw.queue.retire()
	}
	clear(r.pending)
	clear(r.queues)
	r.closeDone.Do(func() { close(r.done) })
	r.pendingMu.Unlock()
}

func (r *connRouter) IncomingInterceptor(msg *dbus.Message) {
	if msg == nil || msg.Type != dbus.TypeMethodCall || r.terminated.Load() {
		return
	}
	parsed, ok := isQueuedWriteCall(msg)
	if !ok {
		return
	}
	snap := r.currentSnapshot()
	if snap == nil {
		return
	}
	win := snap.windows[parsed.winEpoch]
	if win == nil || win.queue == nil || win.nodes[parsed.nodeID] == nil {
		return
	}
	r.pendingMu.Lock()
	if r.terminated.Load() {
		r.pendingMu.Unlock()
		return
	}
	seq, slot, reserved := win.queue.reserve()
	if reserved {
		r.pending[msg] = pendingWrite{queue: win.queue, seq: seq, slot: slot}
		if _, exists := r.queues[win.queue]; !exists {
			for q := range r.queues {
				if q.isRetired() {
					delete(r.queues, q)
				}
			}
			r.queues[win.queue] = struct{}{}
		}
	}
	r.pendingMu.Unlock()
}

func isQueuedWriteCall(msg *dbus.Message) (parsedPath, bool) {
	path, _ := msg.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	parsed := parseObjectPath(path)
	if parsed.kind != pathWindowNode {
		return parsedPath{}, false
	}
	iface, _ := msg.Headers[dbus.FieldInterface].Value().(string)
	member, _ := msg.Headers[dbus.FieldMember].Value().(string)
	switch member {
	case "GrabFocus":
		if iface == componentIface || iface == "" {
			return parsed, true
		}
	case "DoAction":
		if iface == actionIface || iface == "" {
			return parsed, true
		}
	case "Set":
		if (iface == propsIface || iface == "") &&
			len(msg.Body) >= 2 && msg.Body[0] == valueIface && msg.Body[1] == "CurrentValue" {
			return parsed, true
		}
	case "AddRowSelection", "RemoveRowSelection":
		if iface == tableIface || iface == "" {
			return parsed, true
		}
	case "SelectChild", "DeselectChild", "DeselectSelectedChild", "SelectAll", "ClearSelection":
		if iface == selectionIface || iface == "" {
			return parsed, true
		}
	case "SetCaretOffset", "AddSelection", "RemoveSelection", "SetSelection":
		if iface == textIface || iface == "" {
			return parsed, true
		}
	case "SetTextContents", "InsertText", "DeleteText":
		if iface == editableTextIface || iface == "" {
			return parsed, true
		}
	}
	return parsedPath{}, false
}

func isExitedValueSetCall(err *dbus.Error, msg *dbus.Message) bool {
	if err == nil || err.Name != errUnknownObject || msg == nil || len(msg.Body) != 3 {
		return false
	}
	path, _ := msg.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	if parseObjectPath(path).kind != pathWindowNode {
		return false
	}
	iface, _ := msg.Headers[dbus.FieldInterface].Value().(string)
	member, _ := msg.Headers[dbus.FieldMember].Value().(string)
	if member != "Set" || (iface != propsIface && iface != "") {
		return false
	}
	targetIface, ok1 := msg.Body[0].(string)
	prop, ok2 := msg.Body[1].(string)
	val, ok3 := msg.Body[2].(dbus.Variant)
	if !ok1 || !ok2 || !ok3 || targetIface != valueIface || prop != "CurrentValue" {
		return false
	}
	_, isF64 := val.Value().(float64)
	return isF64
}

func (r *connRouter) takePending(msg *dbus.Message) (pendingWrite, bool) {
	if msg == nil {
		return pendingWrite{}, false
	}
	r.pendingMu.Lock()
	pw, ok := r.pending[msg]
	if ok {
		delete(r.pending, msg)
	}
	r.pendingMu.Unlock()
	return pw, ok
}

func (r *connRouter) maybePostDrain(q *epochWriteQueue, headReady bool) {
	if headReady && !r.terminated.Load() && r.postDrain != nil {
		r.postDrain(q.winEpoch, q)
	}
}

func (r *connRouter) cancelSlot(q *epochWriteQueue, seq uint64) {
	headReady := q.cancel(seq)
	r.maybePostDrain(q, headReady)
}

func (r *connRouter) cancelPending(msg *dbus.Message) {
	if pw, ok := r.takePending(msg); ok {
		r.cancelSlot(pw.queue, pw.seq)
	}
}

func writeResultToReply(res writeResult) ([]any, error) {
	if res.errName != "" {
		return nil, makeDBusError(res.errName, res.errMsg)
	}
	return []any{res.status == outcomeTrue}, nil
}

func (r *connRouter) finishCanceledOrClaimed(pw pendingWrite, errMsg string) ([]any, error) {
	claimed, settled, res, headReady := pw.queue.tryCancelOrInspect(pw.slot)
	r.maybePostDrain(pw.queue, headReady)
	if settled {
		return writeResultToReply(res)
	}
	if claimed {
		return nil, makeDBusError(errTimeout, errMsg)
	}
	return []any{false}, nil
}

func (r *connRouter) currentSnapshot() *busSnapshot {
	if r.snapshot == nil {
		return nil
	}
	snap := r.snapshot.Load()
	if snap == nil || snap.connGen != r.connGen {
		return nil
	}
	return snap
}

func (r *connRouter) LookupObject(path dbus.ObjectPath) (dbus.ServerObject, bool) {
	parsed := parseObjectPath(path)
	switch parsed.kind {
	case pathAppRoot:
		return routedObject{router: r, path: path, kind: pathAppRoot}, true
	case pathCache:
		return routedObject{router: r, path: path, kind: pathCache}, true
	case pathAccessibleBase:
		return routedObject{router: r, path: path, kind: pathAccessibleBase}, true
	case pathEpochDir:
		snap := r.currentSnapshot()
		if snap == nil || snap.windows[parsed.winEpoch] == nil {
			return r.missingObject(path), true
		}
		return routedObject{router: r, path: path, kind: pathEpochDir, winEpoch: parsed.winEpoch}, true
	case pathWindowNode:
		snap := r.currentSnapshot()
		if snap == nil {
			return r.missingObject(path), true
		}
		win := snap.windows[parsed.winEpoch]
		if win == nil || win.nodes[parsed.nodeID] == nil {
			return r.missingObject(path), true
		}
		return routedObject{
			router:   r,
			path:     path,
			kind:     pathWindowNode,
			winEpoch: parsed.winEpoch,
			nodeID:   parsed.nodeID,
			ifaces:   win.nodes[parsed.nodeID].ifaces,
		}, true
	default:
		return r.missingObject(path), true
	}
}

func (r *connRouter) missingObject(path dbus.ObjectPath) dbus.ServerObject {
	return errServerObject{
		router: r,
		err:    makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(path))),
	}
}

func makeDBusError(name, msg string) *dbus.Error {
	return &dbus.Error{Name: name, Body: []any{msg}}
}

type routedObject struct {
	router   *connRouter
	path     dbus.ObjectPath
	kind     parsedPathKind
	winEpoch uint64
	nodeID   uint64
	ifaces   ifaceMask
}

func (o routedObject) LookupInterface(name string) (dbus.Interface, bool) {
	if o.kind == pathAccessibleBase || o.kind == pathEpochDir {
		if name == introspectIface || name == "" {
			return routedInterface{obj: o, iface: introspectIface}, true
		}
		return errInterface{
			router: o.router,
			err:    makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(o.path))),
		}, true
	}
	if o.kind == pathCache {
		if name == "" {
			return routedInterface{obj: o, iface: ""}, true
		}
		if name == cacheIface || name == propsIface || name == introspectIface {
			return routedInterface{obj: o, iface: name}, true
		}
		return errInterface{
			router: o.router,
			err:    makeDBusError(errUnknownInterface, fmt.Sprintf("Object does not implement the interface '%s'", name)),
		}, true
	}
	if name == "" {
		return routedInterface{obj: o, iface: ""}, true
	}
	switch name {
	case accessibleIface, propsIface, introspectIface:
		return routedInterface{obj: o, iface: name}, true
	case applicationIface:
		if o.kind == pathAppRoot {
			return routedInterface{obj: o, iface: name}, true
		}
	case componentIface:
		if o.kind == pathWindowNode {
			return routedInterface{obj: o, iface: name}, true
		}
	case actionIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceAction) {
			return routedInterface{obj: o, iface: name}, true
		}
	case valueIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceValue) {
			return routedInterface{obj: o, iface: name}, true
		}
	case tableIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceTable) {
			return routedInterface{obj: o, iface: name}, true
		}
	case tableCellIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceTableCell) {
			return routedInterface{obj: o, iface: name}, true
		}
	case selectionIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceSelection) {
			return routedInterface{obj: o, iface: name}, true
		}
	case textIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceText) {
			return routedInterface{obj: o, iface: name}, true
		}
	case editableTextIface:
		if o.kind == pathWindowNode && o.ifaces.has(ifaceEditableText) {
			return routedInterface{obj: o, iface: name}, true
		}
	}
	return errInterface{
		router: o.router,
		err:    makeDBusError(errUnknownInterface, fmt.Sprintf("Object does not implement the interface '%s'", name)),
	}, true
}

type routedInterface struct {
	obj   routedObject
	iface string
}

func (i routedInterface) LookupMethod(name string) (dbus.Method, bool) {
	if i.obj.kind == pathAccessibleBase || i.obj.kind == pathEpochDir {
		if name == "Introspect" {
			return routedMethod{obj: i.obj, iface: introspectIface, method: name}, true
		}
		return errMethod{
			router: i.obj.router,
			err:    makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(i.obj.path))),
		}, true
	}
	resolved, ok := resolveMethod(i.obj.kind, i.obj.ifaces, i.iface, name)
	if !ok {
		return errMethod{
			router: i.obj.router,
			err:    makeDBusError(errUnknownMethod, fmt.Sprintf("Unknown / invalid method '%s'", name)),
		}, true
	}
	return routedMethod{obj: i.obj, iface: resolved, method: name}, true
}

func resolveMethod(kind parsedPathKind, ifaces ifaceMask, iface, member string) (string, bool) {
	if iface != "" {
		if hasMethod(kind, ifaces, iface, member) {
			return iface, true
		}
		return "", false
	}
	if kind == pathCache {
		candidates := [3]string{cacheIface, propsIface, introspectIface}
		for _, cand := range candidates {
			if hasMethod(kind, ifaces, cand, member) {
				return cand, true
			}
		}
		return "", false
	}
	if kind == pathWindowNode {
		candidates := [10]string{accessibleIface, componentIface, actionIface, tableIface, tableCellIface, selectionIface, textIface, editableTextIface, propsIface, introspectIface}
		for _, cand := range candidates {
			if hasMethod(kind, ifaces, cand, member) {
				return cand, true
			}
		}
		return "", false
	}
	candidates := [4]string{accessibleIface, applicationIface, propsIface, introspectIface}
	for _, cand := range candidates {
		if hasMethod(kind, ifaces, cand, member) {
			return cand, true
		}
	}
	return "", false
}

func hasMethod(kind parsedPathKind, ifaces ifaceMask, iface, member string) bool {
	switch iface {
	case accessibleIface:
		if kind == pathCache {
			return false
		}
		switch member {
		case "GetChildAtIndex", "GetChildren", "GetIndexInParent", "GetRelationSet",
			"GetRole", "GetRoleName", "GetLocalizedRoleName", "GetState",
			"GetAttributes", "GetApplication", "GetInterfaces":
			return true
		}
	case cacheIface:
		return kind == pathCache && member == "GetItems"
	case applicationIface:
		if kind != pathAppRoot {
			return false
		}
		switch member {
		case "GetLocale", "GetApplicationBusAddress", "RegisterEventListener", "DeregisterEventListener":
			return true
		}
	case componentIface:
		if kind != pathWindowNode {
			return false
		}
		switch member {
		case "Contains", "GetAccessibleAtPoint", "GetExtents", "GetPosition", "GetSize",
			"GetLayer", "GetMDIZOrder", "GrabFocus", "GetAlpha", "ScrollTo", "ScrollToPoint",
			"SetExtents", "SetPosition", "SetSize":
			return true
		}
	case actionIface:
		if kind != pathWindowNode || !ifaces.has(ifaceAction) {
			return false
		}
		switch member {
		case "GetDescription", "GetName", "GetLocalizedName", "GetKeyBinding", "GetActions", "DoAction":
			return true
		}
	case tableIface:
		if kind != pathWindowNode || !ifaces.has(ifaceTable) {
			return false
		}
		switch member {
		case "GetAccessibleAt", "GetIndexAt", "GetRowAtIndex", "GetColumnAtIndex",
			"GetRowColumnExtentsAtIndex", "GetRowDescription", "GetColumnDescription",
			"GetRowExtentAt", "GetColumnExtentAt", "GetRowHeader", "GetColumnHeader",
			"GetSelectedRows", "GetSelectedColumns", "IsRowSelected", "IsColumnSelected",
			"IsSelected", "AddRowSelection", "RemoveRowSelection",
			"AddColumnSelection", "RemoveColumnSelection":
			return true
		}
	case tableCellIface:
		if kind != pathWindowNode || !ifaces.has(ifaceTableCell) {
			return false
		}
		switch member {
		case "GetRowColumnSpan", "GetColumnHeaderCells", "GetRowHeaderCells":
			return true
		}
	case selectionIface:
		if kind != pathWindowNode || !ifaces.has(ifaceSelection) {
			return false
		}
		switch member {
		case "GetSelectedChild", "IsChildSelected", "SelectChild", "DeselectChild",
			"DeselectSelectedChild", "SelectAll", "ClearSelection":
			return true
		}
	case textIface:
		if kind != pathWindowNode || !ifaces.has(ifaceText) {
			return false
		}
		switch member {
		case "GetText", "SetCaretOffset", "GetTextBeforeOffset", "GetTextAtOffset",
			"GetTextAfterOffset", "GetStringAtOffset", "GetCharacterAtOffset",
			"GetAttributeValue", "GetAttributes", "GetDefaultAttributes",
			"GetDefaultAttributeSet", "GetCharacterExtents", "GetOffsetAtPoint",
			"GetNSelections", "GetSelection", "AddSelection", "RemoveSelection",
			"SetSelection", "GetRangeExtents", "GetBoundedRanges", "GetAttributeRun",
			"ScrollSubstringTo", "ScrollSubstringToPoint":
			return true
		}
	case editableTextIface:
		if kind != pathWindowNode || !ifaces.has(ifaceEditableText) {
			return false
		}
		switch member {
		case "SetTextContents", "InsertText", "CopyText", "CutText", "DeleteText", "PasteText":
			return true
		}
	case propsIface:
		return member == "Get" || member == "GetAll" || member == "Set"
	case introspectIface:
		return member == "Introspect"
	}
	return false
}

type errServerObject struct {
	router *connRouter
	err    *dbus.Error
}

func (o errServerObject) LookupInterface(string) (dbus.Interface, bool) {
	return errInterface(o), true
}

type errInterface struct {
	router *connRouter
	err    *dbus.Error
}

func (i errInterface) LookupMethod(string) (dbus.Method, bool) {
	return errMethod(i), true
}

// errMethod defers error emission until DecodeArguments so any sequence slot
// reserved by IncomingInterceptor is cancelled before returning the D-Bus error.
type errMethod struct {
	router *connRouter
	err    *dbus.Error
}

func (m errMethod) DecodeArguments(_ *dbus.Conn, _ string, msg *dbus.Message, _ []any) ([]any, error) {
	m.router.onExternal()
	m.router.cancelPending(msg)
	if isExitedValueSetCall(m.err, msg) {
		return nil, nil
	}
	return nil, m.err
}

func (errMethod) Call(...any) ([]any, error) { return nil, nil }
func (errMethod) NumArguments() int          { return 0 }
func (errMethod) NumReturns() int            { return 0 }
func (errMethod) ArgumentValue(int) any      { return nil }
func (errMethod) ReturnValue(int) any        { return nil }

type routedMethod struct {
	obj    routedObject
	iface  string
	method string
}

type callEnvelope struct {
	sender string
	msg    *dbus.Message
	body   []any
}

func (m routedMethod) DecodeArguments(_ *dbus.Conn, sender string, msg *dbus.Message, body []any) ([]any, error) {
	m.obj.router.onExternal()
	return []any{callEnvelope{sender: sender, msg: msg, body: body}}, nil
}

func (m routedMethod) Call(args ...any) ([]any, error) {
	env, ok := args[0].(callEnvelope)
	if !ok {
		return nil, makeDBusError(errInvalidArgs, "invalid call envelope")
	}
	r := m.obj.router
	if m.iface == componentIface && m.method == "GrabFocus" {
		return r.handleGrabFocus(m.obj, env)
	}
	if m.iface == actionIface && m.method == "DoAction" {
		return r.handleDoAction(m.obj, env)
	}
	if m.iface == propsIface && m.method == "Set" {
		return r.handlePropertiesSet(m.obj, env)
	}
	if m.iface == tableIface && (m.method == "AddRowSelection" || m.method == "RemoveRowSelection") {
		return r.handleTableWrite(m.obj, m.method, env)
	}
	if m.iface == selectionIface && isSelectionWriteMethod(m.method) {
		return r.handleSelectionWrite(m.obj, m.method, env)
	}
	if m.iface == textIface && isTextWriteMethod(m.method) {
		return r.handleTextWrite(m.obj, m.method, env)
	}
	if m.iface == editableTextIface && isEditableTextWriteMethod(m.method) {
		return r.handleEditableTextWrite(m.obj, m.method, env)
	}
	r.cancelPending(env.msg)
	switch m.iface {
	case introspectIface:
		return r.handleIntrospect(m.obj, env.body)
	case propsIface:
		return r.handleProperties(m.obj, env.sender, m.method, env.body)
	case accessibleIface:
		return r.handleAccessible(m.obj, m.method, env.body)
	case cacheIface:
		return r.handleCache(m.method, env.body)
	case applicationIface:
		return r.handleApplication(m.method, env.body)
	case componentIface:
		return r.handleComponent(m.obj, m.method, env.body)
	case actionIface:
		return r.handleAction(m.obj, m.method, env.body)
	case tableIface:
		return r.handleTable(m.obj, m.method, env.body)
	case tableCellIface:
		return r.handleTableCell(m.obj, m.method, env.body)
	case selectionIface:
		return r.handleSelection(m.obj, m.method, env.body)
	case textIface:
		return r.handleText(m.obj, m.method, env.body)
	case editableTextIface:
		return r.handleEditableText(m.obj, m.method, env.body)
	default:
		return nil, makeDBusError(errUnknownInterface, m.iface)
	}
}

func (routedMethod) NumArguments() int     { return 0 }
func (routedMethod) NumReturns() int       { return 0 }
func (routedMethod) ArgumentValue(int) any { return nil }
func (routedMethod) ReturnValue(int) any   { return nil }

func (r *connRouter) resolveNode(obj routedObject) (*busSnapshot, *winSnapshot, *pubNode, error) {
	snap := r.currentSnapshot()
	if snap == nil {
		return nil, nil, nil, makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(obj.path)))
	}
	if obj.kind == pathAppRoot {
		return snap, nil, nil, nil
	}
	win := snap.windows[obj.winEpoch]
	if win == nil {
		return nil, nil, nil, makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(obj.path)))
	}
	node := win.nodes[obj.nodeID]
	if node == nil {
		return nil, nil, nil, makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(obj.path)))
	}
	return snap, win, node, nil
}

func (r *connRouter) handleIntrospect(obj routedObject, body []any) ([]any, error) {
	if len(body) != 0 {
		return nil, makeDBusError(errInvalidArgs, "Introspect takes no arguments")
	}
	var b strings.Builder
	b.WriteString(xmlHeader)
	switch obj.kind {
	case pathAccessibleBase:
		b.WriteString("\n  <node name=\"root\"/>")
		if snap := r.currentSnapshot(); snap != nil {
			for _, ep := range snap.sortedEpochs {
				fmt.Fprintf(&b, "\n  <node name=\"e%d\"/>", ep)
			}
		}
	case pathEpochDir:
		snap := r.currentSnapshot()
		if snap == nil || snap.windows[obj.winEpoch] == nil {
			return nil, makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(obj.path)))
		}
		for _, id := range snap.windows[obj.winEpoch].sortedIDs {
			fmt.Fprintf(&b, "\n  <node name=\"%d\"/>", id)
		}
	case pathAppRoot:
		b.WriteString(xmlAccessibleInterface)
		b.WriteString(xmlApplicationInterface)
		b.WriteString(xmlStandardInterfaces)
	case pathCache:
		b.WriteString(xmlCacheInterface)
		b.WriteString(xmlStandardInterfaces)
	case pathWindowNode:
		_, _, node, err := r.resolveNode(obj)
		if err != nil {
			return nil, err
		}
		b.WriteString(xmlAccessibleInterface)
		b.WriteString(xmlComponentInterface)
		if node.ifaces.has(ifaceAction) {
			b.WriteString(xmlActionInterface)
		}
		if node.ifaces.has(ifaceValue) {
			b.WriteString(xmlValueInterface)
		}
		if node.ifaces.has(ifaceSelection) {
			b.WriteString(xmlSelectionInterface)
		}
		if node.ifaces.has(ifaceTable) {
			b.WriteString(xmlTableInterface)
		}
		if node.ifaces.has(ifaceTableCell) {
			b.WriteString(xmlTableCellInterface)
		}
		if node.ifaces.has(ifaceText) {
			b.WriteString(xmlTextInterface)
		}
		if node.ifaces.has(ifaceEditableText) {
			b.WriteString(xmlEditableTextInterface)
		}
		b.WriteString(xmlStandardInterfaces)
	default:
		return nil, makeDBusError(errUnknownObject, fmt.Sprintf("No such object '%s'", string(obj.path)))
	}
	b.WriteString(xmlFooter)
	return []any{b.String()}, nil
}

func (r *connRouter) handleProperties(obj routedObject, sender, method string, body []any) ([]any, error) {
	switch method {
	case "Get":
		if len(body) != 2 {
			return nil, makeDBusError(errInvalidArgs, "Properties.Get expects (ss)")
		}
		iface, ok1 := body[0].(string)
		prop, ok2 := body[1].(string)
		if !ok1 || !ok2 {
			return nil, makeDBusError(errInvalidArgs, "Properties.Get expects (ss)")
		}
		val, err := r.getProperty(obj, iface, prop)
		if err != nil {
			return nil, err
		}
		return []any{val}, nil
	case "GetAll":
		if len(body) != 1 {
			return nil, makeDBusError(errInvalidArgs, "Properties.GetAll expects (s)")
		}
		iface, ok := body[0].(string)
		if !ok {
			return nil, makeDBusError(errInvalidArgs, "Properties.GetAll expects (s)")
		}
		props, err := r.getAllProperties(obj, iface)
		if err != nil {
			return nil, err
		}
		return []any{props}, nil
	case "Set":
		return r.handlePropertiesSet(obj, callEnvelope{sender: sender, body: body})
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func implementsInterface(kind parsedPathKind, ifaces ifaceMask, iface string) bool {
	switch iface {
	case accessibleIface:
		return kind == pathAppRoot || kind == pathWindowNode
	case cacheIface:
		return kind == pathCache
	case applicationIface:
		return kind == pathAppRoot
	case componentIface:
		return kind == pathWindowNode
	case actionIface:
		return kind == pathWindowNode && ifaces.has(ifaceAction)
	case valueIface:
		return kind == pathWindowNode && ifaces.has(ifaceValue)
	case tableIface:
		return kind == pathWindowNode && ifaces.has(ifaceTable)
	case tableCellIface:
		return kind == pathWindowNode && ifaces.has(ifaceTableCell)
	case selectionIface:
		return kind == pathWindowNode && ifaces.has(ifaceSelection)
	case textIface:
		return kind == pathWindowNode && ifaces.has(ifaceText)
	case editableTextIface:
		return kind == pathWindowNode && ifaces.has(ifaceEditableText)
	default:
		return false
	}
}

func (r *connRouter) resolvePropertyNode(obj routedObject, iface string) (*busSnapshot, *winSnapshot, *pubNode, error) {
	if obj.kind == pathCache {
		if !implementsInterface(obj.kind, 0, iface) {
			return nil, nil, nil, makeDBusError(errUnknownInterface, iface)
		}
		return r.currentSnapshot(), nil, nil, nil
	}
	if obj.kind != pathWindowNode {
		if !implementsInterface(obj.kind, 0, iface) {
			return nil, nil, nil, makeDBusError(errUnknownInterface, iface)
		}
		return r.resolveNode(obj)
	}
	snap, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, nil, nil, err
	}
	if !implementsInterface(obj.kind, node.ifaces, iface) {
		return nil, nil, nil, makeDBusError(errUnknownInterface, iface)
	}
	return snap, win, node, nil
}

func (r *connRouter) getProperty(obj routedObject, iface, prop string) (dbus.Variant, error) {
	snap, win, node, err := r.resolvePropertyNode(obj, iface)
	if err != nil {
		return dbus.Variant{}, err
	}
	switch iface {
	case cacheIface:
		return getCacheProperty(prop)
	case applicationIface:
		return r.getApplicationProperty(prop)
	case componentIface:
		if prop == "version" {
			return dbus.MakeVariant(componentIfaceVersion), nil
		}
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	case actionIface:
		return getActionProperty(node, prop)
	case valueIface:
		return getValueProperty(node, prop)
	case tableIface:
		return getTableProperty(node, prop)
	case tableCellIface:
		return getTableCellProperty(win, r.busNameString(), node, prop)
	case selectionIface:
		return getSelectionProperty(node, prop)
	case textIface:
		return getTextProperty(node, prop)
	case editableTextIface:
		return getEditableTextProperty(prop)
	case accessibleIface:
		return r.getAccessibleProperty(snap, win, node, prop)
	default:
		return dbus.Variant{}, makeDBusError(errUnknownInterface, iface)
	}
}

func getActionProperty(node *pubNode, prop string) (dbus.Variant, error) {
	switch prop {
	case "version":
		return dbus.MakeVariant(actionIfaceVersion), nil
	case "NActions":
		return dbus.MakeVariant(int32(len(node.actions))), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func getValueProperty(node *pubNode, prop string) (dbus.Variant, error) {
	switch prop {
	case "version":
		return dbus.MakeVariant(valueIfaceVersion), nil
	case "MinimumValue":
		return dbus.MakeVariant(node.value.min), nil
	case "MaximumValue":
		return dbus.MakeVariant(node.value.max), nil
	case "MinimumIncrement":
		return dbus.MakeVariant(float64(0)), nil
	case "CurrentValue":
		return dbus.MakeVariant(node.value.current), nil
	case "Text":
		return dbus.MakeVariant(node.value.text), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func (r *connRouter) getApplicationProperty(prop string) (dbus.Variant, error) {
	switch prop {
	case "ToolkitName":
		return dbus.MakeVariant(toolkitName), nil
	case "Version", "ToolkitVersion":
		return dbus.MakeVariant(toolkitVersion), nil
	case "InterfaceVersion":
		return dbus.MakeVariant(applicationInterfaceVersion), nil
	case "AtspiVersion":
		return dbus.MakeVariant(atspiSpecVersion), nil
	case "Id":
		return dbus.MakeVariant(r.appID.Load()), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func (r *connRouter) getAccessibleProperty(snap *busSnapshot, win *winSnapshot, node *pubNode, prop string) (dbus.Variant, error) {
	busName := r.busNameString()
	switch prop {
	case "version":
		return dbus.MakeVariant(accessibleIfaceVersion), nil
	case "Name":
		if node == nil {
			return dbus.MakeVariant(""), nil
		}
		return dbus.MakeVariant(node.name), nil
	case "Description", "HelpText":
		if node == nil {
			return dbus.MakeVariant(""), nil
		}
		return dbus.MakeVariant(node.description), nil
	case "Parent":
		if node == nil {
			return dbus.MakeVariant(nullRef), nil
		}
		if node.parentID == 0 {
			return dbus.MakeVariant(objectRef{Name: busName, Path: appRootPath}), nil
		}
		return dbus.MakeVariant(objectRef{Name: busName, Path: formatNodePath(win.winEpoch, node.parentID)}), nil
	case "ChildCount":
		if node == nil {
			return dbus.MakeVariant(int32(len(snap.rootEpochs))), nil
		}
		return dbus.MakeVariant(int32(len(node.children))), nil
	case "Locale":
		return dbus.MakeVariant(""), nil
	case "AccessibleId":
		if node == nil {
			return dbus.MakeVariant(""), nil
		}
		return dbus.MakeVariant(node.accessibleID), nil
	default:
		return dbus.Variant{}, makeDBusError(errUnknownProperty, prop)
	}
}

func (r *connRouter) getAllProperties(obj routedObject, iface string) (map[string]dbus.Variant, error) {
	snap, win, node, err := r.resolvePropertyNode(obj, iface)
	if err != nil {
		return nil, err
	}
	switch iface {
	case cacheIface:
		return allCacheProperties(), nil
	case applicationIface:
		return map[string]dbus.Variant{
			"ToolkitName":      dbus.MakeVariant(toolkitName),
			"Version":          dbus.MakeVariant(toolkitVersion),
			"ToolkitVersion":   dbus.MakeVariant(toolkitVersion),
			"InterfaceVersion": dbus.MakeVariant(applicationInterfaceVersion),
			"AtspiVersion":     dbus.MakeVariant(atspiSpecVersion),
			"Id":               dbus.MakeVariant(r.appID.Load()),
		}, nil
	case componentIface:
		return map[string]dbus.Variant{
			"version": dbus.MakeVariant(componentIfaceVersion),
		}, nil
	case actionIface:
		return map[string]dbus.Variant{
			"version":  dbus.MakeVariant(actionIfaceVersion),
			"NActions": dbus.MakeVariant(int32(len(node.actions))),
		}, nil
	case valueIface:
		return map[string]dbus.Variant{
			"version":          dbus.MakeVariant(valueIfaceVersion),
			"MinimumValue":     dbus.MakeVariant(node.value.min),
			"MaximumValue":     dbus.MakeVariant(node.value.max),
			"MinimumIncrement": dbus.MakeVariant(float64(0)),
			"CurrentValue":     dbus.MakeVariant(node.value.current),
			"Text":             dbus.MakeVariant(node.value.text),
		}, nil
	case tableIface:
		return allTableProperties(node), nil
	case tableCellIface:
		return allTableCellProperties(win, r.busNameString(), node), nil
	case selectionIface:
		return allSelectionProperties(node), nil
	case textIface:
		return allTextProperties(node), nil
	case editableTextIface:
		return allEditableTextProperties(), nil
	case accessibleIface:
		return r.allAccessibleProperties(snap, win, node), nil
	default:
		return nil, makeDBusError(errUnknownInterface, iface)
	}
}

func (r *connRouter) allAccessibleProperties(snap *busSnapshot, win *winSnapshot, node *pubNode) map[string]dbus.Variant {
	busName := r.busNameString()
	if node == nil {
		return map[string]dbus.Variant{
			"version":      dbus.MakeVariant(accessibleIfaceVersion),
			"Name":         dbus.MakeVariant(""),
			"Description":  dbus.MakeVariant(""),
			"HelpText":     dbus.MakeVariant(""),
			"Parent":       dbus.MakeVariant(nullRef),
			"ChildCount":   dbus.MakeVariant(int32(len(snap.rootEpochs))),
			"Locale":       dbus.MakeVariant(""),
			"AccessibleId": dbus.MakeVariant(""),
		}
	}
	parent := objectRef{Name: busName, Path: appRootPath}
	if node.parentID != 0 {
		parent = objectRef{Name: busName, Path: formatNodePath(win.winEpoch, node.parentID)}
	}
	return map[string]dbus.Variant{
		"version":      dbus.MakeVariant(accessibleIfaceVersion),
		"Name":         dbus.MakeVariant(node.name),
		"Description":  dbus.MakeVariant(node.description),
		"HelpText":     dbus.MakeVariant(node.description),
		"Parent":       dbus.MakeVariant(parent),
		"ChildCount":   dbus.MakeVariant(int32(len(node.children))),
		"Locale":       dbus.MakeVariant(""),
		"AccessibleId": dbus.MakeVariant(node.accessibleID),
	}
}

func hasProperty(iface, prop string) bool {
	switch iface {
	case accessibleIface:
		switch prop {
		case "version", "Name", "Description", "HelpText", "Parent", "ChildCount", "Locale", "AccessibleId":
			return true
		}
	case cacheIface:
		return prop == "version"
	case applicationIface:
		switch prop {
		case "ToolkitName", "Version", "ToolkitVersion", "InterfaceVersion", "AtspiVersion", "Id":
			return true
		}
	case componentIface:
		return prop == "version"
	case actionIface:
		return prop == "version" || prop == "NActions"
	case valueIface:
		switch prop {
		case "version", "MinimumValue", "MaximumValue", "MinimumIncrement", "CurrentValue", "Text":
			return true
		}
	case tableIface:
		switch prop {
		case "version", "NRows", "NColumns", "Caption", "Summary", "NSelectedRows", "NSelectedColumns":
			return true
		}
	case tableCellIface:
		switch prop {
		case "version", "ColumnSpan", "RowSpan", "Position", "Table":
			return true
		}
	case selectionIface:
		return prop == "version" || prop == "NSelectedChildren"
	case textIface:
		return prop == "version" || prop == "CharacterCount" || prop == "CaretOffset"
	case editableTextIface:
		return prop == "version"
	}
	return false
}

func (r *connRouter) handlePropertiesSet(obj routedObject, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	if len(env.body) != 3 {
		return nil, makeDBusError(errInvalidArgs, "Properties.Set expects (ssv)")
	}
	iface, ok1 := env.body[0].(string)
	prop, ok2 := env.body[1].(string)
	val, ok3 := env.body[2].(dbus.Variant)
	if !ok1 || !ok2 || !ok3 {
		return nil, makeDBusError(errInvalidArgs, "Properties.Set expects (ssv)")
	}
	if obj.kind == pathWindowNode && iface == valueIface && prop == "CurrentValue" {
		return r.handleValueCurrentSet(obj, pw, hasPending, val, &submitted)
	}
	if err := r.setProperty(obj, env.sender, iface, prop, val); err != nil {
		return nil, err
	}
	return nil, nil
}

// handleValueCurrentSet implements D3614-1B-1 to prevent at-spi2-core 2.62
// SIGABRT on failed Value.set_current_value: valid float64 payloads always
// return an empty method_return (nil, nil) on exit, read-only, range, or race.
func (r *connRouter) handleValueCurrentSet(
	obj routedObject,
	pw pendingWrite,
	hasPending bool,
	val dbus.Variant,
	submitted *bool,
) ([]any, error) {
	v, isF64 := val.Value().(float64)
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		if isF64 {
			return nil, nil
		}
		return nil, err
	}
	if !node.ifaces.has(ifaceValue) {
		if isF64 {
			return nil, nil
		}
		return nil, makeDBusError(errUnknownInterface, valueIface)
	}
	if !isF64 {
		return nil, makeDBusError(errInvalidArgs, "Value.CurrentValue expects float64")
	}
	if !canSubmitValueWrite(r, pw, hasPending, win, node, v) {
		return nil, nil
	}
	if v == 0 {
		v = 0
	}
	req := writeRequest{
		kind:         writeSetValue,
		pubEpoch:     win.pubEpoch,
		winEpoch:     win.winEpoch,
		nodeID:       node.id,
		incarnation:  node.incarnation,
		actionNodeID: node.actionNodeID,
		fp:           node.fp,
		valueStr:     strconv.FormatFloat(v, 'g', -1, 64),
		valueFloat:   v,
	}
	if !pw.queue.submit(pw.seq, req) {
		return nil, nil
	}
	*submitted = true
	if r.terminated.Load() {
		return r.finishValueCanceledOrClaimed(pw)
	}
	r.postDrain(win.winEpoch, pw.queue)
	return r.waitValueWriteResult(pw)
}

func canSubmitValueWrite(r *connRouter, pw pendingWrite, hasPending bool, win *winSnapshot, node *pubNode, v float64) bool {
	if !hasPending || r.terminated.Load() || !node.value.writable || node.actionNodeID == "" {
		return false
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < node.value.min || v > node.value.max {
		return false
	}
	return win.queue == pw.queue && r.postDrain != nil
}

// setProperty enforces the fixed error order:
// UnknownObject/UnknownInterface -> UnknownProperty -> PropertyReadOnly
// -> InvalidArgs (value type) -> AccessDenied.
func (r *connRouter) setProperty(obj routedObject, sender, iface, prop string, val dbus.Variant) error {
	if _, _, _, err := r.resolvePropertyNode(obj, iface); err != nil {
		return err
	}
	if !hasProperty(iface, prop) {
		return makeDBusError(errUnknownProperty, prop)
	}
	if iface != applicationIface || prop != "Id" {
		return makeDBusError(errPropertyReadOnly, prop)
	}
	id, ok := val.Value().(int32)
	if !ok {
		return makeDBusError(errInvalidArgs, "Application.Id expects int32")
	}
	r.embedMu.Lock()
	allowed := !r.terminated.Load() && sender != "" && r.expectedRegistryOwner != "" && sender == r.expectedRegistryOwner
	r.embedMu.Unlock()
	if !allowed {
		return makeDBusError(errAccessDenied, "only the active AT-SPI registry may set Application.Id")
	}
	r.appID.Store(id)
	return nil
}

func (r *connRouter) handleApplication(method string, body []any) ([]any, error) {
	switch method {
	case "GetLocale":
		if len(body) != 1 {
			return nil, makeDBusError(errInvalidArgs, "GetLocale expects (u)")
		}
		if _, ok := body[0].(uint32); !ok {
			return nil, makeDBusError(errInvalidArgs, "GetLocale expects (u)")
		}
		return []any{""}, nil
	case "GetApplicationBusAddress":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetApplicationBusAddress takes no arguments")
		}
		return []any{""}, nil
	case "RegisterEventListener", "DeregisterEventListener":
		if len(body) != 1 {
			return nil, makeDBusError(errInvalidArgs, method+" expects (s)")
		}
		if _, ok := body[0].(string); !ok {
			return nil, makeDBusError(errInvalidArgs, method+" expects (s)")
		}
		return nil, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func (r *connRouter) handleAccessible(obj routedObject, method string, body []any) ([]any, error) {
	snap, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	busName := r.busNameString()
	switch method {
	case "GetChildAtIndex":
		return handleGetChildAtIndex(snap, win, node, busName, body)
	case "GetChildren":
		return handleGetChildren(snap, win, node, busName, body)
	case "GetIndexInParent":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetIndexInParent takes no arguments")
		}
		if node == nil {
			return []any{int32(-1)}, nil
		}
		if node.parentID == 0 {
			return []any{snap.rootIndex(win.winEpoch)}, nil
		}
		return []any{node.indexInParent}, nil
	case "GetRelationSet":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetRelationSet takes no arguments")
		}
		return []any{buildRelationSet(busName, win, node)}, nil
	case "GetRole":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetRole takes no arguments")
		}
		if node == nil {
			return []any{uint32(RoleApplication)}, nil
		}
		return []any{uint32(node.role)}, nil
	case "GetRoleName", "GetLocalizedRoleName":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, method+" takes no arguments")
		}
		if node == nil {
			return []any{roleName(RoleApplication)}, nil
		}
		return []any{roleName(node.role)}, nil
	case "GetState":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetState takes no arguments")
		}
		if node == nil {
			return []any{[]uint32{0, 0}}, nil
		}
		return []any{[]uint32{node.states[0], node.states[1]}}, nil
	case "GetAttributes":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetAttributes takes no arguments")
		}
		if node == nil {
			return []any{map[string]string{}}, nil
		}
		return []any{attrsMap(node.attrs)}, nil
	case "GetApplication":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetApplication takes no arguments")
		}
		return []any{objectRef{Name: busName, Path: appRootPath}}, nil
	case "GetInterfaces":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetInterfaces takes no arguments")
		}
		if node == nil {
			return []any{[]string{accessibleIface, applicationIface}}, nil
		}
		return []any{node.ifaces.names()}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func buildRelationSet(busName string, win *winSnapshot, node *pubNode) []relationEntry {
	if node == nil || win == nil || node.relations == nil {
		return []relationEntry{}
	}
	rel := node.relations
	var out []relationEntry
	appendRelationEntry(&out, busName, win, RelationLabelFor, rel.labelFor)
	appendRelationEntry(&out, busName, win, RelationLabelledBy, rel.labelledBy)
	appendRelationEntry(&out, busName, win, RelationDescriptionFor, rel.descriptionFor)
	appendRelationEntry(&out, busName, win, RelationDescribedBy, rel.describedBy)
	if len(out) == 0 {
		return []relationEntry{}
	}
	return out
}

func appendRelationEntry(out *[]relationEntry, busName string, win *winSnapshot, kind Relation, targetIDs []uint64) {
	if len(targetIDs) == 0 {
		return
	}
	refs := make([]objectRef, 0, len(targetIDs))
	for _, tid := range targetIDs {
		if win.nodes[tid] == nil {
			continue
		}
		refs = append(refs, objectRef{
			Name: busName,
			Path: formatNodePath(win.winEpoch, tid),
		})
	}
	if len(refs) == 0 {
		return
	}
	*out = append(*out, relationEntry{
		Relation: uint32(kind),
		Targets:  refs,
	})
}

func handleGetChildAtIndex(snap *busSnapshot, win *winSnapshot, node *pubNode, busName string, body []any) ([]any, error) {
	if len(body) != 1 {
		return nil, makeDBusError(errInvalidArgs, "GetChildAtIndex expects (i)")
	}
	idx, ok := body[0].(int32)
	if !ok {
		return nil, makeDBusError(errInvalidArgs, "GetChildAtIndex expects (i)")
	}
	if idx < 0 {
		return []any{nullRef}, nil
	}
	if node == nil {
		if int(idx) >= len(snap.rootEpochs) {
			return []any{nullRef}, nil
		}
		ep := snap.rootEpochs[idx]
		childWin := snap.windows[ep]
		if childWin == nil || childWin.rootID == 0 {
			return []any{nullRef}, nil
		}
		return []any{objectRef{Name: busName, Path: formatNodePath(ep, childWin.rootID)}}, nil
	}
	if int(idx) >= len(node.children) {
		return []any{nullRef}, nil
	}
	return []any{objectRef{Name: busName, Path: formatNodePath(win.winEpoch, node.children[idx])}}, nil
}

func handleGetChildren(snap *busSnapshot, win *winSnapshot, node *pubNode, busName string, body []any) ([]any, error) {
	if len(body) != 0 {
		return nil, makeDBusError(errInvalidArgs, "GetChildren takes no arguments")
	}
	if node == nil {
		refs := make([]objectRef, 0, len(snap.rootEpochs))
		for _, ep := range snap.rootEpochs {
			childWin := snap.windows[ep]
			if childWin != nil && childWin.rootID != 0 {
				refs = append(refs, objectRef{Name: busName, Path: formatNodePath(ep, childWin.rootID)})
			}
		}
		return []any{refs}, nil
	}
	refs := make([]objectRef, 0, len(node.children))
	for _, cid := range node.children {
		refs = append(refs, objectRef{Name: busName, Path: formatNodePath(win.winEpoch, cid)})
	}
	return []any{refs}, nil
}

func (r *connRouter) handleComponent(obj routedObject, method string, body []any) ([]any, error) {
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	switch method {
	case "Contains":
		return handleContains(node, body)
	case "GetAccessibleAtPoint":
		return handleGetAccessibleAtPoint(win, node, r.busNameString(), body)
	case "GetExtents":
		coord, err := parseCoordArg(body, "GetExtents")
		if err != nil {
			return nil, err
		}
		return []any{node.rectForCoord(coord).wire()}, nil
	case "GetPosition":
		coord, err := parseCoordArg(body, "GetPosition")
		if err != nil {
			return nil, err
		}
		rect := node.rectForCoord(coord)
		return []any{rect.x, rect.y}, nil
	case "GetSize":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetSize takes no arguments")
		}
		return []any{node.windowRect.w, node.windowRect.h}, nil
	case "GetLayer":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetLayer takes no arguments")
		}
		return []any{uint32(node.layer)}, nil
	case "GetMDIZOrder":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetMDIZOrder takes no arguments")
		}
		return []any{node.mdiZOrder}, nil
	case "GetAlpha":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetAlpha takes no arguments")
		}
		return []any{node.alpha}, nil
	case "ScrollTo":
		return handleScrollTo(body)
	case "ScrollToPoint":
		return handleScrollToPoint(body)
	case "SetExtents":
		return handleSetExtents(body)
	case "SetPosition":
		return handleSetPosition(body)
	case "SetSize":
		return handleSetSize(body)
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func parseCoordArg(body []any, method string) (uint32, error) {
	if len(body) != 1 {
		return 0, makeDBusError(errInvalidArgs, method+" expects (u)")
	}
	coord, ok := body[0].(uint32)
	if !ok || !validCoordType(coord) {
		return 0, makeDBusError(errInvalidArgs, method+" expects valid AtspiCoordType")
	}
	return coord, nil
}

func parsePointCoordArgs(body []any, method string) (x, y int32, coord uint32, err error) {
	if len(body) != 3 {
		return 0, 0, 0, makeDBusError(errInvalidArgs, method+" expects (iiu)")
	}
	x, ok1 := body[0].(int32)
	y, ok2 := body[1].(int32)
	coord, ok3 := body[2].(uint32)
	if !ok1 || !ok2 || !ok3 || !validCoordType(coord) {
		return 0, 0, 0, makeDBusError(errInvalidArgs, method+" expects (iiu) with valid coordType")
	}
	return x, y, coord, nil
}

func handleContains(node *pubNode, body []any) ([]any, error) {
	x, y, coord, err := parsePointCoordArgs(body, "Contains")
	if err != nil {
		return nil, err
	}
	return []any{node.rectForCoord(coord).contains(x, y)}, nil
}

func handleGetAccessibleAtPoint(win *winSnapshot, node *pubNode, busName string, body []any) ([]any, error) {
	x, y, coord, err := parsePointCoordArgs(body, "GetAccessibleAtPoint")
	if err != nil {
		return nil, err
	}
	hit := hitTestChildren(win, node, x, y, coord)
	if hit == 0 {
		return []any{nullRef}, nil
	}
	return []any{objectRef{Name: busName, Path: formatNodePath(win.winEpoch, hit)}}, nil
}

func handleScrollTo(body []any) ([]any, error) {
	if len(body) != 1 {
		return nil, makeDBusError(errInvalidArgs, "ScrollTo expects (u)")
	}
	if _, ok := body[0].(uint32); !ok {
		return nil, makeDBusError(errInvalidArgs, "ScrollTo expects (u)")
	}
	return []any{false}, nil
}

func handleScrollToPoint(body []any) ([]any, error) {
	if len(body) != 3 {
		return nil, makeDBusError(errInvalidArgs, "ScrollToPoint expects (uii)")
	}
	coord, ok1 := body[0].(uint32)
	_, ok2 := body[1].(int32)
	_, ok3 := body[2].(int32)
	if !ok1 || !ok2 || !ok3 || !validCoordType(coord) {
		return nil, makeDBusError(errInvalidArgs, "ScrollToPoint expects (uii) with valid coordType")
	}
	return []any{false}, nil
}

// handleSetExtents accepts both libatspi's wire signature "(iiii)u" and the
// published XML signature "iiiiu" (D3614-3).
func handleSetExtents(body []any) ([]any, error) {
	switch len(body) {
	case 2:
		fields, ok1 := body[0].([]any)
		coord, ok2 := body[1].(uint32)
		if !ok1 || !ok2 || len(fields) != 4 || !validCoordType(coord) {
			return nil, makeDBusError(errInvalidArgs, "SetExtents expects ((iiii)u) or (iiiiu)")
		}
		for _, f := range fields {
			if _, ok := f.(int32); !ok {
				return nil, makeDBusError(errInvalidArgs, "SetExtents extents must be int32")
			}
		}
		return []any{false}, nil
	case 5:
		for i := range 4 {
			if _, ok := body[i].(int32); !ok {
				return nil, makeDBusError(errInvalidArgs, "SetExtents expects (iiiiu)")
			}
		}
		coord, ok := body[4].(uint32)
		if !ok || !validCoordType(coord) {
			return nil, makeDBusError(errInvalidArgs, "SetExtents expects valid coordType")
		}
		return []any{false}, nil
	default:
		return nil, makeDBusError(errInvalidArgs, "SetExtents expects ((iiii)u) or (iiiiu)")
	}
}

func handleSetPosition(body []any) ([]any, error) {
	if _, _, _, err := parsePointCoordArgs(body, "SetPosition"); err != nil {
		return nil, err
	}
	return []any{false}, nil
}

func handleSetSize(body []any) ([]any, error) {
	if len(body) != 2 {
		return nil, makeDBusError(errInvalidArgs, "SetSize expects (ii)")
	}
	_, ok1 := body[0].(int32)
	_, ok2 := body[1].(int32)
	if !ok1 || !ok2 {
		return nil, makeDBusError(errInvalidArgs, "SetSize expects (ii)")
	}
	return []any{false}, nil
}

func (r *connRouter) handleAction(obj routedObject, method string, body []any) ([]any, error) {
	_, _, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceAction) {
		return nil, makeDBusError(errUnknownInterface, actionIface)
	}
	switch method {
	case "GetActions":
		if len(body) != 0 {
			return nil, makeDBusError(errInvalidArgs, "GetActions takes no arguments")
		}
		out := make([]actionInfo, len(node.actions))
		for i, entry := range node.actions {
			out[i] = actionInfo{LocalizedName: entry.name}
		}
		return []any{out}, nil
	case "GetName", "GetLocalizedName":
		entry, ok, err := actionEntryAt(node, body, method)
		if err != nil {
			return nil, err
		}
		if !ok {
			return []any{""}, nil
		}
		return []any{entry.name}, nil
	case "GetDescription", "GetKeyBinding":
		if _, _, err := actionEntryAt(node, body, method); err != nil {
			return nil, err
		}
		return []any{""}, nil
	default:
		return nil, makeDBusError(errUnknownMethod, method)
	}
}

func actionEntryAt(node *pubNode, body []any, method string) (actionEntry, bool, error) {
	if len(body) != 1 {
		return actionEntry{}, false, makeDBusError(errInvalidArgs, method+" expects (i)")
	}
	idx, ok := body[0].(int32)
	if !ok {
		return actionEntry{}, false, makeDBusError(errInvalidArgs, method+" expects (i)")
	}
	if idx < 0 || int(idx) >= len(node.actions) {
		return actionEntry{}, false, nil
	}
	return node.actions[idx], true, nil
}

func (r *connRouter) handleDoAction(obj routedObject, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	if len(env.body) != 1 {
		return nil, makeDBusError(errInvalidArgs, "DoAction expects (i)")
	}
	idx, ok := env.body[0].(int32)
	if !ok {
		return nil, makeDBusError(errInvalidArgs, "DoAction expects (i)")
	}
	if !hasPending || r.terminated.Load() {
		return []any{false}, nil
	}
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if !node.ifaces.has(ifaceAction) {
		return nil, makeDBusError(errUnknownInterface, actionIface)
	}
	if idx < 0 || int(idx) >= len(node.actions) {
		return []any{false}, nil
	}
	if node.actionNodeID == "" || win.queue != pw.queue || r.postDrain == nil {
		return []any{false}, nil
	}
	req := writeRequest{
		kind:         writeDoAction,
		pubEpoch:     win.pubEpoch,
		winEpoch:     win.winEpoch,
		nodeID:       node.id,
		incarnation:  node.incarnation,
		actionNodeID: node.actionNodeID,
		fp:           node.fp,
		actionName:   node.actions[idx].actionName,
	}
	if !pw.queue.submit(pw.seq, req) {
		return []any{false}, nil
	}
	submitted = true
	if r.terminated.Load() {
		return r.finishCanceledOrClaimed(pw, "DoAction interrupted after UI claimed the request")
	}
	r.postDrain(win.winEpoch, pw.queue)
	return r.waitBoolWriteResult(pw, "DoAction")
}

func (r *connRouter) handleGrabFocus(obj routedObject, env callEnvelope) ([]any, error) {
	pw, hasPending := r.takePending(env.msg)
	submitted := false
	defer func() {
		if hasPending && !submitted {
			r.cancelSlot(pw.queue, pw.seq)
		}
	}()
	if len(env.body) != 0 {
		return nil, makeDBusError(errInvalidArgs, "GrabFocus takes no arguments")
	}
	if !hasPending || r.terminated.Load() {
		return []any{false}, nil
	}
	_, win, node, err := r.resolveNode(obj)
	if err != nil {
		return nil, err
	}
	if win.queue != pw.queue || !node.focusable || node.actionNodeID == "" || r.postDrain == nil {
		return []any{false}, nil
	}
	req := writeRequest{
		kind:         writeGrabFocus,
		pubEpoch:     win.pubEpoch,
		winEpoch:     win.winEpoch,
		nodeID:       node.id,
		incarnation:  node.incarnation,
		actionNodeID: node.actionNodeID,
		fp:           node.fp,
	}
	if !pw.queue.submit(pw.seq, req) {
		return []any{false}, nil
	}
	submitted = true
	// Once submitted, a concurrent Terminate may race with UI claiming the slot.
	if r.terminated.Load() {
		return r.finishCanceledOrClaimed(pw, "GrabFocus interrupted after UI claimed the request")
	}
	r.postDrain(win.winEpoch, pw.queue)
	return r.waitBoolWriteResult(pw, "GrabFocus")
}

func (r *connRouter) waitBoolWriteResult(pw pendingWrite, label string) ([]any, error) {
	timer := time.NewTimer(r.callTimeout)
	defer timer.Stop()
	select {
	case res := <-pw.slot.resultCh:
		return writeResultToReply(res)
	case <-timer.C:
		return r.finishCanceledOrClaimed(pw, label+" timed out after UI claimed the request")
	case <-r.done:
		return r.finishCanceledOrClaimed(pw, label+" interrupted after UI claimed the request")
	}
}

func (r *connRouter) finishValueCanceledOrClaimed(pw pendingWrite) ([]any, error) {
	_, _, _, headReady := pw.queue.tryCancelOrInspect(pw.slot)
	r.maybePostDrain(pw.queue, headReady)
	return nil, nil
}

func (r *connRouter) waitValueWriteResult(pw pendingWrite) ([]any, error) {
	timer := time.NewTimer(r.callTimeout)
	defer timer.Stop()
	select {
	case <-pw.slot.resultCh:
		return nil, nil
	case <-timer.C:
		return r.finishValueCanceledOrClaimed(pw)
	case <-r.done:
		return r.finishValueCanceledOrClaimed(pw)
	}
}
