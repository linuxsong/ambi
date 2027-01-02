//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"os"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type colorMockCall struct {
	kind  string // "marshal", "destroy"
	proxy uintptr
	op    uint32
	iface string
	flags uint32
	args  []uintptr
}

type colorMockPlatform struct {
	p         *Platform
	calls     []colorMockCall
	nextProxy uintptr
	failIface string
}

func newColorMockPlatform() *colorMockPlatform {
	m := &colorMockPlatform{
		nextProxy: 1000,
		p: &Platform{
			registry: 10,
			globals:  make(map[uint32]string),
			outputs:  make(map[uintptr]*output),
			windows:  make(map[uintptr]*window),
			proxies:  make(map[uintptr]struct{}),
			tokens:   make(map[uintptr]uintptr),
			wake:     [2]int{-1, -1},
		},
	}
	m.p.client = &client{
		version: func(uintptr) uint32 { return 3 },
		addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 {
			return 0
		},
		destroyProxy: func(proxy uintptr) {
			m.calls = append(m.calls, colorMockCall{kind: "destroy", proxy: proxy})
		},
		marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, flags uint32, args *uintptr) uintptr {
			name := ""
			if iface != nil && iface.name != nil {
				name = unix.BytePtrToString(iface.name)
			}
			var captured []uintptr
			if args != nil && name != "" {
				n := 1
				if name == "wp_color_management_output_v1" {
					n = 2
				}
				captured = append([]uintptr(nil), unsafe.Slice(args, n)...)
			}
			m.calls = append(m.calls, colorMockCall{
				kind:  "marshal",
				proxy: proxy,
				op:    op,
				iface: name,
				flags: flags,
				args:  captured,
			})
			if name == "" {
				return 0
			}
			if m.failIface == name {
				return 0
			}
			m.nextProxy++
			return m.nextProxy
		},
	}
	return m
}

func (m *colorMockPlatform) addCommittedOutput(globalID uint32, name string) (uintptr, *output) {
	m.p.handleRegistryGlobal(globalID, "wl_output", 4)
	for proxy, o := range m.p.outputs {
		if o.id == globalID {
			o.entry.applyName(name)
			o.entry.applyMode(1, 2560, 1440, 120000)
			o.entry.commitWL()
			m.p.displayDirty = false
			return proxy, o
		}
	}
	panic("wl_output not created")
}

func primariesArgs(p wlColorPrimaries) []uintptr {
	return []uintptr{
		uintptr(int64(p.rx)), uintptr(int64(p.ry)),
		uintptr(int64(p.gx)), uintptr(int64(p.gy)),
		uintptr(int64(p.bx)), uintptr(int64(p.by)),
		312700, 329000,
	}
}

