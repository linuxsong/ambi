package core

import (
	"math"
	"time"
)

type animPhase uint8

const (
	animSettled animPhase = iota
	animDelayed
	animMoving
)

// vec4 holds up to four interpolated float32 channels without heap allocation.
type vec4 [4]float32

// maxSpringSettleNS is the largest float64 nanosecond count safely convertible
// to a positive time.Duration without int64 overflow or compile-time constant overflow.
const maxSpringSettleNS = float64(uint64(1)<<63 - 1024)

// animChannel stores one active or settled interpolation channel (up to 4 dims).
// Invariant: ch.phase != animSettled implies ch.dur > 0.
type animChannel struct {
	from  vec4
	to    vec4
	v0    vec4
	start time.Time
	end   time.Time
	dur   time.Duration
	ease  Easing
	dims  uint8
	phase animPhase
}

func (e Easing) specVal() easingSpec {
	if e.spec == (Easing{}).spec {
		return easingSpec{kind: easeKindOut}
	}
	return e.spec.Value()
}

func (e Easing) isSpring() bool {
	return e.specVal().kind == easeKindSpring
}

func (e Easing) springDamping() float64 {
	s := e.specVal()
	if s.kind != easeKindSpring {
		return springDamping
	}
	z := float64(s.p[0])
	if math.IsNaN(z) || math.IsInf(z, 0) {
		return springDamping
	}
	if z < 0.1 {
		return 0.1
	}
	if z > 1.0 {
		return 1.0
	}
	return z
}

func normalizeKeyframesEase(e Easing) Easing {
	if e.isSpring() {
		return EaseInOut
	}
	return e
}

func cubicBezierCoord(p1, p2, u float64) float64 {
	return ((1.0-3.0*p2+3.0*p1)*u+(3.0*p2-6.0*p1))*u*u + 3.0*p1*u
}

func cubicBezierDeriv(p1, p2, u float64) float64 {
	return (3.0*(1.0-3.0*p2+3.0*p1)*u+2.0*(3.0*p2-6.0*p1))*u + 3.0*p1
}

