package ui

import (
	"context"
	"errors"
	"image"
	"io"
	"io/fs"
	"runtime"
	"sync"
	"sync/atomic"

	"testing"
	"time"
)

func TestImageSourceReadQuota(t *testing.T) {
	png := readImageSourceFixture(t, "alpha.png")
	var paths []string
	var showBytes bool
	bytesSource := ImageBytes(png)
	view := newView(func(*Cx) Element {
		root := Div()
		for _, path := range paths {
			root.Child(ImageFromSource(ImageFile(path)).ID(path))
		}
		if showBytes {
			root.Child(ImageFromSource(bytesSource).ID("bytes"))
		}
		return root
	})
	h := headless(t, view)
	calls := imageTestReader(t, h)
	h.Run(func(a *App) {
		paths = []string{"first"}
		h.w.invalidate(view)
	})
	first := nextImageTestCall(t, calls, "first")
	h.Run(func(a *App) {
		paths, showBytes = []string{"first", "second", "queued"}, true
		h.w.invalidate(view)
	})
	second := nextImageTestCall(t, calls, "second")
	waitImageTest(t, func() bool {
		var ready bool
		h.Run(func(a *App) {
			ready = h.w.presented.byID.get("bytes").img != nil
			if a.images.local.active != imageReadQuota || a.images.local.queue.Len() != 1 {
				t.Error("local read quotas were not held independently of byte decoding")
			}
		})
		return ready
	})
	h.Run(func(a *App) {
		paths = paths[:2]
		h.w.invalidate(view)
	})
	second.result <- imageTestRead{image: png}
	waitImageTest(t, func() bool {
		var ready bool
		h.Run(func(a *App) { ready = h.w.presented.byID.get("second").img != nil })
		return ready
	})
	first.result <- imageTestRead{image: png}
	h.Settle()
	if len(calls) != 0 {
		t.Fatal("an unmounted queued read was opened")
	}
	noErrors(t, h)
}

func TestImageSourceDecodeHandoffQuota(t *testing.T) {
	original := runtime.GOMAXPROCS(4)
	t.Cleanup(func() { runtime.GOMAXPROCS(original) })
	limit := imageDecodeLimit()
	png := readImageSourceFixture(t, "alpha.png")
	source := make([]ImageSource, limit+1)
	for i := range source {
		source[i] = ImageBytes(png)
	}
	wake := make(chan struct{}, len(source))
	started := make(chan struct{}, len(source))
	gate := make(chan struct{})
	l := &imageLoader{
		mailbox: &imageMailbox{wake: func() { wake <- struct{}{} }},
		jobs:    make(map[imageRequestKey]*imageJob),
		decode: func(ctx context.Context, data []byte, ignore bool, scale float32) (*image.RGBA, error) {
			started <- struct{}{}
			<-gate
			return decodeSourceImage(ctx, data, ignore, scale)
		},
	}
	defer l.mailbox.close()
	called := 0
	subscriber := imageSubscriber{ready: func(imageRequestKey) { called++ }}
	for _, src := range source {
		l.subscribe(src, &subscriber)
	}
	l.advance()
	close(gate)
	waitImageTest(t, func() bool {
		l.mailbox.mu.Lock()
		defer l.mailbox.mu.Unlock()
		return len(l.mailbox.results) == limit
	})
	if l.decodes != limit || l.decodeQ.Len() != 1 || called != 0 || len(started) != limit {
		t.Fatal("completed work waiting for UI did not hold its decode permit")
	}
	l.unsubscribe(source[0].key, &subscriber)
	l.receive()
	if l.snapshot(source[0].key).ready() || called != limit-1 || l.decodes != 1 {
		t.Fatalf("stale completion accepted or quota incorrect: callbacks=%d, decodes=%d", called, l.decodes)
	}
	waitImageTest(t, func() bool {
		l.mailbox.mu.Lock()
		defer l.mailbox.mu.Unlock()
		return len(l.mailbox.results) == 1
	})
	l.receive()
	if l.decodes != 0 || called != limit {
		t.Fatalf("remaining callbacks=%d, decodes=%d", called, l.decodes)
	}
}