func TestWaylandColorManagementOutOfOrderAndProtocolOwnership(t *testing.T) {
	t.Run("output_before_manager_v1_ready", func(t *testing.T) {
		m := newColorMockPlatform()
		outProxy, o := m.addCommittedOutput(10, "DP-1")
		if o.color.outputProxy != 0 || m.p.hasPendingColorQueries() {
			t.Fatalf("color query started before color manager arrived: %+v", o.color)
		}

		m.p.handleRegistryGlobal(20, "wp_color_manager_v1", 1)
		if m.p.colorManager == 0 || o.color.outputProxy == 0 || o.color.descProxy == 0 || !m.p.hasPendingColorQueries() {
			t.Fatalf("color manager did not bind existing output: mgr=%d color=%+v", m.p.colorManager, o.color)
		}

		// Protocol ownership invariant: never call get_surface (op 2) or get_surface_feedback (op 3).
		for _, c := range m.calls {
			if c.proxy == m.p.colorManager && (c.op == 2 || c.op == 3) {
				t.Fatalf("forbidden wp_color_manager_v1 request opcode %d called", c.op)
			}
		}

		desc := o.color.descProxy
		qGen := o.color.queryGen
		// v1 ready (op 1).
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, qGen, desc, 1, []uintptr{77})
		if o.color.descProxy != 0 || o.color.infoProxy == 0 {
			t.Fatalf("ready(v1) did not advance to infoProxy: %+v", o.color)
		}
		info := o.color.infoProxy
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 7, primariesArgs(scalePrimaries(ciePrimariesDisplayP3)))
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 6, []uintptr{2000, 500, 200})
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 8, []uintptr{50, 600})
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 0, nil)

		if o.color.infoProxy != 0 || m.p.hasPendingColorQueries() || !m.p.displayDirty {
			t.Fatalf("info done did not settle: color=%+v dirty=%v", o.color, m.p.displayDirty)
		}
		// infoProxy has no client request: must call destroyProxy, never release marshal.
		var destroyedInfo, releasedInfo bool
		for _, c := range m.calls {
			if c.proxy == info && c.kind == "destroy" {
				destroyedInfo = true
			}
			if c.proxy == info && c.kind == "marshal" && c.flags == 1 {
				releasedInfo = true
			}
		}
		if !destroyedInfo || releasedInfo {
			t.Fatalf("wp_image_description_info_v1 teardown violated: destroyed=%v released=%v", destroyedInfo, releasedInfo)
		}

		ds := m.p.Displays()
		if len(ds) != 1 || ds[0].ColorGamut != platform.ColorGamutDisplayP3 || !ds[0].HDR || ds[0].HDRHeadroom != 3.0 || ds[0].SDRWhiteNits != 200 {
			t.Fatalf("Displays() = %+v, want DisplayP3 HDR headroom=3 sdr=200", ds)
		}
	})

	t.Run("manager_before_output_v2_ready2_and_rebind", func(t *testing.T) {
		m := newColorMockPlatform()
		m.p.handleRegistryGlobal(20, "wp_color_manager_v1", 3)
		// Re-advertising color manager cleans previous manager cleanly.
		m.p.handleRegistryGlobal(21, "wp_color_manager_v1", 3)
		if m.p.colorManagerID != 21 {
			t.Fatalf("colorManagerID = %d, want 21", m.p.colorManagerID)
		}
		outProxy, o := m.addCommittedOutput(11, "HDMI-A-1")
		if o.color.outputProxy == 0 || o.color.descProxy == 0 {
			t.Fatalf("output added after manager did not start query: %+v", o.color)
		}
		desc := o.color.descProxy
		qGen := o.color.queryGen
		// v2/v3 ready2 (op 2).
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, qGen, desc, 2, []uintptr{0, 88})
		info := o.color.infoProxy
		if info == 0 {
			t.Fatal("ready2 did not create infoProxy")
		}
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 2, primariesArgs(scalePrimaries(ciePrimariesRec2020)))
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 3, []uintptr{uintptr(wpPrimariesBT2020)})
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 6, []uintptr{50, 10000, 203})
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, qGen, info, 0, nil)

		ds := m.p.Displays()
		if len(ds) != 1 || ds[0].ColorGamut != platform.ColorGamutRec2020 || !ds[0].HDR || ds[0].SDRWhiteNits != 203 {
			t.Fatalf("Displays() after ready2 = %+v", ds)
		}
	})
}

