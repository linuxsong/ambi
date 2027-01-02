//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"bytes"
	"errors"
	"image"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
	"golang.org/x/sys/unix"
)

func TestClipboardMIMEPriority(t *testing.T) {
	o := &selectionOffer{types: map[string]string{
		"utf8_string": "UTF8_STRING", "string": "STRING", clipboardTextUTF8: "text/plain;charset=UTF-8",
		"image/png": "image/png", "image/bmp": "image/bmp", "image/jpeg": "image/jpeg",
	}}
	for _, want := range []string{"text/plain;charset=UTF-8", "UTF8_STRING", "STRING", ""} {
		if got := o.preferred(clipboardTextTypes[:]); got != want {
			t.Fatalf("text MIME = %q, want %q", got, want)
		}
		delete(o.types, strings.ToLower(want))
	}
	for _, want := range []string{"image/png", "image/bmp", "image/jpeg", ""} {
		if got := o.preferred(clipboardImageTypes[:]); got != want {
			t.Fatalf("image MIME = %q, want %q", got, want)
		}
		delete(o.types, want)
	}
	if got, err := clipboardText([]byte{0xe9}, "STRING"); err != nil || got != "é" {
		t.Fatalf("Latin-1 transfer: %q, %v", got, err)
	}
}

func TestClipboardRequiresInputSerial(t *testing.T) {
	p := &Platform{clipboardState: clipboardState{dataDeviceManager: 1}}
	p.input = &input{p: p, seats: map[uint32]*inputSeat{}}
	s := &inputSeat{input: p.input, seatClipboard: seatClipboard{dataDevice: 1}}
	p.input.seats[1] = s
	if err := p.WriteClipboardData(platform.ClipboardData{Text: "without focus"}); !errors.Is(err, errClipboardSerial) {
		t.Fatal(err)
	}
	s.focused = &window{}
	if err := p.WriteClipboardData(platform.ClipboardData{Text: "without input"}); !errors.Is(err, errClipboardSerial) {
		t.Fatal(err)
	}
	if p.OwnsClipboard() {
		t.Fatal("a rejected write acquired ownership")
	}
	s.recordSerial(0, s.focused)
	if s.serial.order == 0 || p.clipboardSeat() != s {
		t.Fatal("serial zero after wrap should be valid")
	}
}

type testClipboardImage struct {
	done      chan struct{}
	closeOnce sync.Once
	data      []byte
	cancelled atomic.Bool
}

func (i *testClipboardImage) closeDone() {
	i.closeOnce.Do(func() {
		close(i.done)
	})
}

func (i *testClipboardImage) Done() <-chan struct{} { return i.done }
func (i *testClipboardImage) PNG() []byte           { return i.data }
func (i *testClipboardImage) Image() image.Image    { return nil }
func (i *testClipboardImage) Cancel()               { i.cancelled.Store(true) }

func TestClipboardPipesAndDelayedImage(t *testing.T) {
	newPipe := func() (*os.File, int) {
		t.Helper()
		var fds [2]int
		if err := unix.Pipe2(fds[:], unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		return os.NewFile(uintptr(fds[0]), "clipboard receiver"), fds[1]
	}
	p := &Platform{}
	imageData := bytes.Repeat([]byte("image"), 1<<18)
	img := &testClipboardImage{done: make(chan struct{}), data: imageData}
	src := &selectionSource{data: platform.ClipboardData{Image: img, Sensitive: true}}
	imageRead, imageWrite := newPipe()
	defer imageRead.Close()
	p.sendClipboard(src, clipboardPNG, imageWrite)

	hintRead, hintWrite := newPipe()
	defer hintRead.Close()
	p.sendClipboard(src, clipboardSensitive, hintWrite)
	if hint, err := io.ReadAll(hintRead); err != nil || string(hint) != "secret" {
		t.Fatalf("sensitive marker: %q (%v)", hint, err)
	}
	p.dropClipboardSource(src)
	if img.cancelled.Load() {
		t.Fatal("replacement cancelled an image with a pending request")
	}
	unrequested := &testClipboardImage{done: make(chan struct{})}
	p.dropClipboardSource(&selectionSource{data: platform.ClipboardData{Image: unrequested}})
	if !unrequested.cancelled.Load() {
		t.Fatal("replacement kept encoding an image with no pending request")
	}

	img.closeDone()
	// This slow reader leaves the writer blocked on a full pipe.
	time.Sleep(20 * time.Millisecond)
	brokenRead, brokenWrite := newPipe()
	brokenRead.Close()
	p.sendClipboard(src, clipboardSensitive, brokenWrite)
	if got, err := io.ReadAll(imageRead); err != nil || !bytes.Equal(got, imageData) {
		t.Fatalf("delayed large image: %d bytes (%v)", len(got), err)
	}
	p.clipboardSends.Wait()
}

func clipboardTestPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close(); writer.Close() })
	return reader, writer
}

