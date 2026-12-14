//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package wayland

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
	"golang.org/x/sys/unix"
)

type protocolWindowHandler struct {
	platform.Handler
	window        *window
	width, height int32
	focus         chan bool
}

func (h *protocolWindowHandler) Resized(_, _, _ float32) {
	w := h.window
	if w != nil && w.pacing.configured && (h.width != w.width || h.height != w.height) {
		h.width, h.height = w.width, w.height
		mapProtocolWindow(w)
	}
}

func (h *protocolWindowHandler) FocusChanged(focused bool) {
	h.focus <- focused
}
func (*protocolWindowHandler) Frame(platform.FrameInfo)      {}
func (*protocolWindowHandler) Pointer(platform.PointerEvent) {}
func (*protocolWindowHandler) WindowRegionAt(_, _ float32) platform.WindowRegion {
	return platform.WindowRegionClient
}
func (*protocolWindowHandler) StateChanged()          {}
func (*protocolWindowHandler) Moved()                 {}
func (*protocolWindowHandler) TitleBarChanged()       {}
func (*protocolWindowHandler) Closed()                {}
func (*protocolWindowHandler) VisibilityChanged(bool) {}

func mapProtocolWindow(w *window) {
	p := w.p
	var shm uintptr
	for id, name := range p.globals {
		if name == "wl_shm" {
			shm = p.bind(id, name, 1)
			break
		}
	}
	if shm == 0 {
		p.err = errors.New("protocol test: wl_shm missing")
		return
	}
	defer p.destroy(shm)
	fd, err := unix.MemfdCreate("ambi-wayland-test", unix.MFD_CLOEXEC)
	if err != nil {
		p.err = err
		return
	}
	defer unix.Close(fd)
	length := int(w.width * w.height * 4)
	if err := unix.Ftruncate(fd, int64(length)); err != nil {
		p.err = err
		return
	}
	pool := p.create(shm, 0, "wl_shm_pool", 0, uintptr(fd), uintptr(length))
	buffer := p.create(pool, 0, "wl_buffer", 0, 0, uintptr(w.width), uintptr(w.height), uintptr(w.width*4), 1)
	p.release(pool, 1)
	if w.current.hasSerial && (w.hasPendingAck() || w.hasAckedSerialFor(w.current.serial)) {
		w.sendAck(w.current.serial, true)
	}
	p.send(w.xdg, 3, 0, 0, uintptr(w.width), uintptr(w.height))
	p.send(w.surface, 1, buffer, 0, 0)
	p.send(w.surface, 6)
	p.release(buffer, 0)
	w.hasBuffer = true
	w.committedFrame = w.currentFrameSnapshot()
	w.committedLimits = w.sentLimits
	w.settledSeq = w.configureSeq
	w.pendingBufferSeq = 0
}

