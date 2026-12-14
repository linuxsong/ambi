package main

import (
	"fmt"
	"runtime"
	"sync"
	"time"
)

// The idle window the load matrix judges allocation in (D1178): from
// idleSettle after the idle phase, past an auto-hiding scrollbar's fade, to
// idleWindowEnd, before the idle tail's quit. runtime/metrics publishes a
// small allocation only when its span leaves a P's mcache, so metrics.csv
// can count inside the window allocations made long before it and miss
// ones made in it; runtime.ReadMemStats flushes every mcache, as the idle
// probe's does (D1162), so two snapshots bound the window exactly. The
// watcher prints them after the window as
//
//	load: phase=idle-end at=<time> settled=<time> alloc_bytes=<n> allocs=<n> gc_cycles=<n>
//
// where settled is the first snapshot and at the second.
const (
	idleSettle    = 1500 * time.Millisecond // profile-summary's idleSettle
	idleWindowEnd = idleTail - 500*time.Millisecond
)

var idleWatch sync.Once

// watchIdle starts the idle window's watcher; phase calls it at the idle
// phase, and loads that print their own phases call it at theirs.
func watchIdle() {
	idleWatch.Do(func() {
		diagnose := scheduleIdleAllocs()
		go func() {
			idle := time.Now()
			w := measureIdleWindow(idle.Add(idleSettle), idle.Add(idleWindowEnd), diagnose)
			fmt.Printf("load: phase=idle-end at=%s settled=%s alloc_bytes=%d allocs=%d gc_cycles=%d\n",
				w.at.Format(time.RFC3339Nano), w.settled.Format(time.RFC3339Nano), w.allocBytes, w.allocs, w.gcCycles)
		}()
	})
}

type idleWindow struct {
	settled, at                  time.Time
	allocBytes, allocs, gcCycles uint64
}

type idleSnapshot struct {
	at    time.Time
	stats runtime.MemStats
}

// measureIdleWindow returns what was allocated between settle and end. The
// watcher adds nothing to the window itself: a time.Sleep puts its timer in
// the current P's timer heap when the goroutine parks, which can grow the
// heap, so both sleeps start before settle, one in a goroutine that takes
// the first snapshot and leaves it in a buffered channel, the other here
// for the second. The channel is read only after the window. ReadMemStats
// stops the world, so it runs only at the window's two ends.
func measureIdleWindow(settle, end time.Time, diagnose bool) idleWindow {
	start := make(chan *idleSnapshot, 1)
	first, last := new(idleSnapshot), new(idleSnapshot)
	go func() {
		time.Sleep(time.Until(settle))
		if diagnose {
			snapshotIdleAllocs()
		}
		runtime.ReadMemStats(&first.stats)
		first.at = time.Now()
		start <- first
	}()
	time.Sleep(time.Until(end))
	runtime.ReadMemStats(&last.stats)
	last.at = time.Now()
	s := <-start
	return idleWindow{
		settled:    s.at,
		at:         last.at,
		allocBytes: last.stats.TotalAlloc - s.stats.TotalAlloc,
		allocs:     last.stats.Mallocs - s.stats.Mallocs,
		gcCycles:   uint64(last.stats.NumGC - s.stats.NumGC),
	}
}
