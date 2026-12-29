//go:build windows

package win32

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf16"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

// Functions and constants only the input method tests use.
var (
	procImmGetCompositionWindow  = imm32.NewProc("ImmGetCompositionWindow")
	procImmGetCandidateWindow    = imm32.NewProc("ImmGetCandidateWindow")
	procImmGetConversionStatus   = imm32.NewProc("ImmGetConversionStatus")
	procImmGetOpenStatus         = imm32.NewProc("ImmGetOpenStatus")
	procImmSetCompositionStringW = imm32.NewProc("ImmSetCompositionStringW")
	procImmSetConversionStatus   = imm32.NewProc("ImmSetConversionStatus")
	procImmSetOpenStatus         = imm32.NewProc("ImmSetOpenStatus")
)

const (
	scsSetStr      = 0x9
	imeCModeNative = 0x1
	layoutChinese  = "00000804" // Chinese (Simplified); Microsoft Pinyin where installed
)

// loadPinyin activates the Simplified Chinese keyboard layout on the UI thread.
func (h *harness) loadPinyin() (layout uintptr) {
	h.t.Helper()
	h.do(func() {
		call(procLoadKeyboardLayoutW, uintptr(unsafe.Pointer(utf16Ptr(layoutChinese))), klfActivate|klfSetForProcess)
		layout = call(procGetKeyboardLayout, 0)
	})
	return layout
}

// imeField is a one-line text field with its caret near its start and a stable
// non-zero Session derived from id (D4676).
func imeField(id string) *platform.TextInput {
	var sess uint64 = 1
	for i := 0; i < len(id); i++ {
		sess = sess*131 + uint64(id[i])
	}
	if sess == 0 {
		sess = 1
	}
	return &platform.TextInput{Session: sess, ID: id, X: 20, Y: 30, W: 200, H: 24, CaretX: 40, CaretY: 33, CaretH: 18}
}

// inputContext runs fn on the UI thread with w's input context, 0 when w
// has none.
func (h *harness) inputContext(w *window, fn func(himc uintptr)) {
	h.t.Helper()
	h.do(func() {
		himc := call(procImmGetContext, w.hwnd)
		if himc != 0 {
			defer call(procImmReleaseContext, w.hwnd, himc)
		}
		fn(himc)
	})
}

func (h *harness) hasInputContext(w *window) (ok bool) {
	h.t.Helper()
	h.inputContext(w, func(himc uintptr) { ok = himc != 0 })
	return ok
}

// compose sets the composition of w's input context as an input method
// would; false if the input method refuses. The input method is opened
// first, as it is when one types into it.
func (h *harness) compose(w *window, s string) (ok bool) {
	h.t.Helper()
	u := utf16.Encode([]rune(s))
	h.inputContext(w, func(himc uintptr) {
		if himc == 0 {
			return
		}
		call(procImmSetOpenStatus, himc, 1)
		ok = call(procImmSetCompositionStringW, himc, scsSetStr,
			uintptr(unsafe.Pointer(&u[0])), uintptr(2*len(u)), 0, 0) != 0
	})
	return ok
}

// The tests click at (clickX, clickY) in a window while composing: above
// the caret of imeField, as the candidate window, which takes clicks, is
// below it. TestWin32InputMethod moves the pointer there before composing:
// Microsoft Pinyin committed a composition set by ImmSetCompositionStringW
// by itself right after it, the pointer moving being all that came between.
const clickX, clickY = 150, 10

// pendingComposition returns the composition w's input context still
// holds.
func (h *harness) pendingComposition(w *window) (s string) {
	h.t.Helper()
	h.inputContext(w, func(himc uintptr) {
		if himc != 0 {
			s, _ = compositionText(compositionString(himc, gcsCompStr), -1)
		}
	})
	return s
}

// mark returns the length of r's log, to look at what comes after it.
func (h *harness) mark(r *recorder) (n int) {
	h.do(func() { n = len(r.log) })
	return n
}