func TestImageSourceReadAndCacheLimits(t *testing.T) {
	subscriber := imageSubscriber{}
	l := &imageLoader{jobs: make(map[imageRequestKey]*imageJob)}
	block := make([]byte, imageIdleCacheSize/2)
	for i := range 3 {
		source := ImageFile(string(rune('a' + i)))
		key := source.key
		l.jobs[key] = &imageJob{key: key, phase: imageComplete, listeners: map[*imageSubscriber]int{&subscriber: 1},
			result: imageSnapshot{data: &ImageData{rgba: &image.RGBA{Pix: block}}},
		}
		l.unsubscribe(key, &subscriber)
		l.advance()
	}
	if l.bytes != imageIdleCacheSize || l.jobs[ImageFile("a").key] != nil || l.idle.Len() != 2 {
		t.Fatalf("idle cache size=%d entries=%d", l.bytes, l.idle.Len())
	}
	large := ImageFile("too-large-to-cache").key
	l.jobs[large] = &imageJob{key: large, phase: imageComplete, cancel: func() {},
		listeners: map[*imageSubscriber]int{&subscriber: 1},
		result:    imageSnapshot{data: &ImageData{rgba: &image.RGBA{Pix: make([]byte, imageIdleCacheSize+1)}}},
	}
	l.unsubscribe(large, &subscriber)
	l.advance()
	if l.bytes != imageIdleCacheSize || l.jobs[large] != nil || l.idle.Len() != 2 {
		t.Fatal("an oversized idle result evicted cacheable images")
	}
	l.subscribe(ImageFile("b"), &subscriber)
	if l.bytes != imageIdleCacheSize/2 || l.idle.Len() != 1 {
		t.Fatalf("active image counted as idle: %d bytes", l.bytes)
	}

	for _, size := range []int64{maxImageEncodedBytes, maxImageEncodedBytes + 1} {
		reader := &boundedImageFile{remaining: size + 10, declared: 0, prefix: []byte("\x89PNG\r\n\x1a\n")}
		if size == maxImageEncodedBytes {
			reader.remaining = size
		}
		data, err := readSourceImage(context.Background(), ImageResource(imageFileSystem{reader}, "image"))
		if size == maxImageEncodedBytes && (err != nil || int64(len(data)) != size) {
			t.Errorf("equal limit: %d bytes, %v", len(data), err)
		}
		if size > maxImageEncodedBytes && (!errors.Is(err, ErrImageTooLarge) || reader.remaining != 10) {
			t.Errorf("over limit: %v, %d unread bytes", err, reader.remaining)
		}
	}
}

type imageFileSystem struct{ file fs.File }

func (f imageFileSystem) Open(string) (fs.File, error) { return f.file, nil }

type boundedImageFile struct {
	remaining int64
	declared  int64
	prefix    []byte
	offset    int
}

func (f *boundedImageFile) Read(p []byte) (int, error) {
	n := int(min(f.remaining, int64(len(p))))
	if n == 0 {
		return 0, io.EOF
	}
	if f.offset < len(f.prefix) {
		copied := copy(p[:n], f.prefix[f.offset:])
		f.offset += copied
	}
	f.remaining -= int64(n)
	return n, nil
}

func (f *boundedImageFile) Close() error               { return nil }
func (f *boundedImageFile) Stat() (fs.FileInfo, error) { return f, nil }
func (f *boundedImageFile) Name() string               { return "image" }
func (f *boundedImageFile) Size() int64                { return f.declared }
func (f *boundedImageFile) Mode() fs.FileMode          { return 0600 }
func (f *boundedImageFile) ModTime() time.Time         { return time.Time{} }
func (f *boundedImageFile) IsDir() bool                { return false }
func (f *boundedImageFile) Sys() any                   { return nil }

func TestImageSourceDropsQueuedCompletion(t *testing.T) {
	original := runtime.GOMAXPROCS(4)
	t.Cleanup(func() { runtime.GOMAXPROCS(original) })
	if imageDecodeLimit() < 2 {
		t.Skip("requires decode concurrency >= 2 (single-threaded runtime)")
	}
	var shown bool
	var callbacks atomic.Int32
	sources := []ImageSource{ImageBytes([]byte{1}), ImageBytes([]byte{2})}
	view := newView(func(*Cx) Element {
		root := Div()
		if shown {
			for _, source := range sources {
				root.Child(ImageFromSource(source).OnLoad(func(*Cx, ImageLoad) { callbacks.Add(1) }))
			}
		}
		return root
	})
	h := headless(t, view)
	started := make(chan byte, len(sources))
	decoded := make(chan byte, len(sources))
	var release [2]func()
	var gates [2]chan struct{}
	for i := range gates {
		gates[i] = make(chan struct{})
		release[i] = sync.OnceFunc(func() { close(gates[i]) })
		t.Cleanup(release[i])
	}
	var box *imageMailbox
	h.Run(func(a *App) {
		loader := a.imageLoader()
		box = loader.mailbox
		loader.decode = func(_ context.Context, data []byte, _ bool, _ float32) (*image.RGBA, error) {
			key := data[0]
			started <- key
			<-gates[key-1]
			defer func() { decoded <- key }()
			return image.NewRGBA(image.Rect(0, 0, 4, 4)), nil
		}
		shown = true
		h.w.invalidate(view)
	})
	waitImageTest(t, func() bool { return len(started) == len(sources) })

	blocked, resume := make(chan struct{}), make(chan struct{})
	resumeUI := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(resumeUI)
	go h.Run(func(*App) {
		close(blocked)
		<-resume
	})
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("UI handoff gate did not start")
	}
	release[0]()
	waitImageTest(t, func() bool {
		box.mu.Lock()
		defer box.mu.Unlock()
		return len(box.results) == 1 && box.results[0].pixels != nil
	})
	// Signal shutdown while the UI thread is still blocked in <-resume so the
	// queued completion is dropped on exit, then release the gate and wait for
	// Close to finish teardown.
	h.signalStop()
	resumeUI()
	h.Close()
	waitImageTest(t, func() bool {
		box.mu.Lock()
		defer box.mu.Unlock()
		return box.wake == nil && len(box.results) == 0 && h.w.imageBusy.Load() == 0
	})
	release[1]()
	waitImageTest(t, func() bool { return len(decoded) == len(sources) })
	if callbacks.Load() != 0 {
		t.Error("closing Headless delivered a callback from a queued or late completion")
	}
}

