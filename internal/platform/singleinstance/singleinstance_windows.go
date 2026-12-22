//go:build windows

package singleinstance

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const forwardPipeFlags = windows.FILE_FLAG_OVERLAPPED | windows.SECURITY_SQOS_PRESENT | windows.SECURITY_ANONYMOUS

var errPipeOwner = errors.New("singleinstance: named pipe owner does not match the current user")

type winLock struct {
	mutex     windows.Handle
	pipe      windows.Handle
	stopEvent windows.Handle
	pipeName  string
	closed    atomic.Bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func verifyPeerUID(net.Conn) error { return nil }

func (l *winLock) Close() error {
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		if l.stopEvent != 0 {
			_ = windows.SetEvent(l.stopEvent)
		}
		l.wg.Wait()
		l.closeHandles(windows.CloseHandle)
	})
	return nil
}

func (l *winLock) closeHandles(closeHandle func(windows.Handle) error) {
	// Close the pipe before releasing the mutex so a new primary can
	// immediately claim FILE_FLAG_FIRST_PIPE_INSTANCE.
	for _, h := range []*windows.Handle{&l.pipe, &l.stopEvent, &l.mutex} {
		if *h != 0 {
			_ = closeHandle(*h)
			*h = 0
		}
	}
}

func windowsIdentityScope() (userSID *windows.SID, sidStr string, sessionID uint32, err error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", 0, err
	}
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sessionID); err != nil {
		return nil, "", 0, err
	}
	return user.User.Sid, user.User.Sid.String(), sessionID, nil
}

func ownerOnlySecurityAttributes(userSID *windows.SID) (*windows.SecurityAttributes, error) {
	// The token's default owner can be a group instead of the user.
	sddl := fmt.Sprintf("O:%sD:P(A;;GA;;;%s)(A;;GA;;;SY)", userSID, userSID)
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}, nil
}

// Acquire attempts to become the primary instance for appID. If another
// primary instance is already running, it forwards payload over a named pipe
// and returns (nil, true, nil).
func Acquire(appID string, payload ForwardPayload, onForward func(ForwardPayload)) (Lock, bool, error) {
	key, err := sanitizeKey(appID)
	if err != nil {
		return nil, false, err
	}
	userSID, sidStr, sessionID, err := windowsIdentityScope()
	if err != nil {
		return nil, false, err
	}
	sa, err := ownerOnlySecurityAttributes(userSID)
	if err != nil {
		return nil, false, err
	}
	mutexRaw, pipeName := windowsScopeNames(sidStr, sessionID, key)
	mutexName, err := windows.UTF16PtrFromString(mutexRaw)
	if err != nil {
		return nil, false, err
	}

	h, err := windows.CreateMutex(sa, false, mutexName)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, false, err
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		if ferr := forwardWindows(pipeName, userSID, payload); ferr != nil {
			return nil, false, ferr
		}
		return nil, true, nil
	}

	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, false, err
	}
	pipe, err := createPrimaryPipe(func() (windows.Handle, error) {
		return windows.CreateNamedPipe(
			pipePtr,
			windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
			1, 4096, 4096, 0, sa,
		)
	})
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, false, err
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(pipe)
		_ = windows.CloseHandle(h)
		return nil, false, err
	}

	l := &winLock{mutex: h, pipe: pipe, stopEvent: stopEvent, pipeName: pipeName}
	l.wg.Add(1)
	go l.serve(onForward)
	return l, false, nil
}

// A just-closed primary can briefly leave client handles releasing before the
// OS allows recreating the pipe. Keep first-instance protection on every attempt.
func createPrimaryPipe(create func() (windows.Handle, error)) (windows.Handle, error) {
	for attempt := 0; ; attempt++ {
		h, err := create()
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || attempt == 2 {
			return h, err
		}
		time.Sleep(time.Millisecond)
	}
}

func (l *winLock) serve(onForward func(ForwardPayload)) {
	defer l.wg.Done()
	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(ioEvent) }()

	runPipeServeLoop(
		l.closed.Load,
		func() pipeAcceptStatus { return l.waitConnect(ioEvent) },
		func() { l.handleClient(ioEvent, onForward) },
		l.disconnectPipe,
		func(d time.Duration) bool { return waitStopOrTimeout(l.stopEvent, d) },
	)
}

func (l *winLock) disconnectPipe() bool {
	err := windows.DisconnectNamedPipe(l.pipe)
	return err == nil || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED)
}

func classifyPipeConnectError(err error) pipeAcceptStatus {
	if errors.Is(err, windows.ERROR_NO_DATA) ||
		errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) ||
		errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		return pipeAcceptRetry
	}
	return pipeAcceptFatal
}