func protocolClient(t *testing.T) *Platform {
	t.Helper()
	var client *Platform
	if os.Getenv("AMBI_WAYLAND_TEST_COMPOSITOR") == "sway" {
		var err error
		client, err = newConnection()
		if err != nil {
			t.Fatal(err)
		}
		client.startDesktopServices()
	} else {
		p, err := New(func(platform.SurfaceTarget) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		client = p.(*Platform)
	}
	exit := make(chan error, 1)
	go func() { exit <- client.Run(nil) }()
	t.Cleanup(func() {
		client.Quit()
		select {
		case err := <-exit:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(6 * time.Second):
			t.Error("client did not quit")
		}
	})
	return client
}

func protocolCall[T any](t *testing.T, client *Platform, run func() T) T {
	t.Helper()
	result := make(chan T, 1)
	client.Post(func() { result <- run() })
	select {
	case value := <-result:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("client did not process a posted operation")
		var zero T
		return zero
	}
}

func openProtocolWindow(t *testing.T, client *Platform) *protocolWindowHandler {
	t.Helper()
	h := &protocolWindowHandler{focus: make(chan bool, 16)}
	err := protocolCall(t, client, func() error {
		w, err := client.NewWindow(platform.WindowOptions{Title: "Clipboard test", Width: 300, Height: 200, Resizable: true}, h)
		if err == nil {
			h.window = w.(*window)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	assertProtocolFocus(t, h, true)
	return h
}

func assertProtocolFocus(t *testing.T, h *protocolWindowHandler, want bool) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case focused := <-h.focus:
			if focused == want {
				return
			}
		case <-timer.C:
			t.Fatalf("window did not reach keyboard focus %v", want)
		}
	}
}

func TestWaylandProductionRequiresFIFO(t *testing.T) {
	if os.Getenv("AMBI_WAYLAND_TEST_COMPOSITOR") != "sway" {
		t.Skip("requires the pinned sway compositor without fifo-v1")
	}
	probed := false
	_, err := New(func(platform.SurfaceTarget) error {
		probed = true
		return nil
	})
	if probed || err == nil || !strings.Contains(err.Error(), "wp_fifo_manager_v1 is missing") {
		t.Fatalf("expected production FIFO rejection before surface probing, got %v", err)
	}
}

func TestWaylandCompositorClipboard(t *testing.T) {
	testexcl.Exclusive(t)
	if os.Getenv("AMBI_WAYLAND_CLIPBOARD_TEST") != "1" {
		t.Skip("requires a Wayland compositor with a configured keyboard seat")
	}
	first := protocolClient(t)
	if err := protocolCall(t, first, func() error {
		return first.WriteClipboardData(platform.ClipboardData{Text: "before input"})
	}); !errors.Is(err, errClipboardSerial) {
		t.Fatalf("write before serial: %v", err)
	}
	owner := openProtocolWindow(t, first)
	text := strings.Repeat("Clipboard 中文 ", 1<<15)
	var encoded bytes.Buffer
	pixels := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	pixels.SetNRGBA(1, 1, color.NRGBA{R: 255, G: 70, A: 230})
	if err := png.Encode(&encoded, pixels); err != nil {
		t.Fatal(err)
	}
	img := &testClipboardImage{done: make(chan struct{}), data: encoded.Bytes()}
	defer func() {
		select {
		case <-img.done:
		default:
			close(img.done)
		}
	}()
	if err := protocolCall(t, first, func() error {
		return first.WriteClipboardData(platform.ClipboardData{Text: text, Image: img, Sensitive: true})
	}); err != nil {
		t.Fatal(err)
	}
	if err := protocolCall(t, first, func() error {
		return first.WriteClipboardData(platform.ClipboardData{Text: "serial already used"})
	}); !errors.Is(err, errClipboardSerial) {
		t.Fatalf("write after the serial was used: %v", err)
	}
	second := protocolClient(t)
	_ = openProtocolWindow(t, second)
	assertProtocolFocus(t, owner, false)
	if err := protocolCall(t, first, func() error {
		return first.WriteClipboardData(platform.ClipboardData{Text: "while unfocused"})
	}); !errors.Is(err, errClipboardSerial) {
		t.Fatalf("write while unfocused: %v", err)
	}
	if err := protocolCall(t, first, first.ClearClipboard); !errors.Is(err, errClipboardSerial) {
		t.Fatalf("clear while unfocused: %v", err)
	}
	if local := protocolCall(t, first, func() bool {
		value, ok := first.ReadClipboard()
		return ok && value == text && first.OwnsClipboard()
	}); !local {
		t.Fatal("local selection was lost on focus change")
	}
	want := platform.ClipboardText | platform.ClipboardImage
	if got := protocolCall(t, second, second.ClipboardFormats); got != want {
		t.Fatalf("foreign clipboard formats = %v, want %v", got, want)
	}
	timedOut := make(chan error, 1)
	timeoutStart := time.Now()
	second.Post(func() {
		second.ReadClipboardData(platform.ClipboardImage, func(_ platform.ClipboardData, err error) {
			timedOut <- err
		})
	})
	select {
	case err := <-timedOut:
		if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(timeoutStart) < clipboardImageReadWait {
			t.Fatalf("clipboard read with a waiting source: %v after %v", err, time.Since(timeoutStart))
		}
		t.Logf("unresponsive clipboard source timed out after %v", time.Since(timeoutStart))
	case <-time.After(clipboardImageReadWait + time.Second):
		t.Fatal("clipboard read did not report its deadline")
	}
	type transfer struct {
		data platform.ClipboardData
		err  error
	}
	completed := make(chan transfer, 1)
	readStart := protocolCall(t, second, func() time.Time {
		start := time.Now()
		second.ReadClipboardData(want, func(data platform.ClipboardData, err error) {
			completed <- transfer{data, err}
		})
		return start
	})
	// Keep the image unavailable until after the posted UI task has run,
	// then finish encoding about 300 ms after the reader issued the request.
	postStart := time.Now()
	posted := make(chan time.Duration, 1)
	second.Post(func() { posted <- time.Since(postStart) })
	select {
	case latency := <-posted:
		if latency >= 250*time.Millisecond {
			t.Fatalf("pending clipboard read stalled the receiver UI for %v", latency)
		}
		t.Logf("receiver UI post during pending clipboard read: %v", latency)
	case <-time.After(250 * time.Millisecond):
		t.Fatal("pending clipboard read stalled the receiver UI")
	}
	select {
	case got := <-completed:
		t.Fatalf("clipboard read completed before the source finished: %v", got.err)
	case <-time.After(time.Until(readStart.Add(300 * time.Millisecond))):
		close(img.done)
	}
	var got transfer
	select {
	case got = <-completed:
		t.Logf("delayed clipboard text and PNG received after %v", time.Since(readStart))
	case <-time.After(time.Second):
		t.Fatal("clipboard read callback not delivered")
	}
	if got.err != nil || got.data.Text != text || got.data.ImageType != clipboardPNG ||
		!bytes.Equal(got.data.ImageBytes, encoded.Bytes()) {
		t.Fatalf("foreign transfer: text %d bytes, image %d bytes (%v)", len(got.data.Text), len(got.data.ImageBytes), got.err)
	}
	hint := protocolCall(t, second, func() string {
		offer := second.clipboardOffer()
		typ := offer.preferred([]string{clipboardSensitive})
		if typ == "" {
			return ""
		}
		bytes, err := second.receiveClipboard(offer, typ, time.Now().Add(time.Second))
		if err != nil {
			return err.Error()
		}
		return string(bytes)
	})
	if hint != "secret" {
		t.Fatalf("sensitive MIME = %q", hint)
	}
	type pipe struct {
		fd  int
		err error
	}
	slow := protocolCall(t, second, func() pipe {
		fd, err := second.requestClipboard(second.clipboardOffer(), clipboardTextUTF8)
		return pipe{fd, err}
	})
	if slow.err != nil {
		t.Fatal(slow.err)
	}
	defer unix.Close(slow.fd)
	// Wait until there is data, then leave most of it in the sender's pipe.
	if err := waitClipboardFD(slow.fd, unix.POLLIN, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	owned := protocolCall(t, first, first.OwnsClipboard)
	elapsed := time.Since(start)
	if !owned || elapsed >= 250*time.Millisecond {
		t.Fatalf("slow reader stalled the source UI for %v", elapsed)
	}
	t.Logf("source UI post with a full clipboard pipe: %v", elapsed)
	if err := protocolCall(t, second, func() error {
		return second.WriteClipboardData(platform.ClipboardData{Text: "replaced"})
	}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); protocolCall(t, first, first.OwnsClipboard); {
		if time.Now().After(deadline) {
			t.Fatal("replaced source did not receive cancelled")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// A new keyboard-enter serial represents the user's separate clear
	// action. Weston requires the new serial to be later than the copy.
	_ = openProtocolWindow(t, second)
	if err := protocolCall(t, second, second.ClearClipboard); err != nil {
		t.Fatal(err)
	}
	if protocolCall(t, second, second.OwnsClipboard) {
		t.Fatal("source retained ownership after clear")
	}
	if canRead := protocolCall(t, first, func() bool {
		_, ok := first.ReadClipboard()
		return ok || first.ClipboardFormats() != 0
	}); canRead {
		t.Fatal("unfocused client without a local source could read the old selection")
	}
	if got := protocolCall(t, second, func() platform.ClipboardFormat {
		if second.client.roundtrip(second.display) < 0 {
			return want
		}
		return second.ClipboardFormats()
	}); got != 0 {
		t.Fatalf("formats after the compositor processed clear = %v", got)
	}
}
