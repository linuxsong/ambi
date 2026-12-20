package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func TestParseLinuxProcTaskStatus(t *testing.T) {
	for _, tc := range []struct {
		name      string
		input     string
		wantVol   uint64
		wantInvol uint64
		wantOK    bool
	}{
		{
			name: "standard proc status",
			input: "Name:\tidlecheck\n" +
				"State:\tS (sleeping)\n" +
				"Pid:\t1234\n" +
				"voluntary_ctxt_switches:\t42\n" +
				"nonvoluntary_ctxt_switches:\t7\n",
			wantVol:   42,
			wantInvol: 7,
			wantOK:    true,
		},
		{
			name:      "reversed order with spaces and CRLF",
			input:     "nonvoluntary_ctxt_switches:   0  \r\nvoluntary_ctxt_switches:  999999999999\r\n",
			wantVol:   999999999999,
			wantInvol: 0,
			wantOK:    true,
		},
		{
			name:      "max uint64 boundary",
			input:     "voluntary_ctxt_switches:\t18446744073709551615\nnonvoluntary_ctxt_switches:\t0\n",
			wantVol:   math.MaxUint64,
			wantInvol: 0,
			wantOK:    true,
		},
		{
			name:   "uint64 overflow rejected",
			input:  "voluntary_ctxt_switches:\t18446744073709551616\nnonvoluntary_ctxt_switches:\t1\n",
			wantOK: false,
		},
		{
			name:   "missing nonvoluntary field",
			input:  "voluntary_ctxt_switches:\t10\n",
			wantOK: false,
		},
		{
			name:   "missing voluntary field",
			input:  "nonvoluntary_ctxt_switches:\t10\n",
			wantOK: false,
		},
		{
			name:   "negative value rejected",
			input:  "voluntary_ctxt_switches:\t-1\nnonvoluntary_ctxt_switches:\t2\n",
			wantOK: false,
		},
		{
			name:   "non-digit garbage rejected",
			input:  "voluntary_ctxt_switches:\t12abc\nnonvoluntary_ctxt_switches:\t2\n",
			wantOK: false,
		},
		{
			name:   "empty value rejected",
			input:  "voluntary_ctxt_switches:\t   \nnonvoluntary_ctxt_switches:\t2\n",
			wantOK: false,
		},
		{
			name:   "empty input",
			input:  "",
			wantOK: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vol, invol, ok := parseLinuxProcTaskStatus([]byte(tc.input))
			if ok != tc.wantOK || vol != tc.wantVol || invol != tc.wantInvol {
				t.Fatalf("parseLinuxProcTaskStatus = (%d, %d, %v), want (%d, %d, %v)",
					vol, invol, ok, tc.wantVol, tc.wantInvol, tc.wantOK)
			}
		})
	}
}

func TestFormatAndParseLinuxProcStatusZeroAlloc(t *testing.T) {
	var pathBuf [64]byte
	got := formatProcTaskStatusPath(pathBuf[:0], 123456)
	want := "/proc/self/task/123456/status\x00"
	if string(got) != want {
		t.Fatalf("formatProcTaskStatusPath = %q, want %q", got, want)
	}
	sample := []byte("Name:\tidlecheck\nvoluntary_ctxt_switches:\t15\nnonvoluntary_ctxt_switches:\t2\n")
	if allocs := testing.AllocsPerRun(50, func() {
		_ = formatProcTaskStatusPath(pathBuf[:0], 98765)
		vol, invol, ok := parseLinuxProcTaskStatus(sample)
		if !ok || vol != 15 || invol != 2 {
			t.Fatalf("unexpected parse result: %d %d %v", vol, invol, ok)
		}
	}); allocs != 0 {
		t.Fatalf("Linux /proc helpers allocated %.1f objects per run, want 0", allocs)
	}
}

type syntheticWinThread struct {
	pid uint64
	tid uint64
	csw uint32
}

type syntheticWinProc struct {
	pid     uint64
	threads []syntheticWinThread
}

