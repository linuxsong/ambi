package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
)

// threadOSMetrics holds OS-level activity deltas for one pinned OS thread
// (UI main thread or dedicated render thread) sampled outside the idle window.
type threadOSMetrics struct {
	Available                  bool    `json:"available"`
	TID                        uint64  `json:"tid,omitempty"`
	CPUAvailable               bool    `json:"cpu_available,omitempty"`
	CPUSplitAvailable          bool    `json:"cpu_split_available,omitempty"`
	UserMS                     float64 `json:"user_ms,omitempty"`
	SysMS                      float64 `json:"sys_ms,omitempty"`
	TotalMS                    float64 `json:"total_ms,omitempty"`
	CyclesAvailable            bool    `json:"cycles_available,omitempty"`
	Cycles                     uint64  `json:"cycles,omitempty"`
	ContextSwitchesAvailable   bool    `json:"context_switches_available,omitempty"`
	VoluntaryContextSwitches   uint64  `json:"voluntary_context_switches,omitempty"`
	InvoluntaryContextSwitches uint64  `json:"involuntary_context_switches,omitempty"`
	TotalContextSwitches       uint64  `json:"total_context_switches,omitempty"`
	Source                     string  `json:"source,omitempty"`
	Error                      string  `json:"error,omitempty"`
}

// processOSMetrics holds whole-process OS-level wakeup, context-switch, cycle,
// and CPU deltas sampled outside the idle window. Whole-process counters
// include Go runtime background threads such as sysmon.
type processOSMetrics struct {
	Available                  bool    `json:"available"`
	CPUAvailable               bool    `json:"cpu_available,omitempty"`
	UserMS                     float64 `json:"user_ms,omitempty"`
	SysMS                      float64 `json:"sys_ms,omitempty"`
	TotalMS                    float64 `json:"total_ms,omitempty"`
	CyclesAvailable            bool    `json:"cycles_available,omitempty"`
	Cycles                     uint64  `json:"cycles,omitempty"`
	ContextSwitchesAvailable   bool    `json:"context_switches_available,omitempty"`
	VoluntaryContextSwitches   uint64  `json:"voluntary_context_switches,omitempty"`
	InvoluntaryContextSwitches uint64  `json:"involuntary_context_switches,omitempty"`
	TotalContextSwitches       uint64  `json:"total_context_switches,omitempty"`
	WakeupsAvailable           bool    `json:"wakeups_available,omitempty"`
	PkgIdleWakeups             uint64  `json:"pkg_idle_wakeups,omitempty"`
	InterruptWakeups           uint64  `json:"interrupt_wakeups,omitempty"`
	TimerWakeupsBin1           uint64  `json:"timer_wakeups_bin1,omitempty"`
	TimerWakeupsBin2           uint64  `json:"timer_wakeups_bin2,omitempty"`
	Source                     string  `json:"source,omitempty"`
	Error                      string  `json:"error,omitempty"`
}

// osMetricsReport separates whole-process OS metrics from pinned UI and render
// thread metrics so Go runtime sysmon noise does not obscure thread-level idle
// behavior. Threshold warnings are diagnostic only and do not alter exit codes.
type osMetricsReport struct {
	Available               bool             `json:"available"`
	Platform                string           `json:"platform"`
	Process                 processOSMetrics `json:"process"`
	UIThread                threadOSMetrics  `json:"ui_thread"`
	RenderThread            threadOSMetrics  `json:"render_thread"`
	ThreadCPUWarnMS         float64          `json:"thread_cpu_warn_threshold_ms,omitempty"`
	ThreadCPUWarn           bool             `json:"thread_cpu_warn,omitempty"`
	ThreadCswWarnThreshold  uint64           `json:"thread_csw_warn_threshold,omitempty"`
	ThreadContextSwitchWarn bool             `json:"thread_context_switch_warn,omitempty"`
}

type osProcessSample struct {
	available       bool
	cpuAvailable    bool
	userCPU         time.Duration
	sysCPU          time.Duration
	cyclesAvailable bool
	cycles          uint64
	cswAvailable    bool
	voluntaryCsw    uint64
	involuntaryCsw  uint64
	hasTotalCsw32   bool
	totalCsw32      uint32
	hasTotalCsw64   bool
	totalCsw64      uint64
	wakeupsAvail    bool
	pkgIdleWakeups  uint64
	interruptWkups  uint64
	timerWkupsBin1  uint64
	timerWkupsBin2  uint64
	source          string
	err             string
}

