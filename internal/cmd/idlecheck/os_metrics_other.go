//go:build !((darwin && !ios) || (linux && !android) || windows)

package main

type osSampler struct{}

func (*osSampler) warm()                      {}
func (*osSampler) bindThreads(uint64, uint64) {}
func (*osSampler) close()                     {}
func (*osSampler) sample() osSample           { return osSample{} }
