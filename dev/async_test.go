package dev_test

import (
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type resourceDemoComp struct {
	key  *core.State[int]
	res  *core.Resource[string]
	gate <-chan struct{}
}

func (c *resourceDemoComp) Build(cx *core.Cx) core.Element {
	snap := c.res.Get(cx)
	label := fmt.Sprintf("%s:%s", snap.Phase.String(), snap.Data)
	return core.Column(
		core.Div().ID("load-btn").Style(core.NewStyle().Width(100).Height(40).Build()).OnClick(func(*core.Cx) {
			c.key.Set(c.key.Peek() + 1)
		}),
		core.Text(label).ID("status"),
	)
}

func TestHeadlessClickSettleSyncAndAsyncSettle(t *testing.T) {
	gate := make(chan struct{})
	key := core.NewState(0)

	root := core.Mount(func(ic *core.InitContext) *resourceDemoComp {
		c := &resourceDemoComp{key: key, gate: gate}
		c.res = core.NewResource(
			ic,
			func(rc core.ReadContext) (int, bool) {
				k := key.Get(rc)
				if k == 0 {
					return 0, false
				}
				return k, true
			},
			func(ctx core.ResourceContext, k int) (string, error) {
				select {
				case <-gate:
					return fmt.Sprintf("item-%d", k), nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			},
		)
		return c
	})

	h := dev.NewHeadless(root, dev.WithVerifyIncremental(true))
	defer h.Close()

	// Click uses SettleSync: returns immediately while background fetcher is blocked on gate!
	if err := h.Click("load-btn"); err != nil {
		t.Fatalf("Click(load-btn) err = %v", err)
	}
	infoLoading, err := dev.Inspect(h, "status")
	if err != nil {
		t.Fatalf("Inspect(status) err = %v", err)
	}
	if infoLoading.Text == nil || infoLoading.Text.Content != "Loading:" {
		t.Fatalf("status after Click = %+v, want Loading:", infoLoading.Text)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental while blocked in Loading = %v, want nil", err)
	}

	// Release gate and call Settle(): awaits background fetch and settles final Ready frame.
	close(gate)
	h.Settle()

	infoReady, err := dev.Inspect(h, "status")
	if err != nil {
		t.Fatalf("Inspect(status) after Settle err = %v", err)
	}
	if infoReady.Text == nil || infoReady.Text.Content != "Ready:item-1" {
		t.Fatalf("status after Settle = %+v, want Ready:item-1", infoReady.Text)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Settle = %v, want nil", err)
	}
}

func TestHeadlessPressSettleSyncAndChainedAsyncSettle(t *testing.T) {
	gate := make(chan struct{})
	status := core.NewState("idle")
	var runningAfterPress atomic.Bool

	root := core.Func(func(cx *core.Cx) core.Element {
		label := status.Get(cx)
		return core.Column(
			core.OnKeyDown(func(kcx *core.Cx, ev core.KeyEvent) bool {
				if ev.Key != "r" {
					return false
				}
				kcx.Task("step1", func(ctx core.TaskContext) func(*core.Cx) {
					select {
					case <-gate:
					case <-ctx.Done():
						return nil
					}
					return func(ucx *core.Cx) {
						status.Set("step1-done")
						// Chained Task -> Task must also converge in a single Settle().
						ucx.Task("step2", func(core.TaskContext) func(*core.Cx) {
							return func(*core.Cx) {
								status.Set("step2-done")
							}
						})
					}
				})
				runningAfterPress.Store(kcx.TaskRunning("step1"))
				return true
			}, core.Div().ID("focus-target").Style(core.NewStyle().Width(100).Height(40).Build()).Focusable(true)),
			core.Text(label).ID("task-status"),
		)
	})

	h := dev.NewHeadless(root, dev.WithVerifyIncremental(true))
	defer h.Close()

	h.Focus(h.FocusOrder()[0])
	h.Frame()

	// Press uses SettleSync: never blocks on the gated background Task.
	h.Press("r")
	if !runningAfterPress.Load() {
		t.Fatal("expected TaskRunning == true after Press")
	}

	close(gate)
	h.Settle()

	info, err := dev.Inspect(h, "task-status")
	if err != nil || info.Text == nil || info.Text.Content != "step2-done" {
		t.Fatalf("chained task status = %+v (err=%v), want step2-done", info.Text, err)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after chained tasks = %v", err)
	}
}

type chainedResComp struct {
	res1 *core.Resource[int]
	res2 *core.Resource[string]
}

func (c *chainedResComp) Build(cx *core.Cx) core.Element {
	s2 := c.res2.Get(cx)
	return core.Text(fmt.Sprintf("%s:%s", s2.Phase.String(), s2.Data)).ID("chained-res")
}

func TestHeadlessChainedResourcesConvergeInSingleSettle(t *testing.T) {
	mid := core.NewState(0)
	root := core.Mount(func(ic *core.InitContext) *chainedResComp {
		c := &chainedResComp{}
		c.res1 = core.NewResource(
			ic,
			func(core.ReadContext) (int, bool) { return 7, true },
			func(_ core.ResourceContext, k int) (int, error) { return k * 3, nil },
		)
		core.Effect(ic, func(cx *core.Cx) func() {
			s := c.res1.Get(cx)
			if s.Phase == core.ResourceReady {
				mid.Set(s.Data)
			}
			return nil
		})
		c.res2 = core.NewResource(
			ic,
			func(rc core.ReadContext) (int, bool) {
				v := mid.Get(rc)
				if v == 0 {
					return 0, false
				}
				return v, true
			},
			func(_ core.ResourceContext, k int) (string, error) {
				return fmt.Sprintf("val=%d", k), nil
			},
		)
		return c
	})

	h := dev.NewHeadless(root, dev.WithVerifyIncremental(true))
	defer h.Close()

	h.Settle()
	info, err := dev.Inspect(h, "chained-res")
	if err != nil || info.Text == nil || info.Text.Content != "Ready:val=21" {
		t.Fatalf("chained resource = %+v (err=%v), want Ready:val=21", info.Text, err)
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental = %v", err)
	}
}

func TestHeadlessMultiWindowIsolationNonSettleableAndPendingVerify(t *testing.T) {
	app := core.NewApp()
	defer func() {
		// Closing headless windows cleanly cleans resources.
	}()

	s1 := core.NewState("w1-init")
	s2 := core.NewState("w2-init")
	w2Gate := make(chan struct{})

	h1 := dev.NewHeadlessApp(app, dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
		return core.Text(s1.Get(cx)).ID("t1")
	})))
	defer h1.Close()

	h2 := dev.NewHeadlessApp(app, dev.WithRoot(core.Func(func(cx *core.Cx) core.Element {
		return core.Text(s2.Get(cx)).ID("t2")
	})))
	defer func() {
		close(w2Gate)
		h2.Close()
	}()

	// Start a blocked task on h2; h1.Settle() must NOT block on h2's async work!
	h2.Window().Run(func(cx *core.Cx) {
		cx.Task("w2-blocked", func(ctx core.TaskContext) func(*core.Cx) {
			select {
			case <-w2Gate:
			case <-ctx.Done():
			}
			return nil
		})
	})

	// Cross-window Window.Run from h1's flow mutates h2's state safely.
	if !h2.Window().Run(func(*core.Cx) { s2.Set("w2-from-run") }) {
		t.Fatal("h2.Window().Run returned false")
	}
	h1.Settle() // must return immediately without blocking on w2Gate!

	// Non-settleable context (Batch) calling Settle() panics with lifecycle error.
	var batchPanic any
	func() {
		defer func() { batchPanic = recover() }()
		app.Batch(func() {
			h1.Settle()
		})
	}()
	if batchPanic == nil {
		t.Fatal("Settle inside Batch must panic")
	}

	// Non-empty extPostQueue causes VerifyIncremental() to return an error until settled.
	if !h1.Window().Post(func(*core.Cx) { s1.Set("w1-posted") }) {
		t.Fatal("h1.Window().Post returned false")
	}
	if err := h1.VerifyIncremental(); err == nil {
		t.Fatal("VerifyIncremental must return error while extPostQueue is non-empty")
	}
	h1.Settle()
	if err := h1.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after Settle = %v, want nil", err)
	}
	info1, err := dev.Inspect(h1, "t1")
	if err != nil || info1.Text == nil || info1.Text.Content != "w1-posted" {
		t.Fatalf("t1 = %+v (err=%v), want w1-posted", info1.Text, err)
	}
}
