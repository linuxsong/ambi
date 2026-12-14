package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestEditorCompletionReplacementCancelsPress(t *testing.T) {
	release := make(chan struct{})
	value := ""
	h := headless(t, newView(func(*Cx) Element {
		return Div().Padding(10).Child(Editor("q", value).Width(300).
			OnChange(func(_ *Cx, s string) { value = s }).
			Complete(func(_ *Cx, r *CompletionRequest) {
				r.Show([]Completion{{Label: "local"}})
				r.Go(func(ctx context.Context) []Completion {
					select {
					case <-release:
						return []Completion{{Label: "remote"}}
					case <-ctx.Done():
						return nil
					}
				})
			}))
	}))
	h.Focus("q")
	const row = "q/completions/0"
	p, err := h.center(row)
	must(t, err)
	var oldClick func(*Cx)
	h.do(func() {
		oldClick = h.w.presentedNode(row).onClick
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
		if cap := h.w.activeCaptureID(); cap != row {
			t.Errorf("captured %q, want %q", cap, row)
		}
	})
	close(release)
	h.Settle()
	if rows := rowsOf(h, "q"); !slices.Equal(rows, []string{"remote"}) {
		t.Fatalf("replacement rows = %v", rows)
	}
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: p.X, Y: p.Y, Clicks: 1, Button: platform.PointerButtonPrimary})
		oldClick(nil) // a delayed activation must not target the replacement either
	})
	if value != "" || h.Find(row) == nil {
		t.Fatalf("old press accepted %q or closed new list", value)
	}
	must(t, h.Click(row))
	if value != "remote" {
		t.Fatalf("new press accepted %q", value)
	}
	noErrors(t, h)
}

func TestEditorCompletionEmptyLocalThenRemote(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Editor("q", "").Complete(func(_ *Cx, r *CompletionRequest) {
			r.Show(nil)
			r.Go(func(context.Context) []Completion { return []Completion{{Label: "remote"}} })
		})
	}))
	h.Focus("q")
	h.Settle()
	if rows := rowsOf(h, "q"); !slices.Equal(rows, []string{"remote"}) {
		t.Fatalf("rows = %v", rows)
	}
	noErrors(t, h)
}

func TestEditorCompletionCancelOnInvalidation(t *testing.T) {
	for _, reason := range []string{"removed", "disabled", "hidden", "blur", "replaced"} {
		t.Run(reason, func(t *testing.T) {
			cancelled := make(chan struct{})
			var request *CompletionRequest
			var change string
			v := newView(func(*Cx) Element {
				value := ""
				if change == "replaced" {
					value = "new"
				}
				e := Editor("q", value).Disabled(change == "disabled").Hidden(change == "hidden")
				if change != "removed" {
					e.Complete(func(_ *Cx, r *CompletionRequest) {
						request = r
						r.Show([]Completion{{Label: "local"}})
						r.Go(func(ctx context.Context) []Completion {
							<-ctx.Done()
							close(cancelled)
							return []Completion{{Label: "late"}}
						})
					})
				}
				return Div().Column().Child(e).Child(TextField("other", ""))
			})
			h := headless(t, v)
			h.Focus("q")
			if h.Find("q/completions/0") == nil {
				t.Fatal("missing local answer")
			}
			if reason == "blur" {
				h.Focus("other")
			} else {
				h.do(func() { change = reason; h.w.invalidate(v) })
			}
			select {
			case <-cancelled:
			case <-time.After(2 * time.Second):
				t.Fatal("request not cancelled")
			}
			h.do(func() {
				request.Show([]Completion{{Label: "late"}})
				if c := &h.w.states["q"].edit.cmp; c.open || c.pending {
					t.Errorf("completion open=%t pending=%t", c.open, c.pending)
				}
			})
			if rows := rowsOf(h, "q"); len(rows) != 0 {
				t.Fatalf("stale rows = %v", rows)
			}
			noErrors(t, h)
		})
	}
}

func TestEditorCompletionUnmountOnlyAfterCommit(t *testing.T) {
	show, invalid := true, false
	child := newView(func(*Cx) Element { return Div().ID("other") })
	cancelled := make(chan struct{})
	v := newView(func(*Cx) Element {
		d := Div().Column().Child(Embed(child))
		if show {
			d.Child(Editor("q", "").Complete(func(_ *Cx, r *CompletionRequest) {
				r.Go(func(ctx context.Context) []Completion {
					<-ctx.Done()
					close(cancelled)
					return nil
				})
			}))
		}
		if invalid {
			d.Child(Div().ID("dup")).Child(Div().ID("dup"))
		}
		return d
	})
	h := headless(t, v)
	h.Focus("q")
	key := completionTaskKey("q")
	h.do(func() {
		// Another view's task can use the same key.
		(&Cx{w: h.w, view: child}).Task(key, func(ctx context.Context) func(*Cx) {
			<-ctx.Done()
			return nil
		})
		show, invalid = false, true
		h.w.invalidate(v)
	})
	if errs := h.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate element ID") {
		t.Fatalf("expected rejected frame, got %v", errs)
	}
	h.do(func() {
		if h.w.tasks[taskKey{v, key}] == nil {
			t.Error("failed frame cancelled the presented editor's request")
		}
		invalid = false
		h.w.invalidate(v)
	})
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("unmounted editor still waiting for completion")
	}
	h.do(func() {
		if h.w.tasks[taskKey{child, key}] == nil {
			t.Error("unrelated task was cancelled")
		}
	})
}