func TestImageSourceDecodeConcurrencyTracksGOMAXPROCS(t *testing.T) {
	original := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(original) })
	l := &imageLoader{
		mailbox: &imageMailbox{wake: func() {}},
		jobs:    make(map[imageRequestKey]*imageJob),
	}
	t.Cleanup(l.mailbox.close)
	for _, tc := range []struct{ procs, limit int }{{1, 1}, {2, 1}, {4, 2}, {8, 2}} {
		runtime.GOMAXPROCS(tc.procs)
		if runtime.GOMAXPROCS(0) != tc.procs {
			continue
		}
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(release)
		started := make(chan struct{}, 3)
		l.decode = func(context.Context, []byte, bool, float32) (*image.RGBA, error) {
			started <- struct{}{}
			<-gate
			return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
		}
		done := 0
		subscriber := imageSubscriber{ready: func(imageRequestKey) { done++ }}
		for i := range 3 {
			l.subscribe(ImageBytes([]byte{byte(i)}), &subscriber)
		}
		l.advance()
		if l.decodes != tc.limit || l.decodeQ.Len() != 3-tc.limit {
			t.Errorf("GOMAXPROCS=%d: %d decoding, %d queued, want %d decoding", tc.procs, l.decodes, l.decodeQ.Len(), tc.limit)
		}
		waitImageTest(t, func() bool { return len(started) >= tc.limit })
		release()
		for l.decodes != 0 {
			waitImageTest(t, func() bool {
				l.mailbox.mu.Lock()
				defer l.mailbox.mu.Unlock()
				return len(l.mailbox.results) > 0
			})
			l.receive()
		}
		if done != 3 || l.decodeQ.Len() != 0 {
			t.Fatal("completing a decode did not release capacity for queued work")
		}
	}
}

func TestImageSourceCanceledDecodeDoesNotPublishError(t *testing.T) {
	first := ImageBytes([]byte{1})
	next := ImageBytes([]byte{2})
	var source ImageSource
	var failures []error
	var loaded int
	view := newView(func(*Cx) Element {
		if source.key.kind == 0 {
			return Div()
		}
		return ImageFromSource(source).OnError(func(_ *Cx, err error) {
			failures = append(failures, err)
		}).OnLoad(func(*Cx, ImageLoad) { loaded++ })
	})
	h := headless(t, view)
	started := make(chan struct{})
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	h.Run(func(a *App) {
		a.imageLoader().decode = func(_ context.Context, data []byte, _ bool, _ float32) (*image.RGBA, error) {
			if data[0] == 1 {
				close(started)
				<-gate
				return nil, context.Canceled
			}
			return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
		}
		source = first
		h.w.invalidate(view)
	})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("decode did not start")
	}
	h.Run(func(a *App) {
		// Keep the job installed until handoff to exercise the receive guard
		// independently of the usual unsubscribe/delete path.
		a.images.jobs[first.key].cancel()
	})
	release()
	waitImageTest(t, func() bool {
		var released bool
		h.Run(func(a *App) { released = a.images.decodes == 0 })
		return released
	})
	h.Run(func(a *App) {
		if a.images.snapshot(first.key).ready() {
			t.Error("canceled result was published")
		}
		source = next
		h.w.invalidate(view)
	})
	h.Settle()
	if len(failures) != 0 || loaded != 1 {
		t.Fatalf("canceled decode produced OnError or next decode failed: errors=%v, loads=%d", failures, loaded)
	}
	noErrors(t, h)
}