// waitLog waits until cond holds for r's log after mark.
func (h *harness) waitLog(r *recorder, mark int, what string, cond func(log []string) bool) {
	h.t.Helper()
	h.waitFor(what, func() bool { return cond(r.log[mark:]) }, func() string {
		return fmt.Sprintf("log %q, keys %v", r.log[mark:], keyLog(r.keys))
	})
}

// checkLog compares r's log after mark with want.
func (h *harness) checkLog(r *recorder, mark int, what string, want ...string) {
	h.t.Helper()
	h.do(func() {
		if got := r.log[mark:]; !reflect.DeepEqual(got, want) {
			h.t.Errorf("%s: %q, want %q", what, got, want)
		}
	})
}

func isText(entry string) bool {
	return strings.HasPrefix(entry, "text ") || strings.HasPrefix(entry, "imecommit ")
}

func lastIs(prefix string) func([]string) bool {
	return func(log []string) bool { return len(log) > 0 && strings.HasPrefix(log[len(log)-1], prefix) }
}

func logged(entry string) func([]string) bool {
	return func(log []string) bool { return slices.Contains(log, entry) }
}

// TestWin32InputMethod exercises composition transitions and placement.
// The real Pinyin test separately drives the input method with keystrokes.
func TestWin32InputMethod(t *testing.T) {
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "input method", Width: 300, Height: 200}, r)
		h.place(w, 100, 100)
		h.activate(w)
		if h.hasInputContext(w) {
			t.Errorf("input context without a text field")
		}

		// On Windows, select the input method explicitly so earlier tests
		// cannot leave this test with a plain US keyboard layout.
		if !onWine() && uint16(h.loadPinyin()) == 0x0804 {
			defer h.useLayout(layoutUS)
		}

		// A text field gets the input context, its candidate window
		// placed at the caret, which follows the field's caret.
		ti := imeField("a")
		h.do(func() { w.SetTextInput(ti) })
		if !h.hasInputContext(w) {
			h.fatalf("no input context for a text field")
		}
		checkForms := func() {
			h.inputContext(w, func(himc uintptr) {
				want := spotOf(ti).caretRect(w.scale())
				at := point{want.left, want.top}
				var c candidateForm
				if call(procImmGetCandidateWindow, himc, 0, uintptr(unsafe.Pointer(&c))) == 0 {
					t.Errorf("ImmGetCandidateWindow failed")
				} else if c.style != cfsExclude || c.current != at || c.area != want {
					t.Errorf("candidate form %+v, want CFS_EXCLUDE at the caret %+v", c, want)
				}
				var f compositionForm
				if call(procImmGetCompositionWindow, himc, uintptr(unsafe.Pointer(&f))) == 0 {
					t.Errorf("ImmGetCompositionWindow failed")
				} else if f.style != cfsPoint || f.current != at {
					t.Errorf("composition form %+v, want CFS_POINT at %+v", f, at)
				}
			})
		}
		checkForms()
		ti = imeField("a")
		ti.CaretX = 90
		h.do(func() { w.SetTextInput(ti) })
		checkForms()

		h.moveTo(h.screen(w, clickX, clickY))
		startComposition := func(w *window, text string) {
			hasPreedit := func() bool { return w.ime.preedit == text }
			if h.compose(w, text) && h.poll(2*time.Second, hasPreedit) &&
				!h.poll(50*time.Millisecond, func() bool { return !hasPreedit() }) {
				t.Logf("ImmSetCompositionStringW left %q active", text)
				return
			}
			if onWine() {
				h.fatalf("Wine's input method did not compose %q", text)
			}
			// A Windows input method can refuse the setter or immediately
			// complete the composition. Still exercise each transition
			// with a preedit that is independent of the installed provider.
			t.Logf("ImmSetCompositionStringW did not leave %q active; seeding preedit for the transition", text)
			h.do(func() {
				w.dropComposition()
				sendMessage(w.hwnd, wmIMEStartComposition, 0, 0)
				w.setPreedit(text, len(text))
			})
		}
		startComposition(w, "nihao")

		// A click commits the composition before the ui sees it.
		mark := h.mark(r)
		if call(procGetForegroundWindow) != w.hwnd {
			h.activate(w)
		}
		h.click(platform.PointerButtonPrimary)
		h.waitLog(r, mark, "the press", logged("down"))
		h.checkLog(r, mark, "click while composing", `imecommit "nihao"`, "down")
		if s := h.pendingComposition(w); s != "" {
			t.Errorf("composition %q left after the click", s)
		}

		// Another field drops it silently without committing or echoing Preedit("");
		// the input method can compose again.
		startComposition(w, "hao")
		mark = h.mark(r)
		h.do(func() { w.SetTextInput(imeField("b")) })
		h.checkLog(r, mark, "field change while composing")
		if s := h.pendingComposition(w); s != "" {
			t.Logf("composition %q left after canceling it", s)
		}
		startComposition(w, "zai")

		// Losing the focus commits it.
		mark = h.mark(r)
		other := h.open(platform.WindowOptions{Title: "other", Width: 200, Height: 100}, &recorder{})
		h.place(other, 450, 100)
		h.activate(other)
		h.waitLog(r, mark, "the focus loss", logged("focus false"))
		h.checkLog(r, mark, "focus loss while composing", `imecommit "zai"`, "focus false")
		h.do(func() { other.Close() })
		h.activate(w)

		// Closing a window while composing leaves nothing in the input
		// context the thread's windows share.
		closing := h.open(platform.WindowOptions{Title: "closing", Width: 200, Height: 100}, &recorder{})
		h.place(closing, 450, 100)
		h.activate(closing)
		h.do(func() { closing.SetTextInput(imeField("c")) })
		startComposition(closing, "bye")
		h.do(func() { closing.Close() })
		h.activate(w)
		if s := h.pendingComposition(w); s != "" {
			t.Errorf("composition %q of a closed window left in the input context", s)
		}

		// IMR_QUERYCHARPOSITION: a character of the composition in a
		// multi-line editor, otherwise the caret.
		multi := imeField("m")
		multi.Multiline = true
		h.do(func() {
			w.SetTextInput(multi)
			r.textState = &platform.TextState{Text: "ab你好", MarkStart: 2, MarkEnd: 8}
			r.textRect = func(start, end int) (x, y, height float32, ok bool) {
				return 70, 50, 20, start == 5 && end == 5 // "好"
			}
		})
		query := func(charPos uint32) (q imeCharPosition, ok bool) {
			q = imeCharPosition{charPos: charPos}
			q.size = uint32(unsafe.Sizeof(q))
			h.do(func() { ok = sendMessage(w.hwnd, wmIMERequest, imrQueryCharPosition, uintptr(unsafe.Pointer(&q))) == 1 })
			return q, ok
		}
		var scale float32
		h.do(func() { scale = w.scale() })
		lineHeight := func(y, height float32) uint32 {
			return uint32(physical(y+height, scale) - physical(y, scale))
		}
		top, bottom := h.screen(w, multi.X, multi.Y), h.screen(w, multi.X+multi.W, multi.Y+multi.H)
		document := rect{top.x, top.y, bottom.x, bottom.y}
		if q, ok := query(1); !ok || q.pt != h.screen(w, 70, 50) || q.lineHeight != lineHeight(50, 20) || q.document != document {
			t.Errorf("character 1 of the composition: %+v, %v; want at %+v, %d high, in %+v",
				q, ok, h.screen(w, 70, 50), lineHeight(50, 20), document)
		}
		h.do(func() { r.textState = nil })
		if q, ok := query(0); !ok || q.pt != h.screen(w, multi.CaretX, multi.CaretY) ||
			q.lineHeight != lineHeight(multi.CaretY, multi.CaretH) {
			t.Errorf("without a composition: %+v, %v; want the caret at %+v", q, ok, h.screen(w, multi.CaretX, multi.CaretY))
		}

		// No input method for password fields or without a field.
		secure := imeField("p")
		secure.Secure = true
		h.do(func() { w.SetTextInput(secure) })
		if h.hasInputContext(w) {
			t.Errorf("input context for a password field")
		}
		if _, ok := query(0); ok {
			t.Errorf("IMR_QUERYCHARPOSITION answered for a password field")
		}
		h.do(func() { w.SetTextInput(imeField("a")) })
		h.do(func() { w.SetTextInput(nil) })
		if h.hasInputContext(w) {
			t.Errorf("input context after the field lost the focus")
		}
	})
}