func waitStopOrTimeout(stopEvent windows.Handle, d time.Duration) bool {
	var ms uint32
	if d > 0 {
		msInt := min(max(d.Milliseconds(), 1), int64(windows.INFINITE)-1)
		ms = uint32(msInt)
	}
	wait, err := windows.WaitForSingleObject(stopEvent, ms)
	return err == nil && wait == uint32(windows.WAIT_TIMEOUT)
}

func (l *winLock) waitConnect(ioEvent windows.Handle) pipeAcceptStatus {
	if err := windows.ResetEvent(ioEvent); err != nil {
		if l.closed.Load() {
			return pipeAcceptClosed
		}
		return pipeAcceptFatal
	}
	ov := windows.Overlapped{HEvent: ioEvent}
	err := windows.ConnectNamedPipe(l.pipe, &ov)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		if l.closed.Load() {
			return pipeAcceptClosed
		}
		return pipeAcceptConnected
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		if l.closed.Load() {
			return pipeAcceptClosed
		}
		return classifyPipeConnectError(err)
	}
	wait, err := windows.WaitForMultipleObjects([]windows.Handle{l.stopEvent, ioEvent}, false, windows.INFINITE)
	if err != nil || wait != windows.WAIT_OBJECT_0+1 {
		_ = windows.CancelIoEx(l.pipe, &ov)
		var dummy uint32
		_ = windows.GetOverlappedResult(l.pipe, &ov, &dummy, true)
		if (err == nil && wait == windows.WAIT_OBJECT_0) || l.closed.Load() {
			return pipeAcceptClosed
		}
		return pipeAcceptFatal
	}
	var dummy uint32
	if err := windows.GetOverlappedResult(l.pipe, &ov, &dummy, false); err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		if l.closed.Load() {
			return pipeAcceptClosed
		}
		return classifyPipeConnectError(err)
	}
	if l.closed.Load() {
		return pipeAcceptClosed
	}
	return pipeAcceptConnected
}

func (l *winLock) handleClient(ioEvent windows.Handle, onForward func(ForwardPayload)) {
	line, err := readNamedPipeLine(l.pipe, l.stopEvent, ioEvent, maxForwardPayloadBytes, 2*time.Second)
	if err != nil {
		_ = writeNamedPipeAll(l.pipe, l.stopEvent, ioEvent, []byte("err\n"), time.Second)
		return
	}
	var p ForwardPayload
	if err := json.Unmarshal(line, &p); err != nil {
		_ = writeNamedPipeAll(l.pipe, l.stopEvent, ioEvent, []byte("err\n"), time.Second)
		return
	}
	if onForward != nil {
		onForward(p)
	}
	deadline := time.Now().Add(time.Second)
	if writeNamedPipeAllDeadline(l.pipe, l.stopEvent, ioEvent, []byte("ok\n"), deadline) == nil {
		// DisconnectNamedPipe discards unread bytes. The client closes after
		// reading the ack, so wait for EOF with the same deadline and stop
		// event as the write. Any further input ends this one-request session.
		var extra [1]byte
		_, _ = readNamedPipe(l.pipe, l.stopEvent, ioEvent, extra[:], deadline)
	}
}

func remainingWaitMillis(deadline time.Time) (uint32, bool) {
	rem := time.Until(deadline)
	if rem <= 0 {
		return 0, false
	}
	ms := rem.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return uint32(ms), true
}

func waitOverlappedIO(pipe, stopEvent, ioEvent windows.Handle, ov *windows.Overlapped, deadline time.Time) (uint32, error) {
	ms, ok := remainingWaitMillis(deadline)
	if !ok {
		_ = windows.CancelIoEx(pipe, ov)
		var dummy uint32
		_ = windows.GetOverlappedResult(pipe, ov, &dummy, true)
		return 0, errors.New("singleinstance: named pipe I/O timed out")
	}
	var wait uint32
	var err error
	var ready bool
	if stopEvent != 0 {
		wait, err = windows.WaitForMultipleObjects([]windows.Handle{stopEvent, ioEvent}, false, ms)
		ready = err == nil && wait == windows.WAIT_OBJECT_0+1
	} else {
		wait, err = windows.WaitForSingleObject(ioEvent, ms)
		ready = err == nil && wait == windows.WAIT_OBJECT_0
	}
	if !ready {
		_ = windows.CancelIoEx(pipe, ov)
		var dummy uint32
		_ = windows.GetOverlappedResult(pipe, ov, &dummy, true)
		if stopEvent != 0 && wait == windows.WAIT_OBJECT_0 {
			return 0, errors.New("singleinstance: closed")
		}
		if wait == uint32(windows.WAIT_TIMEOUT) {
			return 0, errors.New("singleinstance: named pipe I/O timed out")
		}
		if err != nil {
			return 0, err
		}
		return 0, fmt.Errorf("singleinstance: unexpected wait status %d", wait)
	}
	var n uint32
	if err := windows.GetOverlappedResult(pipe, ov, &n, false); err != nil {
		return n, err
	}
	return n, nil
}

