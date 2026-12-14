package runlooptrace

import (
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
)

// Dist summarizes durations in milliseconds with nearest-rank percentiles,
// as profile-summary computes them.
type Dist struct {
	N                  int
	P50, P95, P99, Max float64
}

func distOf(v []float64) Dist {
	if len(v) == 0 {
		return Dist{}
	}
	s := slices.Sorted(slices.Values(v))
	p := func(q float64) float64 { return s[max(int(math.Ceil(q/100*float64(len(s))))-1, 0)] }
	return Dist{N: len(s), P50: p(50), P95: p(95), P99: p(99), Max: s[len(s)-1]}
}

func (d Dist) String() string {
	if d.N == 0 {
		return "none"
	}
	return fmt.Sprintf("P50 %.3f, P95 %.3f, P99 %.3f, max %.3f ms (n=%d)", d.P50, d.P95, d.P99, d.Max, d.N)
}

// Summary tells where scroll events waited in a trace. For each scroll
// event, with E its timestamp, D its scrollWheel: and W the last run loop
// wake at or before D, the event is
//   - Asleep if the main thread was asleep when it was stamped: the sleep
//     that W ended began at or before E;
//   - Pending if it was stamped before that sleep began: the main thread
//     went to sleep again without dispatching it, either because the event
//     had not reached the process yet or because AppKit left it queued;
//   - Awake if it was stamped after W: the main thread was running from
//     then until D.
type Summary struct {
	From, To float64 // the window analyzed, host seconds
	Records  int     // records in the window
	Dropped  uint64  // records the whole trace lost

	Wakes       int
	WakesByMode map[string]int

	Scrolls int
	Wait    Dist // E to D, every scroll event

	Asleep         int
	StampToWake    Dist // E to W
	WakeToDispatch Dist // W to D

	Pending     int
	PendingWoke int // pending events stamped before a wake that did not dispatch them
	// PendingWoke split by what those wakes did: one of them ran a frame
	// callback; otherwise one sent other events; otherwise none did either.
	PendingWokeTick, PendingWokeSend, PendingWokeEmpty int
	PendingToWake                                      Dist // E to W
	PendingSleepAge                                    Dist // E to the start of the sleep that W ended

	Awake       int
	AwakeBusy   Dist // E to D
	AwakeInTick int  // awake events stamped inside a frame callback

	NoWake int // no wake recorded at or before D

	WithTick       int  // scroll events dispatched in a wake that also ran a frame callback
	TickAfter      int  // of those, ones the frame callback followed
	DispatchToTick Dist // D to the frame callback that followed in the same wake

	SendToScroll Dist // sendEvent: to scrollWheel: for the same event
	Handler      Dist // scrollWheel: to the handler's return

	Frames      int
	TickToWait0 Dist // frame callback end to the next going-to-sleep, before the next callback
	Wait0Wait1  Dist // the BeforeWaiting observers between ours: Core Animation's commit, autorelease pools
	Sleep       Dist // going to sleep to the next wake
	NoSleep     int  // frames followed by another frame callback before any going-to-sleep
}

