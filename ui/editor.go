package ui

import "context"

// EditorElement is a multi-line text input with decorations (styled ranges, for
// example syntax colors) and completion, for query boxes and small code
// inputs. Like every text input it is drawn by ambi on every platform,
// input method composition included. Create it with Editor().
//
// Like TextField it reports only committed text (never during input method
// composition). When the user leaves the editor while composing, macOS commits
// the composition (as its text views do) and X11 discards it.
type EditorElement struct {
	base
	value         string
	bind          *fieldBinding
	placeholder   string
	rows, maxRows int
	submitOnEnter bool
	readOnly      bool
	acceptsTab    bool
	onSubmit      func(cx *Cx)
	action        ActionCall
	onChange      func(cx *Cx, value string)
	onPaste       func(cx *Cx, formats DataFormat) bool
	onKeyDown     func(cx *Cx, e KeyEvent) bool
	decorations   func(text string) []Decoration
	complete      func(cx *Cx, r *CompletionRequest)
	completionRow func(cx *Cx, it Completion, selected bool) Element
}

func (*EditorElement) isElement() {}

// Editor returns a controlled editor showing value, one line high unless Rows
// or MaxRows say otherwise. Handle OnChange to update the displayed text, or
// pass "" with Bind(*Value[string]). Lines wrap at the editor's width and
// scroll vertically. Enter inserts a newline and mod-Enter submits, as in
// TextArea, unless SubmitOnEnter is set.
func Editor(id, value string) *EditorElement {
	return &EditorElement{base: base{id: id}, value: value, rows: 1}
}

// Bind connects the editor to v for two-way reactive updates anchored to this
// field rather than its enclosing View. Pass "" as the initial value when
// using Bind; setting both a non-empty initial value and Bind is a frame error.
func (e *EditorElement) Bind(v *Value[string]) *EditorElement {
	if v == nil {
		e.bind = nil
		return e
	}
	if e.bind == nil {
		e.bind = &fieldBinding{el: e, bind: v}
	} else {
		e.bind.bind = v
	}
	return e
}

func (e *EditorElement) fieldBind() *fieldBinding { return e.bind }
func (e *EditorElement) initialText() string      { return e.value }
func (e *EditorElement) fieldKindName() string    { return "Editor" }
func (e *EditorElement) lowerResolved(b *builder, _ string, value string, bind *Value[string]) *DivElement {
	return e.lowerWithMetrics(b.th, value, bind, b.controlMetrics(&e.style), b.formReadOnly())
}

// Placeholder sets the hint shown while the value is empty.
func (e *EditorElement) Placeholder(s string) *EditorElement { e.placeholder = s; return e }

// Rows sets the visible height in lines (default 1).
func (e *EditorElement) Rows(n int) *EditorElement { e.rows = max(1, n); return e }

// MaxRows lets the editor grow with its content from Rows up to n lines;
// longer text scrolls.
func (e *EditorElement) MaxRows(n int) *EditorElement { e.maxRows = n; return e }

// SubmitOnEnter makes Enter submit and Shift-Enter insert a newline.
func (e *EditorElement) SubmitOnEnter() *EditorElement { e.submitOnEnter = true; return e }

// ReadOnly makes the value unchangeable while keeping decorations,
// selection, copying, scrolling and OnKeyDown active.
func (e *EditorElement) ReadOnly(readOnly bool) *EditorElement { e.readOnly = readOnly; return e }

// AcceptsTab configures whether Tab indents and Shift-Tab unindents when
// the editor is editable (default false, preserving Tab focus navigation).
// Ctrl-Tab and Ctrl-Shift-Tab move focus out when unhandled by ancestors
// or application key bindings.
func (e *EditorElement) AcceptsTab(accept bool) *EditorElement { e.acceptsTab = accept; return e }

// OnSubmit runs fn when the user submits (mod-Enter, or Enter with
// SubmitOnEnter).
func (e *EditorElement) OnSubmit(fn func(cx *Cx)) *EditorElement { e.onSubmit = fn; return e }

// Action dispatches call when the user submits.
func (e *EditorElement) Action(call ActionCall) *EditorElement { e.action = call; return e }

// OnChange runs fn after every committed edit.
func (e *EditorElement) OnChange(fn func(cx *Cx, value string)) *EditorElement {
	e.onChange = fn
	return e
}

// OnPaste runs fn when the user pastes into the editor (mod-v, Edit > Paste),
// before the default text paste, with the formats the clipboard holds.
// Returning true means fn handled the paste and no text is inserted; read
// the content with App.ReadClipboard, for example to attach an image.
func (e *EditorElement) OnPaste(fn func(cx *Cx, formats DataFormat) bool) *EditorElement {
	e.onPaste = fn
	return e
}

