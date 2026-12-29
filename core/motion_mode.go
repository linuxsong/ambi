package core

import (
	"slices"

	"github.com/linuxsong/ambi/internal/platform"
)

type motionEpochAxis uint8

const (
	motionAxisMovement  motionEpochAxis = iota // Scale/Rotation transitions, non-Color Animated, all Loop
	motionAxisAllMotion                        // Color/Opacity transitions, Color non-Loop Animated
)

type motionEpochState struct {
	movementVersion  uint64 // incremented when entering MotionWithoutMovement or MotionInstant
	allMotionVersion uint64 // incremented only when entering MotionInstant
}

func (e motionEpochState) versionFor(axis motionEpochAxis) uint64 {
	if axis == motionAxisAllMotion {
		return e.allMotionVersion
	}
	return e.movementVersion
}

type appMotionState struct {
	mode                   platform.MotionMode
	declarativeNotifyDepth uint8
	movementVersion        uint64
	allMotionVersion       uint64
	nextSettleKey          uint64
	activeBuildTree        *treeStore
}

func (a *App) withBuildPhase(t *treeStore, fn func()) {
	prevTree := a.motion.activeBuildTree
	a.motion.activeBuildTree = t
	defer func() { a.motion.activeBuildTree = prevTree }()
	a.withPhase(phaseBuild, fn)
}

func motionModeAllowsAxis(mode platform.MotionMode, axis motionEpochAxis) bool {
	switch mode {
	case platform.MotionInstant:
		return false
	case platform.MotionWithoutMovement:
		return axis == motionAxisAllMotion
	default: // platform.MotionFull
		return true
	}
}

func windowHasAnimationClock(win *Window) bool {
	return !(win != nil && win.headless && (win.pipeline == nil || !win.pipeline.manualClock))
}

func effectiveMotionMode(app *App, win *Window) platform.MotionMode {
	if !windowHasAnimationClock(win) {
		return platform.MotionInstant
	}
	if app != nil {
		return app.motion.mode
	}
	return platform.MotionFull
}

func effectiveMotionEpoch(app *App) motionEpochState {
	if app == nil {
		return motionEpochState{}
	}
	return motionEpochState{
		movementVersion:  app.motion.movementVersion,
		allMotionVersion: app.motion.allMotionVersion,
	}
}

func (p *framePipeline) hasAnimationClock() bool {
	if p == nil {
		return true
	}
	if p.verifyOnly && p.tree != nil {
		return !p.tree.verifyNoAnimClock
	}
	return windowHasAnimationClock(p.win)
}

func (p *framePipeline) effectiveMotionMode() platform.MotionMode {
	if p == nil {
		return platform.MotionFull
	}
	if p.verifyOnly && p.tree != nil {
		return p.tree.verifyMotionMode
	}
	var app *App
	if p.tree != nil {
		app = p.tree.app
	}
	return effectiveMotionMode(app, p.win)
}

func (p *framePipeline) effectiveMotionEpoch() motionEpochState {
	if p == nil {
		return motionEpochState{}
	}
	if p.verifyOnly && p.tree != nil {
		return p.tree.verifyMotionEpoch
	}
	if p.tree != nil {
		return effectiveMotionEpoch(p.tree.app)
	}
	return motionEpochState{}
}

func normalizeMotionMode(mode platform.MotionMode) platform.MotionMode {
	switch mode {
	case platform.MotionWithoutMovement, platform.MotionInstant:
		return mode
	default:
		return platform.MotionFull
	}
}

func motionModeForReducedBool(reduced bool) platform.MotionMode {
	if reduced {
		return platform.MotionWithoutMovement
	}
	return platform.MotionFull
}

func (a *App) setMotionMode(mode platform.MotionMode) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.setMotionMode")
	a.applyMotionMode(mode, true)
}

func (a *App) applyMotionMode(mode platform.MotionMode, wake bool) {
	if a == nil {
		return
	}
	mode = normalizeMotionMode(mode)
	if a.motion.mode == mode {
		return
	}
	a.motion.mode = mode
	switch mode {
	case platform.MotionWithoutMovement:
		a.motion.movementVersion++
	case platform.MotionInstant:
		a.motion.movementVersion++
		a.motion.allMotionVersion++
	default:
	}
	wins := slices.Clone(a.windows)
	for _, w := range wins {
		if w == nil || w.closed {
			continue
		}
		if w.pipeline != nil && w.pipeline.tree != nil {
			w.pipeline.tree.markAllAnimAndDelayConsumersDirty()
		}
		w.advanceMatchingAnimSettles(mode)
		w.syncDelayWakeTimer()
		if wake {
			w.wakeIfNeedsNextFrame()
		}
	}
}

func (w *Window) advanceMatchingAnimSettles(mode platform.MotionMode) {
	if w == nil || w.closed || mode == platform.MotionFull {
		return
	}
	q := &w.timers
	if len(q.internalEntries) == 0 {
		return
	}
	now := w.currentNow()
	changed := false
	for i := range q.internalEntries {
		e := &q.internalEntries[i]
		if e.kind != internalTimerAnimSettle {
			continue
		}
		match := mode == platform.MotionInstant || e.meta&internalTimerMetaColorNonLoop == 0
		if match && e.at.After(now) {
			e.at = now
			changed = true
		}
	}
	if !changed {
		return
	}
	for i := len(q.internalEntries)/2 - 1; i >= 0; i-- {
		q.siftDownInternal(i)
	}
	q.syncWallTimer()
}
