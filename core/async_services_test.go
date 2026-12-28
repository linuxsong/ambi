package core

import (
	"context"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

type panicRasterizer struct {
	msg string
}

func (p *panicRasterizer) RenderImage(any, any) (*image.RGBA, error) {
	return nil, nil
}

func (p *panicRasterizer) ReleaseImages([]uint64) {}

func (p *panicRasterizer) Close() {
	panic(p.msg)
}

type asyncTestPlatform struct {
	platform.Platform
	onOpenURL    func(ctx context.Context, rawURL string, from platform.Window, done func(error))
	onOpenFile   func(ctx context.Context, path string, from platform.Window, done func(error))
	onRevealFile func(ctx context.Context, path string, from platform.Window, done func(error))
	onTrashFile  func(ctx context.Context, path string, from platform.Window, done func(error))
	shareSupport platform.CapabilitySupport
	onShare      func(ctx context.Context, w platform.Window, data platform.ShareData, anchor platform.Rect, done func(error))
	shareStreams bool
}

func (p *asyncTestPlatform) OpenURL(ctx context.Context, rawURL string, from platform.Window, done func(error)) {
	if p.onOpenURL != nil {
		p.onOpenURL(ctx, rawURL, from, done)
		return
	}
	done(nil)
}

func (p *asyncTestPlatform) OpenFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	if p.onOpenFile != nil {
		p.onOpenFile(ctx, path, from, done)
		return
	}
	done(nil)
}

func (p *asyncTestPlatform) RevealFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	if p.onRevealFile != nil {
		p.onRevealFile(ctx, path, from, done)
		return
	}
	done(nil)
}

func (p *asyncTestPlatform) TrashFile(ctx context.Context, path string, from platform.Window, done func(error)) {
	if p.onTrashFile != nil {
		p.onTrashFile(ctx, path, from, done)
		return
	}
	done(nil)
}

func (p *asyncTestPlatform) ShareSupport(platform.Window) platform.CapabilitySupport {
	return p.shareSupport
}

func (p *asyncTestPlatform) Share(ctx context.Context, w platform.Window, data platform.ShareData, anchor platform.Rect, done func(error)) {
	if p.onShare != nil {
		p.onShare(ctx, w, data, anchor, done)
		return
	}
	done(nil)
}

func (p *asyncTestPlatform) SupportsShareStreams() bool {
	return p.shareStreams
}

type bareNoCapPlatform struct {
	platform.Platform
}

type shareOnlyNoStreamPlatform struct {
	platform.Platform
	support platform.CapabilitySupport
	onShare func(ctx context.Context, w platform.Window, data platform.ShareData, anchor platform.Rect, done func(error))
}

func (p *shareOnlyNoStreamPlatform) ShareSupport(platform.Window) platform.CapabilitySupport {
	return p.support
}

func (p *shareOnlyNoStreamPlatform) Share(ctx context.Context, w platform.Window, data platform.ShareData, anchor platform.Rect, done func(error)) {
	if p.onShare != nil {
		p.onShare(ctx, w, data, anchor, done)
		return
	}
	done(nil)
}

type asyncMountComp struct {
	onMount func(cx *Cx)
}

func (c *asyncMountComp) OnMount(cx *Cx) {
	if c.onMount != nil {
		c.onMount(cx)
	}
}

func (c *asyncMountComp) Build(*Cx) Element {
	return Div().ID("async-comp")
}

type gatedOpenVirtualFile struct {
	name    string
	entered chan struct{}
	release chan struct{}
	data    []byte
}

func (f *gatedOpenVirtualFile) Name() string                       { return f.name }
func (f *gatedOpenVirtualFile) MIMEType() string                   { return "text/plain" }
func (f *gatedOpenVirtualFile) Size() int64                        { return int64(len(f.data)) }
func (f *gatedOpenVirtualFile) Path() string                       { return "" }
func (f *gatedOpenVirtualFile) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (f *gatedOpenVirtualFile) Close() error                       { return nil }
func (f *gatedOpenVirtualFile) OpenRead() (io.ReadCloser, error) {
	close(f.entered)
	<-f.release
	return io.NopCloser(&oneShotReader{data: f.data}), nil
}

type oneShotReader struct {
	data []byte
	pos  int
}

