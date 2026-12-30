// Package agent defines ambi's Agent protocol v2 and a client for it.
//
// An ambi application started with AMBI_AGENT=stdio serves one session on
// stdin/stdout. AMBI_AGENT=unix:<path> serves one session per connection
// on a private Unix socket. On Windows, use a path such as
// %LOCALAPPDATA%\app.sock in a directory owned by the current user, with
// grants only to that user, SYSTEM or Administrators and at least one grant
// inheritable by files. Headless tests get an in-process client from
// dev.Headless.Agent. The transport is JSON Lines:
// each line is one Request or Response, matched by ID.
//
// A session runs hello, windows, observe, act/invoke, wait and screenshot:
//
//   - Hello requests capabilities (CapRead by default; CapInteract,
//     CapMutate, CapSensitive). The application caps what is granted and
//     returns only the named actions within the granted level.
//   - Windows returns the currently open windows (including lazily created
//     tray panels) without resetting session capabilities.
//   - Observe returns the presented semantic tree (Node) and its revision
//     Rev. Rev changes only when semantic content changes, not on bounds
//     or animation.
//   - Act operates on one element by full ID (OpActivate, OpFocus,
//     OpSetValue, OpToggle, OpScrollTo, OpContextMenu, OpSelect,
//     OpDeselect, OpExpand, OpCollapse). It carries the
//     observed Rev and fails with ErrStale if the tree changed since.
//   - Invoke dispatches a named action (see HelloResult.Actions) from a
//     target element or the focus, like a key binding would.
//   - Act and Invoke with the same non-empty RequestID and operation share
//     an in-flight response. Each session caches up to 2048 keyed successes
//     and ErrFailed responses for replay, evicting the oldest entry first
//     (FIFO). Reusing a pending or cached key for a different operation
//     returns ErrBadRequest.
//     An operation may already have run when it times out waiting for the
//     UI to settle. Timeouts are not cached. A retry after timeout, eviction
//     or disconnect may run the operation again.
//   - Wait blocks until the revision advances and/or the window is idle
//     (WaitParams.Idle: no pending frame and no background task) or its
//     UI is stable (WaitParams.Stable: background tasks may still run).
//     Observe reports running background tasks (ObserveResult.Busy).
//   - Screenshot renders the presented frame offscreen as PNG.
//
// Secret text is protected for every session: password fields
// (Node.Secure) never report their value, and below CapSensitive the
// text of Node.Private elements is withheld from observe and blacked out
// in screenshots.
//
// Failures are returned as *Error with one of the Err* codes; see ErrorCode.
package agent

import "encoding/json"

// Protocol is the protocol identifier returned by hello.
const Protocol = "ambi.agent/2"

// Capability levels, from least to most powerful. Each level includes the
// ones below it. They match core.Read, core.Interact, core.Mutate and
// core.Sensitive.
const (
	CapRead      = "read"
	CapInteract  = "interact"
	CapMutate    = "mutate"
	CapSensitive = "sensitive"
)

// Error codes carried in Error.Code.
const (
	// ErrBadRequest: malformed request, unknown method or op, or an op the
	// target does not support.
	ErrBadRequest = "bad_request"
	// ErrNotFound: no such window, element, action, or no handler for the
	// action on the dispatch path.
	ErrNotFound = "not_found"
	// ErrStale: the act request's Rev is not the current revision; observe
	// again.
	ErrStale = "stale"
	// ErrDenied: hello was not called or the session lacks the capability.
	ErrDenied = "denied"
	// ErrDisabled: the target is disabled or behind a modal dialog.
	ErrDisabled = "disabled"
	// ErrFailed: the operation failed, typically because its handler
	// returned an error.
	ErrFailed = "failed"
	// ErrTimeout: wait timed out, or act or invoke waited five seconds for
	// the UI to settle. Side effects may already have occurred.
	ErrTimeout = "timeout"
)

