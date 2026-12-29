package core

import (
	"math"
	"testing"
	"time"
)

func TestCurveMathAndSpringBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("critical_damping_zero_dim_skip_matches_scalar", func(t *testing.T) {
		t.Parallel()
		crit := SpringBounce(0)
		dScalar := springSettle(vec4{0}, vec4{10}, vec4{}, 200*time.Millisecond, crit.springDamping(), 1)
		dPoint := springSettle(vec4{0, 0}, vec4{10, 0}, vec4{}, 200*time.Millisecond, crit.springDamping(), 2)
		if dScalar <= 0 || dPoint != dScalar {
			t.Fatalf("critical damping Point{0,0}->Point{10,0} settle=%v, scalar=%v", dPoint, dScalar)
		}
		// Same-sign large initial velocity triggers peak-time regression (tauPeak > 0 when B_d > A_d).
		dVel := springSettle(vec4{10}, vec4{0}, vec4{1000}, 200*time.Millisecond, crit.springDamping(), 1)
		if dVel <= dScalar {
			t.Fatalf("expected same-sign large initial velocity settle (%v) > rest settle (%v)", dVel, dScalar)
		}
	})

	t.Run("max_float32_extreme_diff_no_overflow", func(t *testing.T) {
		t.Parallel()
		t0 := time.Unix(1000, 0)
		for _, ease := range []Easing{Spring, SpringBounce(0), EaseOut, Linear} {
			var ch animChannel
			started := ch.startTo(
				vec4{math.MaxFloat32},
				vec4{-math.MaxFloat32},
				vec4{},
				1,
				t0,
				200*time.Millisecond,
				0,
				ease,
			)
			if !started {
				t.Fatalf("ease %v failed to start on extreme float32 endpoints", ease)
			}
			mid := t0.Add(ch.end.Sub(t0) / 2)
			v, _, ph := ch.sample(mid)
			if ph != animMoving || !isFinite(v[0]) {
				t.Fatalf("ease %v mid sample invalid: val=%v phase=%v", ease, v[0], ph)
			}
		}
	})

	t.Run("timing_resolve_and_sample_branches", func(t *testing.T) {
		t.Parallel()
		th := LightTheme()
		th.DurationMedium = 180 * time.Millisecond
		dur, del, ease := (Timing{}).resolve(th)
		if dur != 180*time.Millisecond || del != 0 || ease != EaseOut {
			t.Fatalf("zero timing resolve = (%v, %v, %v)", dur, del, ease)
		}
		durNil, _, _ := (Timing{}).resolve(nil)
		if durNil != defaultDurationMedium {
			t.Fatalf("nil theme resolve dur = %v, want %v", durNil, defaultDurationMedium)
		}
		durInst, delInst, _ := (Timing{}).Duration(0).Delay(50 * time.Millisecond).resolve(th)
		if durInst != 0 || delInst != 50*time.Millisecond {
			t.Fatalf("instant timing resolve = (%v, %v)", durInst, delInst)
		}
		durExp, _, easeExp := (Timing{}).Duration(350 * time.Millisecond).Ease(EaseIn).resolve(th)
		if durExp != 350*time.Millisecond || easeExp != EaseIn {
			t.Fatalf("explicit timing resolve = (%v, %v)", durExp, easeExp)
		}

		t0 := time.Unix(2000, 0)
		var ch animChannel
		// dur <= 0 skips positive delay and snaps immediately.
		if ch.startTo(vec4{1}, vec4{5}, vec4{10}, 1, t0, 0, 100*time.Millisecond, Spring) {
			t.Fatal("dur <= 0 must snap without starting")
		}
		v, _, ph := ch.sample(t0)
		if v[0] != 5 || ph != animSettled {
			t.Fatalf("snapped sample = (%v, %v), want (5, settled)", v[0], ph)
		}

		// Positive delay on spring forces v0 = 0 (no forward overshoot from prior velocity).
		if !ch.startTo(vec4{0}, vec4{10}, vec4{5000}, 1, t0, 200*time.Millisecond, 50*time.Millisecond, SpringBounce(0)) {
			t.Fatal("delayed spring failed to start")
		}
		if ch.v0 != (vec4{}) {
			t.Fatalf("delayed spring must zero v0, got %+v", ch.v0)
		}
		vDel, velDel, phDel := ch.sample(t0.Add(25 * time.Millisecond))
		if phDel != animDelayed || vDel[0] != 0 || velDel[0] != 0 {
			t.Fatalf("delayed sample = (%v, %v, %v), want (0, 0, delayed)", vDel[0], velDel[0], phDel)
		}
		vRun, _, phRun := ch.sample(t0.Add(80 * time.Millisecond))
		if phRun != animMoving || vRun[0] <= 0 || vRun[0] > 10.001 {
			t.Fatalf("critically damped delayed spring sample = (%v, %v), expected smooth approach in (0, 10]", vRun[0], phRun)
		}
		vEnd, _, phEnd := ch.sample(ch.end)
		if phEnd != animSettled || vEnd[0] != 10 {
			t.Fatalf("end sample = (%v, %v), want (10, settled)", vEnd[0], phEnd)
		}

		// Already-settled spring returns 0 duration.
		if d := springSettle(vec4{10}, vec4{10}, vec4{}, 200*time.Millisecond, 0.75, 1); d != 0 {
			t.Fatalf("already-settled spring duration = %v, want 0", d)
		}
	})

	t.Run("css_bezier_flat_and_zero_slope_precision", func(t *testing.T) {
		t.Parallel()
		// CSS ease = cubic-bezier(0.25, 0.1, 0.25, 1.0)
		cssEase := CubicBezier(0.25, 0.1, 0.25, 1.0)
		// Known reference at x=0.5: u≈0.63175..., y≈0.802403...
		if got := cssEase.eval64(0.5); math.Abs(got-0.802403) > 1e-5 {
			t.Fatalf("CSS ease(0.5) = %.8f, want ~0.802403", got)
		}
		// Flat / zero-slope-at-origin curve cubic-bezier(0, 1, 0, 1) at x = 1e-6:
		// x(u) = u^3 => u = (1e-6)^(1/3) = 0.01; y(u) = 1 - (1-u)^3 = 0.029701
		flat := CubicBezier(0, 1, 0, 1)
		uFlat := 1.0 - 0.01
		wantFlat := 1 - uFlat*uFlat*uFlat
		if got := flat.eval64(1e-6); math.Abs(got-wantFlat) > 1e-5 {
			t.Fatalf("flat CubicBezier(0,1,0,1).eval64(1e-6) = %.8f, want %.8f (err=%.2e)", got, wantFlat, math.Abs(got-wantFlat))
		}
		// Zero-slope-at-both-ends curve cubic-bezier(0, 0, 1, 1) is linear; cubic-bezier(1, 0, 0, 1) has zero slope at x=0 and x=1.
		zeroEnds := CubicBezier(1, 0, 0, 1)
		if got := zeroEnds.eval64(0.5); math.Abs(got-0.5) > 1e-5 {
			t.Fatalf("zeroEnds(0.5) = %.8f, want 0.5", got)
		}
		// Exercise eval/evalDeriv on presets.
		for _, e := range []Easing{EaseOut, EaseIn, EaseInOut, Linear, Spring, SpringBounce(0), cssEase} {
			if e.eval64(0) != 0 || e.eval64(1) != 1 {
				t.Fatalf("ease %v endpoints invalid: (0)=%v (1)=%v", e, e.eval64(0), e.eval64(1))
			}
			_ = e.eval64(0.25)
			_ = e.eval64(0.75)
			_ = e.evalDeriv(0.25)
			_ = e.evalDeriv(0.75)
		}
	})

	t.Run("spring_c1_continuity_near_critical_damping", func(t *testing.T) {
		t.Parallel()
		t0 := time.Unix(3000, 0)
		var chCrit, chNear animChannel
		chCrit.startTo(vec4{0}, vec4{100}, vec4{50}, 1, t0, 300*time.Millisecond, 0, SpringBounce(0))
		chNear.startTo(vec4{0}, vec4{100}, vec4{50}, 1, t0, 300*time.Millisecond, 0, SpringBounce(0.0002))
		for _, dt := range []time.Duration{20 * time.Millisecond, 100 * time.Millisecond, 250 * time.Millisecond} {
			v1, vel1, _ := chCrit.sample(t0.Add(dt))
			v2, vel2, _ := chNear.sample(t0.Add(dt))
			if math.Abs(float64(v1[0]-v2[0])) > 0.05 || math.Abs(float64(vel1[0]-vel2[0])) > 1.0 {
				t.Fatalf("C1 discontinuity at dt=%v: crit=(%v,%v) near=(%v,%v)", dt, v1[0], vel1[0], v2[0], vel2[0])
			}
		}
	})
}

