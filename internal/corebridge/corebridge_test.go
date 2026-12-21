package corebridge

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"image"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type dummyApp struct {
	name string
}

type dummyAppHandle struct {
	app        *dummyApp
	extensions map[string]any
	hook       AgentHook
}

func (h *dummyAppHandle) Post(fn func()) bool {
	if fn == nil {
		return false
	}
	fn()
	return true
}

func (h *dummyAppHandle) RunSync(ctx context.Context, fn func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn != nil {
		fn()
	}
	return nil
}

func (h *dummyAppHandle) Alive() bool { return h.app != nil }

func (h *dummyAppHandle) PlatformApp() any { return h.app }

func (h *dummyAppHandle) RegisterDesktopExtension(key string, ext any) error {
	if h.extensions == nil {
		h.extensions = map[string]any{}
	}
	h.extensions[key] = ext
	return nil
}

func (h *dummyAppHandle) DesktopExtension(key string) (any, bool) {
	ext, ok := h.extensions[key]
	return ext, ok
}

func (h *dummyAppHandle) AttachAgentHook(hook AgentHook) (detach func(), err error) {
	h.hook = hook
	return func() { h.hook = nil }, nil
}

type dummyHeadless struct {
	cfg    HeadlessConfig
	closed bool
}

func (h *dummyHeadless) Close()                                  { h.closed = true }
func (h *dummyHeadless) App() any                                { return h.cfg.App }
func (h *dummyHeadless) Window() any                             { return h.cfg.Root }
func (h *dummyHeadless) Run(fn func(app any))                    { fn(h.cfg.App) }
func (h *dummyHeadless) Frame()                                  {}
func (h *dummyHeadless) Resize(float32, float32, float32)        {}
func (h *dummyHeadless) Errors() []error                         { return nil }
func (h *dummyHeadless) EnableManualClock()                      { h.cfg.ManualClock = true }
func (h *dummyHeadless) Inspect(string) (InspectInfo, error)     { return InspectInfo{}, nil }
func (h *dummyHeadless) InspectPath(string) (InspectInfo, error) { return InspectInfo{}, nil }
func (h *dummyHeadless) Counters() FrameCounters                 { return FrameCounters{} }
func (h *dummyHeadless) VerifyIncremental() error                { return nil }

func dummyExtractor() Extractor {
	return Extractor{
		AppBridge: func(app any) AppHandle {
			a, ok := app.(*dummyApp)
			if !ok {
				return nil
			}
			return &dummyAppHandle{app: a}
		},
		NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
			return &dummyHeadless{cfg: cfg}
		},
	}
}

func assertPanicsWith(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("expected panic %q, got none", want)
		}
		got, ok := r.(string)
		if !ok || got != want {
			t.Fatalf("expected panic %q, got %T (%v)", want, r, r)
		}
	}()
	fn()
}

func TestUnregisteredPanics(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	app := &dummyApp{name: "unregistered"}
	assertPanicsWith(t, "corebridge: core runtime not registered", func() {
		_ = AppBridge(app)
	})
	assertPanicsWith(t, "corebridge: core runtime not registered", func() {
		_ = NewHeadless(HeadlessConfig{Width: 640, Height: 480})
	})
}

func TestNilAndTypedNilReturnNil(t *testing.T) {
	var (
		nilPtr   *dummyApp
		nilSlice []int
		nilMap   map[string]int
		nilFunc  func()
		nilChan  chan int
		nilIface AgentHook
	)
	cases := []struct {
		name string
		val  any
	}{
		{name: "untyped_nil", val: nil},
		{name: "typed_nil_pointer", val: nilPtr},
		{name: "typed_nil_interface", val: nilIface},
		{name: "typed_nil_slice", val: nilSlice},
		{name: "typed_nil_map", val: nilMap},
		{name: "typed_nil_func", val: nilFunc},
		{name: "typed_nil_chan", val: nilChan},
	}

	t.Run("before_register", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := AppBridge(tc.val); got != nil {
					t.Fatalf("AppBridge(%s) = %v, want nil", tc.name, got)
				}
			})
		}
	})

	t.Run("after_register", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		called := false
		Register(Extractor{
			AppBridge: func(app any) AppHandle {
				called = true
				return nil
			},
			NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
				return &dummyHeadless{cfg: cfg}
			},
		})
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := AppBridge(tc.val); got != nil {
					t.Fatalf("AppBridge(%s) = %v, want nil", tc.name, got)
				}
			})
		}
		if called {
			t.Fatal("extractor AppBridge must not be invoked for nil or typed-nil inputs")
		}
	})
}

