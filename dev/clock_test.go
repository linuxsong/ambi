package dev_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

type timerMountComp struct {
	name   string
	delay  time.Duration
	onFire func(name string)
	handle *core.TimerHandle
}

func (c *timerMountComp) Build(*core.Cx) core.Element {
	return core.Div().Style(core.NewStyle().Width(20).Height(20).Build())
}

func (c *timerMountComp) OnMount(cx *core.Cx) {
	h := cx.After(c.delay, func(*core.Cx) {
		if c.onFire != nil {
			c.onFire(c.name)
		}
	})
	if c.handle != nil {
		*c.handle = h
	}
}

func TestHeadlessAdvanceAndAnimatingPublicContracts(t *testing.T) {
	// 1. Nil and zero-value receivers are safe no-ops.
	var nilH *dev.Headless
	nilH.Advance(16 * time.Millisecond)
	nilH.Advance(-time.Millisecond)
	if nilH.Animating() {
		t.Fatal("nil Headless.Animating() must be false")
	}
	var zeroH dev.Headless
	zeroH.Advance(16 * time.Millisecond)
	zeroH.Advance(-time.Millisecond)
	if zeroH.Animating() {
		t.Fatal("zero Headless.Animating() must be false")
	}

	// 2. Non-manual clock Advance is a safe no-op even for negative durations.
	rtH := dev.NewHeadless(core.Div(), dev.WithVerifyIncremental(true))
	rtH.Advance(-time.Second)
	rtH.Advance(50 * time.Millisecond)
	if len(rtH.Errors()) != 0 {
		t.Fatalf("non-manual Advance recorded errors: %v", rtH.Errors())
	}
	if rtH.Animating() {
		t.Fatal("static window must not be animating")
	}
	// EnableManualClock enables Advance and negative input validation.
	rtH.EnableManualClock()
	rtH.Advance(-time.Millisecond)
	errs := rtH.Errors()
	if len(errs) != 1 || !errors.Is(errs[0], core.ErrInvalidInput) {
		t.Fatalf("negative Advance errors = %v, want ErrInvalidInput", errs)
	}
	rtH.Close()
	rtH.Advance(16 * time.Millisecond)
	if rtH.Animating() {
		t.Fatal("closed Headless.Animating() must be false")
	}

	// 3. Causal chronological timers, Stop cancellation, unmount cancellation, GlobalKey migration,
	//    and pending Cx.After does not make Animating() true.
	var log []string
	showB := core.NewState(true)
	migrateC := core.NewState(false)
	gkC := core.NewGlobalKey()
	var handleCancel core.TimerHandle

	root := core.Func(func(cx *core.Cx) core.Element {
		var children []core.Element
		children = append(children,
			core.Mount(func(*core.InitContext) *timerMountComp {
				return &timerMountComp{
					name:  "A-10ms",
					delay: 10 * time.Millisecond,
					onFire: func(name string) {
						log = append(log, name)
						handleCancel.Stop()
						showB.Set(false)
						migrateC.Set(true)
					},
				}
			}),
			core.Mount(func(*core.InitContext) *timerMountComp {
				return &timerMountComp{
					name:   "cancel-20ms",
					delay:  20 * time.Millisecond,
					handle: &handleCancel,
					onFire: func(name string) { log = append(log, name) },
				}
			}),
		)
		if showB.Get(cx) {
			children = append(children, core.Mount(func(*core.InitContext) *timerMountComp {
				return &timerMountComp{
					name:   "B-unmount-25ms",
					delay:  25 * time.Millisecond,
					onFire: func(name string) { log = append(log, name) },
				}
			}).Key("B"))
		}
		compC := core.Mount(func(*core.InitContext) *timerMountComp {
			return &timerMountComp{
				name:   "C-migrated-30ms",
				delay:  30 * time.Millisecond,
				onFire: func(name string) { log = append(log, name) },
			}
		}).GlobalKey(gkC)
		if migrateC.Get(cx) {
			children = append(children, core.Div(compC).Key("dst"))
		} else {
			children = append(children, core.Div(compC).Key("src"))
		}
		return core.Column(children...)
	})

	h := dev.NewHeadless(root, dev.WithManualClock(), dev.WithVerifyIncremental(true))
	defer h.Close()

	if h.Animating() {
		t.Fatal("pending Cx.After timers must not report Animating() == true")
	}
	h.Advance(50 * time.Millisecond)
	want := []string{"A-10ms", "C-migrated-30ms"}
	if !slices.Equal(log, want) {
		t.Fatalf("timer log = %v, want %v", log, want)
	}
	if h.Animating() {
		t.Fatal("expected Animating() == false after timers complete")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
	if len(h.Errors()) != 0 {
		t.Fatalf("unexpected errors: %v", h.Errors())
	}
}