// Act operations (ActParams.Op). Node.Actions lists the ones an element
// supports.
const (
	// OpActivate clicks a button, checkbox, list row or other activatable
	// element.
	OpActivate = "activate"
	// OpFocus moves keyboard focus to a focusable element. Focusing a List,
	// Table or Tree item moves to the row as an arrow key would.
	OpFocus = "focus"
	// OpSetValue sets an editable control's value. ActParams.Value is a JSON
	// string. A date field takes YYYY-MM-DD and a time field takes HH:MM or
	// HH:MM:SS according to its precision. An empty string clears either
	// field. A date or time segment takes a decimal integer.
	// The operation needs CapMutate, or CapSensitive for a Node.Secure field.
	OpSetValue = "set_value"
	// OpToggle activates a checkable element (checkbox, switch, radio).
	OpToggle = "toggle"
	// OpScrollTo scrolls the element into view.
	OpScrollTo = "scroll_to"
	// OpContextMenu opens the element's context menu, as a right click on
	// its center would.
	OpContextMenu = "context_menu"
	// OpSelect adds a list, table or tree row to the selection, and
	// OpDeselect removes it; both need CapInteract and do nothing when the
	// row is already in that state. In a container without Multiselectable
	// OpSelect selects only the row, as a click does, and there is no
	// OpDeselect.
	OpSelect   = "select"
	OpDeselect = "deselect"
	// OpExpand and OpCollapse expand and collapse a node with Expanded (a
	// tree item, a disclosure button) and do nothing when it is already in
	// that state. A tree item's need CapInteract; another node's activate
	// it and need what OpActivate needs.
	OpExpand   = "expand"
	OpCollapse = "collapse"
)

// Request is one client message.
type Request struct {
	ID     int64           `json:"id"`               // echoed in the Response
	Method string          `json:"method"`           // hello, windows, observe, act, invoke, wait or screenshot
	Params json.RawMessage `json:"params,omitempty"` // the method's *Params value
}

// Response answers the Request with the same ID and exactly one of Result or Error.
type Response struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"` // the method's *Result value on success
	Error  *Error          `json:"error,omitempty"`  // non-nil on failure
}

// Error is a protocol error.
type Error struct {
	Code    string `json:"code"`    // one of the Err* constants
	Message string `json:"message"` // human-readable detail
}

// Error returns "code: message".
func (e *Error) Error() string { return e.Code + ": " + e.Message }

// HelloParams opens a session.
type HelloParams struct {
	Client       string   `json:"client"`                 // free-form client name
	Capabilities []string `json:"capabilities,omitempty"` // requested Cap* levels; the highest allowed one is granted
}

// HelloResult describes the application.
type HelloResult struct {
	Protocol string       `json:"protocol"` // Protocol
	App      string       `json:"app"`      // application name (os.Args[0])
	Windows  []WindowInfo `json:"windows"`  // open windows
	Granted  []string     `json:"granted"`  // granted levels, from CapRead up to the highest
	Actions  []ActionInfo `json:"actions"`  // named actions within the granted capability
}

// WindowsResult reports the currently open windows, including lazily created
// tray panels.
type WindowsResult struct {
	Windows []WindowInfo `json:"windows"`
}

// WindowInfo.Kind values. Regular top-level windows leave Kind empty.
const (
	// WindowKindDialog marks a secondary dialog window.
	WindowKindDialog = "dialog"
	// WindowKindUtility marks a floating tool or inspector window.
	WindowKindUtility = "utility"
	// WindowKindTrayPanel marks a popup panel attached to a system tray item.
	WindowKindTrayPanel = "tray_panel"
)

// WindowInfo.Modal values. Non-modal windows leave Modal empty.
const (
	// WindowModalWindow marks a window-modal dialog blocking its parent and ancestors.
	WindowModalWindow = "window"
	// WindowModalApplication marks an application-modal dialog blocking all other windows.
	WindowModalApplication = "application"
)

// WindowInfo identifies a window.
type WindowInfo struct {
	ID     string `json:"id"` // used as the Window field of other requests
	Title  string `json:"title"`
	Kind   string `json:"kind,omitempty"`   // empty for regular windows; WindowKindDialog, WindowKindUtility, or WindowKindTrayPanel
	Hidden bool   `json:"hidden,omitempty"` // hidden by the application (in the tray); act is limited there
	Parent string `json:"parent,omitempty"` // owning parent window ID, if any
	Modal  string `json:"modal,omitempty"`  // empty when non-modal; WindowModalWindow or WindowModalApplication
}

