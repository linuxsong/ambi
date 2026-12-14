package platform_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestRunShellOperationReportsRealOutcomeOnce(t *testing.T) {
	posted := make(chan func(), 4)
	post := func(fn func()) { posted <- fn }
	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for posted callback")
		}
	}

	// An ended ctx reports ErrCanceled without running op; deadlines also map to ErrCanceled.
	expired, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-expired.Done()
	var got error
	ran := false
	platform.RunShellOperation(expired, post, func(err error) { got = err }, func() error { ran = true; return nil })
	wait()
	if ran || !errors.Is(got, platform.ErrCanceled) {
		t.Fatalf("expired ctx: ran=%v err=%v, want op skipped and ErrCanceled", ran, got)
	}

	// Cancellation after the commit point never replaces the real outcome.
	ctx, cancelCommitted := context.WithCancel(context.Background())
	calls := 0
	platform.RunShellOperation(ctx, post, func(err error) { calls++; got = err }, func() error {
		if err := platform.ShellCanceled(ctx); err != nil {
			return err
		}
		cancelCommitted()
		return nil
	})
	wait()
	if calls != 1 || got != nil {
		t.Fatalf("committed op: calls=%d err=%v, want exactly one nil result", calls, got)
	}
	select {
	case <-posted:
		t.Fatal("RunShellOperation posted a second callback")
	case <-time.After(20 * time.Millisecond):
	}
}
