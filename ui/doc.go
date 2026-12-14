// Package ui is ambi's application API: retained views, chained-style
// elements laid out with flexbox, controls, actions, focus, semantics and
// windows. Applications import only this package (and package agent to
// drive an application from outside).
//
// # Entry points
//
// Run starts the application on the main thread and calls setup, which
// opens windows with App.OpenWindow and installs menus and key bindings.
// NewHeadless runs the same views without a display for tests.
//
//	type Counter struct{ count int }
//
//	func (c *Counter) Render(cx *ui.Cx) ui.Element {
//		return ui.Div().Column().Gap(12).Padding(24).
//			Child(ui.Text(fmt.Sprintf("Count: %d", c.count))).
//			Child(ui.Button("inc", "Increment").OnClick(func(cx *ui.Cx) { c.count++ }))
//	}
//
//	func main() {
//		ui.Run(ui.AppOptions{}, func(app *ui.App) {
//			app.OpenWindow(ui.WindowOptions{Title: "Counter", Width: 360, Height: 240}, &Counter{})
//		})
//	}
//
// # Views and elements
//
// A View is a stateful value (normally a struct pointer) whose Render
// returns a fresh Element tree. Elements are plain data with no state
// between frames; the framework keeps per-element state (hover, focus,
// scroll offsets, text editing) by element ID. Embed nests another view,
// which re-renders only when it is invalidated itself.
//
// A view re-renders after any of its event or action handlers runs. For
// changes made elsewhere call Cx.Notify (or Cx.NotifyView); from other
// goroutines use Cx.Handle and Handle.Update, or Handle.Go for background
// work. All rendering and handlers run on the single UI thread.
//
// Interactive elements need an ID, unique among the children of the
// nearest ancestor with an ID. Full IDs are slash-separated paths
// ("todo/items/42/done") used by tests, Agents and Cx.Focus alike. To
// focus or scroll an element from code, attach a Ref (.Ref(&v.field) on
// any element, then v.field.Focus(cx)): unlike a full ID it survives
// changes to the element's ancestors.
//
// Every element type has the same chained style setters as Style
// (generated in style_gen.go; they are documented once on Style), named
// after CSS flexbox properties, plus HoverStyle, ActiveStyle, FocusStyle
// and DisabledStyle for state-dependent refinements.
//
//   - Elements: Div, Text, Rich (styled spans), Button, Checkbox (also
//     .Switch()), Radio, Slider, RangeSlider, TextField, TextArea, Editor
//     (decorations and completion), Select, List, Table (Col, TextCol), Image,
//     Icon, Overlay (modal), Anchored (popups), Spacer, Divider, Embed,
//     Canvas (custom drawing with a Painter: Fill*/Stroke*/ClipRect/DrawText/DrawImage
//     shapes, paths, strokes, gradients, text, and images).
//   - Behaviour on Div: OnClick, Action, On (action handlers), OnKeyDown,
//     Focusable, Draggable/OnDrop, OnDrag, OnPointerDown/Move/Up/Cancel/Enter/Leave,
//     OnScroll, ContextMenu (popup
//     menu; ButtonElement.Menu for menu buttons), OnContextMenu, Tooltip, Modal,
//     Role and Label (semantics).
//   - Context in Render, Build and handlers: Cx (Focus, Dispatch,
//     ScrollIntoView, ScrollTo, Notify, Handle, Theme, App, Window,
//     WindowSize).
//
// # Actions
//
// An action is a named command with a Capability: NewAction, or
// NewActionOf for a typed argument. Buttons, menu items (App.SetMenus),
// key bindings (Key, App.BindKeys), accessibility and Agents all trigger
// actions the same way: the call is dispatched from the triggering (or
// focused) element up its ancestors to the first handler registered with
// DivElement.On. Handlers may return an error; wrap ErrInvalidInput for
// validation failures already shown to the user.
//
// # Agents and testing
//
// The presented semantic tree (roles, labels, values, states, available
// actions) is shared by Agents, accessibility and tests. Started with
// AMBI_AGENT=stdio or AMBI_AGENT=unix:<path>, any application serves the
// Agent protocol defined in package agent: observe the tree, act on
// elements by ID, invoke named actions up to the session's Capability
// (App.SetAgentCapability), wait and take screenshots.
//
// On Windows, unix:<path> accepts paths such as %LOCALAPPDATA%\app.sock
// (expand the environment variable in the shell). The parent directory
// must belong to the current user and grant access only to that user,
// SYSTEM or Administrators, with a grant inheritable by files. The full
// path can occupy at most 107 UTF-8 bytes.
//
// NewHeadless returns a Headless window for tests: Click, Type, Press,
// DragTo, Find, Settle, Screenshot, and Agent for an in-process
// agent.Client speaking the same protocol.
//
// See docs/GUIDE.md for a task-oriented guide.
package ui
