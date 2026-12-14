package ui

import (
	"math"
	"time"
)

// scrollSegment has one duration for both axes. Incoming velocity is in
// logical pixels per second, in the same coordinate space as the offset.
type scrollSegment struct {
	start    time.Time
	duration time.Duration
	ease     Easing
	from, to Point
	velocity Point
	minimum  Point
	maximum  Point
}

func (s scrollSegment) sample(now time.Time) (Point, Point) {
	t := max(0, now.Sub(s.start).Seconds())
	d := s.duration.Seconds()
	if t >= d {
		return s.to, Point{}
	}
	x, vx := scrollAxisSample(t, d, s.ease, s.from.X, s.to.X, s.velocity.X, s.minimum.X, s.maximum.X)
	y, vy := scrollAxisSample(t, d, s.ease, s.from.Y, s.to.Y, s.velocity.Y, s.minimum.Y, s.maximum.Y)
	return Point{x, y}, Point{vx, vy}
}

func scrollAxisSample(t, duration float64, ease Easing, from, to, velocity, lo, hi float32) (float32, float32) {
	if from == to && velocity == 0 {
		return to, 0
	}
	distance, speed := float64(to-from), float64(velocity)
	p := t / duration
	if speed == 0 {
		part, slope := scrollProgress(ease, p)
		return from + float32(distance*part), float32(distance * slope / duration)
	}
	if slope := speed * duration / distance; slope > 0 && slope <= 3 {
		// A Hermite segment with the incoming slope and zero end speed.
		// The normalized slope limit keeps the segment monotone.
		n := 1 - p
		part := p*p*(3-2*p) + slope*p*n*n
		dv := 6*p*n + slope*n*(1-3*p)
		return from + float32(distance*part), float32(distance * dv / duration)
	}
	// Braking is necessary when moving away from the new target, or when
	// the available distance is too short for a monotone Hermite segment.
	// Use at most a third of the duration and stop inside the legal range.
	edge := float64(hi - from)
	if speed < 0 {
		edge = float64(lo - from)
	}
	if speed*distance > 0 {
		edge = distance // never pass the new target when already heading to it
	}
	brake := min(duration/3, 2*edge/speed)
	if t < brake {
		return from + float32(speed*t*(1-t/(2*brake))), float32(speed * (1 - t/brake))
	}
	stopped := from + float32(speed*brake/2)
	p = (t - brake) / (duration - brake)
	// Ease from rest after braking, with a zero start and end slope.
	q := p * p * (3 - 2*p)
	part, slope := scrollProgress(ease, q)
	return stopped + (to-stopped)*float32(part), (to - stopped) * float32(slope*6*p*(1-p)/(duration-brake))
}

func scrollProgress(ease Easing, p float64) (float64, float64) {
	e := ease.resolve()
	sample := func(at float64) float64 {
		if e.kind == easeKindSpring {
			// A normalized unit spring uses the duration as its response.
			// The scrolling range caps its usual overshoot.
			sp := newSpring(e, time.Second)
			decay := math.Exp(-sp.a * at)
			if sp.critical {
				return min(1, 1-(1+sp.w0*at)*decay)
			}
			return min(1, 1-(math.Cos(sp.wd*at)+sp.a/sp.wd*math.Sin(sp.wd*at))*decay)
		}
		return max(0, min(1, e.at(at)))
	}
	const step = 1.0 / 4096
	lo, hi := max(0, p-step), min(1, p+step)
	return sample(p), (sample(hi) - sample(lo)) / (hi - lo)
}

func scrollDuration(th *Theme, from, to Point, viewport Size) time.Duration {
	distance := max(math.Abs(float64(to.X-from.X))/float64(max(1, viewport.Width)),
		math.Abs(float64(to.Y-from.Y))/float64(max(1, viewport.Height)))
	fast := th.durationFast()
	slow := max(fast, th.durationSlow())
	return time.Duration(min(float64(slow), float64(fast)*math.Sqrt(max(1, distance))))
}
