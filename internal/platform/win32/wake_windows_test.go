//go:build windows

package win32

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestPostRetriesFullMessageQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &plat{helper: 1}
		prev := postWakeMessage
		defer func() { postWakeMessage = prev }()
		attempts := 0
		postWakeMessage = func(hwnd, m, _, _ uintptr) bool {
			if hwnd != p.helper || m != wmAmbiPost {
				t.Errorf("unexpected wake hwnd=%d message=%d", hwnd, m)
			}
			attempts++
			return attempts >= 3
		}
		var ran []int
		p.Post(func() { ran = append(ran, 1) })
		p.Post(func() { ran = append(ran, 2) })
		if attempts != 1 {
			t.Fatalf("initial attempts = %d, want one coalesced attempt", attempts)
		}
		time.Sleep(3 * frameInterval)
		synctest.Wait()
		if attempts != 3 || len(ran) != 0 {
			t.Fatalf("retry attempts = %d, callbacks = %v", attempts, ran)
		}
		p.runPosted()
		p.Post(func() { ran = append(ran, 3) })
		if attempts != 4 || !slices.Equal(ran, []int{1, 2}) {
			t.Fatalf("next post attempts = %d, callbacks = %v", attempts, ran)
		}
		p.runPosted()
		if !slices.Equal(ran, []int{1, 2, 3}) {
			t.Fatalf("callbacks = %v", ran)
		}
	})
}

func TestQuitWakeRetryStopsAtShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &plat{helper: 1}
		prev := postWakeMessage
		defer func() { postWakeMessage = prev }()
		attempts := 0
		postWakeMessage = func(_, _, _, _ uintptr) bool {
			attempts++
			return false
		}
		p.Quit()
		time.Sleep(frameInterval + 1)
		synctest.Wait()
		p.mu.Lock()
		p.dead = true
		p.mu.Unlock()
		time.Sleep(2 * frameInterval)
		synctest.Wait()
		if attempts != 2 {
			t.Fatalf("attempts = %d, want initial Quit and one retry before shutdown", attempts)
		}
	})
}
