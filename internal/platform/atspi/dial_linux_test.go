//go:build linux && !android && (amd64 || arm64)

package atspi

import (
	"context"
	"image"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/linuxsong/ambi/internal/platform"
)

type termSignalHandler struct {
	terminated atomic.Int32
}

func (h *termSignalHandler) DeliverSignal(string, string, *dbus.Signal) {}
func (h *termSignalHandler) Terminate()                                 { h.terminated.Add(1) }

// Transport unit tests moved to internal/platform/dbusconn/dial_linux_test.go.
// Keep the connRouter integration check here to verify failing candidate 1
// never terminates the shared AT-SPI router before candidate 2 connects.
func TestDialManagedUnixAuthFailureDoesNotTerminateSharedRouter(t *testing.T) {
	badSock := filepath.Join(t.TempDir(), "bad-auth.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: badSock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		c, err := ln.AcceptUnix()
		if err != nil {
			return
		}
		buf := make([]byte, 32)
		_, _ = c.Read(buf)
		_ = c.Close()
	})
	defer func() {
		_ = ln.Close()
		wg.Wait()
	}()

	goodAddr := startIsolatedBus(t)
	regConn := dialPrivateBus(t, goodAddr)
	clientConn := dialPrivateBus(t, goodAddr)

	var snapPtr atomic.Pointer[busSnapshot]
	var nextID, nextInc atomic.Uint64
	q := newEpochWriteQueue(2, 11)
	btn := &platform.AXNode{ID: "btn", Role: "button", Checked: -1, Actions: []string{"focus"}}
	win := &platform.AXNode{ID: "win", Role: "window", Checked: -1, Children: []*platform.AXNode{btn}}
	ws, _, _ := buildWindowSnapshot(1, 11, 1, 1, win, true, 1, false, image.Rectangle{}, nil, &nextID, &nextInc)
	ws.queue = q
	snapPtr.Store(&busSnapshot{connGen: 2, windows: map[uint64]*winSnapshot{11: ws}, rootEpochs: []uint64{11}, sortedEpochs: []uint64{11}})
	var btnID uint64
	for _, n := range ws.nodes {
		if n.accessibleID == "btn" {
			btnID = n.id
		}
	}

	var axCalls atomic.Int32
	router := newConnRouter(2, &snapPtr, func(_ uint64, queue *epochWriteQueue) {
		go func() {
			if slot := queue.drainReady(); slot != nil {
				axCalls.Add(1)
				queue.settle(slot.seq, true)
			}
		}()
	}, 500*time.Millisecond, func() {})
	sigHandler := &termSignalHandler{}
	var failCalls atomic.Int32

	rawAddr := "unix:path=" + badSock + ";" + goodAddr
	mc, err := DialManagedUnix(context.Background(), rawAddr, DialOptions{
		Handler:             router,
		SignalHandler:       sigHandler,
		IncomingInterceptor: router.IncomingInterceptor,
		WriteTimeout:        300 * time.Millisecond,
		OnWriteFail:         func() { failCalls.Add(1) },
	})
	if err != nil {
		t.Fatalf("DialManagedUnix fallback failed: %v", err)
	}
	if failCalls.Load() != 0 {
		t.Fatalf("failing candidate 1 poisoned OnWriteFail: %d", failCalls.Load())
	}
	if router.terminated.Load() || sigHandler.terminated.Load() != 0 {
		t.Fatalf("failing candidate 1 terminated shared handlers: router=%v sig=%d", router.terminated.Load(), sigHandler.terminated.Load())
	}
	select {
	case <-router.done:
		t.Fatal("router.done was closed by failing candidate 1")
	default:
	}

	busName := mc.Conn().Names()[0]
	router.setBusName(busName)
	router.setExpectedRegistryOwner(regConn.Names()[0])
	if err := regConn.Object(busName, appRootPath).Call(propsIface+".Set", 0, applicationIface, "Id", dbus.MakeVariant(int32(9))).Err; err != nil {
		t.Fatalf("Properties.Set(Application.Id) failed on candidate 2: %v", err)
	}
	var focused bool
	if err := clientConn.Object(busName, formatNodePath(11, btnID)).Call(componentIface+".GrabFocus", 0).Store(&focused); err != nil || !focused || axCalls.Load() != 1 {
		t.Fatalf("GrabFocus on candidate 2 = (%v, err=%v, axCalls=%d)", focused, err, axCalls.Load())
	}

	if err := mc.Close(); err != nil {
		t.Fatalf("mc.Close() err = %v", err)
	}
	if !router.terminated.Load() || sigHandler.terminated.Load() != 1 {
		t.Fatalf("committed close did not forward Terminate: router=%v sig=%d", router.terminated.Load(), sigHandler.terminated.Load())
	}
}