// Analyze summarizes the scroll events, wakes and frame callbacks of t
// that fall between host times from and to. It looks outside the window
// for the wakes and sleeps around them.
func Analyze(t *Trace, from, to float64) Summary {
	recs := slices.Clone(t.Records)
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].T < recs[j].T })
	s := Summary{From: from, To: to, Dropped: t.Dropped, WakesByMode: map[string]int{}}
	if len(recs) > 0 {
		s.From, s.To = max(from, recs[0].T), min(to, recs[len(recs)-1].T)
	}
	in := func(x float64) bool { return x >= from && x <= to }

	var at [numKinds][]float64
	var idx [numKinds][]int
	for i, r := range recs {
		at[r.Kind] = append(at[r.Kind], r.T)
		idx[r.Kind] = append(idx[r.Kind], i)
		if !in(r.T) {
			continue
		}
		s.Records++
		if r.Kind == Wake {
			s.Wakes++
			name := t.ModeName(r.Aux)
			if name == "" {
				name = "?"
			}
			s.WakesByMode[name]++
		}
	}
	// lastAt returns the index in at[k] of the last record at or before x,
	// or -1; firstAfter the index of the first record after x, or len.
	lastAt := func(k Kind, x float64) int { return sort.SearchFloat64s(at[k], math.Nextafter(x, math.Inf(1))) - 1 }
	firstAfter := func(k Kind, x float64) int { return lastAt(k, x) + 1 }
	inf := math.Inf(1)
	timeOr := func(k Kind, i int, or float64) float64 {
		if i < 0 || i >= len(at[k]) {
			return or
		}
		return at[k][i]
	}

	var wait, stampWake, wakeDispatch, pendWake, pendAge, busy, toTick, sendScroll, handler []float64
	ms := func(d float64) float64 { return d * 1000 }
	for n, i := range idx[Scroll] {
		r := recs[i]
		d, e := r.T, r.Arg
		if !in(d) {
			continue
		}
		s.Scrolls++
		wait = append(wait, ms(d-e))

		if j := lastAt(Send, d); j >= 0 && recs[idx[Send][j]].Arg == e {
			sendScroll = append(sendScroll, ms(d-at[Send][j]))
		}
		nextScroll := timeOr(Scroll, n+1, inf)
		if h := timeOr(Handled, firstAfter(Handled, d), inf); h < nextScroll {
			handler = append(handler, ms(h-d))
		}

		wi := lastAt(Wake, d)
		if wi < 0 {
			s.NoWake++
			continue
		}
		w := at[Wake][wi]
		sleep := timeOr(Wait1, lastAt(Wait1, w), math.Inf(-1))
		switch {
		case e >= w:
			s.Awake++
			busy = append(busy, ms(d-e))
			if ti := lastAt(Tick, e); ti >= 0 && timeOr(TickEnd, firstAfter(TickEnd, at[Tick][ti]), inf) > e {
				s.AwakeInTick++
			}
		case e >= sleep:
			s.Asleep++
			stampWake = append(stampWake, ms(w-e))
			wakeDispatch = append(wakeDispatch, ms(d-w))
		default:
			s.Pending++
			pendWake = append(pendWake, ms(w-e))
			pendAge = append(pendAge, ms(sleep-e))
			if wk := firstAfter(Wake, e); wk < wi {
				s.PendingWoke++
				// The wakes from wk up to W, each until the next wake.
				lo, hi := at[Wake][wk], w
				has := func(k Kind) bool { return timeOr(k, firstAfter(k, math.Nextafter(lo, math.Inf(-1))), inf) < hi }
				switch {
				case has(Tick):
					s.PendingWokeTick++
				case has(Send):
					s.PendingWokeSend++
				default:
					s.PendingWokeEmpty++
				}
			}
		}

		nextSleep := timeOr(Wait1, firstAfter(Wait1, d), inf)
		before := lastAt(Tick, d) >= 0 && at[Tick][lastAt(Tick, d)] >= w
		next := timeOr(Tick, firstAfter(Tick, d), inf)
		after := next < nextSleep
		if before || after {
			s.WithTick++
		}
		if after {
			s.TickAfter++
			toTick = append(toTick, ms(next-d))
		}
	}

	var tw0, w01, slept []float64
	for n, t0 := range at[Tick] {
		if !in(t0) {
			continue
		}
		s.Frames++
		nextTick := timeOr(Tick, n+1, inf)
		end := timeOr(TickEnd, firstAfter(TickEnd, t0), inf)
		if end >= nextTick {
			continue
		}
		w0 := timeOr(Wait0, firstAfter(Wait0, end), inf)
		if w0 >= nextTick {
			if nextTick < inf {
				s.NoSleep++
			}
			continue
		}
		tw0 = append(tw0, ms(w0-end))
		w1 := timeOr(Wait1, firstAfter(Wait1, w0), inf)
		if w1 == inf {
			continue
		}
		w01 = append(w01, ms(w1-w0))
		if wk := timeOr(Wake, firstAfter(Wake, w1), inf); wk < inf {
			slept = append(slept, ms(wk-w1))
		}
	}

	s.Wait, s.StampToWake, s.WakeToDispatch = distOf(wait), distOf(stampWake), distOf(wakeDispatch)
	s.PendingToWake, s.PendingSleepAge, s.AwakeBusy = distOf(pendWake), distOf(pendAge), distOf(busy)
	s.DispatchToTick, s.SendToScroll, s.Handler = distOf(toTick), distOf(sendScroll), distOf(handler)
	s.TickToWait0, s.Wait0Wait1, s.Sleep = distOf(tw0), distOf(w01), distOf(slept)
	return s
}

