//go:build ambimetalbench && ((darwin && arm64) || linux) && !ios && !android

package metalprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

type config struct{ Starts, Warmup, Frames, Cycles int }

type memory struct {
	GoHeapBytes   uint64
	PhysicalBytes uint64
	GPUBytes      *uint64
	Live, Created counts
}

var readMemory = func(testing.TB, webgpu.Device, *memory) {}

func snapshot(t testing.TB, s *session) memory {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	m := memory{GoHeapBytes: stats.HeapAlloc}
	var dev webgpu.Device
	if s != nil {
		dev = s.d.Device
		m.Live = s.d.live
		m.Created = s.d.created
	}
	readMemory(t, dev, &m)
	return m
}

type cycle struct {
	Startup                                                 startup
	Initialized, Ready, Warm, Peak, BeforeClose, AfterClose memory
	Frames                                                  []frameTime
	FPS                                                     float64
	Close                                                   time.Duration
}

type sample struct {
	Backend, Mode, Adapter string
	Idle                   memory
	Cycles                 []cycle
}

// Record maxima at observation points, not the sum of unified memory
// counters. Sample outside timed intervals to avoid charging instrumentation.
func (peak *memory) observe(m memory) {
	peak.GoHeapBytes = max(peak.GoHeapBytes, m.GoHeapBytes)
	peak.PhysicalBytes = max(peak.PhysicalBytes, m.PhysicalBytes)
	if m.GPUBytes != nil && (peak.GPUBytes == nil || *m.GPUBytes > *peak.GPUBytes) {
		peak.GPUBytes = m.GPUBytes
	}
	peak.Live = m.Live
	peak.Created = m.Created
}

func settings(profile string) config {
	if profile == "smoke" {
		return config{2, 2, 6, 3}
	}
	if profile != "full" {
		panic("profile must be full or smoke")
	}
	return config{20, 100, 1000, 10}
}

