//go:build !unix

package main

import "os"

func shutdownSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func signalExitCode(_ os.Signal) int {
	return 130
}
