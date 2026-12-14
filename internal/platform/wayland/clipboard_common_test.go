package wayland

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestClassifyWaylandOffer(t *testing.T) {
	portalOnly := classifyWaylandOffer(map[string]string{
		clipboardFileTransfer:     clipboardFileTransfer,
		clipboardURIList:          clipboardURIList,
		"text/html":               "text/html",
		"application/x-ambi-item": "application/x-ambi-item",
		"my_app_node":             "MY_APP_NODE",
		"_net_wm_name":            "_NET_WM_NAME",
		clipboardSensitive:        clipboardSensitive,
		"targets":                 "TARGETS",
	})
	wantMask := platform.ClipboardFiles | platform.ClipboardHTML | platform.ClipboardCustom
	if portalOnly.formats != wantMask {
		t.Fatalf("portal offer formats = %b, want %b", portalOnly.formats, wantMask)
	}
	if portalOnly.dragAcceptMIME() != clipboardFileTransfer {
		t.Fatalf("portal dragAcceptMIME = %q, want %q", portalOnly.dragAcceptMIME(), clipboardFileTransfer)
	}
	if len(portalOnly.customMIMEs) != 2 || portalOnly.customMIMEs[0] != "MY_APP_NODE" || portalOnly.customMIMEs[1] != "application/x-ambi-item" {
		t.Fatalf("customMIMEs = %v", portalOnly.customMIMEs)
	}

	uriOnly := classifyWaylandOffer(map[string]string{
		clipboardURIList: clipboardURIList,
	})
	if uriOnly.formats != (platform.ClipboardFiles | platform.ClipboardURLs) {
		t.Fatalf("uri-list only formats = %b, want Files|URLs", uriOnly.formats)
	}

	richNonFile := classifyWaylandOffer(map[string]string{
		clipboardTextPlain: "text/plain",
		clipboardHTML:      "text/html",
		"com.ambi.card":    "com.ambi.card",
	})
	if richNonFile.formats != (platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardCustom) {
		t.Fatalf("richNonFile formats = %b", richNonFile.formats)
	}
	if richNonFile.dragAcceptMIME() != clipboardHTML {
		t.Fatalf("richNonFile dragAcceptMIME = %q, want text/html", richNonFile.dragAcceptMIME())
	}
}

func TestReadLimitedPipeCapAndOverflow(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("os.Pipe is not implemented on js/wasm")
	}
	pipeDeadline := func(d time.Duration) time.Time {
		if runtime.GOOS == "windows" {
			// Windows anonymous pipes do not support SetReadDeadline.
			return time.Time{}
		}
		return time.Now().Add(d)
	}
	writePipe := func(data []byte) ([]byte, error) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_, _ = w.Write(data)
			_ = w.Close()
		}()
		defer r.Close()
		return readLimitedPipe(r, time.Time{}, platform.MaxDataPackageBytes)
	}

	exact := bytes.Repeat([]byte{'w'}, platform.MaxDataPackageBytes)
	got, err := writePipe(exact)
	if err != nil || len(got) != platform.MaxDataPackageBytes {
		t.Fatalf("exact 16 MiB pipe read = (len=%d, err=%v)", len(got), err)
	}

	over := bytes.Repeat([]byte{'x'}, platform.MaxDataPackageBytes+1)
	if _, err := writePipe(over); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("16 MiB + 1 pipe read err = %v, want ErrDataTooLarge", err)
	}

	// Shared atomic budget across concurrent custom pipes aborts immediately when combined bytes > 16 MiB.
	r1, w1, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r1.Close()
	defer r2.Close()
	var budget atomic.Int64
	budget.Store(platform.MaxDataPackageBytes)
	var once sync.Once
	abort := func() {
		once.Do(func() {
			_ = r1.Close()
			_ = r2.Close()
		})
	}
	half := (platform.MaxDataPackageBytes / 2) + 4096
	go func() {
		_, _ = w1.Write(bytes.Repeat([]byte{'a'}, half))
		_ = w1.Close()
	}()
	go func() {
		_, _ = w2.Write(bytes.Repeat([]byte{'b'}, half))
		_ = w2.Close()
	}()
	var err1, err2 error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err1 = readLimitedPipeBudget(r1, pipeDeadline(2*time.Second), platform.MaxDataPackageBytes, &budget, abort)
	}()
	go func() {
		defer wg.Done()
		_, err2 = readLimitedPipeBudget(r2, pipeDeadline(2*time.Second), platform.MaxDataPackageBytes, &budget, abort)
	}()
	wg.Wait()
	if !errors.Is(err1, platform.ErrDataTooLarge) && !errors.Is(err2, platform.ErrDataTooLarge) {
		t.Fatalf("concurrent shared budget overflow errs = (%v, %v), want ErrDataTooLarge", err1, err2)
	}

	// Single pipe exceeding perLimit must also decrement shared remaining budget before returning ErrDataTooLarge.
	r3, w3, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r3.Close()
	var smallBudget atomic.Int64
	smallBudget.Store(64)
	go func() {
		_, _ = w3.Write(bytes.Repeat([]byte{'s'}, 32))
		_ = w3.Close()
	}()
	if _, err := readLimitedPipeBudget(r3, pipeDeadline(time.Second), 16, &smallBudget, nil); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("perLimit exceeded err = %v, want ErrDataTooLarge", err)
	}
	if smallBudget.Load() != 32 {
		t.Fatalf("smallBudget = %d, want 32 (remaining decremented before perLimit reject)", smallBudget.Load())
	}
}
