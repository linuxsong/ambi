//go:build linux && !android && (amd64 || arm64)

package inputinject

import (
	"errors"
	"testing"
	"time"
	"unsafe"
)

func TestChooseXWindow(t *testing.T) {
	var attrs xWindowAttributes
	if unsafe.Sizeof(attrs) != 136 || unsafe.Offsetof(attrs.mapState) != 92 {
		t.Fatal("XWindowAttributes layout does not match Xlib LP64")
	}
	visible := xCandidate{1, 0, false, "app", isViewable}
	hidden := xCandidate{2, 0, false, "app", 0}
	other := xCandidate{3, 0, false, "app", isViewable}
	target := xCandidate{4, 42, true, "app", isViewable}
	foreign := xCandidate{5, 7, true, "app", isViewable}
	for _, tc := range []struct {
		name     string
		windows  []xCandidate
		title    string
		fallback bool
		want     uint64
		err      error
	}{
		{"only visible", []xCandidate{hidden, visible}, "", true, 1, nil},
		{"same title", []xCandidate{visible, other}, "app", true, 0, errAmbiguous},
		{"hidden parent", []xCandidate{{6, 42, true, "app", 1}}, "", true, 0, ErrNoWindow},
		{"prefer PID", []xCandidate{visible, other, foreign, target}, "app", true, 4, nil},
		{"foreign PID", []xCandidate{foreign}, "app", true, 0, ErrNoWindow},
		{"wrong title", []xCandidate{target}, "other", true, 0, ErrNoWindow},
		{"shared display", []xCandidate{visible}, "app", false, 0, ErrNoWindow},
		{"shared with PID", []xCandidate{visible, target}, "", false, 4, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := chooseXWindow(tc.windows, 42, tc.title, tc.fallback)
			if got != tc.want || err != tc.err {
				t.Fatalf("window = %d, %v; want %d, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestX11TitleFallback(t *testing.T) {
	for _, key := range []string{"WAYLAND_DISPLAY", "WAYLAND_SOCKET", "AMBI_X11_TESTS", "AMBI_LOAD_TESTS", "AMBI_WPE_GUI_STRICT", "XAUTHORITY"} {
		t.Setenv(key, "")
	}
	t.Setenv("DISPLAY", ":97")
	t.Setenv("AMBI_WINDOW_BACKEND", "x11")
	t.Setenv("AMBI_GUI_TESTS", "1")
	check := func(want bool, wantErr error) {
		t.Helper()
		if got, err := x11TitleFallback(); got != want || err != wantErr {
			t.Fatalf("title fallback = %t, %v; want %t, %v", got, err, want, wantErr)
		}
	}
	check(false, nil)
	t.Setenv("AMBI_LOAD_TESTS", "1")
	check(false, nil)
	t.Setenv("XAUTHORITY", "/tmp/xvfb-run.test/Xauthority")
	check(true, nil)
	t.Setenv("AMBI_LOAD_TESTS", "")
	t.Setenv("AMBI_WPE_GUI_STRICT", "1")
	check(true, nil)
	t.Setenv("AMBI_WPE_GUI_STRICT", "")
	t.Setenv("AMBI_X11_TESTS", "1")
	t.Setenv("AMBI_WINDOW_BACKEND", "auto")
	check(true, nil)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	check(false, nil)
	t.Setenv("AMBI_WINDOW_BACKEND", "wayland")
	check(false, ErrUnsupported)
	t.Setenv("AMBI_WINDOW_BACKEND", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("WAYLAND_SOCKET", "4")
	check(false, nil)
	t.Setenv("AMBI_WINDOW_BACKEND", "auto")
	t.Setenv("DISPLAY", "")
	check(false, ErrUnsupported)
}

func TestXErrorEventLayoutAndHandler(t *testing.T) {
	var ev xErrorEvent
	if unsafe.Sizeof(ev) != 40 || unsafe.Offsetof(ev.ErrorCode) != 32 {
		t.Fatalf("xErrorEvent size=%d ErrorCode offset=%d, want 40 and 32", unsafe.Sizeof(ev), unsafe.Offsetof(ev.ErrorCode))
	}
	x11ErrMu.Lock()
	prevLast, prevUnexp := x11LastErr, x11Unexpected
	x11LastErr, x11Unexpected = x11ErrorRecord{}, 0
	x11ErrMu.Unlock()
	t.Cleanup(func() {
		x11ErrMu.Lock()
		x11LastErr, x11Unexpected = prevLast, prevUnexp
		x11ErrMu.Unlock()
	})

	if got := handleX11ErrorEvent(0x11, nil); got != 0 {
		t.Fatalf("nil event returned %d, want 0", got)
	}
	if x11ErrSeq() != 0 {
		t.Fatalf("nil event bumped seq to %d", x11ErrSeq())
	}
	handleX11ErrorEvent(0x11, &xErrorEvent{ResourceID: 0x123, ErrorCode: badWindow})
	rec := x11LastError()
	if rec.seq != 1 || rec.dpy != 0x11 || rec.resID != 0x123 || rec.code != badWindow {
		t.Fatalf("badWindow rec = %+v", rec)
	}
	handleX11ErrorEvent(0x11, &xErrorEvent{Display: 0x22, ResourceID: 0x456, ErrorCode: 1})
	x11ErrMu.Lock()
	unexp := x11Unexpected
	x11ErrMu.Unlock()
	if x11LastError().dpy != 0x22 || unexp != 1 {
		t.Fatalf("unexpected err rec=%+v count=%d", x11LastError(), unexp)
	}
}

func TestXWindowPropertyAndCardinalValidation(t *testing.T) {
	prevGet, prevFree := xl.getProperty, xl.free
	t.Cleanup(func() {
		xl.getProperty, xl.free = prevGet, prevFree
	})
	var frees int
	xl.free = func(unsafe.Pointer) int32 {
		frees++
		return 1
	}
	raw := make([]byte, 16)
	raw[0] = 0x2a
	var curFormat int32
	var curN uint64
	xl.getProperty = func(_ uintptr, _, _ uint64, _, _ int64, _ int32, _ uint64, _ *uint64, actualFormat *int32, nitems, _ *uint64, data **byte) int32 {
		*actualFormat = curFormat
		*nitems = curN
		*data = &raw[0]
		return 0
	}
	x := &xWindow{dpy: 1}
	for _, tc := range []struct {
		format  int32
		n       uint64
		wantFmt int32
		wantLen int
		wantN   uint64
	}{
		{8, 3, 8, 3, 3},
		{16, 2, 16, 4, 2},
		{32, 1, 32, 8, 1},
		{24, 1, 0, 0, 0},
		{32, 0, 32, 0, 0},
	} {
		curFormat, curN = tc.format, tc.n
		before := frees
		gotFmt, gotBytes, gotN := x.property(1, 10)
		if frees != before+1 {
			t.Fatalf("format=%d n=%d: free calls=%d, want %d", tc.format, tc.n, frees-before, 1)
		}
		if gotFmt != tc.wantFmt || len(gotBytes) != tc.wantLen || gotN != tc.wantN {
			t.Fatalf("format=%d n=%d: got fmt=%d len=%d n=%d, want fmt=%d len=%d n=%d", tc.format, tc.n, gotFmt, len(gotBytes), gotN, tc.wantFmt, tc.wantLen, tc.wantN)
		}
	}
	curFormat, curN = 32, 1
	if v, ok := x.cardinal(1, 10); !ok || v != 0x2a {
		t.Fatalf("cardinal valid = %d, %t; want 42, true", v, ok)
	}
	curFormat, curN = 8, 1
	if _, ok := x.cardinal(1, 10); ok {
		t.Fatal("cardinal accepted format 8")
	}
	if err := x.button(0, 0, ButtonMiddle+1, true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("button out of range err = %v, want ErrUnsupported", err)
	}
}

func TestWaitXWindowFocus(t *testing.T) {
	const dpy, win, other = uintptr(1), uint64(100), uint64(200)
	runCase := func(
		focusSeq []uint64,
		errs map[int]x11ErrorRecord,
		initErr x11ErrorRecord,
		timeout time.Duration,
	) (error, int, int) {
		now := time.Unix(0, 0)
		curErr := initErr
		focusIdx, raises, sleeps := 0, 0, 0
		err := waitXWindowFocus(
			dpy, win,
			func() uint64 {
				v := focusSeq[min(focusIdx, len(focusSeq)-1)]
				focusIdx++
				return v
			},
			func() {
				raises++
				if rec, ok := errs[raises]; ok {
					curErr = rec
				}
			},
			func() uint64 { return curErr.seq },
			func() x11ErrorRecord { return curErr },
			func() time.Time { return now },
			func(d time.Duration) {
				sleeps++
				now = now.Add(d)
			},
			timeout,
		)
		return err, raises, sleeps
	}

	// Already focused: no raise, no sleep.
	if err, raises, sleeps := runCase([]uint64{win}, nil, x11ErrorRecord{}, time.Second); err != nil || raises != 0 || sleeps != 0 {
		t.Fatalf("already focused: err=%v raises=%d sleeps=%d", err, raises, sleeps)
	}
	// Synchronous focus after raise: no sleep.
	if err, raises, sleeps := runCase([]uint64{other, win}, nil, x11ErrorRecord{}, time.Second); err != nil || raises != 1 || sleeps != 0 {
		t.Fatalf("sync focus: err=%v raises=%d sleeps=%d", err, raises, sleeps)
	}
	// Retry succeeds while ignoring stale BadWindow, foreign BadWindow, and BadMatch.
	stale := x11ErrorRecord{seq: 1, dpy: dpy, resID: win, code: badWindow}
	errs := map[int]x11ErrorRecord{
		1: {seq: 2, dpy: dpy, resID: other, code: badWindow},
		2: {seq: 3, dpy: dpy, resID: win, code: badMatch},
	}
	if err, raises, sleeps := runCase([]uint64{other, other, other, other, other, win}, errs, stale, time.Second); err != nil || raises != 3 || sleeps != 2 {
		t.Fatalf("retry focus: err=%v raises=%d sleeps=%d", err, raises, sleeps)
	}
	// Fresh BadWindow on target aborts immediately with ErrNoWindow.
	targetErr := map[int]x11ErrorRecord{
		1: {seq: 2, dpy: dpy, resID: win, code: badWindow},
	}
	if err, raises, sleeps := runCase([]uint64{other}, targetErr, stale, time.Second); !errors.Is(err, ErrNoWindow) || raises != 1 || sleeps != 0 {
		t.Fatalf("target badWindow: err=%v raises=%d sleeps=%d", err, raises, sleeps)
	}
	// Timeout returns ErrNotFrontmost.
	if err, _, _ := runCase([]uint64{other}, nil, x11ErrorRecord{}, 40*time.Millisecond); !errors.Is(err, ErrNotFrontmost) {
		t.Fatalf("timeout err=%v, want ErrNotFrontmost", err)
	}
}