func TestImageSlotSetInlineUpgradeAndDelete(t *testing.T) {
	s := &imageSubscriptions{
		slots: make(map[*nodeSlot]imageSubscription),
		byKey: make(map[imageRequestKey]imageSlotSet),
	}
	keyA := ImageBytes([]byte{1}).key
	keyB := ImageBytes([]byte{2}).key
	slot1, slot2, slot3, slot4 := &nodeSlot{}, &nodeSlot{}, &nodeSlot{}, &nodeSlot{}

	// 1 & 2 slots stay inline, duplicate add is idempotent, same-key update preserves index.
	s.setSlot(slot1, imageSubscription{key: keyA, active: true})
	s.setSlot(slot1, imageSubscription{key: keyA, active: true, terminal: true})
	s.setSlot(slot2, imageSubscription{key: keyA, active: true})
	set := s.byKey[keyA]
	if set.many != nil || set.count != 2 || set.inline[0] != slot1 || set.inline[1] != slot2 {
		t.Fatalf("inline set unexpected: %+v", set)
	}

	// Adding 3rd slot upgrades to map and clears inline pointers.
	s.setSlot(slot3, imageSubscription{key: keyA, active: true})
	set = s.byKey[keyA]
	if set.many == nil || set.count != 0 || set.inline != ([2]*nodeSlot{}) || len(set.many) != 3 {
		t.Fatalf("upgraded set unexpected: %+v", set)
	}
	s.setSlot(slot4, imageSubscription{key: keyA, active: true})
	if len(s.byKey[keyA].many) != 4 {
		t.Fatalf("len(many) = %d, want 4", len(s.byKey[keyA].many))
	}

	// Switch slot2 to keyB and delete remaining keyA slots until keyA is removed.
	s.setSlot(slot2, imageSubscription{key: keyB, active: true})
	if _, ok := s.byKey[keyA].many[slot2]; ok || len(s.byKey[keyA].many) != 3 {
		t.Fatalf("slot2 not removed from keyA: %+v", s.byKey[keyA].many)
	}
	for _, slot := range []*nodeSlot{slot1, slot3, slot4} {
		s.deleteSlot(slot)
	}
	if _, exists := s.byKey[keyA]; exists {
		t.Fatal("keyA remained in byKey after all slots deleted")
	}

	// Inline removal shifts tail cleanly and clears freed pointer slot.
	s.setSlot(slot1, imageSubscription{key: keyB, active: true})
	s.deleteSlot(slot2)
	set = s.byKey[keyB]
	if set.count != 1 || set.inline[0] != slot1 || set.inline[1] != nil {
		t.Fatalf("inline delete did not clear tail: %+v", set)
	}
	s.deleteSlot(slot1)
	if _, exists := s.byKey[keyB]; exists {
		t.Fatal("keyB remained in byKey after last inline slot deleted")
	}
}

type blockingTrayImageFetcher struct {
	started  chan struct{}
	canceled chan struct{}
}

func (f *blockingTrayImageFetcher) FetchImage(ctx context.Context, _ string) (io.ReadCloser, error) {
	close(f.started)
	<-ctx.Done()
	close(f.canceled)
	return nil, ctx.Err()
}

func TestTrayPanelImageSourceDropOnStopImages(t *testing.T) {
	fetcher := &blockingTrayImageFetcher{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	source := ImageFetch(fetcher, "tray-img")
	panelView := newView(func(*Cx) Element {
		return Div().ID("panelRoot").Child(
			ImageFromSource(source).ID("trayImg").Width(32).Height(32),
		)
	})
	h := NewHeadless(emptyView(), HeadlessOptions{Width: 320, Height: 240, ManualClock: true})
	t.Cleanup(h.Close)

	h.Run(func(a *App) {
		tr, err := a.NewTray(TrayOptions{
			Icon:  trayIcon(),
			Panel: &TrayPanelOptions{Root: panelView},
		})
		if err != nil {
			t.Fatal(err)
		}
		tr.OpenPanel()
	})

	select {
	case <-fetcher.started:
	case <-time.After(5 * time.Second):
		t.Fatal("tray panel image fetch did not start")
	}

	var panelRT *windowRuntime
	h.Run(func(a *App) {
		if len(a.trays) != 1 || a.trays[0].panel == nil || a.trays[0].panel.rt == nil {
			t.Fatal("tray panel runtime missing")
		}
		panelRT = a.trays[0].panel.rt
		if panelRT.sourceSubscriptions == nil || panelRT.imageBusy.Load() != 1 {
			t.Fatalf("unexpected tray panel subscription state: subs=%v busy=%d", panelRT.sourceSubscriptions != nil, panelRT.imageBusy.Load())
		}
	})

	h.Close()
	select {
	case <-fetcher.canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("tray panel image fetch was not canceled on close")
	}
	// dropSourceImages writes sourceSubscriptions = nil before imageBusy.Store(0),
	// so observing imageBusy == 0 synchronizes with the headless pump shutdown.
	waitImageTest(t, func() bool { return panelRT.imageBusy.Load() == 0 })
	if panelRT.sourceSubscriptions != nil {
		t.Fatal("tray panel subscriptions not dropped on close")
	}
}
