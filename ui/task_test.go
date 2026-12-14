package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

// A second task with the same key cancels the first: its context is done
// and its update never runs; the window is busy only while the latest
// task runs.
func TestTaskReplacesAndCancels(t *testing.T) {
	var cx *Cx
	result := ""
	v := newView(func(c *Cx) Element { cx = c; return Div().ID("root").Child(Text(result).ID("r")) })
	h := headless(t, v)
	firstDone := make(chan error, 1)
	release := make(chan struct{})
	h.do(func() {
		cx.Task("search", func(ctx context.Context) func(*Cx) {
			<-ctx.Done() // a context-aware request: returns when cancelled
			firstDone <- ctx.Err()
			return func(*Cx) { result = "first" }
		})
		cx.Task("search", func(ctx context.Context) func(*Cx) {
			<-release
			return func(*Cx) { result = "second" }
		})
	})
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("first task context: %v", err)
	}
	var idle bool
	h.do(func() { idle = h.w.idle() })
	if idle {
		t.Fatal("window idle while the second task runs")
	}
	close(release)
	h.Settle()
	// The task applies its result on the UI thread.
	var got string
	h.do(func() { got = result })
	if got != "second" || h.Find("root/r").Label != "second" {
		t.Fatalf("result = %q", got)
	}
}

// Work that ignores its context keeps running after cancellation, but the
// window stops counting it at once and its update is dropped.
func TestCancelledTaskIsNotWaitedFor(t *testing.T) {
	var cx *Cx
	result := ""
	v := newView(func(c *Cx) Element { cx = c; return Div() })
	h := headless(t, v)
	release := make(chan struct{})
	h.do(func() {
		cx.Task("slow", func(context.Context) func(*Cx) {
			<-release // ignores ctx
			return func(*Cx) { result = "late" }
		})
	})
	var running bool
	h.do(func() { running = cx.TaskRunning("slow"); cx.CancelTask("slow") })
	if !running {
		t.Fatal("TaskRunning false while running")
	}
	start := time.Now()
	h.Settle()
	if time.Since(start) > time.Second {
		t.Fatal("Settle waited for a cancelled task")
	}
	close(release)
	time.Sleep(20 * time.Millisecond)
	h.Settle()
	if result != "" {
		t.Fatalf("cancelled task's update ran: %q", result)
	}
	h.do(func() { running = cx.TaskRunning("slow") })
	if running {
		t.Fatal("cancelled task still running")
	}
}

// Keys are per view; closing the window cancels every task; a view that
// leaves the window loses its tasks.
func TestTaskScopeAndLifetime(t *testing.T) {
	child := newView(func(*Cx) Element { return Div().ID("child") })
	var root, childCx *Cx
	show := true
	v := newView(func(c *Cx) Element {
		root = c
		d := Div().ID("root")
		if show {
			d.Child(Embed(child))
		}
		return d
	})
	child.fn = func(c *Cx) Element { childCx = c; return Div().ID("child") }
	h := headless(t, v)
	done := map[string]chan error{"root": make(chan error, 1), "child": make(chan error, 1)}
	wait := func(name string) func(ctx context.Context) func(*Cx) {
		return func(ctx context.Context) func(*Cx) {
			<-ctx.Done()
			done[name] <- ctx.Err()
			return nil
		}
	}
	h.do(func() {
		root.Task("load", wait("root"))
		childCx.Task("load", wait("child")) // same key, other view: both run
	})
	var both bool
	h.do(func() { both = root.TaskRunning("load") && childCx.TaskRunning("load") })
	if !both {
		t.Fatal("tasks with the same key in two views did not both run")
	}
	// The child view leaves the window: its task is cancelled.
	update(h, v, func() { show = false })
	select {
	case <-done["child"]:
	case <-time.After(5 * time.Second):
		t.Fatal("removed view's task not cancelled")
	}
	h.do(func() { both = root.TaskRunning("load") })
	if !both {
		t.Fatal("root task cancelled with the child view")
	}
	// Closing the window cancels the rest.
	h.do(func() { h.w.closeRuntime() })
	select {
	case <-done["root"]:
	case <-time.After(5 * time.Second):
		t.Fatal("window close did not cancel the task")
	}
}

// D201: while a slow task runs (with a spinner turning), wait stable and
// observe answer at once and report the task; wait idle still waits for
// it, and says why when it times out.
func TestAgentObserveDuringSlowTask(t *testing.T) {
	release := make(chan struct{})
	result := ""
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().
			Child(Text(result).ID("r")).
			Child(Button("load", "Load").OnClick(func(cx *Cx) {
				cx.Task("load", func(ctx context.Context) func(*Cx) {
					<-release
					return func(*Cx) { result = "loaded" }
				})
			}))
		if cx.TaskRunning("load") {
			root.Child(Spinner().ID("spin"))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 200, ManualClock: true})
	defer h.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	if err := h.Click("root/load"); err != nil {
		t.Fatal(err)
	}
	h.Advance(16 * time.Millisecond) // a spinner frame is pending
	c := h.Agent()
	if _, err := c.Hello(agent.HelloParams{Client: "t"}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Wait(agent.WaitParams{Stable: true, TimeoutMS: 5000}); err != nil {
		t.Fatalf("wait stable during a task: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("wait stable took %v", d)
	}
	obs, err := c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !obs.Busy || obs.Tasks != 1 || obs.Tree.Find("root/spin") == nil {
		t.Fatalf("observe during task: busy %v tasks %d spinner %v", obs.Busy, obs.Tasks, obs.Tree.Find("root/spin") != nil)
	}
	_, err = c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 100})
	if agent.ErrorCode(err) != agent.ErrTimeout || !strings.Contains(err.Error(), "1 background task(s)") ||
		!strings.Contains(err.Error(), "stable") || strings.Contains(err.Error(), "frames are still pending") {
		t.Fatalf("wait idle during task: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Wait(agent.WaitParams{Idle: true, TimeoutMS: 5000})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("wait idle returned while the task runs: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	obs, err = c.Observe(agent.ObserveParams{})
	if err != nil {
		t.Fatal(err)
	}
	if obs.Busy || obs.Tasks != 0 || obs.Tree.Find("root/r").Label != "loaded" || obs.Tree.Find("root/spin") != nil {
		t.Fatalf("observe after task: busy %v tasks %d label %q", obs.Busy, obs.Tasks, obs.Tree.Find("root/r").Label)
	}
	// A UI that keeps changing is not stable: the timeout says so.
	var msg string
	h.do(func() {
		h.w.needsFrame = true
		msg = h.w.waitTimeout(&waiter{afterRev: obs.Rev, idle: true}, obs.Rev, time.Second)
		h.w.needsFrame = false
	})
	if !strings.Contains(msg, "frames are still pending") || !strings.Contains(msg, "rev is still") || strings.Contains(msg, "task") {
		t.Fatalf("stable timeout message %q", msg)
	}
	noErrors(t, h)
}
