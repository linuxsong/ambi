package core_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

type spyAgentHook struct {
	mu      sync.Mutex
	added   int
	removed int
	closing int
}

func (s *spyAgentHook) OnWindowAdded(any) {
	s.mu.Lock()
	s.added++
	s.mu.Unlock()
}

func (s *spyAgentHook) OnWindowRemoved(any) {
	s.mu.Lock()
	s.removed++
	s.mu.Unlock()
}

func (s *spyAgentHook) OnResolveWaiters(any) {}

func (s *spyAgentHook) OnAppClosing() {
	s.mu.Lock()
	s.closing++
	s.mu.Unlock()
}

func TestCorebridgeAppAndHeadlessContract(t *testing.T) {
	// Nil / typed-nil / mismatch return nil.
	var nilApp *core.App
	if corebridge.AppBridge(nil) != nil || corebridge.AppBridge(nilApp) != nil || corebridge.AppBridge("wrong") != nil {
		t.Fatal("AppBridge must return nil for nil, typed-nil, or mismatched types")
	}

	app := core.NewApp()
	ah := corebridge.AppBridge(app)
	if ah == nil || !ah.Alive() {
		t.Fatal("AppBridge returned nil or dead handle for live App")
	}

	// Reject nil and typed-nil hooks.
	var typedNilHook *spyAgentHook
	if _, err := ah.AttachAgentHook(nil); err == nil {
		t.Fatal("AttachAgentHook(nil) must fail")
	}
	if _, err := ah.AttachAgentHook(typedNilHook); err == nil {
		t.Fatal("AttachAgentHook(typed-nil) must fail")
	}

	hook := &spyAgentHook{}
	detach, err := ah.AttachAgentHook(hook)
	if err != nil {
		t.Fatalf("AttachAgentHook: %v", err)
	}

	// External App ownership: closing headless window does not kill app.
	hh := corebridge.NewHeadless(corebridge.HeadlessConfig{
		App:                  app,
		Root:                 core.Column(core.Text("hi").ID("t")).ID("root"),
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	if hh.Counters().Renders != 1 {
		t.Fatalf("NewHeadless initial Renders = %d, want 1", hh.Counters().Renders)
	}
	if info, err := hh.Inspect("root"); err != nil || info.ClipRect.Width != 640 || info.ClipRect.Height != 480 {
		t.Fatalf("default headless viewport mismatch: %+v, %v", info, err)
	}

	// Cross-goroutine Post and RunSync drained synchronously on UI thread Frame().
	posted := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		ok := ah.Post(func() { posted = true })
		if !ok {
			t.Error("Post returned false on live App")
		}
	}()
	<-done
	hh.Frame()
	if !posted {
		t.Fatal("posted callback did not run during Frame()")
	}

	// Same-goroutine RunSync executes immediately without deadlock.
	syncRan := false
	if err := ah.RunSync(t.Context(), func() { syncRan = true }); err != nil || !syncRan {
		t.Fatalf("same-goroutine RunSync failed: ran=%v err=%v", syncRan, err)
	}

	// Cancelled RunSync returns context error.
	cctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := ah.RunSync(cctx, func() {}); err == nil {
		t.Fatal("cancelled RunSync must return error")
	}

	// Cross-goroutine RunSync completes when UI thread pumps Frame().
	rsErr := make(chan error, 1)
	rsRan := false
	go func() {
		rsErr <- ah.RunSync(t.Context(), func() { rsRan = true })
	}()
	time.Sleep(5 * time.Millisecond)
	hh.Frame()
	if err := <-rsErr; err != nil || !rsRan {
		t.Fatalf("cross-goroutine RunSync failed: ran=%v err=%v", rsRan, err)
	}

	// Resize updates viewport synchronously.
	hh.Resize(800, 600, 2)
	if info, err := hh.Inspect("root"); err != nil || info.ClipRect.Width != 800 || info.ClipRect.Height != 600 {
		t.Fatalf("Resize viewport = %+v, %v", info, err)
	}

	hh.Close()
	hh.Close() // idempotent
	if !ah.Alive() {
		t.Fatal("closing headless window with external App must not close the App")
	}
	detach()
	detach() // idempotent

	hook.mu.Lock()
	if hook.added != 1 || hook.removed != 1 || hook.closing != 0 {
		t.Fatalf("hook counts = added:%d removed:%d closing:%d, want 1/1/0", hook.added, hook.removed, hook.closing)
	}
	hook.mu.Unlock()

	// Owned App: closing headless marks app not alive.
	owned := corebridge.NewHeadless(corebridge.HeadlessConfig{
		Root:                 core.Div().ID("only"),
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	ownedAH := corebridge.AppBridge(owned.App())
	owned.Close()
	if ownedAH.Alive() {
		t.Fatal("closing owned headless must set App.Alive() == false")
	}
}

func TestDuplicateIDStrictAndDisambiguated(t *testing.T) {
	root := core.Column(
		core.Div().ID("dup"),
		core.Div().ID("dup"),
	).ID("root")

	strict := corebridge.NewHeadless(corebridge.HeadlessConfig{
		Root:                 root,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer strict.Close()

	errs := strict.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "duplicate") {
		t.Fatalf("strict Errors() = %v, want 1 duplicate error", errs)
	}
	if _, err := strict.Inspect("dup"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("strict Inspect(dup) err = %v, want ambiguous duplicate error", err)
	}

	allowed := corebridge.NewHeadless(corebridge.HeadlessConfig{
		Root:                 root,
		AllowDuplicateIDs:    true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer allowed.Close()

	if errs := allowed.Errors(); len(errs) != 0 {
		t.Fatalf("AllowDuplicateIDs Errors() = %v, want empty", errs)
	}
	i1, err := allowed.Inspect("dup")
	if err != nil {
		t.Fatalf("Inspect(dup): %v", err)
	}
	i2, err := allowed.Inspect("dup#2")
	if err != nil {
		t.Fatalf("Inspect(dup#2): %v", err)
	}
	if i1.NodeID == i2.NodeID {
		t.Fatal("disambiguated dup and dup#2 must have distinct NodeIDs")
	}
	r1, err := allowed.InspectPath(i1.Path)
	if err != nil || r1.NodeID != i1.NodeID {
		t.Fatalf("InspectPath round-trip 1 failed: %+v %v", r1, err)
	}
	r2, err := allowed.InspectPath(i2.Path)
	if err != nil || r2.NodeID != i2.NodeID {
		t.Fatalf("InspectPath round-trip 2 failed: %+v %v", r2, err)
	}
}
