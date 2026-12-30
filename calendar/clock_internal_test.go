package calendar

import (
	"testing"
	"time"
)

func TestClockEnvEqual(t *testing.T) {
	t.Parallel()

	d1 := DateOf(2026, time.December, 30)
	d2 := DateOf(2026, time.December, 31)
	if !clockEnvEqual(clockEnv{today: d1, hasNow: true, now: time.Now}, clockEnv{today: d1, hasNow: true, now: defaultClockNow}) {
		t.Fatal("same day and hasNow should compare equal regardless of closure identity")
	}
	if clockEnvEqual(clockEnv{today: d1, hasNow: true}, clockEnv{today: d2, hasNow: true}) {
		t.Fatal("different days must not compare equal")
	}
	if clockEnvEqual(clockEnv{today: d1, hasNow: false}, clockEnv{today: d1, hasNow: true}) {
		t.Fatal("different hasNow flags must not compare equal")
	}
}
