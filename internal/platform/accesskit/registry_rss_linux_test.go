//go:build linux && !android && (amd64 || arm64) && !cgo

package accesskit

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"testing"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	registryRSSWarmup    = 1000
	registryRSSRounds    = 4000
	registryRSSTail      = 2000
	registryRSSInterval  = 50
	registryRSSRepeats   = 3
	registryRSSLimit     = 0.1 // KiB per round over the last 2,000 of 5,000 rounds.
	registryLibcLimit    = 8 * 1024
	registryGoHeapLimit  = 64 * 1024
	registryThreadGrowth = 2 // Go may start more runtime threads after warm-up.
	registryNoTcache     = "glibc.malloc.tcache_count=0"
)

type registryMemorySample struct {
	rssKiB, anonymousKiB, threads    int
	goroutines, heapAlloc, heapInuse uint64
}

type registryRSSReader struct {
	rollup, status int
	buffer         [4096]byte
}

func TestUnixRegistryRSS(t *testing.T) {
	switch os.Getenv(unixTestEnv) {
	case "registry-rss-child":
		runRegistryRSSFixture(t, false)
		return
	case "registry-heap-child":
		runRegistryRSSFixture(t, true)
		return
	case "1":
	default:
		t.Skipf("set %s=1 on a private session bus", unixTestEnv)
	}
	for repeat := range registryRSSRepeats {
		for _, mode := range [...]string{"rebuild", "resident", "pending"} {
			t.Run(fmt.Sprintf("%s-%d", mode, repeat+1), func(t *testing.T) {
				measureRegistryRSS(t, mode, false)
			})
		}
	}
	for repeat := range registryRSSRepeats {
		t.Run(fmt.Sprintf("heap-%d", repeat+1), func(t *testing.T) {
			measureRegistryRSS(t, "rebuild", true)
		})
	}
}