type osThreadSample struct {
	available       bool
	tid             uint64
	cpuAvailable    bool
	cpuSplitAvail   bool
	userCPU         time.Duration
	sysCPU          time.Duration
	totalCPU        time.Duration
	cyclesAvailable bool
	cycles          uint64
	cswAvailable    bool
	voluntaryCsw    uint64
	involuntaryCsw  uint64
	hasTotalCsw32   bool
	totalCsw32      uint32
	source          string
	err             string
}

type osSample struct {
	available    bool
	platform     string
	process      osProcessSample
	uiThread     osThreadSample
	renderThread osThreadSample
}

func subUint64Clamp(start, end uint64) uint64 {
	if end >= start {
		return end - start
	}
	return 0
}

func subUint32Wrap(start, end uint32) uint64 {
	return uint64(end - start)
}

func subDurationClamp(start, end time.Duration) time.Duration {
	if end >= start {
		return end - start
	}
	return 0
}

// filetimeDuration converts an unsigned Windows FILETIME duration (100 ns
// ticks, as returned by GetProcessTimes/GetThreadTimes) to time.Duration,
// saturating at math.MaxInt64 instead of overflowing or applying the 1601
// epoch offset used for wall-clock timestamps.
func filetimeDuration(low, high uint32) time.Duration {
	ticks := (uint64(high) << 32) | uint64(low)
	if ticks > math.MaxInt64/100 {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ticks * 100)
}

const (
	// Linux encodes dynamic per-thread CPU clocks as negative int32 values
	// (~(tid << 3) | 6) and decodes them with arithmetic right shift
	// ~(clk >> 3), so bit 28 must remain 0 to keep clk < 0.
	linuxMaxThreadClockTID = 1 << 28
	linuxCPUClockPerThread = 4 // CPUCLOCK_PERTHREAD_MASK
	linuxCPUClockSched     = 2 // CPUCLOCK_SCHED
)

// makeLinuxThreadCPUClock encodes the stable Linux kernel clockid_t for
// per-thread CPU time (MAKE_THREAD_CPUCLOCK(tid, CPUCLOCK_SCHED)).
func makeLinuxThreadCPUClock(tid uint64) (int32, bool) {
	if tid == 0 || tid >= linuxMaxThreadClockTID {
		return 0, false
	}
	return int32((^uint32(tid))<<3) | (linuxCPUClockPerThread | linuxCPUClockSched), true
}

func diffContextSwitches(startVol, endVol, startInvol, endInvol uint64, hasTotal32 bool, start32, end32 uint32, hasTotal64 bool, start64, end64 uint64) (vol, invol, total uint64) {
	vol = subUint64Clamp(startVol, endVol)
	invol = subUint64Clamp(startInvol, endInvol)
	total = vol + invol
	if hasTotal32 {
		if d := subUint32Wrap(start32, end32); d > total {
			total = d
		}
	}
	if hasTotal64 {
		if d := subUint64Clamp(start64, end64); d > total {
			total = d
		}
	}
	return vol, invol, total
}

func computeProcessOSMetrics(start, end osProcessSample) processOSMetrics {
	out := processOSMetrics{
		Source: firstNonEmpty(end.source, start.source),
		Error:  firstNonEmpty(start.err, end.err),
	}
	if !start.available || !end.available {
		return out
	}
	out.Available = true
	if start.cpuAvailable && end.cpuAvailable {
		user := subDurationClamp(start.userCPU, end.userCPU)
		sys := subDurationClamp(start.sysCPU, end.sysCPU)
		out.CPUAvailable = true
		out.UserMS = msOf(user)
		out.SysMS = msOf(sys)
		out.TotalMS = msOf(user + sys)
	}
	if start.cyclesAvailable && end.cyclesAvailable {
		out.CyclesAvailable = true
		out.Cycles = subUint64Clamp(start.cycles, end.cycles)
	}
	if start.cswAvailable && end.cswAvailable {
		out.ContextSwitchesAvailable = true
		out.VoluntaryContextSwitches, out.InvoluntaryContextSwitches, out.TotalContextSwitches = diffContextSwitches(
			start.voluntaryCsw, end.voluntaryCsw,
			start.involuntaryCsw, end.involuntaryCsw,
			start.hasTotalCsw32 && end.hasTotalCsw32, start.totalCsw32, end.totalCsw32,
			start.hasTotalCsw64 && end.hasTotalCsw64, start.totalCsw64, end.totalCsw64,
		)
	}
	if start.wakeupsAvail && end.wakeupsAvail {
		out.WakeupsAvailable = true
		out.PkgIdleWakeups = subUint64Clamp(start.pkgIdleWakeups, end.pkgIdleWakeups)
		out.InterruptWakeups = subUint64Clamp(start.interruptWkups, end.interruptWkups)
		out.TimerWakeupsBin1 = subUint64Clamp(start.timerWkupsBin1, end.timerWkupsBin1)
		out.TimerWakeupsBin2 = subUint64Clamp(start.timerWkupsBin2, end.timerWkupsBin2)
	}
	return out
}