func TestEditorCompletionDismissTargetsRequest(t *testing.T) {
	showB := true
	v := newView(func(*Cx) Element {
		editor := func(id string) Element {
			return Editor(id, "").Complete(func(_ *Cx, r *CompletionRequest) {
				r.Show([]Completion{{Label: id}})
			})
		}
		d := Div().Column().Child(editor("a"))
		if showB {
			d.Child(editor("b"))
		}
		return d
	})
	h := headless(t, v)
	dismiss := func() (fn func(*Cx)) {
		h.do(func() {
			for _, n := range h.w.presented.root.children {
				if n.layer != nil {
					fn = n.layer.onDismiss
				}
			}
		})
		if fn == nil {
			t.Fatal("missing completion dismissal")
		}
		return fn
	}
	check := func(old func(*Cx)) {
		t.Helper()
		h.do(func() { old(nil) })
		if rows := rowsOf(h, "b"); !slices.Equal(rows, []string{"b"}) {
			t.Fatalf("old dismissal affected new list: %v", rows)
		}
	}
	h.Focus("a")
	oldA := dismiss()
	h.Focus("b")
	check(oldA)
	oldB := dismiss()
	must(t, h.Press("ctrl-space"))
	check(oldB)
	h.do(func() { showB = false; h.w.invalidate(v) })
	h.do(func() { showB = true; h.w.invalidate(v) })
	h.Focus("b")
	check(oldB) // the first request after remount has the original sequence
	noErrors(t, h)
}

func TestEditorCompletionEditMenu(t *testing.T) {
	for _, tt := range []struct {
		name string
		role MenuItemRole
		want string
	}{
		{"undo", MenuItemRoleUndo, ""},
		{"paste", MenuItemRolePaste, "ab!"},
		{"select", MenuItemRoleSelectAll, "ab"},
		{"equalPaste", MenuItemRolePaste, "ab"},
		{"context", 0, "ab"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			value := ""
			h := headless(t, newView(func(*Cx) Element {
				return Editor("q", value).OnChange(func(_ *Cx, s string) { value = s }).
					Complete(func(_ *Cx, r *CompletionRequest) { r.Show([]Completion{{Label: "more"}}) })
			}))
			h.Focus("q")
			h.Type("ab")
			if tt.name == "equalPaste" {
				must(t, h.Press("mod-a"))
				must(t, h.Press("ctrl-space"))
				must(t, h.SetClipboardData(DataPackage{Text: "ab"}))
			} else {
				must(t, h.SetClipboardData(DataPackage{Text: "!"}))
			}
			if h.Find("q/completions/0") == nil {
				t.Fatal("missing initial completion")
			}
			h.do(func() {
				if tt.name == "context" {
					h.w.fieldMenuCommand("q", "a")
				} else {
					h.w.runEditMenuRole(tt.role)
				}
			})
			if rows := rowsOf(h, "q"); len(rows) != 0 || value != tt.want {
				t.Fatalf("rows=%v value=%q, want no list and %q", rows, value, tt.want)
			}
			noErrors(t, h)
		})
	}
}

func TestEditorCompletionEqualReplacementKeepsRedo(t *testing.T) {
	value, changes := "hello", 0
	h := headless(t, newView(func(*Cx) Element {
		return Editor("q", value).OnChange(func(_ *Cx, s string) { value = s; changes++ }).
			Complete(func(_ *Cx, r *CompletionRequest) {
				if r.Trigger == TriggerExplicit {
					r.Show([]Completion{{Label: "he", To: 2}})
				}
			})
	}))
	h.Focus("q")
	h.Type("!")
	must(t, h.Press("mod-z"))
	must(t, h.Press("ctrl-space"))
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	if s, c, a := h.FieldText("q"); s != "hello" || c != 2 || a != 2 || changes != 2 || rowsOf(h, "q") != nil {
		t.Fatalf("after accept: text=%q caret=%d anchor=%d changes=%d", s, c, a, changes)
	}
	must(t, h.Press("mod-shift-z"))
	if value != "hello!" {
		t.Fatalf("redo = %q", value)
	}
	noErrors(t, h)
}