// OnKeyDown runs fn for keys the open completion list does not take, before
// the editor's own editing keys; fn returns true when it consumed the key.
// Use it for keys that would otherwise move the caret, for example Up and
// Down browsing a query history while the caret is on the first or last
// line (see Cx.EditorSelection).
func (e *EditorElement) OnKeyDown(fn func(cx *Cx, e KeyEvent) bool) *EditorElement {
	e.onKeyDown = fn
	return e
}

// Decorations styles parts of the text without changing it, for example to
// color syntax or underline an error: fn receives the committed text and
// returns decorations of byte ranges (see Decorate). They may overlap and
// come in any order; where they overlap, each property comes from the last
// decoration that sets it. Text outside them keeps the editor's style.
// Decorations change only how the text is drawn, not the value, undo or
// what Agents see. An input method composition is drawn without them:
// decorations after it move with the text, and one around it is split.
//
// fn may be called on every frame and should be fast and side-effect free.
// Decorations out of range or splitting a character are dropped and
// reported to App.OnError.
func (e *EditorElement) Decorations(fn func(text string) []Decoration) *EditorElement {
	e.decorations = fn
	return e
}

// Complete shows completions: fn is called when the user types, deletes,
// focuses the editor or asks for completions (Ctrl-Space; Option-Escape or
// F5 on macOS), and answers with CompletionRequest.Show or Go. It is not
// called for pastes, undo and redo, during input method composition or
// when the value is changed by the application or an Agent.
//
// The list opens below the caret (above it when there is no room) with no
// item selected. Up and Down select, Enter accepts the selected item (with
// none selected Enter does what it would do without the list), a click
// accepts the clicked item, and Escape closes the list. Moving the caret,
// leaving the editor and submitting close it too.
func (e *EditorElement) Complete(fn func(cx *Cx, r *CompletionRequest)) *EditorElement {
	e.complete = fn
	return e
}

// CompletionRow builds the content of the completion list's rows in place
// of the default (the label, its Matched parts emphasized, and the
// detail). fn receives the item, with Matched sorted, merged and valid, and
// whether it is selected; MatchedSpans helps to style the matched parts.
//
// The editor still provides each row (selection background, hover, a
// click accepting the item, horizontal padding and a minimum height; taller
// content makes the row taller), the keys, scrolling, placement and
// semantics. The content uses the window's text style, not the editor's
// font, and should hold no interactive elements: a click anywhere on the
// row accepts the item. fn is called on every frame the list is open and
// should be fast and side-effect free.
func (e *EditorElement) CompletionRow(fn func(cx *Cx, it Completion, selected bool) Element) *EditorElement {
	e.completionRow = fn
	return e
}

// Disabled makes the editor unfocusable and turns off user editing and
// scrolling; Cx.ScrollTo still positions it.
func (e *EditorElement) Disabled(disabled bool) *EditorElement { e.disabled = disabled; return e }

// Label sets the semantic label (defaults to the placeholder).
func (e *EditorElement) Label(label string) *EditorElement {
	e.label, e.hasLabel = label, true
	return e
}

// Invalid marks the editor as having failed validation.
func (e *EditorElement) Invalid(invalid bool) *EditorElement { e.setInvalid(invalid); return e }

// editorSpec is what an Editor adds to a multi-line text field.
type editorSpec struct {
	submitOnEnter bool
	onKeyDown     func(cx *Cx, e KeyEvent) bool
	decorations   func(text string) []Decoration
	complete      func(cx *Cx, r *CompletionRequest)
	completionRow func(cx *Cx, it Completion, selected bool) Element
}

func (e *EditorElement) lowerWith(th *Theme, value string, bind *Value[string]) *DivElement {
	return e.lowerWithMetrics(th, value, bind, effectiveMetrics(th, ControlSizeRegular, 1), false)
}

func (e *EditorElement) lowerWithMetrics(th *Theme, value string, bind *Value[string], m controlMetrics, formReadOnly bool) *DivElement {
	d := (&TextAreaElement{base: e.base, value: value, placeholder: e.placeholder, rows: e.rows, maxRows: e.maxRows,
		onSubmit: e.onSubmit, action: e.action, onChange: e.onChange, onPaste: e.onPaste,
		readOnly: e.readOnly, acceptsTab: e.acceptsTab}).lowerWithMetrics(th, value, bind, m, formReadOnly)
	d.tf.editor = &editorSpec{submitOnEnter: e.submitOnEnter,
		onKeyDown: e.onKeyDown, decorations: e.decorations, complete: e.complete, completionRow: e.completionRow}
	return d
}

