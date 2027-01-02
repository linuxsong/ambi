package idleprobe

import (
	"errors"
	"strings"
)

// ErrUnavailable reports that idle probing is only compiled into -tags ambi_metrics builds.
var ErrUnavailable = errors.New("idleprobe: requires -tags ambi_metrics")

// ExternalEventMask classifies platform or OS events that reached the app from
// outside while an idle window was measured.
type ExternalEventMask uint64

const (
	ExtEventPointer ExternalEventMask = 1 << iota
	ExtEventKey
	ExtEventScroll
	ExtEventFocus
	ExtEventVisibility
	ExtEventResizeMove
	ExtEventContentLost
	ExtEventAccessibility
	ExtEventDrag
	ExtEventAppLifecycle
	ExtEventSystemPref
)

var externalEventNames = [...]string{
	"pointer", "key", "scroll", "focus", "visibility", "resize_move",
	"content_lost", "accessibility", "drag", "app_lifecycle", "system_pref",
}

// ExternalEventKindCount is the number of ExternalEventMask bits; kind i is
// bit 1<<i and Snapshot.ExternalEventKinds[i].
const ExternalEventKindCount = len(externalEventNames)

// String returns a comma-separated description of the set bits.
func (m ExternalEventMask) String() string {
	var b strings.Builder
	for i, name := range externalEventNames {
		if m&(1<<i) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(name)
	}
	return b.String()
}

// Snapshot is a point-in-time reading of the idle probe counters and of
// runtime.MemStats, read after the runtime flushed every per-P allocation
// cache so small and tiny allocations are counted exactly.
type Snapshot struct {
	TimestampNano          int64                          `json:"timestamp_nano"`
	PlatformFrameCallbacks uint64                         `json:"platform_frame_callbacks"`
	FrameRequests          uint64                         `json:"frame_requests"`
	TimerWakeups           uint64                         `json:"timer_wakeups"`
	PostWakeups            uint64                         `json:"post_wakeups"`
	ProduceFrames          uint64                         `json:"produce_frames"`
	WSIPresents            uint64                         `json:"wsi_presents"`
	AllocBytes             uint64                         `json:"alloc_bytes"`     // MemStats.TotalAlloc
	Mallocs                uint64                         `json:"mallocs"`         // MemStats.Mallocs, tiny allocations included
	NumGC                  uint64                         `json:"gc_cycles"`       // MemStats.NumGC
	ExternalEvents         uint64                         `json:"external_events"` // sum of ExternalEventKinds
	ExternalEventKinds     [ExternalEventKindCount]uint64 `json:"external_event_kinds"`
	RuntimeErrors          uint64                         `json:"runtime_errors"`
}

// CountersEqual reports whether every counter and memory field except
// TimestampNano matches without allocating.
func (s Snapshot) CountersEqual(other Snapshot) bool {
	s.TimestampNano, other.TimestampNano = 0, 0
	return s == other
}

// Delta is the difference between two idle probe snapshots.
type Delta struct {
	DurationMS             float64 `json:"duration_ms"`
	PlatformFrameCallbacks uint64  `json:"platform_frame_callbacks"`
	FrameRequests          uint64  `json:"frame_requests"`
	TimerWakeups           uint64  `json:"timer_wakeups"`
	PostWakeups            uint64  `json:"post_wakeups"`
	ProduceFrames          uint64  `json:"produce_frames"`
	WSIPresents            uint64  `json:"wsi_presents"`
	AllocBytes             uint64  `json:"alloc_bytes"`
	Mallocs                uint64  `json:"mallocs"`
	NumGC                  uint64  `json:"gc_cycles"`
	ExternalEvents         uint64  `json:"external_events"`
	ExternalEventMask      uint64  `json:"external_event_mask"`
	ExternalEventNames     string  `json:"external_event_names,omitempty"`
	RuntimeErrors          uint64  `json:"runtime_errors"`
}

// Diff returns end - start for every counter, clamping decreases to 0.
func Diff(start, end Snapshot) Delta {
	sub := func(a, b uint64) uint64 {
		if b >= a {
			return b - a
		}
		return 0
	}
	var durationMS float64
	if end.TimestampNano > start.TimestampNano {
		durationMS = float64(end.TimestampNano-start.TimestampNano) / 1e6
	}
	var external uint64
	var mask ExternalEventMask
	for i := range end.ExternalEventKinds {
		if n := sub(start.ExternalEventKinds[i], end.ExternalEventKinds[i]); n > 0 {
			external += n
			mask |= 1 << i
		}
	}
	return Delta{
		DurationMS:             durationMS,
		PlatformFrameCallbacks: sub(start.PlatformFrameCallbacks, end.PlatformFrameCallbacks),
		FrameRequests:          sub(start.FrameRequests, end.FrameRequests),
		TimerWakeups:           sub(start.TimerWakeups, end.TimerWakeups),
		PostWakeups:            sub(start.PostWakeups, end.PostWakeups),
		ProduceFrames:          sub(start.ProduceFrames, end.ProduceFrames),
		WSIPresents:            sub(start.WSIPresents, end.WSIPresents),
		AllocBytes:             sub(start.AllocBytes, end.AllocBytes),
		Mallocs:                sub(start.Mallocs, end.Mallocs),
		NumGC:                  sub(start.NumGC, end.NumGC),
		ExternalEvents:         external,
		ExternalEventMask:      uint64(mask),
		ExternalEventNames:     mask.String(),
		RuntimeErrors:          sub(start.RuntimeErrors, end.RuntimeErrors),
	}
}

// NoActivity reports whether the window saw no frame, framework wakeup,
// allocation or GC cycle.
func (d Delta) NoActivity() bool {
	return d.PlatformFrameCallbacks == 0 &&
		d.FrameRequests == 0 &&
		d.TimerWakeups == 0 &&
		d.PostWakeups == 0 &&
		d.ProduceFrames == 0 &&
		d.WSIPresents == 0 &&
		d.AllocBytes == 0 &&
		d.Mallocs == 0 &&
		d.NumGC == 0
}

// AppState describes, as read on the UI thread, whether the running real-window
// App has settled and whether all its windows are visible and unoccluded.
type AppState struct {
	HasFirstPresent   bool     `json:"has_first_present"`
	Settled           bool     `json:"settled"`
	VisibleUnoccluded bool     `json:"visible_unoccluded"`
	AnyOccluded       bool     `json:"any_occluded"`
	AnyHidden         bool     `json:"any_hidden"`
	WindowCount       int      `json:"window_count"`
	ExecutorMode      string   `json:"executor_mode"`
	UIThreadID        uint64   `json:"ui_thread_id,omitempty"`
	LastError         string   `json:"last_error,omitempty"`
	Snapshot          Snapshot `json:"snapshot"`
}
