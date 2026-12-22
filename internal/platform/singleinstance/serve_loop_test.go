package singleinstance

import (
	"slices"
	"testing"
	"time"
)

func TestPipeRetryBackoff(t *testing.T) {
	cases := []struct {
		attempt int
		want    time.Duration
	}{
		{-1, 10 * time.Millisecond},
		{0, 10 * time.Millisecond},
		{1, 10 * time.Millisecond},
		{2, 20 * time.Millisecond},
		{5, 160 * time.Millisecond},
		{6, 320 * time.Millisecond},
		{100, 320 * time.Millisecond},
		{1_000_000, 320 * time.Millisecond},
	}
	for _, tc := range cases {
		if got := pipeRetryBackoff(tc.attempt); got != tc.want {
			t.Fatalf("pipeRetryBackoff(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
}

func TestRunPipeServeLoop(t *testing.T) {
	t.Run("connected resets backoff after retries", func(t *testing.T) {
		seq := []pipeAcceptStatus{
			pipeAcceptRetry,
			pipeAcceptRetry,
			pipeAcceptConnected,
			pipeAcceptRetry,
			pipeAcceptClosed,
		}
		idx := 0
		handles := 0
		disconnects := 0
		var delays []time.Duration

		runPipeServeLoop(
			func() bool { return false },
			func() pipeAcceptStatus {
				s := seq[idx]
				idx++
				return s
			},
			func() { handles++ },
			func() bool {
				disconnects++
				return true
			},
			func(d time.Duration) bool {
				delays = append(delays, d)
				return true
			},
		)

		wantDelays := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 10 * time.Millisecond}
		if handles != 1 || disconnects != 4 || !slices.Equal(delays, wantDelays) {
			t.Fatalf("handles=%d disconnects=%d delays=%v, want 1/4/%v", handles, disconnects, delays, wantDelays)
		}
	})

	t.Run("disconnect failure after handle exits", func(t *testing.T) {
		accepts := 0
		handles := 0
		runPipeServeLoop(
			func() bool { return false },
			func() pipeAcceptStatus {
				accepts++
				return pipeAcceptConnected
			},
			func() { handles++ },
			func() bool { return false },
			func(time.Duration) bool {
				t.Fatal("unexpected backoff wait")
				return false
			},
		)
		if accepts != 1 || handles != 1 {
			t.Fatalf("accepts=%d handles=%d, want 1/1", accepts, handles)
		}
	})

	for _, status := range []pipeAcceptStatus{pipeAcceptClosed, pipeAcceptFatal} {
		name := "closed exits immediately"
		if status == pipeAcceptFatal {
			name = "fatal exits immediately"
		}
		t.Run(name, func(t *testing.T) {
			accepts := 0
			runPipeServeLoop(
				func() bool { return false },
				func() pipeAcceptStatus {
					accepts++
					return status
				},
				func() { t.Fatal("unexpected handle") },
				func() bool {
					t.Fatal("unexpected disconnect")
					return false
				},
				func(time.Duration) bool {
					t.Fatal("unexpected backoff wait")
					return false
				},
			)
			if accepts != 1 {
				t.Fatalf("accepts=%d, want 1", accepts)
			}
		})
	}

	t.Run("disconnect failure on retry exits", func(t *testing.T) {
		accepts := 0
		runPipeServeLoop(
			func() bool { return false },
			func() pipeAcceptStatus {
				accepts++
				return pipeAcceptRetry
			},
			func() { t.Fatal("unexpected handle") },
			func() bool { return false },
			func(time.Duration) bool {
				t.Fatal("unexpected backoff wait")
				return false
			},
		)
		if accepts != 1 {
			t.Fatalf("accepts=%d, want 1", accepts)
		}
	})

	t.Run("sustained retries saturate backoff until stop", func(t *testing.T) {
		const stopAfter = 12
		var delays []time.Duration
		runPipeServeLoop(
			func() bool { return false },
			func() pipeAcceptStatus { return pipeAcceptRetry },
			func() { t.Fatal("unexpected handle") },
			func() bool { return true },
			func(d time.Duration) bool {
				delays = append(delays, d)
				return len(delays) < stopAfter
			},
		)
		want := []time.Duration{
			10 * time.Millisecond,
			20 * time.Millisecond,
			40 * time.Millisecond,
			80 * time.Millisecond,
			160 * time.Millisecond,
			320 * time.Millisecond,
			320 * time.Millisecond,
			320 * time.Millisecond,
			320 * time.Millisecond,
			320 * time.Millisecond,
			320 * time.Millisecond,
			320 * time.Millisecond,
		}
		if !slices.Equal(delays, want) {
			t.Fatalf("delays = %v, want %v", delays, want)
		}
	})
}