func buildSyntheticWinSystemProcessBuf(procs []syntheticWinProc) []byte {
	var out []byte
	for idx, p := range procs {
		entrySize := winSysProcInfoSize + len(p.threads)*winSysThreadInfoSize
		entry := make([]byte, entrySize)
		if idx < len(procs)-1 {
			binary.LittleEndian.PutUint32(entry[winSysProcNextOff:], uint32(entrySize))
		}
		binary.LittleEndian.PutUint32(entry[winSysProcNumThOff:], uint32(len(p.threads)))
		binary.LittleEndian.PutUint64(entry[winSysProcPIDOff:], p.pid)
		for ti, th := range p.threads {
			base := winSysProcInfoSize + ti*winSysThreadInfoSize
			binary.LittleEndian.PutUint64(entry[base+winSysThreadPIDOff:], th.pid)
			binary.LittleEndian.PutUint64(entry[base+winSysThreadTIDOff:], th.tid)
			binary.LittleEndian.PutUint32(entry[base+winSysThreadCswOff:], th.csw)
		}
		out = append(out, entry...)
	}
	return out
}

func TestParseWindowsSystemProcessInfo(t *testing.T) {
	validBuf := buildSyntheticWinSystemProcessBuf([]syntheticWinProc{
		{
			pid: 100,
			threads: []syntheticWinThread{
				{pid: 100, tid: 101, csw: 999},
			},
		},
		{
			pid: 200,
			threads: []syntheticWinThread{
				{pid: 200, tid: 201, csw: 10},
				{pid: 200, tid: 202, csw: 25},
				{pid: 200, tid: 203, csw: 5},
			},
		},
	})

	snap, ok := parseWindowsSystemProcessInfo(validBuf, 200, 201, 202)
	if !ok {
		t.Fatal("parseWindowsSystemProcessInfo failed on valid buffer")
	}
	if snap.processTotal != 40 || !snap.uiFound || snap.uiCsw != 10 || !snap.renderFound || snap.renderCsw != 25 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Matching a different UI TID with no render thread (inline mode).
	inlineSnap, ok := parseWindowsSystemProcessInfo(validBuf, 200, 203, 0)
	if !ok || inlineSnap.processTotal != 40 || !inlineSnap.uiFound || inlineSnap.uiCsw != 5 || inlineSnap.renderFound {
		t.Fatalf("unexpected inline snapshot: ok=%v snap=%+v", ok, inlineSnap)
	}

	// Missing PID degrades cleanly.
	if _, ok := parseWindowsSystemProcessInfo(validBuf, 999, 201, 202); ok {
		t.Fatal("expected ok=false for absent PID")
	}

	// Truncated buffer degrades cleanly.
	if _, ok := parseWindowsSystemProcessInfo(validBuf[:winSysProcInfoSize-1], 200, 201, 202); ok {
		t.Fatal("expected ok=false for truncated header")
	}

	// Truncated thread array degrades cleanly.
	truncThreads := append([]byte(nil), validBuf...)
	if _, ok := parseWindowsSystemProcessInfo(truncThreads[:len(truncThreads)-4], 200, 201, 202); ok {
		t.Fatal("expected ok=false for truncated thread entry")
	}

	// Malformed NextEntryOffset smaller than header must terminate cleanly.
	badNext := make([]byte, winSysProcInfoSize*2)
	binary.LittleEndian.PutUint32(badNext[winSysProcNextOff:], 16)
	binary.LittleEndian.PutUint64(badNext[winSysProcPIDOff:], 1)
	if _, ok := parseWindowsSystemProcessInfo(badNext, 200, 201, 202); ok {
		t.Fatal("expected ok=false for malformed NextEntryOffset")
	}

	// Mismatched ClientId.UniqueProcess detects struct layout drift cleanly.
	drifted := buildSyntheticWinSystemProcessBuf([]syntheticWinProc{
		{
			pid: 200,
			threads: []syntheticWinThread{
				{pid: 777, tid: 201, csw: 10},
			},
		},
	})
	if _, ok := parseWindowsSystemProcessInfo(drifted, 200, 201, 0); ok {
		t.Fatal("expected ok=false when thread ClientId.UniqueProcess does not match PID")
	}
}

