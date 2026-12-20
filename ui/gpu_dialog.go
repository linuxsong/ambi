package ui

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	gpuErrorDialogEnv         = "AMBI_GPU_ERROR_DIALOG"
	maxFatalDialogSummaryChar = 500
)

// allowFatalDialogInTests lets unit tests opt into exercising the fatal dialog
// policy branch while keeping all other go test invocations non-blocking.
var allowFatalDialogInTests bool

// runningUnderGoTest reports whether the process is a go test binary without
// importing testing in production code. Go's generated testmain registers
// test.v via testing.Init before TestMain runs, including for external packages
// and custom binary names built with go test -c.
func runningUnderGoTest() bool {
	return flag.CommandLine != nil && flag.Lookup("test.v") != nil
}

func fatalDialogBlockedByEnvOrTest() bool {
	if os.Getenv(gpuErrorDialogEnv) == "0" {
		return true
	}
	if os.Getenv("AMBI_AGENT") != "" {
		return true
	}
	if runningUnderGoTest() && !allowFatalDialogInTests {
		return true
	}
	return false
}

func (a *App) hasVisibleWindowForDialog() bool {
	for _, w := range a.windows {
		if !w.closed && !w.hidden {
			return true
		}
	}
	for _, t := range a.trays {
		if t.panel != nil && t.panel.open && t.panel.rt != nil && !t.panel.rt.closed {
			return true
		}
	}
	return false
}

func (a *App) shouldShowFatalGPUDialog() bool {
	if a == nil || a.plat == nil || a.gpuErrorDialogOff || a.gpuErrorDialogShown {
		return false
	}
	if a.agentListener != nil || fatalDialogBlockedByEnvOrTest() {
		return false
	}
	if !a.hasVisibleWindowForDialog() {
		return false
	}
	_, ok := a.plat.(platform.FatalMessageBox)
	return ok
}

func startupFatalDialogTitle(opts AppOptions) string {
	if strings.TrimSpace(opts.Identity.Name) != "" {
		return opts.Identity.Name
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		if base := filepath.Base(os.Args[0]); base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return "ambi"
}

func showStartupGPUFatalDialog(opts AppOptions, err *GPUError) {
	if err == nil || fatalDialogBlockedByEnvOrTest() {
		return
	}
	showStartupPlatformFatalDialog(startupFatalDialogTitle(opts), formatFatalGPUDialogMessage(err))
}

func (a *App) fatalGPUDialogTitle() string {
	for _, w := range a.windows {
		if !w.closed && strings.TrimSpace(w.title) != "" {
			return w.title
		}
	}
	for _, t := range a.trays {
		if t.panel != nil && t.panel.rt != nil && !t.panel.rt.closed && strings.TrimSpace(t.panel.rt.title) != "" {
			return t.panel.rt.title
		}
	}
	if strings.TrimSpace(a.identity.Name) != "" {
		return a.identity.Name
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		if base := filepath.Base(os.Args[0]); base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return "ambi"
}

func formatFatalGPUDialogMessage(err *GPUError) string {
	headline := "The graphics device could not be started."
	stage := GPUStageDevice
	summary := "unknown error"
	if err != nil {
		if err.Stage != 0 {
			stage = err.Stage
		}
		if stage == GPUStageDeviceLost {
			headline = "The graphics device was lost and could not be recovered."
		}
		if err.Err != nil {
			summary = err.Err.Error()
		} else {
			summary = err.Error()
		}
	}
	summary = truncateRunes(strings.TrimSpace(summary), maxFatalDialogSummaryChar)
	return fmt.Sprintf("%s\nStage: %s — %s\nRun with AMBI_GPU_INFO=1 for detailed GPU diagnostics.", headline, stage.String(), summary)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	const ellipsis = "..."
	keep := max(maxRunes-len(ellipsis), 1)
	var b strings.Builder
	b.Grow(keep + len(ellipsis))
	n := 0
	for _, r := range s {
		if n >= keep {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString(ellipsis)
	return b.String()
}
