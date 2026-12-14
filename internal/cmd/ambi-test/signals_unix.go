//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// hupIgnored records whether the runner started with SIGHUP ignored (nohup);
// it is read before any Notify call can change the disposition.
var hupIgnored = signal.Ignored(syscall.SIGHUP)

func shutdownSignals() []os.Signal {
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !hupIgnored {
		sigs = append(sigs, syscall.SIGHUP)
	}
	return sigs
}

func signalExitCode(sig os.Signal) int {
	switch sig {
	case syscall.SIGTERM:
		return 143
	case syscall.SIGHUP:
		return 129
	}
	return 130
}
