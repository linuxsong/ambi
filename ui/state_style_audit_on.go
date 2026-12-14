//go:build ambi_metrics

package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
)

// The ADR-095 stage 0 state style audit (D3562). With AMBI_STATE_STYLE_AUDIT
// set to a directory, every built element with an ID evaluates each of its
// state callbacks on its own, applied to the style the element has without
// that state, and records the callback's source site and whether the change
// is paint-level (paintCompatible) or layout-level. Records go to
// <dir>/audit-<pid>.tsv, one line per distinct site, element kind, state,
// class and changed fields; internal/cmd/state-style-audit runs the tests
// and summarizes them.
var stateStyleAuditDir = os.Getenv("AMBI_STATE_STYLE_AUDIT")

var stateStyleAuditEnabled = stateStyleAuditDir != ""

var stateStyleAudit struct {
	sync.Mutex
	seen map[string]bool
	out  *os.File
}

// stateStyleAuditRoot is the module directory with a trailing slash.
var stateStyleAuditRoot = func() string {
	if _, self, _, ok := runtime.Caller(0); ok {
		return filepath.ToSlash(filepath.Dir(filepath.Dir(self))) + "/"
	}
	return ""
}()

// auditDivStateStyles audits d's state callbacks. control marks elements that
// read their whole element state (text fields, lists, menus and the like).
func (b *builder) auditDivStateStyles(d *DivElement, parent *node, disabled, control bool) {
	if b.w.verifying() {
		return
	}
	var parentStyle *Style
	if parent != nil {
		parentStyle = &parent.style
	}
	resolve := func(state divStyleState) Style {
		s, _ := resolveDivStyleWithMask(d, parentStyle, rootSizingNone, b.th, state, evaluateStateStyle)
		return s
	}
	kind := "div"
	if control {
		kind = "control"
	}
	base := resolve(divStyleState{Disabled: disabled})
	if !disabled {
		auditStateStyles(kind, "hover", base, d.defStates.hover, d.st.hover)
		if len(d.defStates.active) != 0 || len(d.st.active) != 0 {
			auditStateStyles(kind, "press", resolve(divStyleState{Hovered: true}), d.defStates.active, d.st.active)
		}
	}
	auditStateStyles(kind, "focus", base, d.defStates.focus, d.st.focus)
	auditStateStyles(kind, "dragging", base, d.st.dragging)
	auditStateStyles(kind, "dragOver", base, d.st.dragOver)
}

// auditTextStateStyles audits e's state callbacks like auditDivStateStyles.
func (b *builder) auditTextStateStyles(e *TextElement, disabled bool) {
	if b.w.verifying() {
		return
	}
	base := e.style
	e.setDefaultTextCursor(&base)
	if !disabled {
		auditStateStyles("text", "hover", base, e.st.hover)
		if len(e.st.active) != 0 {
			hovered := base
			for _, fn := range e.st.hover {
				if fn != nil {
					r := evaluateStateStyle(fn)
					hovered.apply(&r)
				}
			}
			auditStateStyles("text", "press", hovered, e.st.active)
		}
	}
	auditStateStyles("text", "focus", base, e.st.focus)
}

func evaluateStateStyle(fn func(*Style)) Style {
	var r Style
	fn(&r)
	return r
}

func auditStateStyles(kind, state string, base Style, lists ...[]func(*Style)) {
	for _, list := range lists {
		for _, fn := range list {
			if fn == nil {
				continue
			}
			r := evaluateStateStyle(fn)
			t := base
			t.apply(&r)
			class, fields := classifyStateStyle(base, t)
			site, name := stateStyleSite(fn)
			recordStateStyleAudit(strings.Join([]string{site, name, kind, state, class, fields}, "\t"))
		}
	}
}

// classifyStateStyle names the change from a to b: "none", "paint" when
// paintCompatible lets a repaint frame apply it, otherwise "layout" with the
// changed fields outside the repaint allowlist. Opacity crossing zero is
// reported as opacity0; "set" means only declaration bits changed.
func classifyStateStyle(a, b Style) (class, fields string) {
	if a == b {
		return "none", ""
	}
	if paintCompatible(a, b) {
		return "paint", ""
	}
	var names []string
	av, bv := reflect.ValueOf(a), reflect.ValueOf(b)
	typ := av.Type()
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		switch name {
		case "set", "bg", "borderC", "textColor", "cursor", "underline":
			continue
		case "opacity":
			// An unset opacity is 1, which the zero field does not say.
			oa, ob := effectiveOpacity(a), effectiveOpacity(b)
			switch {
			case (oa == 0) != (ob == 0):
				names = append(names, "opacity0")
			case oa != ob:
				names = append(names, name)
			}
			continue
		}
		if av.Field(i).Equal(bv.Field(i)) {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		names = append(names, "set")
	}
	return "layout", strings.Join(names, ",")
}

func effectiveOpacity(s Style) float32 {
	if s.set[0]&sOpacity == 0 {
		return 1
	}
	return s.opacity
}

// stateStyleSite returns the module-relative file:line and the name of fn.
func stateStyleSite(fn func(*Style)) (site, name string) {
	pc := reflect.ValueOf(fn).Pointer()
	f := runtime.FuncForPC(pc)
	if f == nil {
		return "?", "?"
	}
	file, line := f.FileLine(pc)
	file = filepath.ToSlash(file)
	if stateStyleAuditRoot != "" {
		file = strings.TrimPrefix(file, stateStyleAuditRoot)
	}
	file = strings.TrimPrefix(file, "github.com/linuxsong/ambi/")
	return fmt.Sprintf("%s:%d", file, line), f.Name()
}

func recordStateStyleAudit(line string) {
	a := &stateStyleAudit
	a.Lock()
	defer a.Unlock()
	if a.seen[line] {
		return
	}
	if a.seen == nil {
		a.seen = make(map[string]bool)
	}
	a.seen[line] = true
	if a.out == nil {
		f, err := os.OpenFile(filepath.Join(stateStyleAuditDir, fmt.Sprintf("audit-%d.tsv", os.Getpid())), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ambi: state style audit:", err)
			return
		}
		a.out = f
	}
	fmt.Fprintln(a.out, line)
}