func solveBezierU(x1, x2, x float64) float64 {
	u := x
	for range 8 {
		dx := cubicBezierCoord(x1, x2, u) - x
		slope := cubicBezierDeriv(x1, x2, u)
		if math.Abs(slope) < 1e-6 {
			break
		}
		step := dx / slope
		if math.Abs(dx) < 1e-7 && math.Abs(step) < 1e-7 {
			return u
		}
		next := u - step
		if next < 0 || next > 1 {
			break
		}
		u = next
	}
	lo, hi := 0.0, 1.0
	for range 24 {
		mid := 0.5 * (lo + hi)
		if cubicBezierCoord(x1, x2, mid) < x {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

func (e Easing) eval64(t float64) float64 {
	if math.IsNaN(t) || t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	s := e.specVal()
	switch s.kind {
	case easeKindLinear:
		return t
	case easeKindIn:
		return t * t * t
	case easeKindInOut:
		if t < 0.5 {
			return 4 * t * t * t
		}
		u := -2*t + 2
		return 1 - 0.5*u*u*u
	case easeKindBezier:
		u := solveBezierU(float64(s.p[0]), float64(s.p[2]), t)
		return cubicBezierCoord(float64(s.p[1]), float64(s.p[3]), u)
	case easeKindSpring:
		return evalUnitSpring(t, e.springDamping())
	default: // easeKindOut
		u := 1 - t
		return 1 - u*u*u
	}
}

func evalUnitSpring(t, zeta float64) float64 {
	const omega = 2 * math.Pi
	if math.Abs(1-zeta) < 1e-4 {
		decay := math.Exp(-omega * t)
		return 1 - decay*(1+omega*t)
	}
	wd := omega * math.Sqrt(1-zeta*zeta)
	decay := math.Exp(-zeta * omega * t)
	return 1 - decay*(math.Cos(wd*t)+(zeta*omega/wd)*math.Sin(wd*t))
}

func (e Easing) evalDeriv(t float64) float64 {
	if math.IsNaN(t) || t < 0 || t > 1 {
		return 0
	}
	s := e.specVal()
	switch s.kind {
	case easeKindLinear:
		return 1
	case easeKindIn:
		return 3 * t * t
	case easeKindInOut:
		if t < 0.5 {
			return 12 * t * t
		}
		u := 1 - t
		return 12 * u * u
	case easeKindBezier:
		u := solveBezierU(float64(s.p[0]), float64(s.p[2]), t)
		dx := cubicBezierDeriv(float64(s.p[0]), float64(s.p[2]), u)
		if math.Abs(dx) < 1e-6 {
			return 0
		}
		return cubicBezierDeriv(float64(s.p[1]), float64(s.p[3]), u) / dx
	case easeKindSpring:
		const omega = 2 * math.Pi
		if math.Abs(1-zetaFromSpec(s)) < 1e-4 {
			return omega * omega * t * math.Exp(-omega*t)
		}
		z := zetaFromSpec(s)
		wd := omega * math.Sqrt(1-z*z)
		return (omega * omega / wd) * math.Exp(-z*omega*t) * math.Sin(wd*t)
	default: // easeKindOut
		u := 1 - t
		return 3 * u * u
	}
}

func zetaFromSpec(s easingSpec) float64 {
	z := float64(s.p[0])
	if math.IsNaN(z) || math.IsInf(z, 0) {
		return springDamping
	}
	if z < 0.1 {
		return 0.1
	}
	if z > 1.0 {
		return 1.0
	}
	return z
}

func (t Timing) resolve(th *Theme) (dur, delay time.Duration, ease Easing) {
	switch {
	case t.duration == 0:
		if th != nil {
			dur = max(0, th.DurationMedium)
		} else {
			dur = defaultDurationMedium
		}
	case t.duration < 0:
		dur = 0
	default:
		dur = t.duration
	}
	delay = max(0, t.delay)
	ease = t.easing
	return dur, delay, ease
}

func (ch *animChannel) startTo(from, to, curVel vec4, dims uint8, now time.Time, dur, delay time.Duration, ease Easing) bool {
	if dims > 4 {
		dims = 4
	}
	if dur <= 0 || dims == 0 || (!ease.isSpring() && from == to) {
		*ch = animChannel{from: to, to: to, dims: dims}
		return false
	}
	delay = max(0, delay)
	// ADR-032:72: spring starting after a positive delay always starts from rest.
	if delay > 0 && ease.isSpring() {
		curVel = vec4{}
	}
	startAt := now.Add(delay)
	endAt := startAt.Add(dur)
	if ease.isSpring() {
		settleDur := springSettle(from, to, curVel, dur, ease.springDamping(), dims)
		if settleDur <= 0 {
			*ch = animChannel{from: to, to: to, dims: dims}
			return false
		}
		endAt = startAt.Add(settleDur)
	}
	initPhase := animMoving
	if delay > 0 {
		initPhase = animDelayed
	}
	*ch = animChannel{
		from:  from,
		to:    to,
		v0:    curVel,
		start: startAt,
		end:   endAt,
		dur:   dur,
		ease:  ease,
		dims:  dims,
		phase: initPhase,
	}
	return true
}

func (ch *animChannel) sample(now time.Time) (val, vel vec4, phase animPhase) {
	if ch.phase == animSettled || ch.dur <= 0 || !now.Before(ch.end) {
		return ch.to, vec4{}, animSettled
	}
	if now.Before(ch.start) {
		return ch.from, vec4{}, animDelayed
	}
	dims := min(ch.dims, 4)
	dt := now.Sub(ch.start).Seconds()
	durSec := ch.dur.Seconds()
	if durSec <= 0 {
		return ch.to, vec4{}, animSettled
	}
	if ch.ease.isSpring() {
		return ch.sampleSpring(dt, durSec, dims)
	}
	u := clamp01Float64(dt / durSec)
	k := ch.ease.eval64(u)
	dk := ch.ease.evalDeriv(u)
	for d := range dims {
		f0 := float64(ch.from[d])
		diff := float64(ch.to[d]) - f0
		val[d] = clampFloat32Finite(f0 + diff*k)
		vel[d] = clampFloat32Finite(diff * dk / durSec)
	}
	return val, vel, animMoving
}

func clampFloat32Finite(v float64) float32 {
	if math.IsNaN(v) {
		return 0
	}
	if v > math.MaxFloat32 {
		return math.MaxFloat32
	}
	if v < -math.MaxFloat32 {
		return -math.MaxFloat32
	}
	return float32(v)
}

func (ch *animChannel) sampleSpring(dt, durSec float64, dims uint8) (val, vel vec4, phase animPhase) {
	omega := 2 * math.Pi / durSec
	zeta := ch.ease.springDamping()
	if math.Abs(1-zeta) < 1e-4 {
		decay := math.Exp(-omega * dt)
		for d := range dims {
			x0 := float64(ch.from[d]) - float64(ch.to[d])
			c2 := float64(ch.v0[d]) + omega*x0
			x := decay * (x0 + c2*dt)
			v := decay * (c2 - omega*(x0+c2*dt))
			val[d] = clampFloat32Finite(float64(ch.to[d]) + x)
			vel[d] = clampFloat32Finite(v)
		}
		return val, vel, animMoving
	}
	wd := omega * math.Sqrt(1-zeta*zeta)
	decay := math.Exp(-zeta * omega * dt)
	cosT, sinT := math.Cos(wd*dt), math.Sin(wd*dt)
	for d := range dims {
		x0 := float64(ch.from[d]) - float64(ch.to[d])
		c2 := (float64(ch.v0[d]) + zeta*omega*x0) / wd
		x := decay * (x0*cosT + c2*sinT)
		v := decay * ((wd*c2-zeta*omega*x0)*cosT - (wd*x0+zeta*omega*c2)*sinT)
		val[d] = clampFloat32Finite(float64(ch.to[d]) + x)
		vel[d] = clampFloat32Finite(v)
	}
	return val, vel, animMoving
}

func clamp01Float64(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

// springSettle computes an exact, allocation-free, dimensionally homogeneous
// analytical settling duration for an underdamped or critically damped spring.
func springSettle(from, to, v0 vec4, dur time.Duration, zeta float64, dims uint8) time.Duration {
	durSec := dur.Seconds()
	if durSec <= 0 || dims == 0 {
		return 0
	}
	if dims > 4 {
		dims = 4
	}
	omega := 2 * math.Pi / durSec
	var x0, vel0, u0 [4]float64
	maxDelta := 0.0
	for d := range dims {
		x0[d] = float64(from[d]) - float64(to[d])
		vel0[d] = float64(v0[d])
		u0[d] = vel0[d] / omega
		maxDelta = max(maxDelta, max(math.Abs(x0[d]), math.Abs(u0[d])))
	}
	epsPos := max(1e-4*maxDelta, 1e-6)
	epsVel := epsPos * omega
	settled := true
	for d := range dims {
		if math.Abs(x0[d]) > epsPos || math.Abs(vel0[d]) > epsVel {
			settled = false
			break
		}
	}
	if settled {
		return 0
	}
	var tSec float64
	if math.Abs(1-zeta) < 1e-4 {
		tSec = springSettleCritical(x0, u0, dims, omega, epsPos)
	} else {
		tSec = springSettleUnderdamped(x0, u0, dims, omega, zeta, maxDelta, epsPos)
	}
	ns := math.Ceil(tSec * float64(time.Second))
	if math.IsNaN(ns) || math.IsInf(ns, 0) || ns >= maxSpringSettleNS {
		return time.Duration(math.MaxInt64)
	}
	return max(time.Millisecond, time.Duration(ns))
}

func springSettleUnderdamped(x0, u0 [4]float64, dims uint8, omega, zeta, maxDelta, epsPos float64) float64 {
	if zeta < 0.1 {
		zeta = 0.1
	}
	oneMinusZ2 := 1 - zeta*zeta
	// Normalize by maxDelta to guarantee zero float64 overflow on extreme inputs.
	norm := maxDelta
	if norm <= 0 || math.IsInf(norm, 0) || math.IsNaN(norm) {
		return math.Inf(1)
	}
	maxNormR := 0.0
	for d := range dims {
		nx := x0[d] / norm
		nu := u0[d] / norm
		rSq := (nx*nx + 2*zeta*nx*nu + nu*nu) / oneMinusZ2
		if rSq > 0 {
			maxNormR = max(maxNormR, math.Sqrt(rSq))
		}
	}
	if maxNormR <= 0 {
		return 0
	}
	logRatio := math.Log(maxNormR) + math.Log(norm/epsPos)
	if logRatio <= 0 {
		return 0
	}
	return (logRatio / (zeta * omega)) * (1 + 1e-12)
}

func springSettleCritical(x0, u0 [4]float64, dims uint8, omega, epsPos float64) float64 {
	var aArr, bArr, tauPeak [4]float64
	var active [4]bool
	maxAB := 0.0
	for d := range dims {
		ad := max(math.Abs(x0[d]), math.Abs(u0[d]))
		bd := math.Abs(x0[d] + u0[d])
		if ad == 0 && bd == 0 {
			continue
		}
		active[d] = true
		aArr[d] = ad
		bArr[d] = bd
		if bd > 0 {
			if tp := 1.0 - ad/bd; tp > 0 {
				tauPeak[d] = tp
			}
		}
		maxAB = max(maxAB, max(ad, bd))
	}
	if maxAB <= 0 || math.IsInf(maxAB, 0) || math.IsNaN(maxAB) {
		if math.IsInf(maxAB, 0) || math.IsNaN(maxAB) {
			return math.Inf(1)
		}
		return 0
	}
	tauHi := 2*math.Log(4*maxAB/epsPos) + 4.0
	if tauHi < 0 {
		tauHi = 0
	}
	lo, hi := 0.0, tauHi
	for range 40 {
		mid := 0.5 * (lo + hi)
		if criticalSuffixEnvelope(aArr, bArr, tauPeak, active, dims, mid) > epsPos {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi / omega
}

func criticalSuffixEnvelope(aArr, bArr, tauPeak [4]float64, active [4]bool, dims uint8, tau float64) float64 {
	env := 0.0
	for d := range dims {
		if !active[d] {
			continue
		}
		t := max(tau, tauPeak[d])
		v := math.Exp(-t) * (aArr[d] + bArr[d]*t)
		if v > env {
			env = v
		}
	}
	return env
}
