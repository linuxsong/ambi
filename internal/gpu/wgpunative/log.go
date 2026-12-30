//go:build !wasm && !android && !ios

package wgpunative

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// LogEnv enables forwarding wgpu-native log callbacks to stderr when set to
// error, warn, info, debug, or trace. By default no log callback is registered.
const LogEnv = "AMBI_GPU_LOG"

var wgpuLog struct {
	// configMu serializes callback registration and log-level updates including
	// the native setLogCB/setLogLevel calls.
	configMu     sync.Mutex
	registered   bool
	currentLevel uint32

	// writeMu guards writer access in onWGPULog and tests. configMu and writeMu
	// are never nested so a synchronous log callback during setLogLevel cannot
	// deadlock.
	writeMu sync.Mutex
	writer  io.Writer // nil defaults to os.Stderr
}

func parseWGPULogLevel(raw string) (uint32, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "error":
		return logLevelError, true
	case "warn", "warning":
		return logLevelWarn, true
	case "info":
		return logLevelInfo, true
	case "debug":
		return logLevelDebug, true
	case "trace":
		return logLevelTrace, true
	default:
		return logLevelOff, false
	}
}

func wgpuLogLevelName(level uint32) string {
	switch level {
	case logLevelError:
		return "error"
	case logLevelWarn:
		return "warn"
	case logLevelInfo:
		return "info"
	case logLevelDebug:
		return "debug"
	case logLevelTrace:
		return "trace"
	default:
		return fmt.Sprintf("level(%d)", level)
	}
}

func configureWGPULog(lib *Library) {
	if lib == nil {
		return
	}
	level, ok := parseWGPULogLevel(os.Getenv(LogEnv))
	if !ok {
		return
	}
	initCallbacks()
	wgpuLog.configMu.Lock()
	defer wgpuLog.configMu.Unlock()
	if !wgpuLog.registered {
		if lib.fn.setLogCB != nil {
			lib.fn.setLogCB(callbacks.log, 0)
		}
		wgpuLog.registered = true
		if lib.fn.setLogLevel != nil {
			lib.fn.setLogLevel(level)
		}
		wgpuLog.currentLevel = level
		return
	}
	if wgpuLog.currentLevel != level {
		if lib.fn.setLogLevel != nil {
			lib.fn.setLogLevel(level)
		}
		wgpuLog.currentLevel = level
	}
}

func onWGPULog(level uint32, msg nativeStringView) {
	text := msg.String()
	wgpuLog.writeMu.Lock()
	defer wgpuLog.writeMu.Unlock()
	w := wgpuLog.writer
	if w == nil {
		w = os.Stderr
	}
	_, _ = fmt.Fprintf(w, "[wgpu %s] %s\n", wgpuLogLevelName(level), text)
}
