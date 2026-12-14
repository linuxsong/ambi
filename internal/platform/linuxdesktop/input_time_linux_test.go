//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/linuxsong/ambi/internal/testexcl"
)

func TestMonotonicEventTime(t *testing.T) {
	testexcl.Exclusive(t)
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		t.Fatal(err)
	}
	ms := uint32(ts.Sec*1000 + ts.Nsec/1e6)
	before := time.Now()
	got := MonotonicEventTime(ms - 20)
	if got.IsZero() {
		t.Fatal("a 20 ms old timestamp was rejected")
	}
	if age := before.Sub(got); age < 17*time.Millisecond || age > 200*time.Millisecond {
		t.Fatalf("age = %v, want about 20ms", age)
	}
	if !MonotonicEventTime(ms - 61_000).IsZero() {
		t.Fatal("a 61 s old timestamp was accepted")
	}
}
