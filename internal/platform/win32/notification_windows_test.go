//go:build windows

package win32

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWinRTWorkerInitializationFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &plat{identity: platform.AppIdentity{ID: "ambi.test"}}
		want := errors.New("RoInitialize failed")
		resume := make(chan struct{})
		p.startWinRTWorkerLocked(func() (func(), error) {
			<-resume
			return nil, want
		})
		native := func() error { t.Error("native task ran without WinRT"); return nil }
		results := make(chan error, winrtTaskQueueCap+1)
		go func() { results <- p.runWinRTSync(nil, native) }()
		synctest.Wait()
		for range winrtTaskQueueCap - 1 {
			p.postWinRT(nil, func() { native() }, func(err error) { results <- err })
		}
		// This poster is blocked on a full queue when initialization fails.
		go func() { results <- p.runWinRTSync(nil, native) }()
		synctest.Wait()
		close(resume)
		synctest.Wait()
		if len(results) != cap(results) {
			t.Fatalf("received %d of %d results", len(results), cap(results))
		}
		for range cap(results) {
			if err := <-results; err != want {
				t.Fatalf("queued result = %v, want %v", err, want)
			}
		}
		if err := p.runWinRTSync(nil, native); err != want {
			t.Fatalf("subsequent synchronous result = %v", err)
		}
		var sent, queried error
		p.SendNotification(nil, platform.NotificationSpec{ID: "n", Title: "test"}, func(err error) { sent = err })
		p.PermissionStatus(nil, platform.PermissionNotifications, func(_ platform.PermissionStatus, err error) { queried = err })
		if sent != nil || queried != nil || len(p.queue) != 2 {
			t.Fatal("initialization errors were not posted to the UI queue")
		}
		for _, fn := range p.queue {
			fn()
		}
		if sent != want || queried != want {
			t.Fatalf("send = %v, permission = %v, want %v", sent, queried, want)
		}
		p.stopNotifications()
	})
}

func TestWinRTWorkerLifetime(t *testing.T) {
	p := &plat{}
	released := false
	p.startWinRTWorkerLocked(func() (func(), error) {
		return func() { released = true }, nil
	})
	want := errors.New("task result")
	if err := p.runWinRTSync(nil, func() error { return want }); err != want {
		t.Fatalf("task result = %v", err)
	}
	p.stopNotifications()
	p.stopNotifications()
	if !released {
		t.Fatal("worker did not release its apartment")
	}
	if err := p.runWinRTSync(nil, func() error { return want }); err != platform.ErrUnavailable {
		t.Fatalf("post after stop = %v", err)
	}
}

func TestDismissTrackedToastRetryAndReplacement(t *testing.T) {
	p := &plat{}
	tr := p.getTracker()
	tr.put(toastRecord{notifID: "n", tag: "custom", group: "work"})
	old := tr.items["n"]
	for _, failure := range []error{errors.New("get history"), errors.New("remove"), nil} {
		err := p.dismissTrackedToast("n", func(tag, group string) error {
			if tr.items["n"] != old || tag != "custom" || group != "work" {
				t.Fatalf("lost the original record before removal: %q/%q", tag, group)
			}
			return failure
		})
		if err != failure || (tr.items["n"] != nil) != (failure != nil) {
			t.Fatalf("remove = %v, tracked = %v, failure = %v", err, tr.items["n"], failure)
		}
	}

	tr.put(toastRecord{notifID: "n", group: "first"})
	err := p.dismissTrackedToast("n", func(string, string) error {
		tr.put(toastRecord{notifID: "n", group: "replacement"})
		return nil
	})
	if rec, ok := tr.get("n"); err != nil || !ok || rec.group != "replacement" {
		t.Fatalf("stale removal lost the replacement: %+v, %v", rec, err)
	}
}

func TestClearTrackedToastsRetryAndReplacement(t *testing.T) {
	p := &plat{}
	tr := p.getTracker()
	tr.put(toastRecord{notifID: "a"})
	tr.put(toastRecord{notifID: "b"})
	want := errors.New("clear")
	if err := p.clearTrackedToasts(func() error { return want }); err != want || len(tr.items) != 2 {
		t.Fatalf("failed clear: err=%v, records=%d", err, len(tr.items))
	}
	err := p.clearTrackedToasts(func() error {
		tr.put(toastRecord{notifID: "b", group: "new"})
		tr.put(toastRecord{notifID: "c"})
		return nil
	})
	if rec, ok := tr.get("b"); err != nil || !ok || rec.group != "new" || tr.items["a"] != nil || tr.items["c"] == nil {
		t.Fatalf("clear removed the wrong generations: %v, %+v", err, tr.items)
	}
}

func TestUnregisteredUnpackagedWindowsCapabilitiesAndPermission(t *testing.T) {
	if hasWindowsPackageIdentity() {
		t.Skip("test process has an MSIX package identity")
	}
	p := &plat{
		identity: platform.AppIdentity{ID: "ambi.unregistered.test.aumid.nonexistent"},
	}
	defer p.stopNotifications()

	caps := p.NotificationCapabilities()
	if caps.Supported || !caps.RequiresPackage {
		t.Fatalf("unregistered NotificationCapabilities = %+v, want Supported=false RequiresPackage=true", caps)
	}

	if err := p.DismissNotification(""); err == nil {
		t.Fatal("expected error for empty notification ID")
	}
	if err := p.DismissNotification("n1"); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("unregistered DismissNotification err = %v, want ErrUnavailable", err)
	}
	if err := p.DismissAllNotifications(); !errors.Is(err, platform.ErrUnavailable) {
		t.Fatalf("unregistered DismissAllNotifications err = %v, want ErrUnavailable", err)
	}

	type permResult struct {
		status platform.PermissionStatus
		err    error
	}
	resCh := make(chan permResult, 1)
	p.SetActivationHandler(func(platform.ActivationPayload) {})
	p.PermissionStatus(context.Background(), platform.PermissionNotifications, func(got platform.PermissionStatus, err error) {
		resCh <- permResult{status: got, err: err}
	})
	// Drain queued UI callbacks with timeout until the WinRT worker posts the result.
	deadline := time.Now().Add(5 * time.Second)
	var res permResult
	for got := false; !got; {
		p.mu.Lock()
		q := p.queue
		p.queue = nil
		p.mu.Unlock()
		for _, fn := range q {
			fn()
		}
		select {
		case res = <-resCh:
			got = true
		default:
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for unregistered PermissionStatus callback")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if res.status != platform.PermissionUnsupported || !errors.Is(res.err, platform.ErrUnavailable) {
		t.Fatalf("unregistered PermissionStatus = (st=%v err=%v)", res.status, res.err)
	}
}
