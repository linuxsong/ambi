//go:build ambi_metrics && darwin && !ios && arm64

package darwin

import (
	"errors"
	"runtime"
	"sync"
	"testing"
)

func TestCurrentOSThreadID(t *testing.T) {
	t.Run("real_pthread_id_stable_and_distinct", func(t *testing.T) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		tid1 := CurrentOSThreadID()
		tid2 := CurrentOSThreadID()
		if tid1 == 0 {
			t.Fatal("CurrentOSThreadID() = 0 on darwin/arm64")
		}
		if tid1 != tid2 {
			t.Fatalf("CurrentOSThreadID() changed on locked OS thread: %d vs %d", tid1, tid2)
		}

		otherCh := make(chan uint64, 1)
		release := make(chan struct{})
		done := make(chan struct{})
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			defer close(done)
			otherCh <- CurrentOSThreadID()
			<-release
		}()
		otherTID := <-otherCh
		close(release)
		<-done
		if otherTID == 0 || otherTID == tid1 {
			t.Fatalf("other locked OS thread TID = %d, main = %d", otherTID, tid1)
		}
	})

	t.Run("dlopen_dlsym_and_syscall_failure_paths", func(t *testing.T) {
		origDlopen := threadIDDlopen
		origDlsym := threadIDDlsym
		origQuery := threadIDQuery
		origSym := threadIDSym
		t.Cleanup(func() {
			threadIDDlopen = origDlopen
			threadIDDlsym = origDlsym
			threadIDQuery = origQuery
			threadIDSym = origSym
			threadIDOnce = sync.Once{}
			_ = CurrentOSThreadID()
		})

		threadIDOnce = sync.Once{}
		threadIDSym = 0
		threadIDDlopen = func(string, int) (uintptr, error) {
			return 0, errors.New("dlopen failed")
		}
		if got := CurrentOSThreadID(); got != 0 {
			t.Fatalf("dlopen failure returned %d, want 0", got)
		}

		threadIDOnce = sync.Once{}
		threadIDSym = 0
		threadIDDlopen = func(string, int) (uintptr, error) { return 1, nil }
		threadIDDlsym = func(uintptr, string) (uintptr, error) {
			return 0, errors.New("dlsym failed")
		}
		if got := CurrentOSThreadID(); got != 0 {
			t.Fatalf("dlsym failure returned %d, want 0", got)
		}

		threadIDOnce = sync.Once{}
		threadIDSym = 0
		threadIDDlsym = func(uintptr, string) (uintptr, error) { return 0x1234, nil }
		threadIDQuery = func(uintptr, *uint64) int32 {
			return 1
		}
		if got := CurrentOSThreadID(); got != 0 {
			t.Fatalf("nonzero pthread_threadid_np rc returned %d, want 0", got)
		}
	})
}