func computeThreadOSMetrics(start, end osThreadSample) threadOSMetrics {
	tid := end.tid
	if tid == 0 {
		tid = start.tid
	}
	out := threadOSMetrics{
		TID:    tid,
		Source: firstNonEmpty(end.source, start.source),
		Error:  firstNonEmpty(start.err, end.err),
	}
	if !start.available || !end.available || tid == 0 {
		return out
	}
	out.Available = true
	if start.cpuAvailable && end.cpuAvailable {
		out.CPUAvailable = true
		if start.cpuSplitAvail && end.cpuSplitAvail {
			user := subDurationClamp(start.userCPU, end.userCPU)
			sys := subDurationClamp(start.sysCPU, end.sysCPU)
			out.CPUSplitAvailable = true
			out.UserMS = msOf(user)
			out.SysMS = msOf(sys)
			out.TotalMS = msOf(user + sys)
		} else {
			out.TotalMS = msOf(subDurationClamp(start.totalCPU, end.totalCPU))
		}
	}
	if start.cyclesAvailable && end.cyclesAvailable {
		out.CyclesAvailable = true
		out.Cycles = subUint64Clamp(start.cycles, end.cycles)
	}
	if start.cswAvailable && end.cswAvailable {
		out.ContextSwitchesAvailable = true
		out.VoluntaryContextSwitches, out.InvoluntaryContextSwitches, out.TotalContextSwitches = diffContextSwitches(
			start.voluntaryCsw, end.voluntaryCsw,
			start.involuntaryCsw, end.involuntaryCsw,
			start.hasTotalCsw32 && end.hasTotalCsw32, start.totalCsw32, end.totalCsw32,
			false, 0, 0,
		)
	}
	return out
}

func scalePer10sDuration(per10s time.Duration, windowNano int64) time.Duration {
	if windowNano <= 0 {
		return per10s
	}
	return time.Duration(float64(per10s) * float64(windowNano) / float64(10*time.Second))
}

func scalePer10sCount(per10s uint64, windowNano int64) uint64 {
	if per10s == 0 || windowNano <= 0 {
		return per10s
	}
	scaled := math.Ceil(float64(per10s) * float64(windowNano) / float64(10*time.Second))
	if scaled < 1 {
		return 1
	}
	return uint64(scaled)
}