// TestWin32Pinyin types into Microsoft Pinyin, which the zh-CN virtual
// machine of scripts/windows/vm-test.sh has. It is skipped where no
// Chinese input method is installed.
func TestWin32Pinyin(t *testing.T) {
	if onWine() {
		t.Skip("Wine has no Microsoft Pinyin")
	}
	var skip string
	runHarness(t, func(h *harness) {
		r := &recorder{}
		w := h.open(platform.WindowOptions{Title: "pinyin", Width: 300, Height: 200}, r)
		h.place(w, 100, 100)
		h.activate(w)
		hkl := h.loadPinyin()
		defer h.useLayout(layoutUS)
		if uint16(hkl) != 0x0804 {
			skip = fmt.Sprintf("no Chinese (Simplified) keyboard layout (%#x)", hkl)
			return
		}
		ti := imeField("a")
		h.do(func() { w.SetTextInput(ti) })
		open := false
		h.inputContext(w, func(himc uintptr) {
			if himc == 0 {
				return
			}
			status := func() (open bool, conversion, sentence uint32) {
				call(procImmGetConversionStatus, himc, uintptr(unsafe.Pointer(&conversion)), uintptr(unsafe.Pointer(&sentence)))
				return call(procImmGetOpenStatus, himc) != 0, conversion, sentence
			}
			before, conversion, sentence := status()
			t.Logf("input method before the test: open %v, conversion %#x, sentence %#x", before, conversion, sentence)
			// Open it in Chinese mode and preserve the other modes.
			call(procImmSetOpenStatus, himc, 1)
			if open, conversion, sentence = status(); conversion&imeCModeNative == 0 {
				call(procImmSetConversionStatus, himc, uintptr(conversion|imeCModeNative), uintptr(sentence))
				open, conversion, sentence = status()
			}
			t.Logf("input method for the test: open %v, conversion %#x, sentence %#x", open, conversion, sentence)
		})
		if !open {
			h.fatalf("the input method of layout %#x did not open", hkl)
		}
		composed := func(log []string) bool {
			return len(log) > 0 && strings.HasPrefix(log[len(log)-1], `preedit "`) && !strings.HasPrefix(log[len(log)-1], `preedit ""`)
		}
		// typed reports whether the composition shows all of letters, the
		// syllable separators aside.
		typed := func(letters string) func(log []string) bool {
			return func(log []string) bool {
				var s string
				var caret int
				if len(log) == 0 {
					return false
				}
				if _, err := fmt.Sscanf(log[len(log)-1], "preedit %q %d", &s, &caret); err != nil {
					return false
				}
				return strings.Map(func(c rune) rune {
					if c >= 'a' && c <= 'z' {
						return c
					}
					return -1
				}, s) == letters
			}
		}
		committed := func(log []string) bool {
			return slices.ContainsFunc(log, func(e string) bool {
				return isText(e) && strings.ContainsFunc(e, func(c rune) bool { return unicode.Is(unicode.Han, c) })
			})
		}

		// Batch the letters, then wait for the full preedit and for key
		// releases before sending a selection or changing focus.
		pressed := 0
		typeKey := func(vk uint16) {
			h.press(vk)
			pressed++
		}
		settle := func() {
			h.waitFor("the key releases", func() bool {
				released := 0
				for _, k := range r.keys {
					if !k.Down {
						released++
					}
				}
				return released >= pressed
			}, func() string { return fmt.Sprintf("keys %v", keyLog(r.keys)) })
			time.Sleep(200 * time.Millisecond)
		}
		typeLetters := func(s string) {
			settle()
			mark := h.mark(r)
			var keys []inputRecord
			for _, letter := range strings.ToUpper(s) {
				keys = append(keys, keyInput(uint16(letter), true), keyInput(uint16(letter), false))
			}
			h.send(keys...)
			pressed += len(s)
			h.waitLog(r, mark, fmt.Sprintf("the preedit of %q", s), typed(s))
		}

		commandKey := func(vk uint16) {
			settle()
			typeKey(vk)
		}

		// Letters compose; the candidate window and the system caret are
		// at the field's caret.
		mark := h.mark(r)
		typeLetters("nihao")
		h.do(func() {
			t.Logf("composing: %q", r.log[mark:])
			want := spotOf(ti).caretRect(w.scale())
			if gi, ok := threadInfo(uintptr(h.p.thread.Load())); ok {
				t.Logf("system caret %s at %+v", describe(gi.caret), gi.caretRect)
				if gi.caret != w.hwnd || gi.caretRect.left != want.left || gi.caretRect.top != want.top {
					t.Errorf("system caret %s at %+v, want this window's at %+v", describe(gi.caret), gi.caretRect, want)
				}
			}
		})
		h.inputContext(w, func(himc uintptr) {
			var c candidateForm
			call(procImmGetCandidateWindow, himc, 0, uintptr(unsafe.Pointer(&c)))
			t.Logf("candidate form %+v", c)
		})

		// Microsoft Pinyin can use the first Space to update the candidate
		// list without committing. The number key selects the candidate.
		commandKey('1')
		h.waitLog(r, mark, "the committed text", committed)
		h.waitLog(r, mark, "the end of the composition", lastIs("imecommit "))

		// Escape cancels.
		mark = h.mark(r)
		typeLetters("ni")
		commandKey(vkEscape)
		h.waitLog(r, mark, "the canceled preedit", lastIs(`preedit "" 0`))

		// A click commits.
		mark = h.mark(r)
		typeLetters("nihao")
		settle()
		h.moveTo(h.screen(w, clickX, clickY))
		h.click(platform.PointerButtonPrimary)
		h.waitLog(r, mark, "the press", logged("down"))
		h.do(func() {
			log := r.log[mark:]
			i := slices.Index(log, "down")
			if !slices.ContainsFunc(log[:i], isText) || composed(log[:i]) {
				t.Errorf("click while composing: %q, want a commit before the press", log)
			}
		})

		// Another field drops the composition, and the input method
		// composes in it from scratch.
		mark = h.mark(r)
		typeLetters("ni")
		settle()
		h.do(func() { w.SetTextInput(imeField("b")) })
		h.waitLog(r, mark, "the dropped preedit", lastIs(`preedit "" 0`))
		time.Sleep(300 * time.Millisecond)
		h.do(func() {
			if slices.ContainsFunc(r.log[mark:], isText) {
				t.Errorf("field change while composing: %q, want nothing committed", r.log[mark:])
			}
		})
		mark = h.mark(r)
		typeLetters("ma")
		commandKey('1')
		h.waitLog(r, mark, "the committed text", committed)
		h.do(func() {
			if i := slices.IndexFunc(r.log[mark:], func(e string) bool { return strings.HasPrefix(e, "preedit ") }); i < 0 ||
				!strings.HasPrefix(r.log[mark+i], `preedit "m`) {
				t.Errorf("next composition: %q, want one started afresh", r.log[mark:])
			}
		})

		// Losing the focus commits.
		mark = h.mark(r)
		typeLetters("nihao")
		settle()
		other := h.open(platform.WindowOptions{Title: "other", Width: 200, Height: 100}, &recorder{})
		h.place(other, 450, 100)
		h.activate(other)
		h.waitLog(r, mark, "the focus loss", logged("focus false"))
		h.do(func() {
			log := r.log[mark:]
			i := slices.Index(log, "focus false")
			if !slices.ContainsFunc(log[:i], isText) || composed(log[:i]) {
				t.Errorf("focus loss while composing: %q, want a commit before it", log)
			}
			other.Close()
		})
	})
	if skip != "" {
		t.Skip(skip)
	}
}
