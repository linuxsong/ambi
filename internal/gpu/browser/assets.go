package browser

import _ "embed"

// ExecutorJS holds the Worker-side ES module implementing the frozen 10-method
// WebGPU executor contract.
//
//go:embed js/gpu_executor.mjs
var ExecutorJS string
