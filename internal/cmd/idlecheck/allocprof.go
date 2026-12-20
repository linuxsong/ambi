package main

import (
	"fmt"
	"runtime"
	"sort"
)

// allocStack is one call stack that allocated between the start and the end
// of the idle window, as recorded by the Go memory profiler.
type allocStack struct {
	Objects int64    `json:"objects"`
	Bytes   int64    `json:"bytes"`
	Stack   []string `json:"stack"`
}

// allocRecorder attributes the allocations of the idle window to call
// stacks (-alloc-stacks, D1162). run sets runtime.MemProfileRate to 0 so
// that startup records almost nothing; begin reads the profile and then
// samples every allocation, and end publishes the window with a GC and
// subtracts the baseline. The profiler keeps its records off the Go heap,
// so sampling does not change the counters the window checks.
type allocRecorder struct {
	base map[[32]uintptr][2]int64
	recs []runtime.MemProfileRecord
}

// begin must run before the start snapshot: reading the profile allocates.
func (r *allocRecorder) begin() {
	r.recs = readMemProfile(r.recs)
	r.base = make(map[[32]uintptr][2]int64, len(r.recs))
	for _, rec := range r.recs {
		r.base[rec.Stack0] = [2]int64{rec.AllocObjects, rec.AllocBytes}
	}
	// Room for the stacks the window adds, so end can reuse the slice.
	r.recs = make([]runtime.MemProfileRecord, len(r.recs)+64)
	runtime.MemProfileRate = 1
}

// stop pauses allocation profiling without running GC or allocating so
// out-of-window OS metric sampling after the end snapshot is never attributed
// to the idle window.
func (r *allocRecorder) stop() {
	runtime.MemProfileRate = 0
}

// end must run after the end snapshot. Its result also contains what other
// goroutines allocated between begin and the start snapshot or between the
// end snapshot and end, and samples taken before begin that the last GC did
// not publish; their stacks tell them apart.
func (r *allocRecorder) end() []allocStack {
	runtime.MemProfileRate = 0
	runtime.GC()
	r.recs = readMemProfile(r.recs)
	var out []allocStack
	for _, rec := range r.recs {
		b := r.base[rec.Stack0]
		objects, bytes := rec.AllocObjects-b[0], rec.AllocBytes-b[1]
		if objects == 0 && bytes == 0 {
			continue
		}
		out = append(out, allocStack{Objects: objects, Bytes: bytes, Stack: frames(rec.Stack())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out
}

// readMemProfile returns every published record, reusing recs when it is
// large enough.
func readMemProfile(recs []runtime.MemProfileRecord) []runtime.MemProfileRecord {
	for {
		n, ok := runtime.MemProfile(recs[:cap(recs)], true)
		if ok {
			return recs[:n]
		}
		recs = make([]runtime.MemProfileRecord, n+64)
	}
}

func frames(pcs []uintptr) []string {
	var out []string
	fs := runtime.CallersFrames(pcs)
	for {
		f, more := fs.Next()
		out = append(out, fmt.Sprintf("%s %s:%d", f.Function, f.File, f.Line))
		if !more {
			return out
		}
	}
}