func TestWaylandColorManagementGenerationFailedAndICCFDLeakGuard(t *testing.T) {
	t.Run("stale_query_gen_and_failed_fallback_to_srgb", func(t *testing.T) {
		m := newColorMockPlatform()
		m.p.handleRegistryGlobal(20, "wp_color_manager_v1", 3)
		outProxy, o := m.addCommittedOutput(10, "DP-2")

		// Complete query 1 as Display P3 HDR.
		q1 := o.color.queryGen
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, q1, o.color.descProxy, 2, []uintptr{0, 1})
		info1 := o.color.infoProxy
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 7, primariesArgs(scalePrimaries(ciePrimariesDisplayP3)))
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 6, []uintptr{100, 600, 200})
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 0, nil)
		m.p.displayDirty = false

		// Trigger image_description_changed (op 0) through the registered listener -> starts query 2.
		if raw, ok := listeners.Load(m.p.tokens[o.color.outputProxy]); ok {
			raw.(listener)(0, nil)
		} else {
			t.Fatal("missing registered listener on wp_color_management_output_v1")
		}
		q2 := o.color.queryGen
		desc2 := o.color.descProxy
		if q2 <= q1 || desc2 == 0 {
			t.Fatalf("image_description_changed did not bump queryGen: q1=%d q2=%d desc=%d", q1, q2, desc2)
		}
		// Trigger another change while query 2 is still in flight -> starts query 3 and cancels query 2.
		m.p.handleColorOutputEvent(outProxy, o, o.entry.gen, 0)
		q3 := o.color.queryGen
		desc3 := o.color.descProxy
		// Replay stale query 2 ready event -> must be ignored.
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, q2, desc2, 2, []uintptr{0, 2})
		if o.color.descProxy != desc3 || o.color.infoProxy != 0 {
			t.Fatalf("stale query 2 mutated active query 3: %+v", o.color)
		}
		// Query 3 fails (op 0) -> releases desc3 and falls back to sRGB default.
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, q3, desc3, 0, []uintptr{1, 0})
		if o.color.descProxy != 0 || !m.p.displayDirty {
			t.Fatalf("failed event did not release/fallback: color=%+v dirty=%v", o.color, m.p.displayDirty)
		}
		ds := m.p.Displays()
		if len(ds) != 1 || ds[0].ColorGamut != platform.ColorGamutSRGB || ds[0].HDR || ds[0].HDRHeadroom != 1.0 || ds[0].SDRWhiteNits != 0 {
			t.Fatalf("Displays() after failed = %+v, want sRGB default", ds)
		}

		// get_information allocation failure releases desc and falls back cleanly.
		m.p.handleColorOutputEvent(outProxy, o, o.entry.gen, 0)
		m.failIface = "wp_image_description_info_v1"
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, o.color.queryGen, o.color.descProxy, 1, []uintptr{9})
		m.failIface = ""
		if o.color.descProxy != 0 || o.color.infoProxy != 0 {
			t.Fatalf("failed get_information leaked proxy state: %+v", o.color)
		}
	})

	t.Run("icc_file_fd_always_closed_active_and_stale", func(t *testing.T) {
		assertFDClosed := func(t *testing.T, fd int, label string) {
			t.Helper()
			if _, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != unix.EBADF {
				_ = unix.Close(fd)
				t.Fatalf("%s: fd %d still open (fcntl err=%v), want EBADF", label, fd, err)
			}
		}

		m := newColorMockPlatform()
		m.p.handleRegistryGlobal(20, "wp_color_manager_v1", 3)
		outProxy, o := m.addCommittedOutput(10, "eDP-1")
		q1 := o.color.queryGen
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, q1, o.color.descProxy, 2, []uintptr{0, 1})
		info1 := o.color.infoProxy

		// 1. Active query receives icc_file -> fd closed immediately, ICC-only falls back to sRGB.
		var p1 [2]int
		if err := unix.Pipe2(p1[:], unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		defer unix.Close(p1[1])
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 1, []uintptr{uintptr(p1[0]), 256})
		assertFDClosed(t, p1[0], "active icc_file")
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 0, nil)
		if ds := m.p.Displays(); len(ds) != 1 || ds[0].ColorGamut != platform.ColorGamutSRGB {
			t.Fatalf("ICC-only gamut = %+v, want sRGB", ds)
		}

		// 2. Stale queryGen receives icc_file -> fd STILL closed immediately.
		var p2 [2]int
		if err := unix.Pipe2(p2[:], unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		defer unix.Close(p2[1])
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 1, []uintptr{uintptr(p2[0]), 128})
		assertFDClosed(t, p2[0], "stale icc_file")

		// 3. Removed output receives icc_file -> fd STILL closed immediately.
		m.p.removeOutputGlobal(10)
		var p3 [2]int
		if err := unix.Pipe2(p3[:], unix.O_CLOEXEC); err != nil {
			t.Fatal(err)
		}
		defer unix.Close(p3[1])
		m.p.handleImageDescriptionInfoEvent(outProxy, o, o.entry.gen, q1, info1, 1, []uintptr{uintptr(p3[0]), 64})
		assertFDClosed(t, p3[0], "removed-output icc_file")
	})

	t.Run("symmetric_cleanup_output_manager_and_release_native", func(t *testing.T) {
		// 1. removeOutputGlobal destroys in-flight infoProxy and releases outputProxy.
		m := newColorMockPlatform()
		m.p.handleRegistryGlobal(20, "wp_color_manager_v1", 3)
		outProxy, o := m.addCommittedOutput(10, "DP-3")
		co := o.color.outputProxy
		m.p.handleImageDescriptionEvent(outProxy, o, o.entry.gen, o.color.queryGen, o.color.descProxy, 2, []uintptr{0, 1})
		info := o.color.infoProxy
		m.calls = nil
		m.p.removeOutputGlobal(10)
		if m.p.hasPendingColorQueries() || o.color.outputProxy != 0 || o.color.infoProxy != 0 {
			t.Fatalf("removeOutputGlobal left color proxies: %+v", o.color)
		}
		var sawDestroyInfo, sawReleaseCO bool
		for _, c := range m.calls {
			if c.kind == "destroy" && c.proxy == info {
				sawDestroyInfo = true
			}
			if c.kind == "marshal" && c.flags == 1 && c.proxy == co && c.op == 0 {
				sawReleaseCO = true
			}
		}
		if !sawDestroyInfo || !sawReleaseCO {
			t.Fatalf("removeOutputGlobal cleanup calls missing: destroyInfo=%v releaseCO=%v", sawDestroyInfo, sawReleaseCO)
		}

		// 2. handleRegistryRemove("wp_color_manager_v1") resets output color to sRGB and releases manager.
		outProxy2, o2 := m.addCommittedOutput(12, "DP-4")
		m.p.handleImageDescriptionEvent(outProxy2, o2, o2.entry.gen, o2.color.queryGen, o2.color.descProxy, 2, []uintptr{0, 2})
		m.p.handleImageDescriptionInfoEvent(outProxy2, o2, o2.entry.gen, o2.color.queryGen, o2.color.infoProxy, 7, primariesArgs(scalePrimaries(ciePrimariesDisplayP3)))
		m.p.handleImageDescriptionInfoEvent(outProxy2, o2, o2.entry.gen, o2.color.queryGen, o2.color.infoProxy, 0, nil)
		m.p.displayDirty = false
		mgr := m.p.colorManager
		m.calls = nil
		m.p.handleRegistryRemove(20)
		if m.p.colorManager != 0 || m.p.colorManagerID != 0 || o2.color.outputProxy != 0 || !m.p.displayDirty {
			t.Fatalf("manager removal incomplete: mgr=%d id=%d color=%+v dirty=%v", m.p.colorManager, m.p.colorManagerID, o2.color, m.p.displayDirty)
		}
		if ds := m.p.Displays(); len(ds) != 1 || ds[0].ColorGamut != platform.ColorGamutSRGB {
			t.Fatalf("Displays() after manager removal = %+v, want sRGB", ds)
		}
		if !slices.ContainsFunc(m.calls, func(c colorMockCall) bool {
			return c.kind == "marshal" && c.flags == 1 && c.proxy == mgr && c.op == 0
		}) {
			t.Fatal("manager removal did not release wp_color_manager_v1")
		}

		// 3. releaseNativeResources symmetrically cleans color manager + pending output queries.
		m.p.handleRegistryGlobal(25, "wp_color_manager_v1", 3)
		if !m.p.hasPendingColorQueries() {
			t.Fatal("expected pending query before releaseNativeResources")
		}
		m.p.releaseColorManagementResources()
		if m.p.colorManager != 0 || m.p.hasPendingColorQueries() {
			t.Fatalf("releaseColorManagementResources left state: mgr=%d pending=%v", m.p.colorManager, m.p.hasPendingColorQueries())
		}

		// 4. Defensive guards: mismatched manager ID, unknown op, and proxy creation failures.
		m.p.removeColorManagerGlobal(999)
		m.p.handleColorOutputEvent(outProxy2, o2, o2.entry.gen, 99)
		m.p.cancelOutputColorQuery(nil)
		m.p.cleanupOutputColor(nil)
		m.p.startOutputColorQuery(outProxy2, o2)

		m.failIface = "wp_color_manager_v1"
		m.p.bindColorManagerGlobal(30, 3)
		if m.p.colorManager != 0 {
			t.Fatal("expected colorManager=0 when bind fails")
		}
		m.failIface = "wp_color_management_output_v1"
		m.p.bindColorManagerGlobal(31, 3)
		if o2.color.outputProxy != 0 {
			t.Fatal("expected outputProxy=0 when get_output fails")
		}
		m.failIface = "wp_image_description_v1"
		m.p.bindColorOutput(outProxy2, o2)
		if o2.color.outputProxy == 0 || o2.color.descProxy != 0 {
			t.Fatalf("expected outputProxy!=0 and descProxy=0 when get_image_description fails: %+v", o2.color)
		}
		m.failIface = ""
		m.p.releaseColorManagementResources()
	})
}

