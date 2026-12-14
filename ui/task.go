package ui

import (
	"context"
	"fmt"
)

// taskKey names a task: the view that started it and its key.
type taskKey struct {
	view View
	key  string
}

// task is a running Cx.Task; it lives in windowRuntime.tasks until its
// update is applied or it is cancelled.
type task struct {
	cancel context.CancelFunc
}

// Task runs work on a new goroutine with a context, then applies the
// update it returns (may be nil) on the UI thread, like Handle.Go. Tasks
// are keyed per view: starting a task with the key of one still running
// cancels the old one, whose context is cancelled and whose update is
// dropped, so only the latest search or load lands. Tasks are also
// cancelled by CancelTask, when the window closes and when the view leaves
// the window. While a task runs the window counts as busy (Agent wait with
// idle, Headless.Settle); a cancelled task stops counting at once, even if
// its work ignores the context and keeps running.
//
//	cx.Task("search", func(ctx context.Context) func(cx *ui.Cx) {
//		res, err := client.Search(ctx, q) // cancelled by the next search
//		return func(cx *ui.Cx) { v.res, v.err = res, err }
//	})
//
// Pass ctx to the work's I/O (HTTP requests, database queries) so that
// cancelling also stops it.
func (cx *Cx) Task(key string, work func(ctx context.Context) func(cx *Cx)) {
	w := cx.w
	if w.detached {
		w.app.reportError(fmt.Errorf("ui: Task %q not started: %w", key, errNoWindow))
	}
	if w.closed {
		return
	}
	if w.rechecking {
		return
	}
	k := taskKey{cx.view, key}
	w.cancelTask(k)
	ctx, cancel := context.WithCancel(context.Background())
	t := &task{cancel: cancel}
	if w.tasks == nil {
		w.tasks = map[taskKey]*task{}
	}
	w.tasks[k] = t
	w.pending.Add(1)
	go func() {
		update := work(ctx)
		w.app.post(func() {
			if w.tasks[k] != t {
				return // cancelled (already not counted) or replaced
			}
			delete(w.tasks, k)
			cancel()
			w.pending.Add(-1)
			if !w.closed && update != nil {
				update(&Cx{w: w, view: k.view})
				w.invalidateBy(k.view, causeTask, "")
			}
			w.resolveWaiters()
		})
	}()
}

// CancelTask cancels the view's task with key, if one is running: its
// context is cancelled and its update will not run.
func (cx *Cx) CancelTask(key string) {
	if !cx.w.rechecking {
		cx.w.cancelTask(taskKey{cx.view, key})
	}
}

// TaskRunning reports whether the view's task with key is running.
func (cx *Cx) TaskRunning(key string) bool { return cx.w.tasks[taskKey{cx.view, key}] != nil }

func (w *windowRuntime) cancelTask(k taskKey) {
	t := w.tasks[k]
	if t == nil {
		return
	}
	delete(w.tasks, k)
	t.cancel()
	w.pending.Add(-1)
	w.resolveWaiters()
}

// cancelTasks cancels the tasks of view v (all tasks when v is nil).
func (w *windowRuntime) cancelTasks(v View) {
	for k := range w.tasks {
		if v == nil || k.view == v {
			w.cancelTask(k)
		}
	}
}