// ActionInfo describes a registered named action.
type ActionInfo struct {
	Name       string `json:"name"`       // InvokeParams.Action
	Capability string `json:"capability"` // Cap* level required to invoke it
	HasArg     bool   `json:"has_arg"`    // the action takes a JSON argument (InvokeParams.Arg)
}

// ObserveParams selects a window ("" = the first window) and optionally a
// subtree (Root, an element ID) and a depth limit to keep large trees
// small: MaxDepth > 0 keeps that many levels below the root (1: the root
// and its children).
type ObserveParams struct {
	Window   string `json:"window,omitempty"`
	Root     string `json:"root,omitempty"`
	MaxDepth int    `json:"max_depth,omitempty"`
}

// ObserveResult is the presented semantic tree of a window.
type ObserveResult struct {
	Window string `json:"window"`          // window ID
	Rev    uint64 `json:"rev"`             // semantic revision; pass it to act
	Frame  uint64 `json:"frame"`           // generation of the presented frame
	Focus  string `json:"focus,omitempty"` // full ID of the focused element
	Tree   *Node  `json:"tree"`            // the window root, or the requested subtree
	// Busy reports background work of the window that has not finished
	// (Cx.Task, Resource[T], async clipboard, and async system operations in
	// the core package), Tasks how many. The tree
	// may change when it completes; wait with Idle to wait for it.
	Busy  bool `json:"busy,omitempty"`
	Tasks int  `json:"tasks,omitempty"`
}

// ActParams operates on one element.
type ActParams struct {
	Window    string          `json:"window,omitempty"`     // window ID; "" = the first window
	Rev       uint64          `json:"rev"`                  // revision from the last observe; must be current
	Target    string          `json:"target"`               // full element ID
	Op        string          `json:"op"`                   // one of the Op* constants
	Value     json.RawMessage `json:"value,omitempty"`      // JSON string for OpSetValue
	RequestID string          `json:"request_id,omitempty"` // optional session replay key (2048 entries, FIFO, timeouts excluded)
}

// InvokeParams dispatches a named action from Target (or the focus).
// While no window is open, an invoke without Window and Target runs the
// application-level handler of the action.
type InvokeParams struct {
	Window    string          `json:"window,omitempty"`     // window ID; "" = the first window
	Action    string          `json:"action"`               // action name
	Arg       json.RawMessage `json:"arg,omitempty"`        // JSON argument for typed actions
	Target    string          `json:"target,omitempty"`     // full element ID to dispatch from; "" = the focus (or root)
	RequestID string          `json:"request_id,omitempty"` // optional session replay key (2048 entries, FIFO, timeouts excluded)
}

// ActResult is returned by act and invoke once the resulting frame is
// presented.
type ActResult struct {
	OK  bool   `json:"ok"`  // always true; failures are returned as *Error
	Rev uint64 `json:"rev"` // semantic revision after the operation
}

// WaitParams waits until the window's rev exceeds AfterRev (when non-zero)
// and, if Idle, until no work is pending, or, if Stable, until no frame is
// pending. Frames that only advance animations (spinners) never count as
// pending. Stable suits observing a window while a slow load runs (the
// observe result reports it as Busy); Idle waits for the load too.
type WaitParams struct {
	Window    string `json:"window,omitempty"`     // window ID; "" = the first window
	AfterRev  uint64 `json:"after_rev,omitempty"`  // wake when the revision exceeds this; 0 = no condition
	Idle      bool   `json:"idle,omitempty"`       // also wait for no pending frame or background task
	Stable    bool   `json:"stable,omitempty"`     // also wait for no pending frame; ignored with Idle
	TimeoutMS int    `json:"timeout_ms,omitempty"` // fails with ErrTimeout after this; <= 0 means 5000
}