// TestWaylandColorManagementRealWeston verifies real wp_color_management_output_v1
// queries against a compositor advertising wp_color_manager_v1 (such as Weston 16
// with --renderer=gl and [core] color-management=true).
func TestWaylandColorManagementRealWeston(t *testing.T) {
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		if os.Getenv("AMBI_REQUIRE_WAYLAND_COLOR") == "1" {
			t.Fatal("WAYLAND_DISPLAY not set with AMBI_REQUIRE_WAYLAND_COLOR=1")
		}
		t.Skip("WAYLAND_DISPLAY not set")
	}
	p, err := newConnection()
	if err != nil {
		t.Fatalf("newConnection failed: %v", err)
	}
	defer p.shutdown()

	if p.colorManager == 0 {
		if os.Getenv("AMBI_REQUIRE_WAYLAND_COLOR") == "1" {
			t.Fatal("compositor did not advertise wp_color_manager_v1 with AMBI_REQUIRE_WAYLAND_COLOR=1")
		}
		t.Skip("compositor does not advertise wp_color_manager_v1")
	}
	if p.hasPendingColorQueries() {
		t.Fatal("newConnection returned with pending wp_color_management_v1 queries")
	}
	ds := p.Displays()
	if len(ds) == 0 {
		t.Fatal("Displays() returned empty slice on active Wayland compositor")
	}
	t.Logf("Wayland real color management displays: %+v", ds)

	if wantGamut := strings.TrimSpace(os.Getenv("AMBI_EXPECT_WAYLAND_GAMUT")); wantGamut != "" {
		if ds[0].ColorGamut.String() != wantGamut {
			t.Fatalf("display[0].ColorGamut = %q, want %q (display=%+v)", ds[0].ColorGamut.String(), wantGamut, ds[0])
		}
	}
	switch os.Getenv("AMBI_EXPECT_WAYLAND_HDR") {
	case "1":
		if !ds[0].HDR || ds[0].HDRHeadroom <= 1.0 || ds[0].SDRWhiteNits <= 0 {
			t.Fatalf("expected HDR output, got %+v", ds[0])
		}
	case "0":
		if ds[0].HDR || ds[0].HDRHeadroom != 1.0 {
			t.Fatalf("expected SDR output, got %+v", ds[0])
		}
	}
}