func readNamedPipe(pipe, stopEvent, ioEvent windows.Handle, dst []byte, deadline time.Time) (uint32, error) {
	if err := windows.ResetEvent(ioEvent); err != nil {
		return 0, err
	}
	ov := windows.Overlapped{HEvent: ioEvent}
	var n uint32
	err := windows.ReadFile(pipe, dst, &n, &ov)
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		n, err = waitOverlappedIO(pipe, stopEvent, ioEvent, &ov, deadline)
		runtime.KeepAlive(dst)
	}
	return n, err
}

func readNamedPipeLine(pipe, stopEvent, ioEvent windows.Handle, maxBytes int, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	var buf []byte
	var chunk [4096]byte
	for {
		n, err := readNamedPipe(pipe, stopEvent, ioEvent, chunk[:], deadline)
		if n > 0 {
			data := chunk[:n]
			if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
				if len(buf)+idx+1 > maxBytes {
					return nil, errPayloadTooLarge
				}
				buf = append(buf, data[:idx]...)
				return bytes.TrimSpace(buf), nil
			}
			if len(buf)+len(data) > maxBytes {
				return nil, errPayloadTooLarge
			}
			buf = append(buf, data...)
		}
		if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, errors.New("singleinstance: read timed out")
		}
	}
}

func writeNamedPipeAll(pipe, stopEvent, ioEvent windows.Handle, data []byte, timeout time.Duration) error {
	return writeNamedPipeAllDeadline(pipe, stopEvent, ioEvent, data, time.Now().Add(timeout))
}

func writeNamedPipeAllDeadline(pipe, stopEvent, ioEvent windows.Handle, data []byte, deadline time.Time) error {
	for len(data) > 0 {
		if err := windows.ResetEvent(ioEvent); err != nil {
			return err
		}
		ov := windows.Overlapped{HEvent: ioEvent}
		var written uint32
		err := windows.WriteFile(pipe, data, &written, &ov)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			written, err = waitOverlappedIO(pipe, stopEvent, ioEvent, &ov, deadline)
		}
		if err != nil {
			return err
		}
		if written == 0 {
			return errors.New("singleinstance: short pipe write")
		}
		data = data[written:]
	}
	return nil
}

func forwardWindowsConn(h windows.Handle, userSID *windows.SID, data []byte, deadline time.Time) error {
	defer func() { _ = windows.CloseHandle(h) }()
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !owner.Equals(userSID) {
		return errPipeOwner
	}
	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(ioEvent) }()

	if err := writeNamedPipeAllDeadline(h, 0, ioEvent, data, deadline); err != nil {
		return err
	}
	var ackBuf []byte
	var chunk [64]byte
	for {
		if time.Now().After(deadline) {
			return errors.New("singleinstance: ack timed out")
		}
		read, rerr := readNamedPipe(h, 0, ioEvent, chunk[:], deadline)
		if read > 0 {
			if idx := bytes.IndexByte(chunk[:read], '\n'); idx >= 0 {
				if len(ackBuf)+idx+1 > maxAckLineBytes {
					return errInvalidAck
				}
				ackBuf = append(ackBuf, chunk[:idx]...)
				if string(bytes.TrimSpace(ackBuf)) != "ok" {
					return errInvalidAck
				}
				return nil
			}
			if len(ackBuf)+int(read) > maxAckLineBytes {
				return errInvalidAck
			}
			ackBuf = append(ackBuf, chunk[:read]...)
		}
		if rerr != nil && !errors.Is(rerr, windows.ERROR_MORE_DATA) {
			return rerr
		}
		if time.Now().After(deadline) {
			return errors.New("singleinstance: ack timed out")
		}
	}
}

func forwardWindows(pipeName string, userSID *windows.SID, payload ForwardPayload) error {
	data, err := encodeForwardPayload(payload)
	if err != nil {
		return err
	}
	pipePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		h, err := windows.CreateFile(pipePtr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, forwardPipeFlags, 0)
		if err == nil {
			return forwardWindowsConn(h, userSID, data, deadline)
		}
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
}
