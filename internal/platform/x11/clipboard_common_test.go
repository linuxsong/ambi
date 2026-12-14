package x11

import (
	"bytes"
	"errors"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11CustomTargetFiltering(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{name: "application/x-ambi-node", want: true},
		{name: "com.example.card", want: true},
		{name: "MY_APP_NODE", want: true},
		{name: "TARGETS", want: false},
		{name: "TIMESTAMP", want: false},
		{name: "MULTIPLE", want: false},
		{name: "SAVE_TARGETS", want: false},
		{name: "UTF8_STRING", want: false},
		{name: "text/html", want: false},
		{name: "text/html;charset=utf-8", want: false},
		{name: "text/uri-list", want: false},
		{name: "x-special/gnome-copied-files", want: false},
		{name: "image/png", want: false},
		{name: "x-kde-passwordManagerHint", want: false},
		{name: "XdndSelection", want: false},
		{name: "xdndCustomLower", want: false},
		{name: "_NET_WM_NAME", want: false},
		{name: "_net_wm_name", want: false},
		{name: "wm_protocols", want: false},
		{name: "bad key", want: false},
	}
	for _, tc := range cases {
		if got := isX11CustomTargetName(tc.name); got != tc.want {
			t.Errorf("isX11CustomTargetName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestX11IncrAccumulatorLimits(t *testing.T) {
	// Exact 16 MiB across multiple chunks succeeds.
	acc := incrAccumulator{maxBytes: platform.MaxDataPackageBytes}
	chunk := bytes.Repeat([]byte{'a'}, 1<<20)
	for range 16 {
		if err := acc.push(chunk); err != nil {
			t.Fatalf("unexpected error at cap: %v", err)
		}
	}
	if len(acc.buf) != platform.MaxDataPackageBytes || acc.total != platform.MaxDataPackageBytes {
		t.Fatalf("exact cap len=%d total=%d, want %d", len(acc.buf), acc.total, platform.MaxDataPackageBytes)
	}

	// Single trailing byte (+1 over 16 MiB) aborts immediately and drops buffered chunks.
	if err := acc.push([]byte{'b'}); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("cap+1 push err = %v, want ErrDataTooLarge", err)
	}
	if acc.buf != nil {
		t.Fatalf("expected buffer cleared on ErrDataTooLarge")
	}

	// Zero remaining budget (maxBytes == 0) must reject non-empty chunks.
	zeroAcc := incrAccumulator{maxBytes: 0}
	if err := zeroAcc.push([]byte{'x'}); !errors.Is(err, platform.ErrDataTooLarge) {
		t.Fatalf("maxBytes=0 non-empty chunk err = %v, want ErrDataTooLarge", err)
	}
}
