package main

// The load matrix (-matrix) judges the runs the e2e load tests recorded
// into AMBI_LOAD_OUT (D1170) against the performance targets of
// docs/ARCHITECTURE.md#performance-goals (D1484), by the rules of D1171.
// Every target of a load is 达标 (met), 超出 (exceeded) or 未测 (not
// measured, with the reason); the stutter rate is only reported.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	refreshCap     = 1000.0 / 120 // ms: faster displays are judged at 120 Hz
	refreshUnknown = 1000.0 / 60  // ms: an unknown refresh rate is judged at 60 Hz
	idleSettle     = 1500.0       // ms after the idle phase: past the scrollbar auto-hide fade (D1178)
	minIdleWindow  = 5000.0       // ms of idle window a run needs
	minFrames      = 100          // frames or continuous inputs an item needs
	minDiscrete    = 20           // discrete operations an item needs
	minStartups    = 10           // startup runs an item needs
	frozenMS       = 700.0
	discreteMS     = 100.0
	hangMS         = 250.0
	startupMS      = 400.0
	startupFailMS  = 1000.0
	gcShareLimit   = 5.0 // percent of busy CPU
	gcOverlapLimit = 0.1 // percent of produced frames
	stutterGood    = 5.0 // ms/s, Apple's "good"

	// The memory item (D1177) compares the first and the last fifth of a
	// measure window of at least longrunMinMS: each median may grow by
	// memoryGrowth plus a fixed slack.
	longrunMinMS = 25 * 60 * 1000.0
	memoryGrowth = 1.10
	heapSlack    = 4 << 20  // bytes
	rssSlack     = 16 << 20 // bytes
)

type verdict int

const (
	untested verdict = iota
	met
	exceeded
	reported
)

func (v verdict) String() string { return [...]string{"未测", "达标", "超出", "仅报告"}[v] }

// item is a row of the performance target table.
type item int

const (
	itemSteady item = iota
	itemRebuild
	itemRender
	itemContinuous
	itemDiscrete
	itemStartup
	itemIdle
	itemGCShare
	itemGCOverlap
	itemMemory
	itemStutter
)

func (i item) String() string {
	return [...]string{"稳态帧", "整树重建", "渲染执行器", "连续输入", "离散操作", "启动", "空闲", "GC 占 CPU", "GC 重叠慢帧", "内存", "卡顿率"}[i]
}

// matrixRow is a load of §4 of the performance draft: the internal/cmd/load
// loads that implement it, named as the e2e load tests name their run
// directories, and the targets they are judged by.
type matrixRow struct {
	row   string
	loads []string
	items []item
}

var (
	interactive = []item{itemSteady, itemRender, itemContinuous, itemGCShare, itemGCOverlap, itemIdle}
	keyboard    = []item{itemSteady, itemRender, itemDiscrete, itemGCShare, itemGCOverlap, itemIdle}
	scrolling   = []item{itemSteady, itemRender, itemContinuous, itemGCShare, itemGCOverlap, itemStutter, itemIdle}
)

var matrixRows = []matrixRow{
	{"启动", []string{"startup-hello", "startup-gallery"}, []item{itemStartup}},
	{"整树重建", []string{"rebuild"}, []item{itemRebuild, itemRender, itemGCShare, itemGCOverlap, itemIdle}},
	{"离散操作", []string{"discrete"}, []item{itemDiscrete, itemRender, itemGCShare, itemGCOverlap, itemIdle}},
	{"悬停与焦点", []string{"hover-tree"}, interactive},
	{"悬停与焦点", []string{"focus-form"}, keyboard}, // Tab is a discrete input (D1173)
	{"滚动", []string{"scroll-list", "scroll-log"}, scrolling},
	{"文字", []string{"textedit"}, interactive},
	{"动画", []string{"motion"}, []item{itemSteady, itemRender, itemGCShare, itemGCOverlap, itemStutter, itemIdle}},
	{"持续更新", []string{"trading"}, []item{itemSteady, itemRender, itemGCShare, itemGCOverlap, itemIdle}},
	{"窗口", []string{"resize"}, []item{itemSteady, itemRender, itemGCShare, itemGCOverlap, itemIdle}},
	{"空闲", []string{"idle"}, []item{itemIdle}},
	{"长跑", []string{"longrun"}, []item{itemMemory}},
	{"日期与时间控件", []string{"date-controls"}, []item{itemRebuild, itemSteady, itemDiscrete}},
	{"图片列表（ADR-045）", []string{"image-hot"}, []item{itemSteady, itemRender, itemGCShare, itemGCOverlap, itemStutter, itemIdle}},
}