// Write writes s as text.
func (s Summary) Write(w io.Writer) {
	pct := func(n, of int) string {
		if of == 0 {
			return "0"
		}
		return fmt.Sprintf("%d (%.1f%%)", n, 100*float64(n)/float64(of))
	}
	secs := s.To - s.From
	fmt.Fprintf(w, "%d records in %.2f s (host time %.3f to %.3f), %d dropped in the whole trace\n",
		s.Records, secs, s.From, s.To, s.Dropped)
	rate := 0.0
	if secs > 0 {
		rate = float64(s.Wakes) / secs
	}
	fmt.Fprintf(w, "wakes: %d (%.1f/s)", s.Wakes, rate)
	modes := make([]string, 0, len(s.WakesByMode))
	for m := range s.WakesByMode {
		modes = append(modes, m)
	}
	slices.Sort(modes)
	for _, m := range modes {
		fmt.Fprintf(w, ", %s %d", m, s.WakesByMode[m])
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "scroll events: %d; stamp to scrollWheel: %v\n", s.Scrolls, s.Wait)
	fmt.Fprintf(w, "  asleep when stamped: %s\n", pct(s.Asleep, s.Scrolls))
	fmt.Fprintf(w, "    stamp to wake: %v\n", s.StampToWake)
	fmt.Fprintf(w, "    wake to scrollWheel: %v\n", s.WakeToDispatch)
	fmt.Fprintf(w, "  stamped before the last sleep: %s, %d of them before a wake that did not dispatch them\n",
		pct(s.Pending, s.Scrolls), s.PendingWoke)
	fmt.Fprintf(w, "    those wakes: %d ran a frame callback, %d sent other events, %d did neither\n",
		s.PendingWokeTick, s.PendingWokeSend, s.PendingWokeEmpty)
	fmt.Fprintf(w, "    stamp to wake: %v\n", s.PendingToWake)
	fmt.Fprintf(w, "    stamp to that sleep: %v\n", s.PendingSleepAge)
	fmt.Fprintf(w, "  awake: %s, %d stamped inside a frame callback\n", pct(s.Awake, s.Scrolls), s.AwakeInTick)
	fmt.Fprintf(w, "    stamp to scrollWheel: %v\n", s.AwakeBusy)
	if s.NoWake > 0 {
		fmt.Fprintf(w, "  no wake before: %d\n", s.NoWake)
	}
	fmt.Fprintf(w, "  in a wake with a frame callback: %s, followed by one: %d\n", pct(s.WithTick, s.Scrolls), s.TickAfter)
	fmt.Fprintf(w, "    scrollWheel: to that callback: %v\n", s.DispatchToTick)
	fmt.Fprintf(w, "  sendEvent: to scrollWheel: %v\n", s.SendToScroll)
	fmt.Fprintf(w, "  handler: %v\n", s.Handler)
	fmt.Fprintf(w, "frame callbacks: %d, %d followed by another before going to sleep\n", s.Frames, s.NoSleep)
	fmt.Fprintf(w, "  callback end to going to sleep: %v\n", s.TickToWait0)
	fmt.Fprintf(w, "  BeforeWaiting observers (commit, pools): %v\n", s.Wait0Wait1)
	fmt.Fprintf(w, "  sleep: %v\n", s.Sleep)
}
