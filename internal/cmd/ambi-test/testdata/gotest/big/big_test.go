package big

import (
	"fmt"
	"os"
	"testing"
	"time"

	"fixture/stamp"
	"fixture/testexcl"
)

// GOTEST_FIXTURE selects the failure the gotest tests expect.
func mode() string { return os.Getenv("GOTEST_FIXTURE") }

func TestA(t *testing.T) { t.Run("sub", func(t *testing.T) {}) }
func TestB(t *testing.T) {}
func TestC(t *testing.T) {}
func TestD(t *testing.T) {}

func TestFail(t *testing.T) {
	if mode() == "fail" {
		t.Fatal("fixture failure")
	}
}

func TestPanic(t *testing.T) {
	if mode() == "panic" {
		panic("fixture panic")
	}
}

func TestExit0(t *testing.T) {
	if mode() == "exit0" {
		os.Exit(0)
	}
}

func TestHang(t *testing.T) {
	if mode() == "timeout" {
		time.Sleep(time.Minute)
	}
}

func TestRace(t *testing.T) {
	if mode() != "race" {
		return
	}
	x := 0
	done := make(chan bool)
	go func() {
		x = 1
		done <- true
	}()
	x = 2
	<-done
	_ = x
}

func TestParallelA(t *testing.T) {
	t.Parallel()
	stamp.Record(t, "big", 300*time.Millisecond)
}

func TestParallelB(t *testing.T) {
	t.Parallel()
	stamp.Record(t, "big", 300*time.Millisecond)
}

func TestSlowShared(t *testing.T) { stamp.Record(t, "big", 300*time.Millisecond) }

// TestExclBig runs alone after every shard.
func TestExclBig(t *testing.T) {
	testexcl.Exclusive(t)
	stamp.Record(t, "big", 100*time.Millisecond)
	if mode() == "exclfail" {
		t.Fatal("exclusive fixture failure")
	}
}

// TestHidden declares Exclusive where gotest cannot see it when the mode is
// "hidden", so it runs in the shared phase and fails.
func TestHidden(t *testing.T) {
	if mode() == "hidden" {
		declare(t)
	}
}

func declare(t *testing.T) { testexcl.Exclusive(t) }

func ExampleAdd() {
	fmt.Println(Add(1, 2))
	// Output: 3
}

func ExampleAdd_noOutput() {
	_ = Add(1, 1)
}