func computeOSMetricsReport(cfg config, windowNano int64, start, end osSample) osMetricsReport {
	cpuThresh := scalePer10sDuration(cfg.threadCPUWarnPer10s, windowNano)
	cswThresh := scalePer10sCount(cfg.threadCswWarnPer10s, windowNano)
	rep := osMetricsReport{
		Platform:               firstNonEmpty(end.platform, start.platform),
		Process:                computeProcessOSMetrics(start.process, end.process),
		UIThread:               computeThreadOSMetrics(start.uiThread, end.uiThread),
		RenderThread:           computeThreadOSMetrics(start.renderThread, end.renderThread),
		ThreadCPUWarnMS:        msOf(cpuThresh),
		ThreadCswWarnThreshold: cswThresh,
	}
	rep.Available = start.available && end.available && (rep.Process.Available || rep.UIThread.Available || rep.RenderThread.Available)
	if !rep.Available {
		return rep
	}
	cpuLimitMS := rep.ThreadCPUWarnMS
	if (rep.UIThread.CPUAvailable && rep.UIThread.TotalMS > cpuLimitMS) ||
		(rep.RenderThread.CPUAvailable && rep.RenderThread.TotalMS > cpuLimitMS) {
		rep.ThreadCPUWarn = true
	}
	if cswThresh > 0 {
		if (rep.UIThread.ContextSwitchesAvailable && rep.UIThread.TotalContextSwitches > cswThresh) ||
			(rep.RenderThread.ContextSwitchesAvailable && rep.RenderThread.TotalContextSwitches > cswThresh) {
			rep.ThreadContextSwitchWarn = true
		}
	}
	return rep
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// formatProcTaskStatusPath writes "/proc/self/task/<tid>/status\x00" into dst
// without allocating when cap(dst) >= 48.
func formatProcTaskStatusPath(dst []byte, tid uint64) []byte {
	dst = append(dst[:0], "/proc/self/task/"...)
	dst = strconv.AppendUint(dst, tid, 10)
	dst = append(dst, "/status\x00"...)
	return dst
}

var (
	linuxVolCswPrefix    = []byte("voluntary_ctxt_switches:")
	linuxNonVolCswPrefix = []byte("nonvoluntary_ctxt_switches:")
)

// parseLinuxProcTaskStatus parses voluntary_ctxt_switches and
// nonvoluntary_ctxt_switches from Linux /proc/self/task/<tid>/status without
// heap allocation. Both fields must be present and valid unsigned integers.
func parseLinuxProcTaskStatus(data []byte) (voluntary, involuntary uint64, ok bool) {
	var haveVol, haveInvol bool
	for len(data) > 0 {
		line := data
		if nl := bytes.IndexByte(data, '\n'); nl >= 0 {
			line = data[:nl]
			data = data[nl+1:]
		} else {
			data = nil
		}
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if v, matched, valid := parseStatusUint64Line(line, linuxVolCswPrefix); matched {
			if !valid {
				return 0, 0, false
			}
			voluntary, haveVol = v, true
		} else if v, matched, valid := parseStatusUint64Line(line, linuxNonVolCswPrefix); matched {
			if !valid {
				return 0, 0, false
			}
			involuntary, haveInvol = v, true
		}
		if haveVol && haveInvol {
			return voluntary, involuntary, true
		}
	}
	return 0, 0, false
}

func parseStatusUint64Line(line, prefix []byte) (val uint64, matched, valid bool) {
	if !bytes.HasPrefix(line, prefix) {
		return 0, false, false
	}
	rest := line[len(prefix):]
	for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
		rest = rest[1:]
	}
	for len(rest) > 0 && (rest[len(rest)-1] == ' ' || rest[len(rest)-1] == '\t') {
		rest = rest[:len(rest)-1]
	}
	v, ok := parseUint64ASCII(rest)
	return v, true, ok
}