func TestUnsignedDeltaHelpers(t *testing.T) {
	if got := subUint64Clamp(10, 10); got != 0 {
		t.Fatalf("subUint64Clamp(10, 10) = %d, want 0", got)
	}
	if got := subUint64Clamp(25, 10); got != 0 {
		t.Fatalf("subUint64Clamp(25, 10) = %d, want 0", got)
	}
	if got := subUint64Clamp(10, 42); got != 32 {
		t.Fatalf("subUint64Clamp(10, 42) = %d, want 32", got)
	}
	if got := subUint32Wrap(0xFFFFFFFE, 5); got != 7 {
		t.Fatalf("subUint32Wrap wraparound = %d, want 7", got)
	}
	if got := subUint32Wrap(100, 100); got != 0 {
		t.Fatalf("subUint32Wrap zero delta = %d, want 0", got)
	}
}

func TestFiletimeDuration(t *testing.T) {
	const maxTicks = uint64(math.MaxInt64 / 100)
	const overflowTicks = maxTicks + 1
	for _, tc := range []struct {
		name string
		low  uint32
		high uint32
		want time.Duration
	}{
		{name: "zero", low: 0, high: 0, want: 0},
		{name: "normal 15.625ms", low: 156250, high: 0, want: 156250 * 100 * time.Nanosecond},
		{name: "high word non-zero", low: 5, high: 1, want: time.Duration(((uint64(1) << 32) | 5) * 100)},
		{name: "exact max int64 ticks", low: uint32(maxTicks & 0xffffffff), high: uint32(maxTicks >> 32), want: time.Duration(maxTicks * 100)},
		{name: "one tick over saturates", low: uint32(overflowTicks & 0xffffffff), high: uint32(overflowTicks >> 32), want: time.Duration(math.MaxInt64)},
		{name: "max uint64 saturates", low: math.MaxUint32, high: math.MaxUint32, want: time.Duration(math.MaxInt64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := filetimeDuration(tc.low, tc.high); got != tc.want {
				t.Fatalf("filetimeDuration(%#x, %#x) = %v, want %v", tc.low, tc.high, got, tc.want)
			}
		})
	}
}

func TestMakeLinuxThreadCPUClock(t *testing.T) {
	for _, badTID := range []uint64{0, 1 << 28, (1 << 29) - 1, 1 << 29} {
		if clk, ok := makeLinuxThreadCPUClock(badTID); ok {
			t.Fatalf("makeLinuxThreadCPUClock(%d) = (%d, true), want rejected", badTID, clk)
		}
	}
	for _, tid := range []uint64{1, 42, 65535, (1 << 28) - 1} {
		clk, ok := makeLinuxThreadCPUClock(tid)
		if !ok {
			t.Fatalf("makeLinuxThreadCPUClock(%d) rejected, want accepted", tid)
		}
		if clk >= 0 || ^(clk>>3) != int32(tid) || clk&7 != 6 {
			t.Fatalf("makeLinuxThreadCPUClock(%d) = %d (%#x): want clk<0, ^(clk>>3)==%d, clk&7==6",
				tid, clk, uint32(clk), tid)
		}
	}
}