// WaitResult reports the rev at wake-up.
type WaitResult struct {
	Rev uint64 `json:"rev"`
}

// ScreenshotParams selects a window ("" = the first window).
type ScreenshotParams struct {
	Window string `json:"window,omitempty"`
}

// ScreenshotResult is the presented frame rendered offscreen as PNG.
type ScreenshotResult struct {
	Rev    uint64 `json:"rev"`    // semantic revision of the window
	Width  int    `json:"width"`  // in physical pixels
	Height int    `json:"height"` // in physical pixels
	PNG    []byte `json:"png"`    // base64 in JSON
}

// InlineSemanticSpan identifies an inline semantic sub-range within a Node's
// Label as UTF-8 byte offsets [Start, End).
type InlineSemanticSpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Role  string `json:"role"`
}

// Node is one semantic node. Bounds are logical window coordinates.
type Node struct {
	ID    string `json:"id,omitempty"`    // full element ID; empty for anonymous text and images
	Role  string `json:"role"`            // ui.Role value, e.g. "button", "textfield"
	Label string `json:"label,omitempty"` // accessible name; full text for text nodes
	Value string `json:"value,omitempty"` // current value of fields, sliders, comboboxes
	// ValueText is the localized, human-readable value of a range control.
	ValueText string `json:"value_text,omitempty"`
	// Description is supplementary text: a dialog's message, a field's help
	// or error text, or the tooltip of an element that has a label.
	Description string `json:"description,omitempty"`
	// Placeholder is a text field's hint shown while it is empty; omitted
	// when it is also the Label (a field labeled by its placeholder).
	Placeholder string `json:"placeholder,omitempty"`
	// Min and Max bound the Value, a number, of a range control (slider,
	// split divider); nil when not a range control or not published (a
	// split divider's Max depends on layout).
	Min     *float64   `json:"min,omitempty"`
	Max     *float64   `json:"max,omitempty"`
	Bounds  [4]float32 `json:"bounds"`            // x, y, width, height
	Checked *bool      `json:"checked,omitempty"` // nil unless checkable
	// Mixed marks a checkbox in the mixed state (some of what it controls
	// is checked); Checked is then false and toggling checks it.
	Mixed    bool  `json:"mixed,omitempty"`
	Expanded *bool `json:"expanded,omitempty"` // tree items, disclosure buttons
	// HasPopup is the kind of popup the node opens when activated: "menu",
	// "listbox" or "dialog"; empty when it opens none.
	HasPopup string `json:"has_popup,omitempty"`
	// Multiselectable marks a collection with multiple selection. Count
	// includes virtualized items: list/table rows, a tree's visible rows,
	// a grid's cells, or the items of a menu radio group.
	Multiselectable bool `json:"multiselectable,omitempty"`
	Count           *int `json:"count,omitempty"`
	// Grid dimensions cover the entire model, including unbuilt rows.
	// RowIndex is the absolute row of a row group or gridcell; ColumnIndex
	// is a gridcell's logical column. Both are zero-based.
	RowCount    *int `json:"row_count,omitempty"`
	ColumnCount *int `json:"column_count,omitempty"`
	RowIndex    *int `json:"row_index,omitempty"`
	ColumnIndex *int `json:"column_index,omitempty"`
	// Index is the zero-based model index of a row or gridcell, or the
	// zero-based position of a menu radio item within its group. Level
	// is a tree item's depth, 1 for the top level (0: not a tree item).
	Index    *int `json:"index,omitempty"`
	Level    int  `json:"level,omitempty"`
	Disabled bool `json:"disabled,omitempty"`
	// ReadOnly marks a text field whose value can be focused, selected and
	// copied but not changed: it has no set_value.
	ReadOnly bool `json:"read_only,omitempty"`
	// Required marks a form control the application requires a value for;
	// Invalid one whose value failed the application's validation, with the
	// error in Description. The framework validates nothing itself.
	Required bool `json:"required,omitempty"`
	Invalid  bool `json:"invalid,omitempty"`
	// Orientation publishes "horizontal" or "vertical" for oriented controls
	// such as toolbars, split dividers, sliders and resize handles.
	Orientation string `json:"orientation,omitempty"`
	// SortDirection publishes "ascending" or "descending" on a sorted table
	// column header; omitted when unsorted.
	SortDirection string `json:"sort_direction,omitempty"`
	// Live publishes "off", "polite" or "assertive" for live-region
	// announcements; empty when unset.
	Live string `json:"live,omitempty"`
	// LiveAtomic reports whether assistive technologies should present the
	// entire live region as a whole when changes occur within it.
	LiveAtomic bool `json:"live_atomic,omitempty"`
	Focused    bool `json:"focused,omitempty"`
	Selected   bool `json:"selected,omitempty"`
	// Secure marks a password field: its Value and ValueText are never
	// reported (to any session or to accessibility), and set_value needs
	// CapSensitive.
	Secure bool `json:"secure,omitempty"`
	// Modal marks the root of a modal scope (a dialog): while it is shown,
	// acting on a node outside it fails with code "disabled".
	Modal bool `json:"modal,omitempty"`
	// Busy marks a control whose operation is in progress (such as a loading
	// button): activation actions are withheld while it stays busy.
	Busy bool `json:"busy,omitempty"`
	// Private marks an element (or a descendant of one) whose text the
	// application declared private: sessions below CapSensitive get it
	// without Label, InlineSemantics, Value, ValueText, Description,
	// Placeholder, Min, Max and Options, and their screenshots show its bounds
	// as an opaque block. Roles, IDs, bounds, states and actions stay, so
	// Agents can still navigate and operate it.
	Private bool `json:"private,omitempty"`
	// Actions lists the supported Op* values followed by the names of
	// named actions handled on this element and filtered to the session's
	// live effective capability. Built-in operations omit increment,
	// decrement, and scroll_to; scroll_to is accepted on any visible live
	// node without appearing in Actions.
	Actions []string `json:"actions,omitempty"`
	// Options lists a select's choices or a text field's suggestions. A
	// searchbox with suggestions configured reports an empty array when
	// none are available. Without suggestions the member is omitted.
	Options []string `json:"options,omitzero"`
	// InlineSemantics lists UTF-8 byte sub-ranges [Start, End) within Label
	// carrying inline semantic roles (for example "code" or "mark"), when
	// Label was not explicitly overridden.
	InlineSemantics []InlineSemanticSpan `json:"inline_semantics,omitempty"`
	// LabelledBy lists public agent.Node.ID targets from the window's full
	// semantic tree that label this node. Anonymous targets are omitted here,
	// though their one-hop derived text still contributes to Label. Targets may
	// lie outside a subtree pruned by ObserveParams.Root or MaxDepth.
	LabelledBy []string `json:"labelled_by,omitempty"`
	// DescribedBy lists public agent.Node.ID targets from the window's full
	// semantic tree that describe this node. Anonymous targets are omitted here,
	// though their one-hop derived text still contributes to Description.
	DescribedBy []string `json:"described_by,omitempty"`
	Children    []*Node  `json:"children,omitempty"`
}

// Find returns the node with the given ID in the subtree, or nil.
func (n *Node) Find(id string) *Node {
	if n == nil {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, c := range n.Children {
		if f := c.Find(id); f != nil {
			return f
		}
	}
	return nil
}

// Prune returns a copy of the subtree limited to depth levels below n:
// Prune(1) keeps n and its children (depth <= 0 means unlimited).
// Truncated nodes keep no children.
func (n *Node) Prune(depth int) *Node {
	if n == nil || depth <= 0 {
		return n
	}
	return n.prune(depth)
}

func (n *Node) prune(levels int) *Node {
	c := *n
	c.Children = nil
	if levels > 0 {
		for _, k := range n.Children {
			if k == nil {
				continue
			}
			c.Children = append(c.Children, k.prune(levels-1))
		}
	}
	return &c
}

// Walk calls fn for every node in depth-first order.
func (n *Node) Walk(fn func(*Node)) {
	if n == nil {
		return
	}
	fn(n)
	for _, c := range n.Children {
		c.Walk(fn)
	}
}