func TestSpringSettleLongDurationDoesNotHardSnap(t *testing.T) {
	t.Parallel()

	// 1. Long-running underdamped spring: zeta=0.1, dur=2h, from=1e6, to=0, v0=0.
	// Expected settleDur > 24h (~29h); at t=24h it is still smoothly evolving and
	// at settleDur residual position <= epsPos and |v| <= epsVel.
	t0 := time.Unix(10000, 0)
	dur := 2 * time.Hour
	ease := SpringBounce(0.9) // zeta = 0.1
	settleDur := springSettle(vec4{1e6}, vec4{0}, vec4{}, dur, ease.springDamping(), 1)
	if settleDur <= 24*time.Hour {
		t.Fatalf("expected settleDur > 24h (no 24h hard cap), got %v", settleDur)
	}
	var ch animChannel
	if !ch.startTo(vec4{1e6}, vec4{0}, vec4{}, 1, t0, dur, 0, ease) {
		t.Fatal("long spring failed to start")
	}
	v24, _, ph24 := ch.sample(t0.Add(24 * time.Hour))
	if ph24 != animMoving || !isFinite(v24[0]) {
		t.Fatalf("at 24h spring must still evolve smoothly: val=%v phase=%v", v24[0], ph24)
	}
	// Just before end: verify residual within tolerance.
	omega := 2 * math.Pi / dur.Seconds()
	epsPos := 1e-4 * 1e6
	epsVel := epsPos * omega
	vNear, velNear, _ := ch.sample(t0.Add(settleDur - time.Nanosecond))
	if math.Abs(float64(vNear[0])) > epsPos*1.01 || math.Abs(float64(velNear[0])) > epsVel*1.01 {
		t.Fatalf("residual at settleDur exceeded tolerance: pos=%v (eps=%v) vel=%v (eps=%v)",
			vNear[0], epsPos, velNear[0], epsVel)
	}

	// 2. Extreme float32 endpoints + large initial velocity remain finite.
	dExt := springSettle(vec4{math.MaxFloat32}, vec4{-math.MaxFloat32}, vec4{1e30}, time.Second, 0.5, 1)
	if dExt <= 0 {
		t.Fatalf("extreme float32 springSettle = %v, want > 0", dExt)
	}

	// 3. > 292-year settling duration explicitly saturates to time.Duration(math.MaxInt64).
	dSat := springSettle(vec4{1e6}, vec4{0}, vec4{}, 25*365*24*time.Hour, 0.1, 1)
	if dSat != time.Duration(math.MaxInt64) {
		t.Fatalf("expected saturation to MaxInt64, got %v", dSat)
	}
}