func measureRegistryRSS(t *testing.T, mode string, activeHeap bool) {
	t.Helper()
	// The Go memory profiler's hash buckets grow as it samples new call
	// stacks. Disable this unrelated measurement artifact in the provider.
	debug := "memprofilerate=0"
	if inherited := os.Getenv("GODEBUG"); inherited != "" {
		debug = inherited + "," + debug
	}
	child := "registry-rss-child"
	env := []string{"MALLOC_ARENA_MAX=1", "GODEBUG=" + debug}
	var stderr io.Writer = os.Stderr
	var heapStats bytes.Buffer
	if activeHeap {
		child = "registry-heap-child"
		env = append(env, "GLIBC_TUNABLES="+registryNoTcache)
		heapStats.Grow(4096)
		stderr = &heapStats
	}
	totalRounds := registryRSSWarmup + registryRSSRounds
	f := startRegistryFixture(t, "TestUnixRegistryRSS", child, totalRounds, stderr, env...)
	if mode == "resident" {
		f.register()
		f.windows(2)
	}
	reader := registryRSSReader{
		rollup: openRegistryProc(t, f.cmd.Process.Pid, "smaps_rollup"),
		status: openRegistryProc(t, f.cmd.Process.Pid, "status"),
	}
	f.request('s', "sample ")
	if allocs := testing.AllocsPerRun(10, func() {
		if _, err := reader.read(); err != nil {
			t.Fatal(err)
		}
	}); allocs != 0 {
		t.Fatalf("RSS reader allocates %.2f times per read", allocs)
	}

	var samples [registryRSSRounds/registryRSSInterval + 1]registryMemorySample
	var cold registryMemorySample
	advance := func(round int) {
		switch mode {
		case "rebuild":
			f.rebuild()
		case "resident":
			f.windows(2)
		case "pending":
			f.windows(0)
		}
		if round%2 == 0 {
			f.request('g', "collected")
		}
	}
	for round := 0; round <= totalRounds; round++ {
		if round != 0 {
			advance(round)
		}
		if round%registryRSSInterval != 0 || round < registryRSSWarmup && !(activeHeap && round == 0) {
			continue
		}
		request := byte('s')
		if activeHeap && (round == 0 || round == registryRSSWarmup || round == totalRounds) {
			request = 'm'
		}
		line := f.request(request, "sample ")
		sample, err := reader.read()
		if err != nil {
			t.Fatal(err)
		}
		values := [...]*uint64{&sample.goroutines, &sample.heapAlloc, &sample.heapInuse}
		for _, value := range values {
			var raw []byte
			raw, line, _ = bytes.Cut(line, []byte(" "))
			*value, err = strconv.ParseUint(string(raw), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
		}
		f.checkConnections()
		t.Logf("RSS mode=%s round=%d rss_kib=%d anonymous_kib=%d threads=%d goroutines=%d heap_alloc=%d heap_inuse=%d",
			mode, round, sample.rssKiB, sample.anonymousKiB, sample.threads, sample.goroutines, sample.heapAlloc, sample.heapInuse)
		if round == 0 {
			cold = sample
			continue
		}
		samples[(round-registryRSSWarmup)/registryRSSInterval] = sample
	}
	f.finish()
	tailRSS, tailAnonymous := registryRSSSlopes(samples[(registryRSSRounds-registryRSSTail)/registryRSSInterval:])
	t.Logf("slope mode=%s tail_rss=%+.5f tail_anonymous=%+.5f KiB/round, zero sampler allocations", mode, tailRSS, tailAnonymous)
	if mode == "rebuild" && !activeHeap && tailRSS > registryRSSLimit {
		t.Errorf("rebuild tail RSS slope %+.5f KiB/round exceeds %.1f", tailRSS, registryRSSLimit)
	}
	if mode == "rebuild" {
		t.Logf("all %d retired adapter branches absent including warm-up", len(f.captured))
	}
	for i, sample := range samples {
		if sample.goroutines != 7 {
			t.Errorf("provider goroutines at round %d: got %d, want 7", registryRSSWarmup+i*registryRSSInterval, sample.goroutines)
			break
		}
	}
	baseline := samples[0].threads
	peak, peakRound := baseline, registryRSSWarmup
	if activeHeap && cold.threads > peak {
		peak, peakRound = cold.threads, 0
	}
	for i, sample := range samples {
		if sample.threads > peak {
			peak, peakRound = sample.threads, registryRSSWarmup+i*registryRSSInterval
		}
	}
	limit := baseline + registryThreadGrowth
	t.Logf("provider threads: warm-up=%d peak=%d (round %d) limit=%d", baseline, peak, peakRound, limit)
	if peak > limit {
		t.Errorf("provider threads at round %d: got %d, exceeds warm-up %d + %d", peakRound, peak, baseline, registryThreadGrowth)
	}
	if activeHeap {
		last := samples[len(samples)-1]
		libc := registryLibcInUse(t, heapStats.Bytes())
		goHeap := [3]uint64{cold.heapInuse, samples[0].heapInuse, last.heapInuse}
		libcDelta := libc[2] - libc[0]
		// Startup garbage collected during warm-up can skew the Go heap comparison.
		goDelta := int64(goHeap[2]) - int64(goHeap[1])
		t.Logf("active heap at rounds 0, %d, %d: libc_in_use=%v delta=%+d B, go_heap_inuse=%v warm_to_end=%+d B",
			registryRSSWarmup, totalRounds, libc, libcDelta, goHeap, goDelta)
		if libcDelta > registryLibcLimit {
			t.Errorf("libc in-use growth %d B exceeds %d B", libcDelta, registryLibcLimit)
		}
		if goDelta < -registryGoHeapLimit || goDelta > registryGoHeapLimit {
			t.Errorf("Go HeapInuse change from round %d to %d: %+d B exceeds ±%d B", registryRSSWarmup, totalRounds, goDelta, registryGoHeapLimit)
		}
	}
}

func registryRSSSlopes(series []registryMemorySample) (rss, anonymous float64) {
	midpoint := float64(len(series)-1) / 2
	var denominator float64
	for i, sample := range series {
		x := float64(i) - midpoint
		rss += x * float64(sample.rssKiB)
		anonymous += x * float64(sample.anonymousKiB)
		denominator += x * x
	}
	return rss / denominator / registryRSSInterval, anonymous / denominator / registryRSSInterval
}

func registryLibcInUse(t *testing.T, stats []byte) (totals [3]int64) {
	t.Helper()
	parts := bytes.Split(stats, []byte("Total (incl. mmap):"))
	if len(parts) != len(totals)+1 {
		t.Fatalf("expected %d malloc_stats totals: %s", len(totals), stats)
	}
	for i, part := range parts[1:] {
		_, rest, found := bytes.Cut(part, []byte("in use bytes"))
		line, _, _ := bytes.Cut(rest, []byte{'\n'})
		value, err := strconv.ParseInt(string(bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(line), []byte("=")))), 10, 64)
		if !found || err != nil || value <= 0 {
			t.Fatalf("invalid malloc_stats total: %s", part)
		}
		totals[i] = value
	}
	return totals
}