// Each invocation runs exactly one mode and backend in a fresh process.
// Only the release mode deliberately repeats open/draw/close in-process.
func TestBenchWorker(t *testing.T) {
	dst := os.Getenv("AMBI_PROBE_CHILD")
	if dst == "" {
		t.Skip("started by TestHeadlessSuite")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cfg := settings(os.Getenv("AMBI_PROBE_PROFILE"))
	out := sample{Backend: os.Getenv("AMBI_PROBE_BACKEND"), Mode: os.Getenv("AMBI_PROBE_MODE")}
	frames := workload()
	count := 1
	if out.Mode == "release" {
		count = cfg.Cycles
	}
	out.Cycles = make([]cycle, count)
	runtime.GC()
	out.Idle = snapshot(t, nil)
	for i := range out.Cycles {
		c := &out.Cycles[i]
		// Measure a complete cold first draw separately from phase timers.
		begin := time.Now()
		s := openSession(t, out.Backend, &c.Startup)
		// Do not interrupt cold-start samples with memory instrumentation.
		if out.Mode != "startup" {
			c.Initialized = snapshot(t, s)
		}
		first := s.frame(t, frames[0], false)
		c.Startup.FirstFrame = first.Total
		if out.Mode == "startup" {
			c.Startup.Total = time.Since(begin)
		}
		adapter := s.d.AdapterInfo()
		out.Adapter = adapter.Name
		if runtime.GOOS == "darwin" && (adapter.Backend != webgpu.BackendMetal || adapter.Software) {
			t.Fatalf("unexpected adapter %+v", adapter)
		}
		c.Ready = snapshot(t, s)
		read := out.Mode == "readback"
		if out.Mode != "startup" {
			for k := range cfg.Warmup {
				s.frame(t, frames[k%2], read)
			}
			c.Warm = snapshot(t, s)
			c.Peak.observe(c.Warm)
			if out.Mode != "release" {
				c.Frames = make([]frameTime, cfg.Frames)
				var total time.Duration
				for k := range c.Frames {
					v := s.frame(t, frames[k%2], read)
					c.Frames[k] = v
					total += v.Total
					if (k+1)%50 == 0 {
						c.Peak.observe(snapshot(t, s))
					}
				}
				c.FPS = float64(cfg.Frames) / total.Seconds()
			}
			if c.Warm.Created != s.d.created {
				t.Fatalf("persistent resource churn after warmup: %+v -> %+v", c.Warm.Created, s.d.created)
			}
		}
		c.BeforeClose = snapshot(t, s)
		c.Peak.observe(c.BeforeClose)
		start := time.Now()
		s.close(t)
		c.Close = time.Since(start)
		s = nil
		runtime.GC()
		c.AfterClose = snapshot(t, nil)
	}
	writeJSON(t, dst, out)
}

func writeJSON(t testing.TB, path string, v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}

type stats struct {
	N           int
	Median, P95 float64
}

func summarize(values []float64) stats {
	slices.Sort(values)
	n := len(values)
	return stats{n, (values[(n-1)/2] + values[n/2]) / 2, values[int(math.Ceil(float64(n)*0.95))-1]}
}

func TestProbeStats(t *testing.T) {
	if got := summarize([]float64{4, 1, 3, 2}); got != (stats{4, 2.5, 4}) {
		t.Fatal(got)
	}
	var v []float64
	for i := 1; i <= 20; i++ {
		v = append(v, float64(i))
	}
	if got := summarize(v); got != (stats{20, 10.5, 19}) {
		t.Fatal(got)
	}
}

type report struct {
	Go, OS, Arch string
	Config       config
	Results      []sample
	Summary      map[string]stats
}

func (r *report) summarize() {
	series := map[string][]float64{}
	for _, v := range r.Results {
		add := func(key string, x float64) {
			k := v.Backend + "/" + v.Mode + "/" + key
			series[k] = append(series[k], x)
		}
		for _, c := range v.Cycles {
			if v.Mode == "startup" {
				add("load_ns", float64(c.Startup.Load))
				add("device_queue_ns", float64(c.Startup.Device))
				add("context_pipelines_ns", float64(c.Startup.Pipelines))
				add("first_draw_ns", float64(c.Startup.FirstFrame))
				add("first_complete_ns", float64(c.Startup.Total))
			}
			if len(c.Frames) > 0 {
				for _, f := range c.Frames {
					add("cpu_submit_ns", float64(f.Submit))
					add("host_complete_ns", float64(f.Complete))
					add("total_ns", float64(f.Total))
				}
				add("serial_fps", c.FPS)
			}
			if v.Mode == "release" {
				add("close_ns", float64(c.Close))
			}
			for label, m := range map[string]memory{"initialized": c.Initialized, "first": c.Ready, "warm": c.Warm, "peak": c.Peak, "before_close": c.BeforeClose, "after_close": c.AfterClose} {
				if m.GoHeapBytes != 0 {
					add(label+"_go_heap_bytes", float64(m.GoHeapBytes))
				}
				if m.PhysicalBytes != 0 {
					add(label+"_physical_bytes", float64(m.PhysicalBytes))
				}
				if m.GPUBytes != nil {
					add(label+"_gpu_bytes", float64(*m.GPUBytes))
				}
			}
		}
		if v.Idle.PhysicalBytes != 0 {
			add("idle_physical_bytes", float64(v.Idle.PhysicalBytes))
		}
		add("idle_go_heap_bytes", float64(v.Idle.GoHeapBytes))
	}
	r.Summary = map[string]stats{}
	for key, values := range series {
		r.Summary[key] = summarize(values)
	}
}

func TestHeadlessSuite(t *testing.T) {
	path := os.Getenv("AMBI_PROBE_REPORT")
	if path == "" {
		t.Skip("use run-headless.sh")
	}
	if os.Getenv("AMBI_METAL_WINDOW") != "" {
		t.Fatal("window mode is not allowed")
	}
	cfg := settings(os.Getenv("AMBI_PROBE_PROFILE"))
	r := report{Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, Config: cfg}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"metal", "wgpu"}
	if runtime.GOOS == "linux" {
		names = []string{"wgpu"}
	}
	for _, n := range names {
		if openers[n] == nil {
			t.Fatalf("missing %s backend, check build tags", n)
		}
	}
	dir := t.TempDir()
	var adapter string
	idx := 0
	for _, mode := range []string{"startup", "draw", "readback", "release"} {
		rounds := 2
		if mode == "startup" {
			rounds = cfg.Starts
		}
		if mode == "release" {
			rounds = 1
		}
		for i := range rounds {
			for k := range names {
				name := names[(i+k)%len(names)]
				idx++
				dst := filepath.Join(dir, fmt.Sprintf("%03d.json", idx))
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				cmd := exec.CommandContext(ctx, exe, "-test.run=^TestBenchWorker$", "-test.timeout=175s")
				cmd.Env = append(os.Environ(), "AMBI_PROBE_CHILD="+dst, "AMBI_PROBE_BACKEND="+name, "AMBI_PROBE_MODE="+mode)
				log, err := cmd.CombinedOutput()
				cancel()
				if err != nil {
					t.Fatalf("%s/%s #%d: %v\n%s", name, mode, i, err, log)
				}
				data, err := os.ReadFile(dst)
				if err != nil {
					t.Fatal(err)
				}
				var v sample
				if err := json.Unmarshal(data, &v); err != nil {
					t.Fatal(err)
				}
				if v.Adapter == "" || adapter != "" && adapter != v.Adapter {
					t.Fatalf("adapter mismatch: %q vs %q", adapter, v.Adapter)
				}
				adapter = v.Adapter
				r.Results = append(r.Results, v)
			}
		}
	}
	r.summarize()
	writeJSON(t, path, r)
	t.Logf("%s: %d isolated runs, timing in ns, memory in bytes: %s", adapter, len(r.Results), path)
}

// For short, interactive runs. Use the isolated suite for comparisons.
func BenchmarkHeadless(b *testing.B) {
	for _, name := range []string{"metal", "wgpu"} {
		if openers[name] == nil {
			continue
		}
		for _, read := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/readback=%t", name, read), func(b *testing.B) {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				s := openSession(b, name, new(startup))
				defer s.close(b)
				frames := workload()
				for i := range 100 {
					s.frame(b, frames[i%2], read)
				}
				i := 0
				for b.Loop() {
					s.frame(b, frames[i%2], read)
					i++
				}
			})
		}
	}
}
