//go:build !js

package web

import _ "embed"

// HostJS holds the main-thread ES module host shell.
//
//go:embed js/host.mjs
var HostJS string

// WorkerJS holds the dedicated Worker ES module runtime.
//
//go:embed js/worker.mjs
var WorkerJS string