// Decoration styles a range of an Editor's text (see EditorElement.Decorations).
// Create it with Decorate. Properties it does not set keep the editor's
// style, or come from an earlier decoration of the same text.
type Decoration struct {
	start, end int
	weight     Weight // 0: not set
	color      Color
	hasColor   bool
	italic     bool
	underline  bool
	strike     bool
}

// Decorate returns a decoration of the bytes [start, end) of an Editor's
// text; both offsets must be on character boundaries.
func Decorate(start, end int) Decoration { return Decoration{start: start, end: end} }

// TextColor sets the color of the text, its underline and strikethrough.
func (d Decoration) TextColor(c Color) Decoration { d.color, d.hasColor = c, true; return d }

// Bold sets the bold weight.
func (d Decoration) Bold() Decoration { d.weight = Bold; return d }

// FontWeight sets the font weight, like Style.FontWeight.
func (d Decoration) FontWeight(w Weight) Decoration { d.weight = w; return d }

// Italic uses the italic face of the font (or slants it when the font has
// none).
func (d Decoration) Italic() Decoration { d.italic = true; return d }

// Underline draws a line under the text.
func (d Decoration) Underline() Decoration { d.underline = true; return d }

// Strikethrough draws a line through the text.
func (d Decoration) Strikethrough() Decoration { d.strike = true; return d }

// CompletionTrigger tells why an Editor asks for completions.
type CompletionTrigger uint8

// Completion triggers.
const (
	TriggerTyping   CompletionTrigger = iota + 1 // text was typed or committed by an input method
	TriggerDeleting                              // Backspace or Delete removed text
	TriggerFocus                                 // the editor got focus
	TriggerExplicit                              // the user asked, or an accepted item has Retrigger
)

// CompletionRequest is one request for completions. Answer it with Show,
// Go or both; a request answered with neither closes the list.
type CompletionRequest struct {
	Text    string // the committed text
	Caret   int    // the caret, a byte offset into Text
	Trigger CompletionTrigger

	w           *windowRuntime
	key         completionID
	dispatching bool // Show(nil) can still be followed by Go in the callback
}

// Show shows items now (an empty list closes it).
func (r *CompletionRequest) Show(items []Completion) { r.w.showCompletions(r, items) }

// Go computes items on a new goroutine and shows them when work returns,
// replacing what Show showed; until then the previous list stays visible
// but cannot be accepted. ctx is cancelled, and the result dropped, when
// the request is superseded (the user typed on), the list closes or the
// editor loses focus; debounce by waiting on ctx. While work runs the
// window counts as busy, like Cx.Task.
func (r *CompletionRequest) Go(work func(ctx context.Context) []Completion) {
	r.w.goCompletions(r, work)
}

// Completion is an item of an Editor's completion list. Accepting it
// replaces the bytes [From, To) of the request's Text with Insert (Label
// when empty) and puts the caret after it. From and To are usually the
// start of the word before the caret and the caret.
type Completion struct {
	Label  string // shown in the list
	Detail string // secondary text, shown dimmed on the right
	From   int
	To     int
	Insert string
	// Retrigger asks for completions again after the item is accepted
	// (TriggerExplicit), for example to continue with a field name after
	// inserting "AND ".
	Retrigger bool
	// Info builds details shown next to the list while the item is
	// selected (a function's signature, description and example).
	Info func() Element
	// Matched lists the parts of Label that match what the user typed,
	// emphasized in the list. FilterCompletions sets it; ranges out of
	// Label or splitting a character are dropped and reported to
	// App.OnError.
	Matched []TextRange
}

// TextRange is the bytes [Start, End) of a text.
type TextRange struct{ Start, End int }

// EditorSelection returns the selection of the Editor with full ID id as
// byte offsets into its committed text (start == end for a caret). ok is
// false when there is no such editor or it has no editing state yet (it
// was never focused).
func (cx *Cx) EditorSelection(id string) (start, end int, ok bool) {
	w := cx.w
	f := w.presented
	if f == nil {
		return 0, 0, false
	}
	n := f.byID.get(id)
	if n == nil || n.tf == nil || n.tf.editor == nil {
		return 0, 0, false
	}
	st := w.states[n.id]
	if st == nil || st.edit == nil {
		return 0, 0, false
	}
	ed := w.fieldEdit(n)
	a, b := ed.selRange()
	return a, b, true
}
