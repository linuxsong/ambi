//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/linuxsong/ambi/internal/platform"
)

const maxDebugCStringBytes = 4096

type debugMessage struct {
	severity uint32
	msgTypes uint32
	idName   string
	message  string
}

type debugCollector struct {
	mu             sync.Mutex
	syncValEnabled bool
	errors         int
	warnings       int
	messages       []debugMessage
}

func (c *debugCollector) setSyncValEnabled(enabled bool) {
	c.mu.Lock()
	c.syncValEnabled = enabled
	c.mu.Unlock()
}

func (c *debugCollector) record(severity, msgTypes uint32, idName, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	msg := debugMessage{
		severity: severity,
		msgTypes: msgTypes,
		idName:   idName,
		message:  message,
	}
	if severity&vkDebugUtilsMessageSeverityErrorBitEXT != 0 {
		c.errors++
	}
	if severity&vkDebugUtilsMessageSeverityWarningBitEXT != 0 {
		c.warnings++
	}
	c.messages = append(c.messages, msg)
}

func (c *debugCollector) summary() (errs, warns int, text string) {
	_, errs, warns, text = c.detailedSummary()
	return errs, warns, text
}

func (c *debugCollector) detailedSummary() (syncValEnabled bool, errs, warns int, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	syncValEnabled = c.syncValEnabled
	errs = c.errors
	warns = c.warnings
	if len(c.messages) == 0 {
		return syncValEnabled, errs, warns, ""
	}
	var b strings.Builder
	for i, m := range c.messages {
		if i > 0 {
			b.WriteString("; ")
		}
		tag := "INFO"
		if m.severity&vkDebugUtilsMessageSeverityErrorBitEXT != 0 {
			tag = "ERROR"
		} else if m.severity&vkDebugUtilsMessageSeverityWarningBitEXT != 0 {
			tag = "WARN"
		}
		if m.idName != "" {
			fmt.Fprintf(&b, "[%s %s] %s", tag, m.idName, m.message)
		} else {
			fmt.Fprintf(&b, "[%s] %s", tag, m.message)
		}
	}
	return syncValEnabled, errs, warns, b.String()
}

type debugCollectorRegistry struct {
	mu        sync.Mutex
	nextToken uintptr
	active    map[uintptr]*debugCollector
}

var (
	vkDebugCallbackOnce sync.Once
	vkDebugCallbackPtr  uintptr
	debugRegistry       = debugCollectorRegistry{
		active: make(map[uintptr]*debugCollector),
	}
)

// ensureDebugCallback registers a single process-wide purego callback so
// repeated probes never approach purego's maxCB limit (2000).
func ensureDebugCallback() uintptr {
	vkDebugCallbackOnce.Do(func() {
		vkDebugCallbackPtr = purego.NewCallback(vkDebugUtilsCallback)
	})
	return vkDebugCallbackPtr
}

func registerDebugCollector(c *debugCollector) uintptr {
	debugRegistry.mu.Lock()
	defer debugRegistry.mu.Unlock()
	debugRegistry.nextToken++
	if debugRegistry.nextToken == 0 {
		debugRegistry.nextToken = 1
	}
	tok := debugRegistry.nextToken
	debugRegistry.active[tok] = c
	return tok
}

func unregisterDebugCollector(token uintptr) {
	if token == 0 {
		return
	}
	debugRegistry.mu.Lock()
	delete(debugRegistry.active, token)
	debugRegistry.mu.Unlock()
}

func activeDebugCollectorCount() int {
	debugRegistry.mu.Lock()
	defer debugRegistry.mu.Unlock()
	return len(debugRegistry.active)
}

var testDebugCallbackHook func()

func vkDebugUtilsCallback(severity, msgTypes uint32, cbData, userData uintptr) (ret uint32) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			platform.CatchActiveFFIPanic(r)
		}
	}()
	if platform.ActiveFFITripped() {
		return 0
	}
	if testDebugCallbackHook != nil {
		testDebugCallbackHook()
	}
	debugRegistry.mu.Lock()
	collector := debugRegistry.active[userData]
	debugRegistry.mu.Unlock()
	if collector == nil || cbData == 0 {
		return 0
	}
	data := (*vkDebugUtilsMessengerCallbackDataEXT)(addrToUnsafePtr(cbData))
	idName := readCStringBounded(data.pMessageIdName, maxDebugCStringBytes)
	msg := readCStringBounded(data.pMessage, maxDebugCStringBytes)
	collector.record(severity, msgTypes, idName, msg)
	return 0
}

func readCStringBounded(addr uintptr, maxBytes int) string {
	if addr == 0 || maxBytes <= 0 {
		return ""
	}
	p := addrToUnsafePtr(addr)
	buf := make([]byte, 0, 128)
	for i := range maxBytes {
		b := *(*byte)(unsafe.Add(p, i))
		if b == 0 {
			break
		}
		buf = append(buf, b)
	}
	return string(buf)
}