func (r *oneShotReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	if r.pos >= len(r.data) {
		return n, io.EOF
	}
	return n, nil
}

func TestAsyncSilentCloseAbortWindowContextAtomicAndCancelByOwner(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(windowAsyncState{}); got != 88 {
			t.Fatalf("windowAsyncState size = %d B, want 88 B", got)
		}
	}

	t.Run("codex_p1_1_op_aware_completion_anti_toctou", func(t *testing.T) {
		// (a) Callback starts Window.Share and closes shared App's last window;
		// after cancel settlement completes, late worker calling
		// postOpCompletionWithExistingLease must not enqueue and must release wl.
		app := NewApp()
		t.Cleanup(app.closeApp)
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:  app,
			Root: Div().ID("root"),
		})
		vf := &gatedOpenVirtualFile{
			name:    "late.txt",
			entered: make(chan struct{}),
			release: make(chan struct{}),
			data:    []byte("late-body"),
		}
		var shareErr error
		var shareCalls int
		app.OpenURL(t.Context(), "https://example.com/trigger", func(err error) {
			if err != nil {
				t.Errorf("trigger OpenURL err = %v", err)
			}
			hc.win.Share(t.Context(), FilesPackage(vf), Rect{}, func(err error) {
				shareCalls++
				shareErr = err
			})
			<-vf.entered
			hc.Close()
		})
		app.drainExternalPosts()
		s := app.sysOps.Load()
		if shareCalls != 1 || !errors.Is(shareErr, ErrCanceled) {
			t.Fatalf("late share after last-window close in callback = (%d, %v), want (1, ErrCanceled)", shareCalls, shareErr)
		}
		if len(s.inflight) != 0 {
			t.Fatalf("inflight after cancel settle = %d, want 0", len(s.inflight))
		}
		close(vf.release)
		waitUntil(t, 2*time.Second, func() bool {
			return s.pendingOps.Load() == 0
		}, "late worker lease release")
		app.postMu.Lock()
		qLen := len(app.extPosts.queue)
		app.postMu.Unlock()
		if qLen != 0 || s.pendingOps.Load() != 0 || len(s.inflight) != 0 {
			t.Fatalf("zombie post/lease leaked: queue=%d pending=%d inflight=%d", qLen, s.pendingOps.Load(), len(s.inflight))
		}

		// (b) Whitebox pre-held wl rejected atomically under CancelQueued, Settled,
		// closed window (op.isCx), and closed App; plus normal postOpCompletionWithLease.
		app2 := NewApp()
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{App: app2, Root: Div().ID("w2")})
		s2 := app2.ensureSysOps()

		// Normal postOpCompletionWithLease hits wrapper closure and releases lease.
		opNormal := newSysAsyncOp(s2, sysAsyncOpSpec{
			app:              app2,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
		})
		normalRan := false
		app2.postOpCompletionWithLease(s2, opNormal, func() {
			normalRan = true
			opNormal.finishOnUI(nil)
		})
		app2.drainExternalPosts()
		if !normalRan || s2.pendingOps.Load() != 0 {
			t.Fatalf("postOpCompletionWithLease normal = (ran=%v pending=%d)", normalRan, s2.pendingOps.Load())
		}

		// CancelQueued rejection.
		opCQ := newSysAsyncOp(s2, sysAsyncOpSpec{
			app:              app2,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
		})
		opCQ.requestCancelOnUI(sysCancelReasonSuperseded)
		wlCQ := s2.acquireLease(app2)
		ranCQ := false
		app2.postOpCompletionWithExistingLease(wlCQ, opCQ, func() { ranCQ = true })
		app2.drainExternalPosts()
		if ranCQ || s2.pendingOps.Load() != 0 {
			t.Fatalf("CancelQueued completion ran=%v pending=%d", ranCQ, s2.pendingOps.Load())
		}

		// Settled rejection.
		opSet := newSysAsyncOp(s2, sysAsyncOpSpec{
			app:              app2,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
		})
		opSet.abortLifecycle()
		wlSet := s2.acquireLease(app2)
		ranSet := false
		app2.postOpCompletionWithExistingLease(wlSet, opSet, func() { ranSet = true })
		if ranSet || s2.pendingOps.Load() != 0 {
			t.Fatalf("Settled completion ran=%v pending=%d", ranSet, s2.pendingOps.Load())
		}

		// op.isCx with closed window rejection.
		opCxClosed := newSysAsyncOp(s2, sysAsyncOpSpec{
			app:              app2,
			win:              hc2.win,
			isCx:             true,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
		})
		hc2.win.async.closedAtomic.Store(true)
		wlWinClosed := s2.acquireLease(app2)
		ranWinClosed := false
		app2.postOpCompletionWithExistingLease(wlWinClosed, opCxClosed, func() { ranWinClosed = true })
		hc2.win.async.closedAtomic.Store(false)
		opCxClosed.abortLifecycle()
		if ranWinClosed || s2.pendingOps.Load() != 0 {
			t.Fatalf("closed-window op.isCx completion ran=%v pending=%d", ranWinClosed, s2.pendingOps.Load())
		}

		// failValidationAsync: deliverUI == nil error route, ErrCanceled silent, and dead Cx skip.
		var valReported []error
		app2.OnError(func(err error) { valReported = append(valReported, err) })
		app2.failValidationAsync(s2, failValidationSpec{err: errors.New("val-err")})
		app2.failValidationAsync(s2, failValidationSpec{err: ErrCanceled})
		deadValSlot := &componentSlot{ownerNodeID: 888, unmounted: true}
		app2.failValidationAsync(s2, failValidationSpec{
			win: hc2.win, slot: deadValSlot, ownerNodeID: 888, isCx: true,
			err: errors.New("dead-cx-val"), deliverUI: func(*Cx, error) { t.Error("dead Cx validation must not run") },
		})
		app2.drainExternalPosts()
		if len(valReported) != 1 || s2.pendingOps.Load() != 0 {
			t.Fatalf("failValidationAsync error route = (%v, pending=%d)", valReported, s2.pendingOps.Load())
		}

		// Closed App rejection via postExternalIfAliveWithDrop, postWithLease, and postOpCompletionWithExistingLease.
		hc2.Close()
		app2.closeApp()
		app2.postWithLease(s2, nil, func() { t.Fatal("postWithLease on closed App must not run") })
		if app2.postExternalIfAliveWithDrop(func() {}, nil) {
			t.Fatal("postExternalIfAliveWithDrop must reject closed App")
		}
		wlAppClosed := s2.acquireLease(app2)
		opAppClosed := &sysAsyncOp{app: app2}
		app2.postOpCompletionWithExistingLease(wlAppClosed, opAppClosed, func() {})
		if s2.pendingOps.Load() != 0 {
			t.Fatalf("closed App postOpCompletionWithExistingLease leaked pending=%d", s2.pendingOps.Load())
		}

		// (c) Pre-close queued Cx.TrashFile completion (carrying win = op.win) is
		// extracted by closeWindowExternalPosts(w) and its onDrop releases wl to 0.
		app3 := NewApp()
		t.Cleanup(app3.closeApp)
		var trashDone func(error)
		trashEntered := make(chan struct{})
		app3.attachPlatform(&asyncTestPlatform{
			onTrashFile: func(_ context.Context, _ string, _ platform.Window, done func(error)) {
				trashDone = done
				close(trashEntered)
			},
		})
		sample := filepath.Join(t.TempDir(), "trash-me.txt")
		if err := os.WriteFile(sample, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		var trashCbCalls int
		hc3 := newHeadlessCore(corebridge.HeadlessConfig{
			App: app3,
			Root: Mount(func(*InitContext) *asyncMountComp {
				return &asyncMountComp{onMount: func(cx *Cx) {
					cx.TrashFile(t.Context(), LocalFile(sample), func(*Cx, error) {
						trashCbCalls++
					})
				}}
			}),
		})
		waitUntil(t, 2*time.Second, func() bool {
			app3.drainExternalPosts()
			select {
			case <-trashEntered:
				return true
			default:
				return false
			}
		}, "Cx.TrashFile reached platform")
		// Platform invokes done while op is Active, enqueueing extPostItem{win: hc3.win}.
		trashDone(nil)
		hc3.Close()
		s3 := app3.sysOps.Load()
		app3.postMu.Lock()
		remQ := len(app3.extPosts.queue)
		app3.postMu.Unlock()
		if trashCbCalls != 0 || remQ != 0 || s3.pendingOps.Load() != 0 || len(s3.inflight) != 0 {
			t.Fatalf("pre-close Cx.TrashFile completion leak: cb=%d queue=%d pending=%d inflight=%d",
				trashCbCalls, remQ, s3.pendingOps.Load(), len(s3.inflight))
		}

		// (d) Cx.* validation failure is bound to spec.win so closing the window on a
		// shared live App immediately extracts it and releases pendingOps to 0.
		app4 := NewApp()
		t.Cleanup(app4.closeApp)
		hc4a := newHeadlessCore(corebridge.HeadlessConfig{App: app4, Root: Div().ID("val-w1")})
		hc4b := newHeadlessCore(corebridge.HeadlessConfig{App: app4, Root: Div().ID("val-w2")})
		t.Cleanup(hc4b.Close)
		var valCbCalls int
		hc4a.win.Run(func(cx *Cx) {
			cx.OpenURL(t.Context(), "   ", func(*Cx, error) { valCbCalls++ })
		})
		s4 := app4.sysOps.Load()
		if s4.pendingOps.Load() != 1 {
			t.Fatalf("expected 1 pending Cx validation op before Close, got %d", s4.pendingOps.Load())
		}
		hc4a.Close()
		app4.postMu.Lock()
		remQ4 := len(app4.extPosts.queue)
		app4.postMu.Unlock()
		if s4.pendingOps.Load() != 0 || remQ4 != 0 || valCbCalls != 0 {
			t.Fatalf("Cx validation failure not extracted on window close: pending=%d queue=%d calls=%d",
				s4.pendingOps.Load(), remQ4, valCbCalls)
		}
	})

	t.Run("resolve_live_async_cx_all_branches", func(t *testing.T) {
		if _, ok := resolveLiveAsyncCx(nil, t.Context(), "test"); ok {
			t.Fatal("nil Cx must return false")
		}
		hc := newAsyncTestHeadless(t, Div().ID("live"), nil)
		offlineCx := &Cx{app: hc.app, win: hc.win, offline: &offlineNodeCtx{}}
		if _, ok := resolveLiveAsyncCx(offlineCx, t.Context(), "test"); ok {
			t.Fatal("offline Cx must return false")
		}
		noWinCx := &Cx{app: hc.app}
		if _, ok := resolveLiveAsyncCx(noWinCx, t.Context(), "test"); ok {
			t.Fatal("win==nil Cx must return false")
		}
		deadSlot := &componentSlot{ownerNodeID: 999, unmounted: true}
		deadOwnerCx := &Cx{app: hc.app, win: hc.win, scope: deadSlot}
		if _, ok := resolveLiveAsyncCx(deadOwnerCx, t.Context(), "test"); ok {
			t.Fatal("dead owner slot Cx must return false")
		}
		hc.win.Run(func(cx *Cx) {
			sc, ok := resolveLiveAsyncCx(cx, nil, "test")
			if !ok || sc.app != hc.app || sc.win != hc.win || sc.ctx == nil {
				t.Fatalf("live window Cx resolve failed: ok=%v sc=%+v", ok, sc)
			}
		})
	})

	t.Run("bare_window_panic_isolation_and_finish_close_app", func(t *testing.T) {
		app := NewApp()
		hcHelper := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div().ID("ov-helper"),
		})
		// Build a live tree with an overflow state attached to exercise
		// closeWindowResourcesCollectPanic's unbindOverflowStatesForClose branch.
		ovPipe := hcHelper.win.pipeline
		wClosed := &Window{app: app, closed: true}
		w1 := &Window{
			app:             app,
			pipeline:        ovPipe,
			offscreenRaster: &panicRasterizer{msg: "P1"},
		}
		w1.async.init()
		w2 := &Window{
			app:             app,
			offscreenRaster: &panicRasterizer{msg: "P2"},
		}
		w2.async.init()
		app.windows = append(app.windows, nil, wClosed, w1, w2)

		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			app.closeApp()
		}()
		if gotPanic != "P1" {
			t.Fatalf("closeApp panic = %v, want P1", gotPanic)
		}
		if !w1.closed || !w2.closed {
			t.Fatalf("both bare windows must be closed: w1=%v w2=%v", w1.closed, w2.closed)
		}
		hcHelper.Close()

		// Also exercise finishCloseApp with a lingering window and active sysOps.
		appFinish := NewApp()
		sFinish := appFinish.ensureSysOps()
		_ = newSysAsyncOp(sFinish, sysAsyncOpSpec{
			app:              appFinish,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
		})
		lingering := &Window{app: appFinish, offscreenRaster: &panicRasterizer{msg: "PFinish"}}
		lingering.async.init()
		appFinish.windows = append(appFinish.windows, lingering)
		var finishPanic any
		func() {
			defer func() { finishPanic = recover() }()
			appFinish.finishCloseApp(nil)
		}()
		if finishPanic != "PFinish" {
			t.Fatalf("finishCloseApp panic = %v, want PFinish", finishPanic)
		}
		if sFinish.pendingOps.Load() != 0 || len(sFinish.inflight) != 0 {
			t.Fatalf("finishCloseApp did not abort sysOps: pending=%d inflight=%d", sFinish.pendingOps.Load(), len(sFinish.inflight))
		}
	})

	t.Run("cx_trash_unmount_and_window_close_and_blocked_lstat", func(t *testing.T) {
		sample := filepath.Join(t.TempDir(), "file.txt")
		if err := os.WriteFile(sample, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		// 1. Unmount component while Cx.TrashFile is held in host -> immediate abort.
		app := NewApp()
		t.Cleanup(app.closeApp)
		gate := make(chan struct{})
		entered := make(chan struct{})
		app.attachPlatform(&asyncTestPlatform{
			onTrashFile: func(_ context.Context, _ string, _ platform.Window, done func(error)) {
				close(entered)
				go func() {
					<-gate
					done(nil)
				}()
			},
		})
		show := NewState(true)
		var trashCalls int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App: app,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div().ID("empty")
				}
				return Mount(func(*InitContext) *asyncMountComp {
					return &asyncMountComp{onMount: func(cx *Cx) {
						cx.TrashFile(t.Context(), LocalFile(sample), func(*Cx, error) {
							trashCalls++
						})
					}}
				})
			}),
		})
		t.Cleanup(hc.Close)
		waitUntil(t, 2*time.Second, func() bool {
			app.drainExternalPosts()
			select {
			case <-entered:
				return true
			default:
				return false
			}
		}, "Cx.TrashFile entered host")

		hc.Run(func(any) { show.Set(false) })
		s := app.sysOps.Load()
		if len(s.inflight) != 0 || s.pendingOps.Load() != 0 {
			t.Fatalf("unmount did not abort Cx.TrashFile immediately: inflight=%d pending=%d", len(s.inflight), s.pendingOps.Load())
		}
		hc.Settle() // must return immediately even while gate is still closed
		close(gate)
		if trashCalls != 0 {
			t.Fatalf("unmounted Cx.TrashFile callback called %d times, want 0", trashCalls)
		}

		// 2. Dual windows: close W1 while W1's Cx.TrashFile is blocked in shellLstatFn.
		origLstat := shellLstatFn
		lstatEntered := make(chan struct{})
		lstatRelease := make(chan struct{})
		shellLstatFn = func(path string) (os.FileInfo, error) {
			close(lstatEntered)
			<-lstatRelease
			return origLstat(path)
		}
		t.Cleanup(func() { shellLstatFn = origLstat })

		appDual := NewApp()
		t.Cleanup(appDual.closeApp)
		var dualTrashCalls int
		w1 := newHeadlessCore(corebridge.HeadlessConfig{
			App: appDual,
			Root: Mount(func(*InitContext) *asyncMountComp {
				return &asyncMountComp{onMount: func(cx *Cx) {
					cx.TrashFile(t.Context(), LocalFile(sample), func(*Cx, error) {
						dualTrashCalls++
					})
				}}
			}),
		})
		w2 := newHeadlessCore(corebridge.HeadlessConfig{App: appDual, Root: Div().ID("w2")})
		t.Cleanup(w2.Close)
		<-lstatEntered
		w1.Close()
		sDual := appDual.sysOps.Load()
		waitUntil(t, 2*time.Second, func() bool {
			return sDual.pendingOps.Load() == 0
		}, "blocked shellLstatFn canceled on window close")
		appDual.postMu.Lock()
		qDual := len(appDual.extPosts.queue)
		appDual.postMu.Unlock()
		if qDual != 0 || len(sDual.inflight) != 0 || dualTrashCalls != 0 {
			t.Fatalf("dual window close leaked blocked TrashFile: q=%d inflight=%d calls=%d", qDual, len(sDual.inflight), dualTrashCalls)
		}
		w2.Settle()
		close(lstatRelease)
	})

	t.Run("settle_request_cancel_record_error_and_concurrent_watcher", func(t *testing.T) {
		app := NewApp()
		t.Cleanup(app.closeApp)
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("settle-root")})
		t.Cleanup(hc.Close)
		s := app.ensureSysOps()

		var reported []error
		app.OnError(func(err error) { reported = append(reported, err) })

		// deliverUI == nil with non-cancel error routes to recordAsyncServiceError,
		// while ErrCanceled stays silent.
		opErr := newSysAsyncOp(s, sysAsyncOpSpec{app: app, callerCtx: t.Context(), allowEarlyCancel: true})
		commitCalled := false
		opErr.commitOnSuccessUI = func() { commitCalled = true }
		wantErr := errors.New("async-boom")
		opErr.finishOnUI(wantErr)
		// Second settle is a no-op.
		opErr.finishOnUI(errors.New("duplicate"))
		if commitCalled || len(reported) != 1 || !errors.Is(reported[0], wantErr) {
			t.Fatalf("settleOnUI error route = (commit=%v reported=%v)", commitCalled, reported)
		}

		opCancelSilent := newSysAsyncOp(s, sysAsyncOpSpec{app: app, callerCtx: t.Context(), allowEarlyCancel: true})
		opCancelSilent.finishOnUI(ErrCanceled)
		if len(reported) != 1 {
			t.Fatalf("ErrCanceled unexpectedly reported: %v", reported)
		}

		// commitOnSuccessUI executes ONLY when finalErr == nil.
		opSuccess := newSysAsyncOp(s, sysAsyncOpSpec{app: app, callerCtx: t.Context(), allowEarlyCancel: true})
		opSuccess.commitOnSuccessUI = func() { commitCalled = true }
		opSuccess.finishOnUI(nil)
		if !commitCalled {
			t.Fatal("commitOnSuccessUI did not run on nil finalErr")
		}

		// op.isCx with dead owner returns early without committing or delivering.
		deadSlot := &componentSlot{ownerNodeID: 777, unmounted: true}
		opDeadCx := newSysAsyncOp(s, sysAsyncOpSpec{
			app:              app,
			win:              hc.win,
			slot:             deadSlot,
			ownerNodeID:      777,
			isCx:             true,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
			deliverUI: func(*Cx, error) {
				t.Error("dead Cx op must not deliver")
			},
		})
		deadCommitted := false
		opDeadCx.commitOnSuccessUI = func() { deadCommitted = true }
		opDeadCx.finishOnUI(nil)
		if deadCommitted {
			t.Fatal("dead Cx op must not run commitOnSuccessUI")
		}

		// Double requestCancelOnUI: second call hits CAS false and releases wl immediately.
		var cancelDelivered int
		opDoubleCancel := newSysAsyncOp(s, sysAsyncOpSpec{
			app:              app,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
			deliverUI: func(_ *Cx, err error) {
				if errors.Is(err, ErrCanceled) {
					cancelDelivered++
				}
			},
		})
		opDoubleCancel.requestCancelOnUI(sysCancelReasonSuperseded)
		opDoubleCancel.requestCancelOnUI(sysCancelReasonWindowClosed)
		app.drainExternalPosts()
		if cancelDelivered != 1 || s.pendingOps.Load() != 0 {
			t.Fatalf("double requestCancelOnUI = (delivered=%d pending=%d)", cancelDelivered, s.pendingOps.Load())
		}

		// op.isCx cancel queued then window closed -> closeWindowExternalPosts drops & releases wl.
		hcDrop := newHeadlessCore(corebridge.HeadlessConfig{App: app, Root: Div().ID("cx-drop")})
		opCxCancel := newSysAsyncOp(s, sysAsyncOpSpec{
			app:              app,
			win:              hcDrop.win,
			isCx:             true,
			callerCtx:        t.Context(),
			allowEarlyCancel: true,
			deliverUI: func(*Cx, error) {
				t.Error("closed window Cx cancel must not deliver")
			},
		})
		opCxCancel.requestCancelOnUI(sysCancelReasonSuperseded)
		hcDrop.Close()
		if s.pendingOps.Load() != 0 {
			t.Fatalf("op.isCx cancel item not dropped on window close: pending=%d", s.pendingOps.Load())
		}

		// Late requestCancelOnUI after abortLifecycle must reject and release wl.
		opLateCancel := newSysAsyncOp(s, sysAsyncOpSpec{app: app, callerCtx: t.Context(), allowEarlyCancel: true})
		opLateCancel.abortLifecycle()
		opLateCancel.requestCancelOnUI(sysCancelReasonContext)
		if s.pendingOps.Load() != 0 {
			t.Fatalf("late requestCancelOnUI leaked pending=%d", s.pendingOps.Load())
		}

		// Concurrent context watcher vs closeApp race stress.
		appRace := NewApp()
		sRace := appRace.ensureSysOps()
		var cancels []context.CancelFunc
		for range 16 {
			cctx, cancel := context.WithCancel(t.Context())
			cancels = append(cancels, cancel)
			_ = newSysAsyncOp(sRace, sysAsyncOpSpec{
				app:              appRace,
				callerCtx:        cctx,
				allowEarlyCancel: true,
			})
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			for _, c := range cancels {
				c()
			}
		})
		appRace.closeApp()
		wg.Wait()
		waitUntil(t, 2*time.Second, func() bool {
			return sRace.pendingOps.Load() == 0 && len(sRace.inflight) == 0
		}, "concurrent watcher vs closeApp leases released")

		// recordAsyncServiceError while VerifyReadOnly and after app close stays silent.
		before := len(reported)
		app.verifyCtx = &verifyReadContext{app: app}
		app.recordAsyncServiceError(errors.New("ignored-verify"))
		app.verifyCtx = nil
		if len(reported) != before {
			t.Fatalf("recordAsyncServiceError fired during VerifyReadOnly: %v", reported)
		}
		appDead := NewApp()
		appDead.closeApp()
		appDead.recordAsyncServiceError(errors.New("ignored-closed"))
		if len(appDead.errLedger.entries) != 0 {
			t.Fatal("recordAsyncServiceError recorded on closed App")
		}
	})

	t.Run("window_context_concurrent_and_nil_guards", func(t *testing.T) {
		var nilWin *Window
		if nilWin.Context().Err() == nil {
			t.Fatal("nil Window.Context must be pre-canceled")
		}
		bareWin := &Window{}
		if bareWin.Context().Err() == nil {
			t.Fatal("uninitialized bare Window.Context must be pre-canceled")
		}
		var nilCx *Cx
		if nilCx.WindowContext().Err() == nil {
			t.Fatal("nil Cx.WindowContext must be pre-canceled")
		}
		hc := newHeadlessCore(corebridge.HeadlessConfig{Root: Div().ID("ctx-win")})
		liveCtx := hc.win.Context()
		if liveCtx.Err() != nil {
			t.Fatalf("live Window.Context err = %v, want nil", liveCtx.Err())
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 64 {
					_ = hc.win.Context().Err()
				}
			})
		}
		hc.Close()
		wg.Wait()
		if liveCtx.Err() == nil || hc.win.Context().Err() == nil {
			t.Fatal("closed Window.Context must be canceled")
		}
		// Cover nil/empty cancelSystemOpsByOwner branches directly.
		var nilApp *App
		nilApp.cancelSystemOpsByOwner(nil, 1)
		coldApp := NewApp()
		t.Cleanup(coldApp.closeApp)
		coldApp.cancelSystemOpsByOwner(nil, 1)
		coldApp.ensureSysOps()
		coldApp.cancelSystemOpsByOwner(nil, 1)
		// Cover combineContext with identical winCtx == callerCtx.
		sameCtx, sameCancel := combineContext(liveCtx, liveCtx)
		sameCancel()
		if sameCtx.Err() == nil {
			t.Fatal("combineContext same ctx should cancel")
		}
	})
}
