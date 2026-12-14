package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"testing"
	"time"
)

type incrementalImageResult struct {
	pixels *image.RGBA
	err    error
}

type incrementalImageDecode struct {
	token byte
	reply chan incrementalImageResult
}

func makeSniffablePayload(token byte) []byte {
	payload := make([]byte, imageHeaderSniffBytes+1)
	copy(payload, "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	payload[len(payload)-1] = token
	return payload
}

type incrementalTestFetcher struct {
	id string
}

func (incrementalTestFetcher) FetchImage(_ context.Context, key string) (io.ReadCloser, error) {
	token := byte(1)
	if len(key) > 0 && key[len(key)-1] == '2' {
		token = 2
	}
	return io.NopCloser(bytes.NewReader(makeSniffablePayload(token))), nil
}

// Keep the image trace independent of the general tree's random draws. A
// gated decoder lets a real completion arrive after the same key has been
// subscribed again, without racing the random mutations or sleeping for I/O.
func runIncrementalImageChanges(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	const listID = "root/probe/list"
	rowID := func(row int) string { return listID + "/" + strconv.Itoa(row) }
	rows := make([]int, 32)
	for i := range rows {
		rows[i] = i
	}
	active := -1
	var source ImageSource
	var picture, waiting, retry Ref
	type notification struct {
		row  int
		load ImageLoad
		err  error
	}
	var calls []notification
	var siblingText string
	sibling := newView(func(*Cx) Element { return Text(siblingText).ID("unrelated") })
	probe := newView(func(*Cx) Element {
		list := List("list", Slice(rows, strconv.Itoa), func(_ *Cx, row, _ int) Element {
			if row != active {
				return Text("Other row")
			}
			return ImageFromSource(source).ID("image").Ref(&picture).Width(112).Height(28).AlignSelf(Start).
				Label("Image probe").
				Placeholder(Button("waiting", "Waiting").Ref(&waiting)).
				Fallback(Div().Row().Child(Text("Failed"), Button("retry", "Retry").Ref(&retry))).
				OnLoad(func(_ *Cx, load ImageLoad) {
					calls = append(calls, notification{row: row, load: load})
				}).
				OnError(func(_ *Cx, err error) {
					calls = append(calls, notification{row: row, err: err})
				})
		}).RowHeight(32).Height(64).Shrink(0)
		return Div().ID("probe").Column().Child(Div().ID("memo").Child(Text("Images")), list)
	})
	// Lists rebuild their containing views on scroll. Put an unrelated
	// resource leaf and its changing sibling under a reusable view so the
	// trace also exercises subscription inheritance through a path copy.
	pathView := newView(func(*Cx) Element {
		return Div().ID("path").Child(ImageFromSource(ImageSource{}).ID("path-image").Size(0), Embed(sibling))
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(Embed(probe), Embed(pathView))
	})
	h := NewHeadless(root, HeadlessOptions{
		Width: 200, Height: 144, ManualClock: true, verifyIncremental: true, verifyNotify: true,
	})
	started := make(chan incrementalImageDecode, 4)
	stop := make(chan struct{})
	defer func() {
		close(stop)
		h.Close()
	}()
	var loader *imageLoader
	h.do(func() {
		h.app.SetImageHTTPOptions(ImageHTTPOptions{
			EncodedCacheBytes: -1,
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				token := byte(1)
				if len(req.URL.Path) > 0 && req.URL.Path[len(req.URL.Path)-1] == '2' {
					token = 2
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     http.Header{"Cache-Control": []string{"no-store"}},
					Body:       io.NopCloser(bytes.NewReader(makeSniffablePayload(token))),
					Request:    req,
				}, nil
			}),
		})
		loader = h.app.imageLoader()
		loader.decode = func(_ context.Context, data []byte, _ bool, _ float32) (*image.RGBA, error) {
			request := incrementalImageDecode{token: data[len(data)-1], reply: make(chan incrementalImageResult, 1)}
			select {
			case started <- request:
			case <-stop:
				return nil, context.Canceled
			}
			select {
			case result := <-request.reply:
				return result.pixels, result.err
			case <-stop:
				return nil, context.Canceled
			}
		}
	})

	nextDecode := func(token byte) incrementalImageDecode {
		t.Helper()
		select {
		case request := <-started:
			if request.token != token {
				t.Fatalf("started decode for token %d, want %d", request.token, token)
			}
			return request
		case <-time.After(5 * time.Second):
			t.Fatalf("decode for token %d did not start", token)
			return incrementalImageDecode{}
		}
	}
	waitDecodes := func(want int) {
		t.Helper()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			var decodes int
			h.do(func() { decodes = loader.decodes })
			if decodes == want {
				return
			}
			select {
			case <-deadline.C:
				t.Fatalf("loader has %d decodes, want %d", decodes, want)
			default:
			}
		}
	}
	mount := func(row int, value ImageSource, reveal bool) {
		h.do(func() {
			active, source = row, value
			h.w.invalidate(probe)
			if reveal {
				(&Cx{w: h.w, view: probe}).ScrollToIndex(listID, row, ScrollOptions{})
			}
		})
	}
	var history []repaintFrameSnapshot
	check := func(row int, role Role, branch string, count int) {
		t.Helper()
		noErrors(t, h)
		id := rowID(row) + "/image"
		if picture.ID() != id {
			t.Fatalf("image ref = %q, want %q", picture.ID(), id)
		}
		n := h.Find(id)
		if n == nil || n.Role != string(role) || n.Label != "Image probe" {
			t.Fatalf("%s: image semantics = %#v, want labeled %s", id, n, role)
		}
		for _, part := range []struct {
			name string
			ref  *Ref
		}{{"waiting", &waiting}, {"retry", &retry}} {
			child := id + "/" + part.name
			if part.name == branch {
				if part.ref.ID() != child || n.Find(child) == nil {
					t.Fatalf("active %s branch was not attached", part.name)
				}
			} else if part.ref.ID() != "" || n.Find(child) != nil {
				t.Fatalf("inactive %s branch stayed attached", part.name)
			}
		}
		h.do(func() {
			if len(calls) != count {
				t.Errorf("image callbacks = %v, want %d", calls, count)
			}
			if err := checkSlots(h.w); err != nil {
				t.Error(err)
			}
			for _, old := range history {
				assertRepaintSnapshot(t, old)
			}
		})
	}
	remember := func() {
		h.do(func() { history = append(history, snapshotRepaintFrame(h.w.presented)) })
	}
	failed := errors.New("generated image decode failure")
	stale := errors.New("stale image decode failure")
	rounds := 0
	for step := 0; step < steps; step += 53 {
		rounds++
		near, far := rng.Intn(3), len(rows)-1-rng.Intn(3)
		if rng.Intn(2) == 0 {
			near, far = far, near
		}
		var a, b ImageSource
		switch rounds % 3 {
		case 0:
			a, b = ImageBytes([]byte{1}), ImageBytes([]byte{2})
		case 1:
			v := strconv.Itoa(rounds)
			a = ImageURL("https://fuzz.example/item1").WithVersion(v)
			b = ImageURL("https://fuzz.example/item2").WithVersion(v)
		default:
			v := strconv.Itoa(rounds)
			f := incrementalTestFetcher{id: "fuzz"}
			a = ImageFetch(f, "item1").WithVersion(v)
			b = ImageFetch(f, "item2").WithVersion(v)
		}
		h.do(func() { calls = calls[:0]; history = history[:0] })

		mount(near, a, true)
		old := nextDecode(1)
		check(near, RoleGroup, "waiting", 0)
		remember()

		mount(near, b, false)
		// A non-cooperative decoder holds its slot until it returns. With
		// one slot, finish A while B is queued; with two, keep A alive
		// until the same key has been subscribed again.
		pending := 1
		if imageDecodeLimit() == 1 {
			old.reply <- incrementalImageResult{err: stale}
			pending = 0
		}
		nextDecode(2).reply <- incrementalImageResult{err: failed}
		waitDecodes(pending)
		check(near, RoleGroup, "retry", 1)
		remember()
		h.Focus(retry.ID())
		if h.Focused() != retry.ID() {
			t.Fatal("fallback button could not receive focus")
		}

		mount(near, a, false)
		fresh := nextDecode(1)
		if h.Focused() != "" {
			t.Fatalf("focus outlived the fallback branch: %q", h.Focused())
		}
		// Change the unrelated view while the source's view can be kept.
		update(h, sibling, func() { siblingText = strconv.Itoa(rng.Intn(32)) })
		if pending != 0 {
			old.reply <- incrementalImageResult{err: stale}
			waitDecodes(1)
		}
		check(near, RoleGroup, "waiting", 1)

		width, height := 2+rng.Intn(3), 2+rng.Intn(3)
		pixels := image.NewRGBA(image.Rect(0, 0, width, height))
		pixels.SetRGBA(0, 0, color.RGBA{R: uint8(1 + rng.Intn(255)), A: 255})
		fresh.reply <- incrementalImageResult{pixels: pixels}
		waitDecodes(0)
		check(near, RoleImage, "", 2)
		remember()
		// Rebuild the virtual row window far away from the previous image.
		// The new row uses the hot result, with a distinct subscription.
		mount(far, a, true)
		check(far, RoleImage, "", 3)
		if h.Find(rowID(near)) != nil {
			t.Fatalf("row %d stayed mounted after revealing distant row %d", near, far)
		}
		h.do(func() {
			if len(calls) == 3 {
				gotError := calls[0]
				if gotError.row != near || !errors.Is(gotError.err, failed) {
					t.Errorf("failure callback = %v, want row %d with error %v", gotError, near, failed)
				}
				for i, row := range []int{near, far} {
					got := calls[i+1]
					if got.row != row || got.err != nil || got.load.PixelWidth != width || got.load.PixelHeight != height {
						t.Errorf("load callback = %v, want row %d with pixels %dx%d", got, row, width, height)
					}
				}
			}
			if got := h.w.presented.scene.Images; len(got) != 1 || got[0].Src != pixels {
				t.Errorf("distant row did not paint the cached pixels")
			}
			if loader.decodes != 0 || len(started) != 0 {
				t.Error("frame replay or a hot result started an extra decode")
			}
		})
	}
	h.do(func() {
		w := h.w
		if w.keptViews == 0 || w.pathViews == 0 || w.reusedElems == 0 || w.reruns == 0 {
			t.Errorf("image trace: %d kept views, %d path rebuilds, %d element memos, %d verification reruns",
				w.keptViews, w.pathViews, w.reusedElems, w.reruns)
		}
	})
	t.Logf("%d synchronized image source traces", rounds)
}
