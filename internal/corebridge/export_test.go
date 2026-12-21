package corebridge

// resetForTest clears the registered extractor for isolated unit tests.
// This file is compiled only during go test and is invisible in production builds.
func resetForTest() {
	registered.Store(nil)
}
