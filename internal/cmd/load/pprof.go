package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"sync/atomic"
)

// Diagnostic profiles of a load (D1178). They cost CPU, and the allocation
// snapshots run a GC in the idle tail, so runs with them are for profiling
// and stay out of the load matrix's AMBI_LOAD_OUT. Both write into the
// AMBI_PROFILE directory:
//
//   - AMBI_LOAD_CPUPROFILE=1: cpu.pprof, from start to quit;
//   - AMBI_LOAD_IDLEALLOCS=1: every allocation is sampled, and the
//     allocation profile is written as the idle window opens, idleSettle
//     after the idle phase (allocs-idle.pprof), and when the application
//     quits (allocs-quit.pprof). go tool pprof -diff_base allocs-idle.pprof
//     allocs-quit.pprof shows what the idle tail and the quit allocated.
const (
	cpuProfileEnv = "AMBI_LOAD_CPUPROFILE"
	idleAllocsEnv = "AMBI_LOAD_IDLEALLOCS"
)

// startDiagnostics starts the profiles the environment asks for; the
// returned function stops the CPU profile.
func startDiagnostics() (stop func(), err error) {
	if os.Getenv(idleAllocsEnv) == "1" {
		if _, err := diagnosticPath("allocs-idle.pprof"); err != nil {
			return nil, err
		}
		runtime.MemProfileRate = 1
	}
	if os.Getenv(cpuProfileEnv) != "1" {
		return func() {}, nil
	}
	path, err := diagnosticPath("cpu.pprof")
	if err != nil {
		return nil, err
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		pprof.StopCPUProfile()
		if err := f.Close(); err != nil {
			fmt.Fprintln(os.Stderr, "load:", err)
		}
	}, nil
}

var (
	idleAllocsScheduled atomic.Bool
	idleAllocsTaken     = make(chan struct{}) // closed once allocs-idle.pprof is written
)

// scheduleIdleAllocs reports whether allocs-idle.pprof is wanted; the
// idle watcher then calls snapshotIdleAllocs as the window opens.
func scheduleIdleAllocs() bool {
	if os.Getenv(idleAllocsEnv) != "1" {
		return false
	}
	idleAllocsScheduled.Store(true)
	return true
}

// snapshotIdleAllocs writes allocs-idle.pprof. Its GC runs before the
// idle watcher's first snapshot, so the window counts no cycle of it.
func snapshotIdleAllocs() {
	defer close(idleAllocsTaken)
	if err := writeAllocs("allocs-idle.pprof"); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
	}
}

// snapshotQuitAllocs writes allocs-quit.pprof when the application quits
// after allocs-idle.pprof was written.
func snapshotQuitAllocs() {
	if !idleAllocsScheduled.Load() {
		return
	}
	select {
	case <-idleAllocsTaken:
	default:
		fmt.Fprintln(os.Stderr, "load: quit before allocs-idle.pprof")
		return
	}
	if err := writeAllocs("allocs-quit.pprof"); err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
	}
}

func writeAllocs(name string) error {
	path, err := diagnosticPath(name)
	if err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	// The allocation profile counts allocations up to the last completed GC.
	runtime.GC()
	err = pprof.Lookup("allocs").WriteTo(f, 0)
	return errors.Join(err, f.Close())
}

func diagnosticPath(name string) (string, error) {
	dir := os.Getenv("AMBI_PROFILE")
	if dir == "" {
		return "", fmt.Errorf("%s and %s need AMBI_PROFILE", cpuProfileEnv, idleAllocsEnv)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}
