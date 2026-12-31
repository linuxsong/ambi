//go:build windows

package win32

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestDialogCancellationGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &plat{dialogGen: 1, dialog: 42}
		var closed comObject
		queueCancel := func() func() {
			ctx, cancel := context.WithCancel(context.Background())
			stop := p.watchDialogCancel(ctx, func(d comObject) { closed = d })
			cancel()
			synctest.Wait()
			stop()
			if len(p.queue) != 1 {
				t.Fatalf("queued %d cancellations, want one", len(p.queue))
			}
			fn := p.queue[0]
			p.queue = nil
			return fn
		}
		stale := queueCancel()
		// The next dialog can even reuse the previous COM address.
		p.dialogGen++
		stale()
		if closed != 0 {
			t.Fatal("old cancellation closed the replacement")
		}
		current := queueCancel()
		current()
		if closed != p.dialog {
			t.Fatalf("active cancellation target = %d", closed)
		}
	})
}

func TestDialogCanceledBeforeShow(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := &plat{}
	// A null COM object would report E_POINTER if Show were called.
	if chosen, err := p.show(ctx, 0); chosen || err != platform.ErrCanceled {
		t.Fatalf("show = (%v, %v), want cancellation", chosen, err)
	}
}

func TestWin32BusyDialogWrapsErrUnavailable(t *testing.T) {
	if !errors.Is(errDialogShown, platform.ErrUnavailable) {
		t.Fatalf("errDialogShown = %v, want wrapping platform.ErrUnavailable", errDialogShown)
	}
	p := &plat{dialogBusy: true}
	var openErr, saveErr error
	var openCalls, saveCalls int
	p.OpenFiles(context.Background(), platform.OpenOptions{}, func(_ []string, err error) {
		openCalls++
		openErr = err
	})
	p.SaveFile(context.Background(), platform.SaveOptions{}, func(_ string, err error) {
		saveCalls++
		saveErr = err
	})
	for _, fn := range p.queue {
		fn()
		fn()
	}
	if openCalls != 1 || !errors.Is(openErr, errDialogShown) || !errors.Is(openErr, platform.ErrUnavailable) {
		t.Fatalf("OpenFiles busy = (calls=%d, err=%v), want (1, errDialogShown/ErrUnavailable)", openCalls, openErr)
	}
	if saveCalls != 1 || !errors.Is(saveErr, errDialogShown) || !errors.Is(saveErr, platform.ErrUnavailable) {
		t.Fatalf("SaveFile busy = (calls=%d, err=%v), want (1, errDialogShown/ErrUnavailable)", saveCalls, saveErr)
	}
}
