//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"fmt"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform/linuxwpe"
)

type readyGLibTimer struct{ fakeWaylandGLibOps }

func (*readyGLibTimer) Prepare(uintptr, *int32) bool { return true }

func TestWaylandDispatchBatch(t *testing.T) {
	const limit = maxEventsPerQueue
	for _, burst := range [][2]int{
		{limit, limit}, {limit + 1, limit + 1}, {limit, limit + 1}, {2*limit + 1, 1},
	} {
		t.Run(fmt.Sprint(burst), func(t *testing.T) {
			var calls [2]int
			var cancels, flushes, timers, posted int
			h := &frameSignalHandler{}
			w := &window{handler: h}
			p := &Platform{
				feedbackQueue: 1, wake: [2]int{-1, -1}, windows: map[uintptr]*window{1: w},
				dispatchSingle: func(_, queue uintptr) int32 {
					calls[queue]++
					if burst[queue] == 0 {
						return 0
					}
					burst[queue]--
					return 1
				},
				client: &client{
					prepareRead:      func(uintptr) int32 { return -int32(burst[0]) },
					prepareReadQueue: func(_, q uintptr) int32 { return -int32(burst[q]) },
					cancelRead:       func(uintptr) { cancels++ },
					flush:            func(uintptr) int32 { flushes++; return 0 },
					fd:               func(uintptr) int32 { return -1 },
				},
			}
			timer := &readyGLibTimer{}
			timer.fd = -1
			timer.onDispatch = func() {
				timers++
				p.Post(func() { posted++ })
			}
			p.wpe = linuxwpe.NewTestManager(p.Post, timer)
			for turn := 1; burst != [2]int{}; turn++ {
				before := burst
				calls = [2]int{}
				cancels = 0
				w.pacing.request(time.Now().Add(-logicalInterval))
				p.iterate()
				for q, n := range before {
					if calls[q] != min(limit, n+1) || burst[q] != max(0, n-limit) {
						t.Fatalf("turn %d queue %d: %d events, %d calls, %d left", turn, q, n, calls[q], burst[q])
					}
				}
				// A busy main queue takes no reservation. A busy feedback queue
				// cancels the first. Empty queues cancel both after a timer wake.
				wantCancels := 0
				if burst[0] == 0 {
					wantCancels++
					if burst[1] == 0 {
						wantCancels++
					}
				}
				if p.err != nil || cancels != wantCancels || flushes != turn ||
					timers != turn || posted != turn-1 || len(h.frames) != turn {
					t.Fatalf("turn %d: err=%v cancels=%d flushes=%d timers=%d posted=%d frames=%d",
						turn, p.err, cancels, flushes, timers, posted, len(h.frames))
				}
			}
		})
	}
}

func TestWaylandDispatchBatchErrorAfterLimit(t *testing.T) {
	remaining := maxEventsPerQueue
	p := &Platform{
		client: &client{displayError: func(uintptr) int32 { return 0 }},
		dispatchSingle: func(_, _ uintptr) int32 {
			if remaining == 0 {
				return -1
			}
			remaining--
			return 1
		},
	}
	if !p.dispatchBatch(0) || remaining != 0 {
		t.Fatalf("first batch left %d events", remaining)
	}
	p.iterate()
	if p.err == nil {
		t.Fatal("next turn ignored the dispatch failure")
	}
}
