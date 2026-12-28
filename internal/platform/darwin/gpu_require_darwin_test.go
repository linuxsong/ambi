//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

func skipOrRequireGPU(tb testing.TB, err error) {
	tb.Helper()
	if os.Getenv("AMBI_REQUIRE_GPU") == "1" {
		tb.Fatalf("AMBI_REQUIRE_GPU=1, but gpu unavailable: %v", err)
	}
	tb.Skipf("gpu unavailable: %v", err)
}

type fakeTBStop struct{}

type fakeTB struct {
	testing.TB
	skipped bool
	fataled bool
	msg     string
}

func (f *fakeTB) Helper() {}
func (f *fakeTB) Fatal(args ...any) {
	f.fataled = true
	f.msg = fmt.Sprint(args...)
	panic(fakeTBStop{})
}
func (f *fakeTB) Skipf(format string, args ...any) {
	f.skipped = true
	f.msg = fmt.Sprintf(format, args...)
	panic(fakeTBStop{})
}
func (f *fakeTB) Fatalf(format string, args ...any) {
	f.fataled = true
	f.msg = fmt.Sprintf(format, args...)
	panic(fakeTBStop{})
}

func TestSkipOrRequireGPU(t *testing.T) {
	call := func(tb testing.TB, err error) {
		tb.Helper()
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("skipOrRequireGPU did not terminate test")
			}
			if _, ok := r.(fakeTBStop); !ok {
				panic(r)
			}
		}()
		skipOrRequireGPU(tb, err)
	}

	t.Setenv("AMBI_REQUIRE_GPU", "")
	tb := &fakeTB{}
	call(tb, errors.New("no metal device"))
	if !tb.skipped || tb.fataled || tb.msg != "gpu unavailable: no metal device" {
		t.Fatalf("unset: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
	}

	t.Setenv("AMBI_REQUIRE_GPU", "1")
	tb = &fakeTB{}
	call(tb, errors.New("no metal device"))
	if tb.skipped || !tb.fataled || tb.msg != "AMBI_REQUIRE_GPU=1, but gpu unavailable: no metal device" {
		t.Fatalf("required: skipped=%v fataled=%v msg=%q", tb.skipped, tb.fataled, tb.msg)
	}
}
