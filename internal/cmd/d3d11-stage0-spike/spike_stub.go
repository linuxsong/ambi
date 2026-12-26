//go:build !(windows && (amd64 || arm64))

package main

import "errors"

func runPlatformSpike(_ bool) (*SpikeReport, error) {
	return nil, errors.New("d3d11-stage0-spike runtime probe requires windows/amd64 or windows/arm64")
}
