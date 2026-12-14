//go:build ambi_metrics

package ui

import (
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProfileImageDecode(t *testing.T) {
	t.Run("headless_concurrent_decode_writes_images_csv", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		var profileStopped atomic.Bool
		stopProfile := func() error {
			if profileStopped.Swap(true) {
				return nil
			}
			return p.stop()
		}
		t.Cleanup(func() {
			if err := stopProfile(); err != nil {
				t.Errorf("cleanup p.stop(): %v", err)
			}
		})

		png := readImageSourceFixture(t, "alpha.png")
		showImages := false
		showCancel := true
		var okLoads, errLoads atomic.Int32

		view := newView(func(*Cx) Element {
			root := Div().ID("root").Column().AlignItems(Start)
			if !showImages {
				return root
			}
			root.
				Child(ImageFromSource(ImageFile("ok-0.png")).ID("ok0").Size(16).OnLoad(func(*Cx, ImageLoad) {
					okLoads.Add(1)
				})).
				Child(ImageFromSource(ImageFile("ok-1.png")).ID("ok1").Size(16).OnLoad(func(*Cx, ImageLoad) {
					okLoads.Add(1)
				})).
				Child(ImageFromSource(ImageFile("bad.png")).ID("bad").Size(16).OnError(func(*Cx, error) {
					errLoads.Add(1)
				}))
			if showCancel {
				root.Child(ImageFromSource(ImageFile("cancel.png")).ID("cancel").Size(16))
			}
			return root
		})

		h := NewHeadless(view, HeadlessOptions{})
		t.Cleanup(h.Close)

		type decodeGateState struct {
			started chan struct{}
			release chan struct{}
		}
		var decodeGate atomic.Pointer[decodeGateState]

		calls := imageTestReader(t, h)
		h.Run(func(a *App) {
			a.profile = p
			h.w.enableProfile(p)
			loader := a.imageLoader()
			origDecode := loader.decode
			loader.decode = func(ctx context.Context, data []byte, ignoreOrientation bool, scale float32) (*image.RGBA, error) {
				rgba, err := origDecode(ctx, data, ignoreOrientation, scale)
				if gate := decodeGate.Swap(nil); gate != nil {
					close(gate.started)
					<-gate.release
				}
				return rgba, err
			}
			showImages = true
			h.w.invalidate(view)
		})

		var cancelCall imageTestCall
		for received := range 4 {
			select {
			case c := <-calls:
				switch c.name {
				case "ok-0.png", "ok-1.png":
					c.result <- imageTestRead{image: png}
				case "bad.png":
					c.result <- imageTestRead{image: []byte("corrupt-image-bytes")}
				case "cancel.png":
					cancelCall = c
				default:
					t.Fatalf("unexpected image read: %s", c.name)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for read %d of 4", received+1)
			}
		}
		if cancelCall.result == nil {
			t.Fatal("cancel.png read was never requested")
		}

		waitForCond(t, "initial ok and corrupt decodes finish", 5*time.Second, func() bool {
			h.Run(func(*App) {})
			return okLoads.Load() == 2 && errLoads.Load() == 1
		})

		// Unmount cancel.png while its background decode is in flight so the
		// completion records an unaccepted decode row (accepted=0).
		gate := &decodeGateState{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		var releaseOnce sync.Once
		releaseGate := func() {
			releaseOnce.Do(func() {
				close(gate.release)
			})
		}
		t.Cleanup(releaseGate)
		decodeGate.Store(gate)
		cancelCall.result <- imageTestRead{image: png}

		select {
		case <-gate.started:
		case <-time.After(5 * time.Second):
			t.Fatal("cancel.png decode never entered")
		}

		h.Run(func(*App) {
			showCancel = false
			h.w.invalidate(view)
		})
		releaseGate()
		h.Settle()

		waitForCond(t, "in-flight cancel decode completes", 5*time.Second, func() bool {
			var idle bool
			h.Run(func(a *App) {
				idle = a.imageLoader().decodes == 0
			})
			return idle
		})

		var stopErr error
		h.Run(func(a *App) {
			a.profile = nil
			stopErr = stopProfile()
		})
		if stopErr != nil {
			t.Fatalf("p.stop(): %v", stopErr)
		}
		if p.frames != nil || p.views != nil || p.images != nil {
			t.Fatalf("profile writers not cleared on stop: frames=%v views=%v images=%v", p.frames != nil, p.views != nil, p.images != nil)
		}

		header, rows := readProfileCSV(t, filepath.Join(p.dir, "images.csv"))
		wantHeader := []string{"t_ms", "decode_ms", "accepted", "failed"}
		if strings.Join(header, ",") != strings.Join(wantHeader, ",") {
			t.Fatalf("images.csv header = %v, want %v", header, wantHeader)
		}
		if len(rows) < 4 {
			t.Fatalf("expected at least 4 decode rows (2 ok, 1 bad, 1 cancelled), got %d: %v", len(rows), rows)
		}

		var seenOK, seenFailed, seenDiscarded bool
		for i, row := range rows {
			if len(row) != 4 {
				t.Fatalf("row %d = %v, want 4 columns", i, row)
			}
			for col := range 2 {
				if v, err := strconv.ParseFloat(row[col], 64); err != nil || v < 0 {
					t.Fatalf("row %d col %d invalid float %q (err=%v)", i, col, row[col], err)
				}
			}
			switch row[2] + "," + row[3] {
			case "1,0":
				seenOK = true
			case "1,1":
				seenFailed = true
			case "0,0", "0,1":
				seenDiscarded = true
			}
		}
		if !seenOK || !seenFailed || !seenDiscarded {
			t.Fatalf("missing expected decode outcome states (ok=%v failed=%v discarded=%v) in %v", seenOK, seenFailed, seenDiscarded, rows)
		}
	})

	t.Run("concurrent_stop_and_late_calls_no_race", func(t *testing.T) {
		p, err := startProfileSession(t.TempDir(), 0, false)
		if err != nil {
			t.Fatal(err)
		}
		var stopped atomic.Bool
		stopProfile := func() error {
			if stopped.Swap(true) {
				return nil
			}
			return p.stop()
		}
		t.Cleanup(func() {
			if err := stopProfile(); err != nil {
				t.Errorf("cleanup p.stop(): %v", err)
			}
		})
		app := newApp(nil, nil)
		app.profile = p

		const workers = 8
		const perWorker = 25
		start := make(chan struct{})
		var startOnce sync.Once
		releaseWorkers := func() {
			startOnce.Do(func() { close(start) })
		}
		var wg sync.WaitGroup
		t.Cleanup(func() {
			releaseWorkers()
			wg.Wait()
		})
		wg.Add(workers)
		for w := range workers {
			go func(id int) {
				defer wg.Done()
				<-start
				for i := range perWorker {
					var decodeErr error
					if (id+i)%3 == 0 {
						decodeErr = errors.New("decode boom")
					}
					app.profileImageDecode(imageCompletion{
						duration: time.Millisecond,
						err:      decodeErr,
					}, i%2 == 0)
				}
			}(w)
		}

		releaseWorkers()
		if err := stopProfile(); err != nil {
			t.Fatalf("p.stop(): %v", err)
		}
		wg.Wait()

		if p.frames != nil || p.views != nil || p.images != nil {
			t.Fatalf("writers not cleared after stop: frames=%v views=%v images=%v", p.frames != nil, p.views != nil, p.images != nil)
		}
		if p.err != nil {
			t.Fatalf("unexpected profile error during concurrent stop: %v", p.err)
		}

		// Calling profileImageDecode after stop must ignore writes safely.
		csvPath := filepath.Join(p.dir, "images.csv")
		before, err := os.ReadFile(csvPath)
		if err != nil {
			t.Fatal(err)
		}
		app.profileImageDecode(imageCompletion{duration: time.Millisecond}, true)
		app.profileImageDecode(imageCompletion{duration: 0}, true)
		if p.err != nil {
			t.Fatalf("late profileImageDecode set p.err: %v", p.err)
		}
		after, err := os.ReadFile(csvPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Fatalf("images.csv modified after stop: before=%d bytes after=%d bytes", len(before), len(after))
		}
	})
}
