//go:build linux && !android && (amd64 || arm64)

package vulkannative

import (
	"fmt"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const maxDebugCStringBytes = 4096

type debugMessage struct {
	severity uint32
	msgTypes uint32
	idName   string
	message  string
}

type debugCollector struct {
	mu       sync.Mutex
	errors   int
	warnings int
	messages []debugMessage
	general  []debugMessage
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
	// Loader/ICD probe failures without hardware (for example powervr_mesa on
	// headless containers with no VK_DRIVER_FILES) emit GENERAL_BIT messages.
	// Keep them for diagnostics, but only count VALIDATION|PERFORMANCE as
	// validation failures so unrelated ICD probing never causes false reds.
	if msgTypes&(vkDebugUtilsMessageTypeValidationBitEXT|vkDebugUtilsMessageTypePerformanceBitEXT) == 0 {
		c.general = append(c.general, msg)
		return
	}
	if severity&vkDebugUtilsMessageSeverityErrorBitEXT != 0 {
		c.errors++
	}
	if severity&vkDebugUtilsMessageSeverityWarningBitEXT != 0 {
		c.warnings++
	}
	c.messages = append(c.messages, msg)
}

func (c *debugCollector) generalCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.general)
}

func (c *debugCollector) summary() (errs, warns int, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	errs = c.errors
	warns = c.warnings
	if len(c.messages) == 0 {
		return errs, warns, ""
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
	return errs, warns, b.String()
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

func vkDebugUtilsCallback(severity, msgTypes uint32, cbData, userData uintptr) uint32 {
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