func parseUint64ASCII(b []byte) (uint64, bool) {
	if len(b) == 0 {
		return 0, false
	}
	var n uint64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if n > (math.MaxUint64-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	return n, true
}

// 64-bit Windows SYSTEM_PROCESS_INFORMATION and SYSTEM_THREAD_INFORMATION
// byte offsets (identical on windows/amd64 and windows/arm64).
const (
	winSysProcInfoSize   = 256
	winSysProcNextOff    = 0
	winSysProcNumThOff   = 4
	winSysProcPIDOff     = 80
	winSysThreadInfoSize = 80
	winSysThreadPIDOff   = 40
	winSysThreadTIDOff   = 48
	winSysThreadCswOff   = 64
)

type winSystemCswSnapshot struct {
	processTotal uint64
	uiFound      bool
	uiCsw        uint32
	renderFound  bool
	renderCsw    uint32
}

// parseWindowsSystemProcessInfo extracts optional context-switch diagnostics
// from a 64-bit NtQuerySystemInformation(SystemProcessInformation) buffer.
// Any truncated entry, malformed offset, or mismatched ClientId.UniqueProcess
// returns ok=false so the caller degrades cleanly without crashing.
func parseWindowsSystemProcessInfo(buf []byte, pid, uiTID, renderTID uint64) (winSystemCswSnapshot, bool) {
	var offset uint64
	bufLen := uint64(len(buf))
	for {
		if offset > bufLen || bufLen-offset < winSysProcInfoSize {
			return winSystemCswSnapshot{}, false
		}
		entry := buf[offset:]
		nextOff := uint64(binary.LittleEndian.Uint32(entry[winSysProcNextOff:]))
		numThreads := uint64(binary.LittleEndian.Uint32(entry[winSysProcNumThOff:]))
		entryPID := binary.LittleEndian.Uint64(entry[winSysProcPIDOff:])

		entryEnd := bufLen
		if nextOff != 0 {
			if nextOff < winSysProcInfoSize || nextOff > bufLen-offset {
				return winSystemCswSnapshot{}, false
			}
			entryEnd = offset + nextOff
		}
		if entryPID == pid {
			return parseWindowsProcessThreads(buf[offset:entryEnd], pid, numThreads, uiTID, renderTID)
		}
		if nextOff == 0 {
			return winSystemCswSnapshot{}, false
		}
		offset += nextOff
	}
}

func parseWindowsProcessThreads(entry []byte, pid, numThreads, uiTID, renderTID uint64) (winSystemCswSnapshot, bool) {
	availBytes := uint64(len(entry) - winSysProcInfoSize)
	if numThreads > availBytes/winSysThreadInfoSize {
		return winSystemCswSnapshot{}, false
	}
	var out winSystemCswSnapshot
	base := uint64(winSysProcInfoSize)
	for i := range numThreads {
		th := entry[base+i*winSysThreadInfoSize:]
		thPID := binary.LittleEndian.Uint64(th[winSysThreadPIDOff:])
		if thPID != pid {
			return winSystemCswSnapshot{}, false
		}
		thTID := binary.LittleEndian.Uint64(th[winSysThreadTIDOff:])
		csw := binary.LittleEndian.Uint32(th[winSysThreadCswOff:])
		out.processTotal += uint64(csw)
		if uiTID != 0 && thTID == uiTID {
			out.uiFound = true
			out.uiCsw = csw
		}
		if renderTID != 0 && thTID == renderTID {
			out.renderFound = true
			out.renderCsw = csw
		}
	}
	return out, true
}

func writeOSMetricsReport(w io.Writer, m osMetricsReport) {
	if !m.Available {
		return
	}
	p := m.Process
	if p.Available {
		fmt.Fprintf(w, "  os.process[%s]:", m.Platform)
		if p.CPUAvailable {
			fmt.Fprintf(w, " cpu=%.3f ms (user %.3f, sys %.3f)", p.TotalMS, p.UserMS, p.SysMS)
		}
		if p.WakeupsAvailable {
			fmt.Fprintf(w, " pkg_idle_wkups=%d intr_wkups=%d timer_bin1=%d timer_bin2=%d",
				p.PkgIdleWakeups, p.InterruptWakeups, p.TimerWakeupsBin1, p.TimerWakeupsBin2)
		}
		if p.ContextSwitchesAvailable {
			fmt.Fprintf(w, " csw=%d (vol %d, invol %d)",
				p.TotalContextSwitches, p.VoluntaryContextSwitches, p.InvoluntaryContextSwitches)
		}
		if p.CyclesAvailable {
			fmt.Fprintf(w, " cycles=%d", p.Cycles)
		}
		fmt.Fprintln(w)
	}
	writeThreadOSMetricsLine(w, "os.ui_thread", m.UIThread)
	if m.RenderThread.Available || m.RenderThread.TID != 0 || m.RenderThread.Error != "" {
		writeThreadOSMetricsLine(w, "os.render_thread", m.RenderThread)
	}
	if m.ThreadCPUWarn || m.ThreadContextSwitchWarn {
		fmt.Fprintf(w, "  os.thread_warn: cpu_above_%.3fms=%v csw_above_%d=%v\n",
			m.ThreadCPUWarnMS, m.ThreadCPUWarn, m.ThreadCswWarnThreshold, m.ThreadContextSwitchWarn)
	}
}

func writeThreadOSMetricsLine(w io.Writer, label string, tm threadOSMetrics) {
	if !tm.Available {
		if tm.Error != "" {
			fmt.Fprintf(w, "  %s: unavailable (%s)\n", label, tm.Error)
		}
		return
	}
	fmt.Fprintf(w, "  %s[tid=%d]:", label, tm.TID)
	if tm.CPUAvailable {
		if tm.CPUSplitAvailable {
			fmt.Fprintf(w, " cpu=%.3f ms (user %.3f, sys %.3f)", tm.TotalMS, tm.UserMS, tm.SysMS)
		} else {
			fmt.Fprintf(w, " cpu=%.3f ms", tm.TotalMS)
		}
	}
	if tm.ContextSwitchesAvailable {
		fmt.Fprintf(w, " csw=%d (vol %d, invol %d)",
			tm.TotalContextSwitches, tm.VoluntaryContextSwitches, tm.InvoluntaryContextSwitches)
	}
	if tm.CyclesAvailable {
		fmt.Fprintf(w, " cycles=%d", tm.Cycles)
	}
	fmt.Fprintln(w)
}
