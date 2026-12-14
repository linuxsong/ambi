package linuxdesktop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"strings"
	"time"
)

const (
	defaultFatalDialogTimeout = 60 * time.Second
	maxFatalDialogStderrBytes = 8 * 1024
)

type limitedBuffer struct {
	max int
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.max <= 0 {
		return n, nil
	}
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			p = p[:rem]
		}
		_, _ = b.buf.Write(p)
	}
	return n, nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func sanitizeDialogText(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// escapeKDialogPlainText wraps escaped plain text in a minimal HTML block so
// Qt's Qt::mightBeRichText always selects the rich-text path consistently:
// arbitrary characters like "<nil>" or "<b>" render literally, and newlines
// survive as <br> instead of being collapsed.
func escapeKDialogPlainText(s string) string {
	escaped := html.EscapeString(s)
	escaped = strings.ReplaceAll(escaped, "\r\n", "\n")
	escaped = strings.ReplaceAll(escaped, "\r", "\n")
	escaped = strings.ReplaceAll(escaped, "\n", "<br>")
	return "<p>" + escaped + "</p>"
}

type fatalDialogCmd struct {
	tool string // "zenity" or "kdialog"
	path string
	args []string
}

type fatalDialogExecResult struct {
	exitCode int
	stderr   string
	timedOut bool
	err      error
}

func hasGraphicalSession(getenv func(string) string) bool {
	return getenv("WAYLAND_DISPLAY") != "" || getenv("WAYLAND_SOCKET") != "" || getenv("DISPLAY") != ""
}

func isKDESession(currentDesktop, desktopSession string) bool {
	combined := strings.ToLower(currentDesktop + ":" + desktopSession)
	return strings.Contains(combined, "kde") || strings.Contains(combined, "plasma")
}

// fatalDialogCommands selects the ordered list of Linux fatal message box
// helper commands for the current desktop session (KDE prefers kdialog;
// other desktop environments prefer zenity).
func fatalDialogCommands(title, message string, getenv func(string) string, lookPath func(string) (string, error)) []fatalDialogCmd {
	if !hasGraphicalSession(getenv) {
		return nil
	}
	cleanTitle := sanitizeDialogText(title)
	cleanMessage := sanitizeDialogText(message)
	order := []string{"zenity", "kdialog"}
	if isKDESession(getenv("XDG_CURRENT_DESKTOP"), getenv("DESKTOP_SESSION")) {
		order = []string{"kdialog", "zenity"}
	}
	var cmds []fatalDialogCmd
	for _, tool := range order {
		path, err := lookPath(tool)
		if err != nil || path == "" {
			continue
		}
		var args []string
		if tool == "zenity" {
			args = []string{"--error", "--no-markup", "--title=" + cleanTitle, "--text=" + cleanMessage}
		} else {
			// Use --flag=value so titles or messages starting with '-' cannot
			// be parsed as kdialog flags.
			args = []string{"--title=" + cleanTitle, "--error=" + escapeKDialogPlainText(cleanMessage)}
		}
		cmds = append(cmds, fatalDialogCmd{tool: tool, path: path, args: args})
	}
	return cmds
}

func isDisplayFailure(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, needle := range []string{
		"cannot open display",
		"failed to open display",
		"could not connect to any x display",
		"could not connect to display",
		"failed to connect to display",
		"cannot connect to x server",
		"no display",
		"no protocol specified",
		"authorization required",
		"unable to init server",
		"cannot initialize gtk",
		"gtk-warning",
		"gtk-critical",
		"gdk-error",
		"qt.qpa.",
		"failed to create wl_display",
		"wayland display",
		"xkbcommon",
		"dbus",
	} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func showFatalDialogWith(
	title, message string,
	timeout time.Duration,
	getenv func(string) string,
	lookPath func(string) (string, error),
	run func(ctx context.Context, path string, args []string) fatalDialogExecResult,
	fallback io.Writer,
) bool {
	if timeout <= 0 {
		timeout = defaultFatalDialogTimeout
	}
	if fallback == nil {
		fallback = os.Stderr
	}
	cmds := fatalDialogCommands(title, message, getenv, lookPath)
	for _, c := range cmds {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		res := run(ctx, c.path, c.args)
		cancel()
		if res.timedOut || errors.Is(res.err, context.DeadlineExceeded) {
			break
		}
		if res.err == nil {
			return true
		}
		// Closing a zenity/kdialog box via window close/Esc typically exits 1
		// without a display-connection error. Treat that as dismissed.
		if res.exitCode == 1 && !isDisplayFailure(res.stderr) {
			return true
		}
	}
	_, _ = fmt.Fprintf(fallback, "%s: %s\n", title, message)
	return false
}