func openRegistryProc(t *testing.T, pid int, file string) int {
	t.Helper()
	fd, err := unix.Open(fmt.Sprintf("/proc/%d/%s", pid, file), unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return fd
}

func (r *registryRSSReader) read() (registryMemorySample, error) {
	n, err := unix.Pread(r.rollup, r.buffer[:], 0)
	if err != nil {
		return registryMemorySample{}, err
	}
	sample := registryMemorySample{
		rssKiB:       registryProcField(r.buffer[:n], "Rss:"),
		anonymousKiB: registryProcField(r.buffer[:n], "Anonymous:"),
	}
	n, err = unix.Pread(r.status, r.buffer[:], 0)
	if err != nil {
		return registryMemorySample{}, err
	}
	sample.threads = registryProcField(r.buffer[:n], "Threads:")
	if sample.rssKiB <= 0 || sample.anonymousKiB <= 0 || sample.threads <= 0 {
		return sample, fmt.Errorf("missing RSS, Anonymous or Threads in provider proc files: %+v", sample)
	}
	return sample, nil
}

func registryProcField(data []byte, name string) int {
	for len(data) != 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		raw, ok := bytes.CutPrefix(line, []byte(name))
		if !ok {
			continue
		}
		raw = bytes.TrimLeft(raw, " \t")
		var value int
		for _, digit := range raw {
			if digit < '0' || digit > '9' {
				break
			}
			value = value*10 + int(digit-'0')
		}
		return value
	}
	return 0
}

func runRegistryRSSFixture(t *testing.T, activeHeap bool) {
	if os.Getenv("MALLOC_ARENA_MAX") != "1" {
		t.Fatal("RSS provider must start with MALLOC_ARENA_MAX=1")
	}
	if runtime.MemProfileRate != 0 {
		t.Fatal("RSS provider must start with GODEBUG=memprofilerate=0")
	}
	if activeHeap && os.Getenv("GLIBC_TUNABLES") != registryNoTcache {
		t.Fatal("active heap provider must start with glibc tcache disabled")
	}
	libc, err := purego.Dlopen("libc.so.6", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(libc)
	trim, err := purego.Dlsym(libc, "malloc_trim")
	if err != nil {
		t.Fatal(err)
	}
	var mallocStats uintptr
	if activeHeap {
		mallocStats, err = purego.Dlsym(libc, "malloc_stats")
		if err != nil {
			t.Fatal(err)
		}
	}
	var output [96]byte
	var stats runtime.MemStats
	runRegistryFixture(t, func(request byte) {
		// Trim in the provider before the client reads its proc files. The
		// acknowledgement uses fixed storage even after an explicit GC.
		purego.SyscallN(trim, 0)
		if request == 'm' {
			purego.SyscallN(mallocStats)
		}
		runtime.ReadMemStats(&stats)
		reply := append(output[:0], "sample "...)
		reply = strconv.AppendUint(reply, uint64(runtime.NumGoroutine()), 10)
		reply = strconv.AppendUint(append(reply, ' '), stats.HeapAlloc, 10)
		reply = strconv.AppendUint(append(reply, ' '), stats.HeapInuse, 10)
		if _, err := os.Stdout.Write(append(reply, '\n')); err != nil {
			t.Fatal(err)
		}
	})
}