func TestAnimChannelExtremeVelocitySpringRetargetFinite(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)

	// 1. animChannel.sample derivative velocity clamps to finite float32 even for 1ns huge delta,
	// so retargeting to Spring / critically-damped Spring never produces NaN or Inf.
	var ch animChannel
	ch.startTo(vec4{-1e35}, vec4{1e35}, vec4{}, 1, t0, 2*time.Nanosecond, 0, EaseInOut)
	val, vel, ph := ch.sample(t0.Add(time.Nanosecond))
	if ph != animMoving || !isFinite(val[0]) || !isFinite(vel[0]) {
		t.Fatalf("extreme animChannel.sample non-finite: val=%v vel=%v phase=%v", val[0], vel[0], ph)
	}
	for _, ease := range []Easing{Spring, SpringBounce(0)} {
		var sp animChannel
		sp.startTo(val, vec4{0}, vel, 1, t0.Add(time.Nanosecond), 100*time.Millisecond, 0, ease)
		for _, dt := range []time.Duration{time.Millisecond, 25 * time.Millisecond, 100 * time.Millisecond} {
			sv, svel, _ := sp.sample(t0.Add(time.Nanosecond + dt))
			if !isFinite(sv[0]) || !isFinite(svel[0]) {
				t.Fatalf("spring retarget (%v) at +%v produced non-finite val=%v vel=%v", ease, dt, sv[0], svel[0])
			}
		}
	}

	// 2. Animated.Keyframes (evalKeyframesAt) extreme velocity retargeting to Spring remains finite.
	var kf Animated[float32]
	hc := newAnimManualHeadless(t, Div(), false)
	hc.Settle()
	hc.win.Run(func(cx *Cx) {
		kf.Keyframes(cx, Timing{}.Duration(4*time.Nanosecond).Ease(EaseInOut), -1e35, 1e35, -1e35)
	})
	hc.Advance(time.Nanosecond)
	hc.win.Run(func(cx *Cx) {
		kf.AnimateTo(cx, 0, Timing{}.Duration(100*time.Millisecond).Ease(Spring))
	})
	hc.Advance(25 * time.Millisecond)
	var sampled float32
	hc.win.Run(func(cx *Cx) {
		sampled = kf.Value(cx)
	})
	if !isFinite(sampled) {
		t.Fatalf("Keyframes extreme velocity spring retarget produced non-finite value: %v", sampled)
	}
}