func TestClipboardReadPipe(t *testing.T) {
	testexcl.Exclusive(t)
	t.Run("chunks and EOF", func(t *testing.T) {
		reader, writer := clipboardTestPipe(t)
		chunk := bytes.Repeat([]byte("clipboard"), 4096)
		written := make(chan error, 1)
		go func() {
			defer writer.Close()
			for range 3 {
				if _, err := writer.Write(chunk); err != nil {
					written <- err
					return
				}
			}
			written <- nil
		}()
		got, err := (clipboardRead{file: reader, deadline: time.Now().Add(time.Second), limit: platform.MaxDataPackageBytes}).read()
		if err != nil || !bytes.Equal(got, bytes.Repeat(chunk, 3)) {
			t.Fatalf("read %d bytes: %v", len(got), err)
		}
		if err := <-written; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("timeout with partial data", func(t *testing.T) {
		reader, writer := clipboardTestPipe(t)
		if _, err := writer.WriteString("partial"); err != nil {
			t.Fatal(err)
		}
		data, err := (clipboardRead{file: reader, deadline: time.Now().Add(20 * time.Millisecond), limit: platform.MaxDataPackageBytes}).read()
		if len(data) != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("read %q: %v", data, err)
		}
	})
	t.Run("shutdown while reading", func(t *testing.T) {
		reader, _ := clipboardTestPipe(t)
		p := &Platform{clipboardState: clipboardState{clipboardReadFiles: map[*os.File]struct{}{reader: {}}}}
		started := make(chan struct{})
		done := make(chan error, 1)
		p.clipboardReads.Go(func() {
			close(started)
			_, err := (clipboardRead{file: reader, deadline: time.Now().Add(time.Second), limit: platform.MaxDataPackageBytes}).read()
			done <- err
		})
		<-started
		select {
		case err := <-done:
			t.Fatalf("read stopped before shutdown: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		start := time.Now()
		p.finishClipboard()
		if err := <-done; !errors.Is(err, os.ErrClosed) || time.Since(start) >= 250*time.Millisecond {
			t.Fatalf("shutdown took %v, read error: %v", time.Since(start), err)
		}
	})
}

func TestClipboardSyncReadDeadline(t *testing.T) {
	testexcl.Exclusive(t)
	reader, _ := clipboardTestPipe(t)
	if clipboardSyncReadWait != 100*time.Millisecond {
		t.Fatalf("sync read wait = %v, want 100 ms", clipboardSyncReadWait)
	}
	start := time.Now()
	_, err := (clipboardRead{file: reader, deadline: start.Add(clipboardSyncReadWait), limit: platform.MaxDataPackageBytes}).read()
	elapsed := time.Since(start)
	if !errors.Is(err, os.ErrDeadlineExceeded) || elapsed < clipboardSyncReadWait || elapsed >= 250*time.Millisecond {
		t.Fatalf("sync read deadline: %v after %v", err, elapsed)
	}
}

func TestWaylandClipboardRichOwnedAndForeign(t *testing.T) {
	// Owned selectionSource reports full formats and clones slices/maps safely.
	wantHTML := "<b>Wayland</b>"
	wantURLs := []string{"https://example.com/wl"}
	wantFiles := []string{"/tmp/wl.txt"}
	wantCustom := map[string][]byte{"application/x-ambi-wl": {1, 2, 3}}

	p := &Platform{
		clipboardState: clipboardState{
			dataDeviceManager: 10,
			clipboardSource: &selectionSource{
				hasText: true,
				data: platform.ClipboardData{
					Text:   "wl",
					HTML:   wantHTML,
					URLs:   wantURLs,
					Files:  wantFiles,
					Custom: wantCustom,
				},
			},
		},
	}
	wantMask := platform.ClipboardText | platform.ClipboardHTML |
		platform.ClipboardURLs | platform.ClipboardFiles | platform.ClipboardCustom
	if f := p.ClipboardFormats(); f != wantMask {
		t.Fatalf("owned ClipboardFormats = %b, want %b", f, wantMask)
	}

	gotCh := make(chan platform.ClipboardData, 1)
	p.ReadClipboardData(wantMask, func(d platform.ClipboardData, err error) {
		if err != nil {
			t.Errorf("ReadClipboardData err = %v", err)
		}
		gotCh <- d
	})
	p.mu.Lock()
	q := p.posted
	p.posted = nil
	p.mu.Unlock()
	for _, fn := range q {
		fn()
	}
	d := <-gotCh
	if d.Text != "wl" || d.HTML != wantHTML || !reflect.DeepEqual(d.URLs, wantURLs) ||
		!reflect.DeepEqual(d.Files, wantFiles) || !bytes.Equal(d.Custom["application/x-ambi-wl"], []byte{1, 2, 3}) {
		t.Fatalf("owned ReadClipboardData = %+v", d)
	}

	// Reject invalid Custom key / >16 MiB before acquiring seat or writing wire data.
	if err := p.WriteClipboardData(platform.ClipboardData{Custom: map[string][]byte{"bad key": {1}}}); err == nil {
		t.Fatalf("expected invalid custom key error")
	}
	if err := p.WriteClipboardData(platform.ClipboardData{HTML: strings.Repeat("x", platform.MaxDataPackageBytes+1)}); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("oversized HTML write = %v, want ErrDataTooLarge", err)
	}

	// Empty WriteClipboardText("") must expose ClipboardText in ClipboardFormats().
	pEmpty := &Platform{
		clipboardState: clipboardState{
			dataDeviceManager: 10,
			clipboardSource:   &selectionSource{hasText: true},
		},
	}
	if f := pEmpty.ClipboardFormats(); f != platform.ClipboardText {
		t.Fatalf("empty text ClipboardFormats = %b, want ClipboardText", f)
	}
}