func TestComputeOSMetricsReportSeparatesProcessAndThreads(t *testing.T) {
	cfg := config{
		threadCPUWarnPer10s: 10 * time.Millisecond,
		threadCswWarnPer10s: 20,
	}
	start := osSample{
		available: true,
		platform:  "darwin",
		process: osProcessSample{
			available:       true,
			cpuAvailable:    true,
			userCPU:         50 * time.Millisecond,
			sysCPU:          20 * time.Millisecond,
			cyclesAvailable: true,
			cycles:          1_000_000,
			cswAvailable:    true,
			voluntaryCsw:    100,
			involuntaryCsw:  50,
			hasTotalCsw32:   true,
			totalCsw32:      150,
			wakeupsAvail:    true,
			pkgIdleWakeups:  10,
			interruptWkups:  40,
			timerWkupsBin1:  3,
			timerWkupsBin2:  1,
			source:          "proc_pid_rusage+task_info+getrusage",
		},
		uiThread: osThreadSample{
			available:     true,
			tid:           1001,
			cpuAvailable:  true,
			cpuSplitAvail: true,
			userCPU:       12 * time.Millisecond,
			sysCPU:        3 * time.Millisecond,
			cswAvailable:  true,
			voluntaryCsw:  20,
			source:        "thread",
		},
		renderThread: osThreadSample{
			available:     true,
			tid:           1002,
			cpuAvailable:  true,
			cpuSplitAvail: true,
			userCPU:       8 * time.Millisecond,
			sysCPU:        2 * time.Millisecond,
			cswAvailable:  true,
			voluntaryCsw:  10,
			source:        "thread",
		},
	}
	end := start
	// Whole process sees sysmon wakeups, while pinned UI/render threads stay quiet.
	end.process.userCPU += 30 * time.Millisecond
	end.process.sysCPU += 15 * time.Millisecond
	end.process.cycles += 500_000
	end.process.voluntaryCsw += 800
	end.process.involuntaryCsw += 200
	end.process.totalCsw32 += 1000
	end.process.pkgIdleWakeups += 250
	end.process.interruptWkups += 900
	end.process.timerWkupsBin1 += 40
	end.process.timerWkupsBin2 += 12

	rep := computeOSMetricsReport(cfg, int64(10*time.Second), start, end)
	if !rep.Available || !rep.Process.Available || !rep.UIThread.Available || !rep.RenderThread.Available {
		t.Fatalf("expected process and pinned threads available: %+v", rep)
	}
	if rep.Process.PkgIdleWakeups != 250 || rep.Process.InterruptWakeups != 900 || rep.Process.TotalContextSwitches != 1000 {
		t.Fatalf("unexpected process deltas: %+v", rep.Process)
	}
	if rep.UIThread.TotalMS != 0 || rep.UIThread.TotalContextSwitches != 0 {
		t.Fatalf("expected zero UI thread delta, got %+v", rep.UIThread)
	}
	if rep.RenderThread.TotalMS != 0 || rep.RenderThread.TotalContextSwitches != 0 {
		t.Fatalf("expected zero render thread delta, got %+v", rep.RenderThread)
	}
	if rep.ThreadCPUWarn || rep.ThreadContextSwitchWarn {
		t.Fatalf("quiet pinned threads should not warn despite process sysmon noise: %+v", rep)
	}

	// Exceeding thread CPU and csw thresholds warns without failing.
	endBusy := end
	endBusy.uiThread.userCPU += 11 * time.Millisecond
	endBusy.renderThread.voluntaryCsw += 21
	warnRep := computeOSMetricsReport(cfg, int64(10*time.Second), start, endBusy)
	if !warnRep.ThreadCPUWarn || !warnRep.ThreadContextSwitchWarn {
		t.Fatalf("expected thread warnings on busy threads: %+v", warnRep)
	}

	// Verify JSON round-trip and human-readable formatting do not fail.
	data, err := json.Marshal(warnRep)
	if err != nil {
		t.Fatalf("json.Marshal(osMetricsReport): %v", err)
	}
	var decoded osMetricsReport
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(osMetricsReport): %v", err)
	}
	if decoded.UIThread.TID != 1001 || decoded.RenderThread.TID != 1002 || decoded.Process.PkgIdleWakeups != 250 {
		t.Fatalf("round-trip mismatch: %+v", decoded)
	}
	var text bytes.Buffer
	writeOSMetricsReport(&text, warnRep)
	s := text.String()
	for _, want := range []string{"os.process[darwin]:", "os.ui_thread[tid=1001]:", "os.render_thread[tid=1002]:", "os.thread_warn:"} {
		if !strings.Contains(s, want) {
			t.Errorf("formatted report missing %q:\n%s", want, s)
		}
	}
}

