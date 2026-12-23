//go:build windows

package singleinstance

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsForwardPipeFlags(t *testing.T) {
	const want = windows.FILE_FLAG_OVERLAPPED | windows.SECURITY_SQOS_PRESENT | windows.SECURITY_ANONYMOUS
	if forwardPipeFlags != want {
		t.Fatalf("forward pipe flags = %#x, want %#x", forwardPipeFlags, want)
	}
}

func TestWindowsCloseHandleOrder(t *testing.T) {
	l := winLock{mutex: 1, pipe: 2, stopEvent: 3}
	var closed []windows.Handle
	l.closeHandles(func(h windows.Handle) error {
		closed = append(closed, h)
		return nil
	})
	if !slices.Equal(closed, []windows.Handle{2, 3, 1}) || l.mutex != 0 || l.pipe != 0 || l.stopEvent != 0 {
		t.Fatalf("closed %v, remaining mutex=%d pipe=%d event=%d", closed, l.mutex, l.pipe, l.stopEvent)
	}
}

func TestClassifyPipeConnectError(t *testing.T) {
	cases := []struct {
		err  error
		want pipeAcceptStatus
	}{
		{windows.ERROR_NO_DATA, pipeAcceptRetry},
		{windows.ERROR_BROKEN_PIPE, pipeAcceptRetry},
		{windows.ERROR_PIPE_NOT_CONNECTED, pipeAcceptRetry},
		{windows.ERROR_OPERATION_ABORTED, pipeAcceptRetry},
		{windows.ERROR_INVALID_HANDLE, pipeAcceptFatal},
	}
	for _, tc := range cases {
		if got := classifyPipeConnectError(tc.err); got != tc.want {
			t.Fatalf("classifyPipeConnectError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestWindowsCreatePrimaryPipeHandoff(t *testing.T) {
	for _, tc := range []struct {
		name               string
		fail               error
		failures, attempts int
		want               error
	}{
		{"handoff", windows.ERROR_ACCESS_DENIED, 2, 3, nil},
		{"conflict", windows.ERROR_ACCESS_DENIED, 3, 3, windows.ERROR_ACCESS_DENIED},
		{"other error", windows.ERROR_INVALID_PARAMETER, 1, 1, windows.ERROR_INVALID_PARAMETER},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempts := 0
			h, err := createPrimaryPipe(func() (windows.Handle, error) {
				attempts++
				if attempts <= tc.failures {
					return 0, tc.fail
				}
				return 1, nil
			})
			if attempts != tc.attempts || !errors.Is(err, tc.want) || (err == nil && h != 1) {
				t.Fatalf("attempts=%d handle=%d err=%v", attempts, h, err)
			}
		})
	}
}

func TestWindowsForwardRejectsWrongOwner(t *testing.T) {
	other, err := windows.StringToSid("S-1-0-0") // Null SID, never a user.
	if err != nil {
		t.Fatal(err)
	}
	delivered := false
	id := fmt.Sprintf("%s-%d", t.Name(), os.Getpid())
	lock, forwarded, err := Acquire(id, ForwardPayload{}, func(ForwardPayload) { delivered = true })
	if err != nil || forwarded || lock == nil {
		t.Fatalf("primary acquire: lock=%v forwarded=%v err=%v", lock, forwarded, err)
	}
	err = forwardWindows(lock.(*winLock).pipeName, other, ForwardPayload{URL: "app://private"})
	_ = lock.Close() // Join the server before checking delivery.
	if !errors.Is(err, errPipeOwner) || delivered {
		t.Fatalf("owner mismatch: err=%v delivered=%v", err, delivered)
	}
}

// Leave the client open after reading only the first byte of the reply.
// This proves the server has sent the ack without draining the pipe.
func primaryWithUnreadReply(t *testing.T) *winLock {
	t.Helper()
	id := fmt.Sprintf("%s-%d", t.Name(), os.Getpid())
	lock, forwarded, err := Acquire(id, ForwardPayload{}, nil)
	if err != nil || forwarded || lock == nil {
		t.Fatalf("primary acquire: lock=%v forwarded=%v err=%v", lock, forwarded, err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	primary := lock.(*winLock)
	name, err := windows.UTF16PtrFromString(primary.pipeName)
	if err != nil {
		t.Fatal(err)
	}
	client, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, forwardPipeFlags, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.CloseHandle(client) })
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(event)
	deadline := time.Now().Add(2 * time.Second)
	if err := writeNamedPipeAllDeadline(client, 0, event, []byte("{}\n"), deadline); err != nil {
		t.Fatal(err)
	}
	var first [1]byte
	if n, err := readNamedPipe(client, 0, event, first[:], deadline); err != nil || n != 1 || first[0] != 'o' {
		t.Fatalf("first ack byte = %q, n=%d err=%v", first, n, err)
	}
	return primary
}

func TestWindowsCloseWithUnreadReply(t *testing.T) {
	primary := primaryWithUnreadReply(t)
	done := make(chan error, 1)
	go func() { done <- primary.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close blocked on a client that stopped reading")
	}
}

func TestWindowsForwardAfterUnreadReply(t *testing.T) {
	primary := primaryWithUnreadReply(t)
	userSID, _, _, err := windowsIdentityScope()
	if err != nil {
		t.Fatal(err)
	}
	if err := forwardWindows(primary.pipeName, userSID, ForwardPayload{URL: "app://next"}); err != nil {
		t.Fatalf("forward while previous client is stalled: %v", err)
	}
}