// unlisted judges the loads matrixRows does not name.
var unlisted = []item{itemSteady, itemRender, itemGCShare, itemGCOverlap, itemIdle}

type span struct{ from, to float64 } // ms since the profile start

func (s span) has(ms float64) bool { return ms >= s.from && ms < s.to }

// matrixRun is one run directory, <load>-<n>.
type matrixRun struct {
	name     string
	info     map[string]string
	frames   *table
	samples  *table
	measure  []span
	idle     span // from the last idle phase to done or the profile end
	hasIdle  bool
	exact    *idleCounts // the load's own idle window counts; nil for none
	interval float64     // refresh_interval_ms of run.txt; 0 unknown
	rss      []rssSample
}

// idleCounts is an idle-end line: runtime.ReadMemStats differences the
// load runner took over its idle window (D1178).
type idleCounts struct {
	window                span
	bytes, allocs, cycles float64
}

// rssSample is a row of rss.csv, the resident set size the e2e driver
// sampled from outside the process (D1177).
type rssSample struct{ at, bytes float64 } // at: ms since the profile start

func readMatrixRun(dir string) (*matrixRun, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var sessions []string
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(dir, e.Name(), "run.txt")); e.IsDir() && err == nil {
			sessions = append(sessions, filepath.Join(dir, e.Name()))
		}
	}
	if len(sessions) != 1 {
		return nil, fmt.Errorf("%d profile sessions, want 1", len(sessions))
	}
	session := sessions[0]
	r := &matrixRun{name: filepath.Base(dir)}
	if r.info, _, err = readRunInfo(filepath.Join(session, "run.txt")); err != nil {
		return nil, err
	}
	start, err := time.Parse(time.RFC3339Nano, r.info["start"])
	if err != nil {
		return nil, fmt.Errorf("run.txt start: %w", err)
	}
	if r.frames, err = readTable(filepath.Join(session, "frames.csv")); err != nil {
		return nil, err
	}
	if r.samples, err = readTable(filepath.Join(session, "metrics.csv")); err != nil {
		return nil, err
	}
	if v, ok := parseNonNegative(r.info["refresh_interval_ms"]); ok {
		r.interval = v
	}
	if t, err := readTable(filepath.Join(dir, "rss.csv")); err == nil {
		for _, row := range t.rows {
			r.rss = append(r.rss, rssSample{t.num(row, "time_unix_ms") - float64(start.UnixMilli()), t.num(row, "rss_bytes")})
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	end := math.Inf(1)
	if d, err := time.ParseDuration(r.info["duration"]); err == nil {
		end = ms(d)
	}
	data, err := os.ReadFile(filepath.Join(dir, "phases.txt"))
	if err != nil {
		return nil, err
	}
	open := math.NaN()
	for line := range strings.Lines(string(data)) {
		name, at, ok := parsePhase(line)
		if !ok {
			continue
		}
		t := ms(at.Sub(start))
		switch name {
		case "measure":
			open = t
		case "measure-end":
			if !math.IsNaN(open) {
				r.measure = append(r.measure, span{open, t})
				open = math.NaN()
			}
		case "idle":
			r.idle.from, r.hasIdle = t, true
		case "idle-end":
			if r.exact, err = parseIdleEnd(line, start, t); err != nil {
				return nil, fmt.Errorf("phases.txt: %w", err)
			}
		case "done":
			end = min(end, t)
		}
	}
	if !math.IsNaN(open) {
		return nil, fmt.Errorf("phases.txt: measure at %.0f ms has no measure-end", open)
	}
	r.idle.to = end
	return r, nil
}

// parsePhase reads a "<driver>: phase=<name> at=<RFC 3339 time>" line;
// drivers may append further key=value fields.
func parsePhase(line string) (string, time.Time, bool) {
	_, rest, ok := strings.Cut(strings.TrimSpace(line), ": phase=")
	if !ok {
		return "", time.Time{}, false
	}
	name, at, ok := strings.Cut(rest, " at=")
	if !ok {
		return "", time.Time{}, false
	}
	at, _, _ = strings.Cut(at, " ")
	t, err := time.Parse(time.RFC3339Nano, at)
	return name, t, err == nil
}

// parseIdleEnd reads the fields of an idle-end line that ended at end ms.
func parseIdleEnd(line string, start time.Time, end float64) (*idleCounts, error) {
	fields := map[string]string{}
	for _, f := range strings.Fields(line) {
		if k, v, ok := strings.Cut(f, "="); ok {
			fields[k] = v
		}
	}
	settled, err := time.Parse(time.RFC3339Nano, fields["settled"])
	if err != nil {
		return nil, fmt.Errorf("idle-end settled: %w", err)
	}
	c := &idleCounts{window: span{ms(settled.Sub(start)), end}}
	for name, v := range map[string]*float64{"alloc_bytes": &c.bytes, "allocs": &c.allocs, "gc_cycles": &c.cycles} {
		n, err := strconv.ParseUint(fields[name], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("idle-end %s: %w", name, err)
		}
		*v = float64(n)
	}
	return c, nil
}

func ms(d time.Duration) float64 { return float64(d) / 1e6 }

// matrixLoad is the runs of one load.
type matrixLoad struct {
	name    string
	runs    []*matrixRun
	skipped []string // runs that could not be read, with the reason
}

// refresh returns the refresh interval the load is judged at: the shortest
// of its runs', at most 120 Hz, 60 Hz when no run knows its own.
func (l *matrixLoad) refresh() (float64, string) {
	iv, known := 0.0, 0
	for _, r := range l.runs {
		if r.interval > 0 {
			v := max(r.interval, refreshCap)
			if iv == 0 || v < iv {
				iv = v
			}
			known++
		}
	}
	switch {
	case known == 0:
		return refreshUnknown, fmt.Sprintf("%.3f ms（刷新率未知，按 60 Hz）", refreshUnknown)
	case known < len(l.runs):
		return iv, fmt.Sprintf("%.3f ms（%d 次运行刷新率未知）", iv, len(l.runs)-known)
	}
	return iv, fmt.Sprintf("%.3f ms", iv)
}

// measured returns col of the frames in the measure windows that keep
// accepts, skipping empty cells, and whether any run has the column.
func (l *matrixLoad) measured(col string, keep func(t *table, row []string) bool) ([]float64, bool) {
	var vals []float64
	hasCol := false
	for _, r := range l.runs {
		if _, ok := r.frames.columns[col]; ok {
			hasCol = true
		}
	}
	l.eachMeasured(func(t *table, row []string) {
		if _, ok := t.columns[col]; !ok || !keep(t, row) {
			return
		}
		if v, ok := parseNonNegative(t.str(row, col)); ok {
			vals = append(vals, v)
		}
	})
	slices.Sort(vals)
	return vals, hasCol
}

// eachMeasured calls fn with every frame in the measure windows.
func (l *matrixLoad) eachMeasured(fn func(t *table, row []string)) {
	for _, r := range l.runs {
		t := r.frames
		for _, row := range t.rows {
			at := t.num(row, "t_ms")
			if slices.ContainsFunc(r.measure, func(s span) bool { return s.has(at) }) {
				fn(t, row)
			}
		}
	}
}

func isDiscreteFlush(t *table, row []string) bool { return t.str(row, "discrete_flush") == "1" }
func produced(t *table, row []string) bool {
	return t.str(row, "kind") != "none" && !isDiscreteFlush(t, row)
}
func builds(t *table, row []string) bool {
	return t.str(row, "kind") == "build" && !isDiscreteFlush(t, row)
}
func anyFrame(*table, []string) bool { return true }

// judgment is one target of one load.
type judgment struct {
	verdict              verdict
	value, target, notes string
}

func distribution(sorted []float64) string {
	return fmt.Sprintf("P95 %.3f ms（P50 %.3f，P99 %.3f，n=%d）",
		percentile(sorted, 95), percentile(sorted, 50), percentile(sorted, 99), len(sorted))
}

func countAbove(sorted []float64, limit float64) int {
	i, _ := slices.BinarySearch(sorted, math.Nextafter(limit, math.Inf(1)))
	return len(sorted) - i
}

func share(n, of int) float64 { return 100 * float64(n) / math.Max(1, float64(of)) }

// atMost judges the P95 of sorted against limit.
func atMost(sorted []float64, limit float64, need int, what string) judgment {
	j := judgment{target: fmt.Sprintf("P95 ≤ %.3f ms", limit)}
	if len(sorted) < need {
		j.notes = fmt.Sprintf("测量区间内%s %d 个，少于 %d", what, len(sorted), need)
		return j
	}
	j.value = distribution(sorted)
	j.verdict = met
	if percentile(sorted, 95) > limit {
		j.verdict = exceeded
	}
	return j
}

func (l *matrixLoad) judge(it item, iv float64) judgment {
	switch it {
	case itemSteady:
		vals, _ := l.measured("frame_ms", produced)
		j := atMost(vals, iv/2, minFrames, "产出帧")
		var notes []string
		if j.value != "" {
			notes = append(notes, fmt.Sprintf("慢帧（> %.3f ms）%.2f%%", iv, share(countAbove(vals, iv), len(vals))))
		} else if j.notes != "" {
			notes = append(notes, j.notes)
		}
		if flushes, _ := l.measured("frame_ms", isDiscreteFlush); len(flushes) > 0 {
			notes = append(notes, fmt.Sprintf("同拍离散冲刷 %d 次（P95 %.3f ms，不计入稳态）", len(flushes), percentile(flushes, 95)))
		}
		j.notes = strings.Join(notes, "；")
		return j
	case itemRebuild:
		vals, _ := l.measured("frame_ms", builds)
		j := atMost(vals, iv, minFrames, "构建帧")
		if j.value != "" {
			j.notes = fmt.Sprintf("冻结帧（> %.0f ms）%d 个", frozenMS, countAbove(vals, frozenMS))
		}
		return j
	case itemRender:
		vals, _ := l.measured("render_ms", produced)
		j := atMost(vals, iv/2, minFrames, "产出帧")
		if acquire, _ := l.measured("acquire_ms", produced); len(acquire) > 0 && j.value != "" {
			j.notes = fmt.Sprintf("acquire_ms P95 %.3f ms", percentile(acquire, 95))
		}
		return j
	case itemContinuous:
		return l.continuous(iv)
	case itemDiscrete:
		j := l.input("input_discrete_ms", discreteMS, minDiscrete, "离散操作")
		if j.value != "" {
			vals, _ := l.measured("input_discrete_ms", anyFrame)
			j.notes = fmt.Sprintf("挂起（> %.0f ms）%d 次", hangMS, countAbove(vals, hangMS))
		}
		return j
	case itemStartup:
		return l.startup()
	case itemIdle:
		return l.idle()
	case itemGCShare:
		return l.gcShare()
	case itemGCOverlap:
		vals, _ := l.measured("frame_ms", produced)
		j := judgment{target: fmt.Sprintf("≤ %.1f%%", gcOverlapLimit)}
		if len(vals) < minFrames {
			j.notes = fmt.Sprintf("测量区间内产出帧 %d 个，少于 %d", len(vals), minFrames)
			return j
		}
		overlap, _ := l.measured("frame_ms", func(t *table, row []string) bool {
			return produced(t, row) && t.num(row, "gc_pauses") > 0 && t.num(row, "frame_ms") > iv
		})
		p := share(len(overlap), len(vals))
		j.value = fmt.Sprintf("%.2f%%（%d / %d）", p, len(overlap), len(vals))
		j.notes = fmt.Sprintf("超出 %.3f ms 且帧内有 GC 停顿", iv)
		j.verdict = met
		if p > gcOverlapLimit {
			j.verdict = exceeded
		}
		return j
	case itemMemory:
		return l.memory()
	case itemStutter:
		vals, _ := l.measured("frame_ms", produced)
		j := judgment{target: fmt.Sprintf("< %.0f ms/s 良好", stutterGood)}
		if len(vals) < minFrames {
			j.notes = fmt.Sprintf("测量区间内产出帧 %d 个，少于 %d", len(vals), minFrames)
			return j
		}
		var over, seconds float64
		for _, v := range vals {
			over += max(0, v-iv)
		}
		for _, r := range l.runs {
			for _, s := range r.measure {
				seconds += (s.to - s.from) / 1000
			}
		}
		j.verdict = reported
		j.value = fmt.Sprintf("%.2f ms/s", over/math.Max(seconds, 1e-9))
		return j
	}
	panic("unknown item")
}

func (l *matrixLoad) input(col string, limit float64, need int, what string) judgment {
	vals, hasCol := l.measured(col, anyFrame)
	if !hasCol {
		return judgment{target: fmt.Sprintf("P95 ≤ %.3f ms", limit), notes: "frames.csv 没有 " + col + " 列（1c，D1166）"}
	}
	return atMost(vals, limit, need, what)
}

// continuous judges continuous input from its dispatch, as GPUI does
// (D3524): the platform holds events back to the next frame on its own
// (D3523), so that wait is reported, not judged. A frame's dispatch
// latency is its earliest continuous input's handoff latency less the
// wait input_wait_ms gives for the frame's earliest input. Frames whose
// earliest input may be discrete carry another input's wait and are
// skipped; an empty wait means the input fell back to its dispatch time,
// so its handoff latency already starts there.
func (l *matrixLoad) continuous(iv float64) judgment {
	target := fmt.Sprintf("P95 ≤ %.3f ms", iv)
	if _, has := l.measured("input_continuous_ms", anyFrame); !has {
		return judgment{target: target, notes: "frames.csv 没有 input_continuous_ms 列（1c，D1166）"}
	}
	var dispatch, event, wait []float64
	frames, skipped := 0, 0
	l.eachMeasured(func(t *table, row []string) {
		c, ok := parseNonNegative(t.str(row, "input_continuous_ms"))
		if !ok {
			return
		}
		frames++
		event = append(event, c)
		if d, ok := parseNonNegative(t.str(row, "input_discrete_ms")); ok && d >= c {
			skipped++
			return
		}
		w, ok := parseNonNegative(t.str(row, "input_wait_ms"))
		if !ok {
			dispatch = append(dispatch, c)
			return
		}
		dispatch = append(dispatch, max(c-w, 0))
		wait = append(wait, w)
	})
	slices.Sort(dispatch)
	slices.Sort(event)
	slices.Sort(wait)
	j := atMost(dispatch, iv, minFrames, "从派发起算的连续输入")
	var notes []string
	if j.value != "" {
		j.value = "从派发起算 " + j.value
		notes = append(notes, fmt.Sprintf("从事件时间起算 P95 %.3f ms（P50 %.3f）", percentile(event, 95), percentile(event, 50)))
		if len(wait) > 0 {
			notes = append(notes, fmt.Sprintf("派发等待（input_wait_ms）P50 %.3f、P95 %.3f ms", percentile(wait, 50), percentile(wait, 95)))
		}
	} else if j.notes != "" {
		notes = append(notes, j.notes)
	}
	if skipped > 0 {
		s := fmt.Sprintf("最早输入可能是离散操作、跳过的帧 %d / %d", skipped, frames)
		if float64(skipped) > 0.1*float64(frames) {
			s = "口径不可靠：" + s
		}
		notes = append(notes, s)
	}
	j.notes = strings.Join(notes, "；")
	return j
}

func (l *matrixLoad) startup() judgment {
	var vals []float64
	for _, r := range l.runs {
		if v, ok := parseNonNegative(r.info["startup_ms"]); ok {
			vals = append(vals, v)
		}
	}
	slices.Sort(vals)
	j := judgment{target: fmt.Sprintf("P95 ≤ %.0f ms", startupMS)}
	if len(vals) < minStartups {
		j.notes = fmt.Sprintf("有 startup_ms 的运行 %d 次，少于 %d", len(vals), minStartups)
		return j
	}
	j.value = distribution(vals)
	j.notes = fmt.Sprintf("不合格（> %.0f ms）%d 次", startupFailMS, countAbove(vals, startupFailMS))
	j.verdict = met
	if percentile(vals, 95) > startupMS {
		j.verdict = exceeded
	}
	return j
}

// idle checks each run's idle tail after idleSettle: no frame or empty
// frame attempt, and no allocation or GC cycle. The allocations are the
// idle-end line's runtime.ReadMemStats differences over the load runner's
// own window (D1178); runs without one fall back to the first and the last
// metrics.csv sample inside the tail, which runtime/metrics updates only
// as spans leave the per-P caches. The frames before idleSettle, such as
// a scrollbar fading out, are an animation ending rather than idle; they
// are only reported, with their own allocation.
func (l *matrixLoad) idle() judgment {
	j := judgment{target: "0 帧，零分配，零次 GC"}
	var frames, attempts, settling int
	var allocs, objects, cycles, seconds, busy, busySeconds, settleAlloc, settleLast float64
	tails, counted, exact := 0, 0, 0
	for _, r := range l.runs {
		w := span{r.idle.from + idleSettle, r.idle.to}
		if !r.hasIdle || w.to-w.from < minIdleWindow {
			continue
		}
		tails++
		settle := span{r.idle.from, w.from}
		for _, row := range r.frames.rows {
			at := r.frames.num(row, "t_ms")
			isProduced := r.frames.str(row, "kind") != "none"
			switch {
			case w.has(at) && isProduced:
				frames++
			case w.has(at):
				attempts++
			case settle.has(at) && isProduced:
				settling++
				settleAlloc += r.frames.num(row, "alloc_bytes")
				settleLast = max(settleLast, at-settle.from)
			}
		}
		first, last := sampleBounds(r.samples, w)
		d := func(name string) float64 { return r.samples.num(last, name) - r.samples.num(first, name) }
		if first != nil {
			busy += d("/cpu/classes/total:cpu-seconds") - d("/cpu/classes/idle:cpu-seconds")
			busySeconds += d("t_s")
		}
		switch {
		case r.exact != nil:
			counted++
			exact++
			allocs += r.exact.bytes
			objects += r.exact.allocs
			cycles += r.exact.cycles
			seconds += (r.exact.window.to - r.exact.window.from) / 1000
		case first != nil:
			counted++
			allocs += d("/gc/heap/allocs:bytes")
			cycles += d("/gc/cycles/total:gc-cycles")
			seconds += d("t_s")
		}
	}
	if tails == 0 {
		j.notes = fmt.Sprintf("没有 ≥ %g s 的空闲尾段", (minIdleWindow+idleSettle)/1000)
		return j
	}
	j.value = fmt.Sprintf("帧 %d，空帧 %d", frames, attempts)
	if counted > 0 {
		j.value += "，分配 " + formatBytes(allocs)
		if exact > 0 {
			j.value += fmt.Sprintf("（%.0f 个对象）", objects)
		}
		j.value += fmt.Sprintf("，GC %.0f 次（%.1f s）", cycles, seconds)
	}
	if busySeconds > 0 {
		j.notes = fmt.Sprintf("Go 估计的忙 CPU %.1f ms/10 s；", 1e4*busy/busySeconds)
	}
	j.notes += fmt.Sprintf("%d 次运行，稳定 %.0f ms 后起算", tails, idleSettle)
	if approximate := counted - exact; approximate > 0 {
		j.notes += fmt.Sprintf("；%d 次运行没有 idle-end，分配与 GC 取自 metrics.csv（小对象按 span 批量计入，只是近似）", approximate)
	}
	if settling > 0 {
		j.notes += fmt.Sprintf("；稳定前 %d 帧（不计入），最晚在 idle 后 %.0f ms，帧内分配 %s",
			settling, settleLast, formatBytes(settleAlloc))
	}
	switch {
	case frames > 0 || attempts > 0 || allocs > 0 || objects > 0 || cycles > 0:
		j.verdict = exceeded
	case counted < tails:
		j.notes = "空闲尾段缺 idle-end 且 metrics.csv 样本不足；" + j.notes
	default:
		j.verdict = met
	}
	return j
}

// memory compares the median live heap (metrics.csv) and resident set
// size (rss.csv) of the first and the last fifth of every measure window
// of at least longrunMinMS (D1177).
func (l *matrixLoad) memory() judgment {
	j := judgment{target: fmt.Sprintf("首末五分之一中位数增长 ≤ ×%.2f + %d MiB（存活堆）、%d MiB（常驻内存）",
		memoryGrowth, heapSlack>>20, rssSlack>>20)}
	var values []string
	windows, heapOver, rssOver, rssMissing := 0, false, false, false
	for _, r := range l.runs {
		for _, s := range r.measure {
			if s.to-s.from < longrunMinMS {
				continue
			}
			fifth := (s.to - s.from) / 5
			early, late := span{s.from, s.from + fifth}, span{s.to - fifth, s.to}
			h0, h1 := sampleMedian(r.samples, early), sampleMedian(r.samples, late)
			if math.IsNaN(h0) || math.IsNaN(h1) {
				continue
			}
			windows++
			heapOver = heapOver || h1 > h0*memoryGrowth+heapSlack
			v := fmt.Sprintf("存活堆 %.1f → %.1f MiB", h0/(1<<20), h1/(1<<20))
			r0, r1 := rssMedian(r.rss, early), rssMedian(r.rss, late)
			if math.IsNaN(r0) || math.IsNaN(r1) {
				rssMissing = true
			} else {
				rssOver = rssOver || r1 > r0*memoryGrowth+rssSlack
				v += fmt.Sprintf("，常驻内存 %.1f → %.1f MiB", r0/(1<<20), r1/(1<<20))
			}
			values = append(values, v)
		}
	}
	if windows == 0 {
		j.notes = fmt.Sprintf("没有 ≥ %.0f 分钟且有 metrics.csv 样本的测量区间（AMBI_LOAD_LONGRUN=1）", longrunMinMS/60000)
		return j
	}
	j.value = strings.Join(values, "；")
	switch {
	case heapOver || rssOver:
		j.verdict = exceeded
	case rssMissing:
		j.notes = "没有 rss.csv 样本，常驻内存未测"
	default:
		j.verdict = met
	}
	return j
}

// sampleMedian is the median live heap of the metrics.csv samples in w,
// NaN without any.
func sampleMedian(t *table, w span) float64 {
	var vals []float64
	for _, row := range t.rows {
		if w.has(1000 * t.num(row, "t_s")) {
			vals = append(vals, t.num(row, "/gc/heap/live:bytes"))
		}
	}
	return median(vals)
}

// rssMedian is the median resident set size of the samples in w, NaN
// without any.
func rssMedian(samples []rssSample, w span) float64 {
	var vals []float64
	for _, s := range samples {
		if w.has(s.at) {
			vals = append(vals, s.bytes)
		}
	}
	return median(vals)
}

func median(vals []float64) float64 {
	if len(vals) == 0 {
		return math.NaN()
	}
	slices.Sort(vals)
	return percentile(vals, 50)
}

// sampleBounds returns the first and the last metrics.csv sample inside
// w, nil without two.
func sampleBounds(t *table, w span) (first, last []string) {
	i, j := -1, -1
	for k, row := range t.rows {
		if at := 1000 * t.num(row, "t_s"); at >= w.from && at <= w.to {
			if i < 0 {
				i = k
			}
			j = k
		}
	}
	if i < 0 || i == j {
		return nil, nil
	}
	return t.rows[i], t.rows[j]
}

// gcShare is the GC CPU time over the busy CPU time (total minus idle)
// between the first and the last sample of each measure window, both
// without idle-priority mark work, which runs only on Ps that would
// otherwise be idle (D1178, D3520). The notes keep the share with idle
// mark and the idle mark share. Runs recorded before the idle mark
// column existed are judged on the share with idle mark, which is never
// smaller.
func (l *matrixLoad) gcShare() judgment {
	const idleMarkName = "/cpu/classes/gc/mark/idle:cpu-seconds"
	j := judgment{target: fmt.Sprintf("≤ %.0f%%（扣除空闲标记）", gcShareLimit)}
	var gc, idleMark, busy, cycles, seconds float64
	hasIdleMark := len(l.runs) > 0
	for _, r := range l.runs {
		if _, ok := r.samples.columns[idleMarkName]; !ok {
			hasIdleMark = false
		}
		for _, s := range r.measure {
			first, last := sampleBounds(r.samples, s)
			if first == nil {
				continue
			}
			d := func(name string) float64 { return r.samples.num(last, name) - r.samples.num(first, name) }
			gc += d("/cpu/classes/gc/total:cpu-seconds")
			idleMark += d(idleMarkName)
			busy += d("/cpu/classes/total:cpu-seconds") - d("/cpu/classes/idle:cpu-seconds")
			cycles += d("/gc/cycles/total:gc-cycles")
			seconds += d("t_s")
		}
	}
	if seconds == 0 || busy <= 0 {
		j.notes = "测量区间内的 metrics.csv 样本不足"
		return j
	}
	total := 100 * gc / busy
	p := total
	j.notes = fmt.Sprintf("GC %.0f 次，样本 %.1f s", cycles, seconds)
	if hasIdleMark {
		if busy <= idleMark {
			j.notes += "；扣除空闲标记后没有忙碌 CPU"
			return j
		}
		p = 100 * (gc - idleMark) / (busy - idleMark)
		j.notes += fmt.Sprintf("；含空闲标记 %.2f%%，空闲标记占 %.2f%%", total, 100*idleMark/busy)
	} else {
		j.notes += "；没有空闲标记列，按含空闲标记的占比判"
	}
	j.value = fmt.Sprintf("%.2f%%", p)
	j.verdict = met
	if p > gcShareLimit {
		j.verdict = exceeded
	}
	return j
}

// readMatrix reads the run directories in dir by load.
func readMatrix(dir string) (map[string]*matrixLoad, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	loads := map[string]*matrixLoad{}
	for _, e := range entries {
		i := strings.LastIndexByte(e.Name(), '-')
		if !e.IsDir() || i <= 0 {
			continue
		}
		if _, err := strconv.ParseUint(e.Name()[i+1:], 10, 32); err != nil {
			continue
		}
		name := e.Name()[:i]
		l := loads[name]
		if l == nil {
			l = &matrixLoad{name: name}
			loads[name] = l
		}
		r, err := readMatrixRun(filepath.Join(dir, e.Name()))
		if err != nil {
			l.skipped = append(l.skipped, fmt.Sprintf("%s：%v", e.Name(), err))
			continue
		}
		l.runs = append(l.runs, r)
	}
	return loads, nil
}

// matrix writes the load matrix of the runs in dir as Markdown.
func matrix(w io.Writer, dir string) error {
	loads, err := readMatrix(dir)
	if err != nil {
		return err
	}
	rows := slices.Clone(matrixRows)
	listed := map[string]bool{}
	for _, row := range rows {
		for _, name := range row.loads {
			listed[name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(loads)) {
		if !listed[name] {
			rows = append(rows, matrixRow{"（未登记）", []string{name}, unlisted})
		}
	}
	fmt.Fprintf(w, "# 负载矩阵\n\n%s。目标见 docs/ARCHITECTURE.md 性能目标（D1484），判定口径见 D1171。\n\n", dir)
	fmt.Fprintln(w, "| 负载 | 程序 | 运行 | 刷新间隔 | 项 | 判定 | 实测 | 目标 | 说明 |")
	fmt.Fprintln(w, "| --- | --- | ---: | --- | --- | --- | --- | --- | --- |")
	var counts [4]int
	var skipped []string
	for _, row := range rows {
		for _, name := range row.loads {
			l := loads[name]
			if l == nil {
				l = &matrixLoad{name: name}
			}
			skipped = append(skipped, l.skipped...)
			iv, ivText := l.refresh()
			if len(l.runs) == 0 {
				ivText = "—"
			}
			for _, it := range row.items {
				j := judgment{notes: "未运行"}
				if len(l.runs) > 0 {
					j = l.judge(it, iv)
				}
				counts[j.verdict]++
				fmt.Fprintf(w, "| %s | %s | %d | %s | %s | %s | %s | %s | %s |\n", row.row, name, len(l.runs), ivText,
					it, j.verdict, dash(j.value), dash(j.target), dash(markdownCell(j.notes)))
			}
		}
	}
	fmt.Fprintf(w, "\n达标 %d 项，超出 %d 项，未测 %d 项，仅报告 %d 项。\n", counts[met], counts[exceeded], counts[untested], counts[reported])
	if len(skipped) > 0 {
		fmt.Fprintln(w, "\n未能读取的运行：")
		fmt.Fprintln(w)
		for _, s := range skipped {
			fmt.Fprintf(w, "- %s\n", s)
		}
	}
	fmt.Fprintln(w, "\n## 运行环境\n\n| 运行 | os | go | gomaxprocs | 执行器 | 修订 | 帧 | startup_ms |\n| --- | --- | --- | ---: | --- | --- | ---: | ---: |")
	for _, name := range slices.Sorted(maps.Keys(loads)) {
		for _, r := range loads[name].runs {
			rev := r.info["vcs.revision"]
			if len(rev) > 10 {
				rev = rev[:10]
			}
			if r.info["vcs.modified"] == "true" {
				rev += "+"
			}
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", r.name, dash(r.info["os"]), dash(r.info["go"]),
				dash(r.info["gomaxprocs"]), dash(r.info["render_executor"]), dash(rev), dash(r.info["frames"]), dash(r.info["startup_ms"]))
		}
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