func TestThreadCPUAvailabilityThreeStates(t *testing.T) {
	cfg := config{
		threadCPUWarnPer10s: 5 * time.Millisecond,
		threadCswWarnPer10s: 20,
	}

	// 1. CPU unavailable: cpu= omitted from text output and ThreadCPUWarn stays false.
	sNoCPU := osSample{
		available: true,
		platform:  "linux",
		process:   osProcessSample{available: true, cswAvailable: true, voluntaryCsw: 10},
		uiThread:  osThreadSample{available: true, tid: 10, cswAvailable: true, voluntaryCsw: 1},
	}
	eNoCPU := sNoCPU
	eNoCPU.process.voluntaryCsw = 20
	eNoCPU.uiThread.voluntaryCsw = 2
	repNoCPU := computeOSMetricsReport(cfg, int64(10*time.Second), sNoCPU, eNoCPU)
	if repNoCPU.Process.CPUAvailable || repNoCPU.UIThread.CPUAvailable || repNoCPU.UIThread.CPUSplitAvailable || repNoCPU.ThreadCPUWarn {
		t.Fatalf("unexpected CPU availability/warn when CPU was not sampled: %+v", repNoCPU)
	}
	var bufNoCPU bytes.Buffer
	writeOSMetricsReport(&bufNoCPU, repNoCPU)
	if strings.Contains(bufNoCPU.String(), "cpu=") {
		t.Fatalf("expected cpu= omitted when CPUAvailable=false, got:\n%s", bufNoCPU.String())
	}

	// 2. Total-only thread CPU (Linux clock_gettime): CPUAvailable=true, CPUSplitAvailable=false.
	sTotal := osSample{
		available: true,
		platform:  "linux",
		process:   osProcessSample{available: true, cpuAvailable: true, userCPU: time.Millisecond},
		uiThread:  osThreadSample{available: true, tid: 11, cpuAvailable: true, totalCPU: 2 * time.Millisecond},
	}
	eTotal := sTotal
	eTotal.process.userCPU = 3 * time.Millisecond
	eTotal.uiThread.totalCPU = 9 * time.Millisecond
	repTotal := computeOSMetricsReport(cfg, int64(10*time.Second), sTotal, eTotal)
	if !repTotal.UIThread.CPUAvailable || repTotal.UIThread.CPUSplitAvailable || repTotal.UIThread.TotalMS != 7 || !repTotal.ThreadCPUWarn {
		t.Fatalf("unexpected total-only thread CPU report: %+v", repTotal)
	}
	var bufTotal bytes.Buffer
	writeOSMetricsReport(&bufTotal, repTotal)
	outTotal := bufTotal.String()
	if !strings.Contains(outTotal, "os.ui_thread[tid=11]: cpu=7.000 ms\n") || strings.Contains(outTotal, "os.ui_thread[tid=11]: cpu=7.000 ms (user") {
		t.Fatalf("unexpected total-only formatting:\n%s", outTotal)
	}

	// 3. Split thread CPU (Darwin/Windows): CPUAvailable=true, CPUSplitAvailable=true.
	sSplit := osSample{
		available: true,
		platform:  "darwin",
		process:   osProcessSample{available: true, cpuAvailable: true},
		uiThread:  osThreadSample{available: true, tid: 12, cpuAvailable: true, cpuSplitAvail: true, userCPU: time.Millisecond, sysCPU: time.Millisecond},
	}
	eSplit := sSplit
	eSplit.uiThread.userCPU = 3 * time.Millisecond
	eSplit.uiThread.sysCPU = 2 * time.Millisecond
	repSplit := computeOSMetricsReport(cfg, int64(10*time.Second), sSplit, eSplit)
	if !repSplit.UIThread.CPUAvailable || !repSplit.UIThread.CPUSplitAvailable || repSplit.UIThread.UserMS != 2 || repSplit.UIThread.SysMS != 1 || repSplit.UIThread.TotalMS != 3 {
		t.Fatalf("unexpected split thread CPU report: %+v", repSplit)
	}
	var bufSplit bytes.Buffer
	writeOSMetricsReport(&bufSplit, repSplit)
	if !strings.Contains(bufSplit.String(), "os.ui_thread[tid=12]: cpu=3.000 ms (user 2.000, sys 1.000)") {
		t.Fatalf("unexpected split formatting:\n%s", bufSplit.String())
	}
}