func TestRegisterValidationAndDuplicatePanic(t *testing.T) {
	t.Run("missing_app_bridge", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{
				NewHeadless: func(cfg HeadlessConfig) HeadlessHandle {
					return &dummyHeadless{cfg: cfg}
				},
			})
		})
	})

	t.Run("missing_new_headless", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		assertPanicsWith(t, "corebridge: incomplete extractor registration", func() {
			Register(Extractor{
				AppBridge: func(app any) AppHandle { return nil },
			})
		})
	})

	t.Run("duplicate_register_panics", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)
		ext := dummyExtractor()
		Register(ext)
		assertPanicsWith(t, "corebridge: extractor already registered", func() {
			Register(ext)
		})
	})

	t.Run("concurrent_register_exactly_one_wins", func(t *testing.T) {
		resetForTest()
		t.Cleanup(resetForTest)

		const workers = 32
		start := make(chan struct{})
		var (
			wg         sync.WaitGroup
			succeeded  atomic.Int32
			panicked   atomic.Int32
			wrongPanic atomic.Int32
		)

		ext := dummyExtractor()
		for range workers {
			wg.Go(func() {
				<-start
				defer func() {
					if r := recover(); r != nil {
						if msg, ok := r.(string); ok && msg == "corebridge: extractor already registered" {
							panicked.Add(1)
						} else {
							wrongPanic.Add(1)
						}
					}
				}()
				Register(ext)
				succeeded.Add(1)
			})
		}

		close(start)
		wg.Wait()

		if got := succeeded.Load(); got != 1 {
			t.Fatalf("succeeded = %d, want 1", got)
		}
		if got := panicked.Load(); got != workers-1 {
			t.Fatalf("panicked = %d, want %d", got, workers-1)
		}
		if got := wrongPanic.Load(); got != 0 {
			t.Fatalf("wrongPanic = %d, want 0", got)
		}
	})
}

func TestMultiInstanceIsolationAndTypeMismatch(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)
	Register(dummyExtractor())

	// Non-nil value of an unrelated type returns nil without panicking.
	if got := AppBridge("not-an-app"); got != nil {
		t.Fatalf("AppBridge(string) = %v, want nil", got)
	}
	if got := AppBridge(42); got != nil {
		t.Fatalf("AppBridge(int) = %v, want nil", got)
	}

	const instances = 16
	t.Run("parallel_instances", func(t *testing.T) {
		for i := range instances {
			t.Run("instance_"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				name := "app-" + strconv.Itoa(i)
				app := &dummyApp{name: name}
				ah := AppBridge(app)
				if ah == nil {
					t.Fatalf("AppBridge(%s) = nil", name)
				}
				if got, ok := ah.PlatformApp().(*dummyApp); !ok || got != app {
					t.Fatalf("PlatformApp() = %v, want %p", got, app)
				}
				if err := ah.RegisterDesktopExtension("tray", name); err != nil {
					t.Fatalf("RegisterDesktopExtension failed: %v", err)
				}
				if ext, ok := ah.DesktopExtension("tray"); !ok || ext != name {
					t.Fatalf("DesktopExtension = (%v, %v), want (%q, true)", ext, ok, name)
				}
				hh := NewHeadless(HeadlessConfig{
					App:    app,
					Root:   name,
					Width:  800,
					Height: 600,
					Scale:  2,
				})
				if hh == nil {
					t.Fatal("NewHeadless returned nil")
				}
				if got, ok := hh.App().(*dummyApp); !ok || got != app {
					t.Fatalf("headless.App() = %v, want %p", got, app)
				}
				if got, ok := hh.Window().(string); !ok || got != name {
					t.Fatalf("headless.Window() = %v, want %q", got, name)
				}
				hh.Close()
			})
		}
	})
}

func TestErrDidNotSettleAndOptionalInterfaces(t *testing.T) {
	t.Parallel()
	wrapped := errors.Join(errors.New("frame limit"), ErrDidNotSettle)
	if !errors.Is(wrapped, ErrDidNotSettle) {
		t.Fatalf("errors.Is(%v, ErrDidNotSettle) = false", wrapped)
	}

	// Compile-time check that DTOs and optional interfaces remain self-contained
	// pure-value contracts using only Go standard library types.
	var _ = (HeadlessInput)(nil)
	var _ = (HeadlessMotion)(nil)
	var _ = (HeadlessSemantics)(nil)
	var _ = (HeadlessAsync)(nil)
	var _ = (HeadlessWindowing)(nil)
	var _ = func(w HeadlessWindowing) (*image.RGBA, error) { return w.Screenshot() }
	var _ = PointerEvent{Timestamp: time.Millisecond}
	var _ = AXNodeSnapshot{
		ID:       "root",
		Role:     "window",
		Bounds:   Rect{Width: 640, Height: 480},
		Children: []AXNodeSnapshot{{ID: "btn", Role: "button"}},
	}
	var _ = InspectInfo{
		NodeID: 1,
		Text:   &InspectText{Redacted: true},
		Scroll: &InspectScroll{CanScrollY: true},
	}
}

func TestStdlibOnlyImports(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	parsed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", name, err)
		}
		parsed++
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, name, err)
			}
			if strings.Contains(path, ".") {
				t.Fatalf("non-stdlib import %q in %s violates stdlib-only contract", path, name)
			}
		}
	}
	if parsed == 0 {
		t.Fatal("expected at least one production Go file")
	}
}
