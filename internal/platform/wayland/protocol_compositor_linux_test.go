//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package wayland

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func init() {
	protocolSpecs = append(protocolSpecs, testProtocolSpecs...)
}

func swayOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("AMBI_WAYLAND_TEST_COMPOSITOR") != "sway" {
		t.Skip("requires the pinned sway compositor")
	}
}

func bindTestGlobal(p *Platform, wanted string) uintptr {
	for id, name := range p.globals {
		if name == wanted {
			return p.bind(id, name, 1)
		}
	}
	return 0
}

func awaitClient(t *testing.T, p *Platform, description string, ready func() bool) {
	t.Helper()
	for until := time.Now().Add(2 * time.Second); ; {
		if protocolCall(t, p, ready) {
			return
		}
		if time.Now().After(until) {
			t.Fatal(description)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWaylandCompositorCursorShape(t *testing.T) {
	swayOnly(t)
	app := protocolClient(t)
	peer := protocolClient(t)
	h := openProtocolWindow(t, app)
	type shapeRequest struct{ serial, shape uint32 }
	var requests []shapeRequest
	protocolCall(t, app, func() bool {
		h.window.SetCursor(platform.CursorText)
		native := *app.client
		send := native.marshal
		native.marshal = func(proxy uintptr, op uint32, iface *wlInterface, version, flags uint32, a *uintptr) uintptr {
			for _, s := range app.input.seats {
				if s.cursorDevice != 0 && proxy == s.cursorDevice && op == 1 {
					args := unsafe.Slice(a, 2)
					requests = append(requests, shapeRequest{uint32(args[0]), uint32(args[1])})
				}
			}
			return send(proxy, op, iface, version, flags, a)
		}
		app.client = &native
		return true
	})
	pointer := protocolCall(t, peer, func() uintptr {
		manager := bindTestGlobal(peer, "zwlr_virtual_pointer_manager_v1")
		for _, seat := range peer.input.seats {
			if manager != 0 {
				return peer.create(manager, 0, "zwlr_virtual_pointer_v1", seat.proxy, 0)
			}
		}
		return 0
	})
	if pointer == 0 {
		t.Fatal("could not create virtual pointer")
	}
	awaitClient(t, app, "virtual pointer capability or shape device missing", func() bool {
		for _, s := range app.input.seats {
			if s.pointer != 0 && s.cursorDevice != 0 {
				return true
			}
		}
		return false
	})
	protocolCall(t, peer, func() bool {
		peer.send(pointer, 1, 1, 640, 400, 1280, 800)
		peer.send(pointer, 4)
		return true
	})
	awaitClient(t, app, "the surface did not receive pointer enter and set_shape", func() bool {
		for _, seat := range app.input.seats {
			if seat.pointed == h.window && slices.Contains(requests, shapeRequest{seat.pointerSerial, uint32(shapeText)}) {
				h.window.SetCursor(platform.CursorGrabbing)
				return slices.Contains(requests, shapeRequest{seat.pointerSerial, uint32(shapeGrabbing)})
			}
		}
		return false
	})
}

func TestWaylandCompositorCursorTheme(t *testing.T) {
	if os.Getenv("AMBI_WAYLAND_CLIPBOARD_TEST") != "1" || os.Getenv("AMBI_WAYLAND_TEST_COMPOSITOR") == "sway" {
		t.Skip("requires Weston headless with the fake pointer seat")
	}
	t.Setenv("XCURSOR_THEME", "Adwaita")
	t.Setenv("XCURSOR_SIZE", "24")
	app := protocolClient(t)
	h := openProtocolWindow(t, app)
	if details := protocolCall(t, app, func() string {
		if app.shapeManager != 0 || app.shm == 0 {
			return "expected wl_shm and no cursor-shape manager"
		}
		for _, seat := range app.input.seats {
			if seat.pointer == 0 {
				continue
			}
			// Weston --fake-seat has no input injection protocol. Exercise
			// native theme loading and buffer requests with a client-side enter.
			h.window.scale = 1.5
			h.window.SetCursor(platform.CursorText)
			seat.pointerEvent(0, []uintptr{uintptr(seat.serial.value), h.window.surface, 100 * 256, 100 * 256})
			if seat.cursorSurface != 0 && seat.appliedShape == shapeText && seat.appliedTheme.pixels == 36 {
				return ""
			}
			return fmt.Sprintf("cursor surface %d, applied shape %d, theme %+v", seat.cursorSurface, seat.appliedShape, seat.appliedTheme)
		}
		return "no pointer resource"
	}); details != "" {
		t.Fatal(details)
	}
}

func TestWaylandCompositorActivation(t *testing.T) {
	swayOnly(t)
	p := protocolClient(t)
	h := openProtocolWindow(t, p)
	type request struct {
		serial, seat, origin, target uintptr
		requested                    bool
	}
	var observed request
	protocolCall(t, p, func() bool {
		native := *p.client
		send := native.marshal
		native.marshal = func(proxy uintptr, op uint32, iface *wlInterface, version, flags uint32, a *uintptr) uintptr {
			switch {
			case proxy == p.activationManager && op == 1:
				observed = request{requested: true}
			case proxy == h.window.activationRequest && proxy != 0 && op == 0:
				args := unsafe.Slice(a, 2)
				observed.serial, observed.seat = args[0], args[1]
			case proxy == h.window.activationRequest && proxy != 0 && op == 2:
				observed.origin = *a
			case proxy == p.activationManager && op == 2:
				observed.target = unsafe.Slice(a, 2)[1]
			}
			return send(proxy, op, iface, version, flags, a)
		}
		p.client = &native
		h.window.Activate()
		return true
	})
	awaitClient(t, p, "no activate request after token was returned", func() bool {
		return observed.target == h.window.surface
	})
	if got := protocolCall(t, p, func() bool {
		for _, seat := range p.input.seats {
			if observed.seat == seat.proxy && observed.serial == uintptr(seat.serial.value) &&
				observed.origin == h.window.surface && observed.requested {
				return true
			}
		}
		return false
	}); !got {
		t.Fatalf("activation request did not carry the current focus and serial: %+v", observed)
	}
	protocolCall(t, p, func() bool {
		for _, seat := range p.input.seats {
			seat.serial = inputSerial{}
		}
		h.window.Activate()
		return true
	})
	awaitClient(t, p, "no activate request without a serial", func() bool {
		return observed.requested && observed.target == h.window.surface && observed.seat == 0 && observed.origin == h.window.surface
	})
}

type protocolIMEWindow struct {
	protocolWindowHandler
	record imeRecorder
}

func (h *protocolIMEWindow) TextStateFor(session uint64) (platform.TextState, bool) {
	return h.record.TextStateFor(session)
}
func (h *protocolIMEWindow) TextRectFor(session uint64, start, end int) (float32, float32, float32, float32, bool) {
	return h.record.TextRectFor(session, start, end)
}
func (h *protocolIMEWindow) TextIndexAtFor(session uint64, x, y float32) int {
	return h.record.TextIndexAtFor(session, x, y)
}
func (h *protocolIMEWindow) Preedit(e platform.PreeditEvent)     { h.record.Preedit(e) }
func (h *protocolIMEWindow) IMECommit(e platform.IMECommitEvent) { h.record.IMECommit(e) }
func (h *protocolIMEWindow) Text(text string)                    { h.record.Text(text) }
func (h *protocolIMEWindow) ReplaceText(start, end int, text string) {
	h.record.ReplaceText(start, end, text)
}

func TestWaylandCompositorTextInput(t *testing.T) {
	swayOnly(t)
	app, method := protocolClient(t), protocolClient(t)
	type inputMethod struct {
		proxy       uintptr
		done        uint32
		active      bool
		surround    surroundingText
		cause, hint uint32
		purpose     uint32
	}
	var im inputMethod
	if ok := protocolCall(t, method, func() bool {
		manager := bindTestGlobal(method, "zwp_input_method_manager_v2")
		if manager == 0 {
			return false
		}
		for _, seat := range method.input.seats {
			im.proxy = method.create(manager, 0, "zwp_input_method_v2", seat.proxy, 0)
			break
		}
		method.listen(im.proxy, func(op uint32, a []uintptr) {
			switch op {
			case 0:
				im.active = true
			case 1:
				im.active = false
			case 2:
				im.surround = surroundingText{nativeString(a[0]), int(uint32(a[1])), int(uint32(a[2])), true}
			case 3:
				im.cause = uint32(a[0])
			case 4:
				im.hint, im.purpose = uint32(a[0]), uint32(a[1])
			case 5:
				im.done++
			}
		})
		return im.proxy != 0
	}); !ok {
		t.Fatal("could not attach a test input method to the seat")
	}
	original := strings.Repeat("中", 1600) + "xy"
	h := &protocolIMEWindow{
		protocolWindowHandler: protocolWindowHandler{focus: make(chan bool, 16)},
		record: imeRecorder{id: "first", doc: platform.TextState{
			Text: original, SelStart: len(original) - 1, SelEnd: len(original) - 1, MarkStart: -1, MarkEnd: -1,
		}},
	}
	field := &platform.TextInput{Session: 1, ID: "first", Multiline: true, CaretX: 100, CaretY: 56, CaretH: 18}
	var sentRectangle [4]int32
	if err := protocolCall(t, app, func() error {
		native := *app.client
		send := native.marshal
		native.marshal = func(proxy uintptr, op uint32, iface *wlInterface, version, flags uint32, a *uintptr) uintptr {
			for _, seat := range app.input.seats {
				if proxy == seat.textInputProxy && op == 6 {
					for i, v := range unsafe.Slice(a, 4) {
						sentRectangle[i] = int32(v)
					}
				}
			}
			return send(proxy, op, iface, version, flags, a)
		}
		app.client = &native
		w, err := app.NewWindow(platform.WindowOptions{Title: "IME test", Width: 300, Height: 200, Resizable: true}, h)
		if err == nil {
			h.window = w.(*window)
			h.window.SetTextInput(field)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertProtocolFocus(t, &h.protocolWindowHandler, true)
	awaitClient(t, method, "input method did not receive activation and state", func() bool {
		return im.active && im.done > 0 && im.surround.valid
	})
	if got := protocolCall(t, method, func() inputMethod { return im }); got.hint != 0x200 || got.purpose != 0 ||
		got.cause != imeChangeOther || len(got.surround.text) > 4000 || !utf8.ValidString(got.surround.text) ||
		got.surround.cursor != len(got.surround.text)-1 || got.surround.anchor != got.surround.cursor {
		t.Fatalf("input method state: hint=%#x, purpose=%d, cause=%d, surrounding length=%d, cursor=%d, anchor=%d",
			got.hint, got.purpose, got.cause, len(got.surround.text), got.surround.cursor, got.surround.anchor)
	}
	if rect := protocolCall(t, app, func() [4]int32 { return sentRectangle }); rect != ([4]int32{100, 56, 1, 18}) {
		t.Fatalf("cursor rectangle = %v", rect)
	}
	if delta := protocolCall(t, app, func() uint32 {
		var seat *inputSeat
		for _, s := range app.input.seats {
			if s.textWindow == h.window {
				seat = s
				break
			}
		}
		if seat == nil {
			return 1
		}
		before := seat.commits
		for range 30 {
			h.window.SetTextInput(field)
		}
		return seat.commits - before
	}); delta != 0 {
		t.Fatalf("unchanged SetTextInput made %d commits in 30 calls", delta)
	}
	protocolCall(t, method, func() bool {
		method.send(im.proxy, 2, 2, 1) // Delete around the UTF-8 cursor.
		method.sendString(im.proxy, 0, "拼")
		method.sendString(im.proxy, 1, "词", 0, 3)
		method.send(im.proxy, 3, uintptr(im.done))
		return true
	})
	const ending = `imecommit del=2,1 text="拼" next="词"@0-3`
	awaitClient(t, app, "text-input did not apply the input method transaction", func() bool {
		return slices.Contains(h.record.events, ending)
	})
	if doc := protocolCall(t, app, func() string { return h.record.committedText() }); doc != strings.Repeat("中", 1599)+"拼" {
		t.Fatalf("wrong document length after delete+commit: %d", len(doc))
	}
	awaitClient(t, method, "commit did not send input_method change cause", func() bool {
		return im.cause == imeChangeInputMethod && strings.HasSuffix(im.surround.text, "拼")
	})
	if delta := protocolCall(t, app, func() uint32 {
		// Clear the follow-up preedit mark before exercising non-composing
		// external document edits (12 distinct snapshots -> 12 commits).
		h.record.doc.Text = h.record.committedText()
		h.record.doc.MarkStart, h.record.doc.MarkEnd = -1, -1
		for _, seat := range app.input.seats {
			if seat.textWindow == h.window {
				before := seat.commits
				for range 12 {
					h.record.doc.Text += "a"
					h.record.doc.SelStart, h.record.doc.SelEnd = len(h.record.doc.Text), len(h.record.doc.Text)
					h.window.SetTextInput(field)
				}
				return seat.commits - before
			}
		}
		return 0
	}); delta != 12 {
		t.Fatalf("12 changed field synchronizations made %d commits", delta)
	}
	t.Log("text-input commits: 0 per unchanged snapshot, 1 per changed snapshot")
	protocolCall(t, app, func() bool {
		h.record.id = "password"
		h.window.SetTextInput(&platform.TextInput{ID: "password", Secure: true})
		return true
	})
	awaitClient(t, method, "Secure field did not deactivate the input method", func() bool { return !im.active })
}
