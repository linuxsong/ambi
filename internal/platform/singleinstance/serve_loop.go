package singleinstance

import "time"

type pipeAcceptStatus uint8

const (
	pipeAcceptConnected pipeAcceptStatus = iota
	pipeAcceptClosed
	pipeAcceptRetry
	pipeAcceptFatal
)

const (
	pipeRetryBaseDelay = 10 * time.Millisecond
	pipeRetryMaxDelay  = 320 * time.Millisecond
	pipeRetryMaxStep   = 6
)

func pipeRetryBackoff(attempt int) time.Duration {
	d := pipeRetryBaseDelay
	for i := 1; i < attempt && d < pipeRetryMaxDelay; i++ {
		d = min(d*2, pipeRetryMaxDelay)
	}
	return d
}

func runPipeServeLoop(
	closed func() bool,
	accept func() pipeAcceptStatus,
	handle func(),
	disconnect func() bool,
	waitBackoff func(time.Duration) bool,
) {
	consecutiveErrs := 0
	for !closed() {
		switch accept() {
		case pipeAcceptConnected:
			consecutiveErrs = 0
			handle()
			if !disconnect() {
				return
			}
		case pipeAcceptClosed, pipeAcceptFatal:
			return
		case pipeAcceptRetry:
			if !disconnect() {
				return
			}
			if consecutiveErrs < pipeRetryMaxStep {
				consecutiveErrs++
			}
			if !waitBackoff(pipeRetryBackoff(consecutiveErrs)) {
				return
			}
		}
	}
}
