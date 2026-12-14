package platform

import (
	"os"
	"path/filepath"
	"strings"
)

// ProcessNamePlatform is optionally implemented by a Platform whose runtime
// process display name comes from a platform API (such as NSProcessInfo on
// macOS).
type ProcessNamePlatform interface {
	ProcessName() string
}

// ProcessName returns the runtime process display name, preferring a platform's
// ProcessNamePlatform implementation and falling back to os.Args[0],
// os.Executable(), and finally "ambi".
func ProcessName(p Platform) string {
	if pp, ok := p.(ProcessNamePlatform); ok && pp != nil {
		if name := pp.ProcessName(); name != "" {
			return name
		}
	}
	var arg0 string
	if len(os.Args) > 0 {
		arg0 = os.Args[0]
	}
	execPath, _ := os.Executable()
	return fallbackProcessName(arg0, execPath)
}

func fallbackProcessName(arg0, execPath string) string {
	if name := executableBaseName(arg0); name != "" {
		return name
	}
	if name := executableBaseName(execPath); name != "" {
		return name
	}
	return "ambi"
}

func executableBaseName(path string) string {
	path = strings.TrimRight(path, `/\`)
	if path == "" {
		return ""
	}
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		path = path[i+1:]
	}
	if path == "" || path == "." || path == ".." {
		return ""
	}
	if strings.EqualFold(filepath.Ext(path), ".exe") {
		path = path[:len(path)-4]
	}
	return path
}
