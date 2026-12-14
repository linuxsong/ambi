package linuxdesktop

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFatalDialogSelectionAndFallback(t *testing.T) {
	envMap := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	bothTools := func(name string) (string, error) { return "/usr/bin/" + name, nil }

	t.Run("no_graphical_session_falls_back_to_stderr", func(t *testing.T) {
		var fb bytes.Buffer
		called := 0
		shown := showFatalDialogWith("App", "gpu failed", time.Second, envMap(nil), bothTools,
			func(context.Context, string, []string) fatalDialogExecResult {
				called++
				return fatalDialogExecResult{}
			}, &fb)
		if shown || called != 0 {
			t.Fatalf("shown=%v called=%d, want false/0", shown, called)
		}
		if !strings.Contains(fb.String(), "App: gpu failed") {
			t.Fatalf("stderr fallback = %q", fb.String())
		}
	})

	t.Run("gnome_prefers_zenity_with_no_markup", func(t *testing.T) {
		var gotPath string
		var gotArgs []string
		var fb bytes.Buffer
		shown := showFatalDialogWith("MyApp", "<b>err</b>", time.Second,
			envMap(map[string]string{"DISPLAY": ":0", "XDG_CURRENT_DESKTOP": "GNOME"}),
			bothTools,
			func(_ context.Context, path string, args []string) fatalDialogExecResult {
				gotPath = path
				gotArgs = slices.Clone(args)
				return fatalDialogExecResult{}
			}, &fb)
		if !shown || gotPath != "/usr/bin/zenity" {
			t.Fatalf("shown=%v path=%q, want true /usr/bin/zenity", shown, gotPath)
		}
		want := []string{"--error", "--no-markup", "--title=MyApp", "--text=<b>err</b>"}
		if !slices.Equal(gotArgs, want) {
			t.Fatalf("args = %v, want %v", gotArgs, want)
		}
		if fb.Len() != 0 {
			t.Fatalf("unexpected stderr fallback: %q", fb.String())
		}
	})

	t.Run("kde_prefers_kdialog_and_falls_back_to_zenity_on_display_error", func(t *testing.T) {
		var tried []string
		var fb bytes.Buffer
		shown := showFatalDialogWith("MyApp", "failed", time.Second,
			envMap(map[string]string{"WAYLAND_DISPLAY": "wayland-0", "XDG_CURRENT_DESKTOP": "KDE"}),
			bothTools,
			func(_ context.Context, path string, _ []string) fatalDialogExecResult {
				tried = append(tried, path)
				if path == "/usr/bin/kdialog" {
					return fatalDialogExecResult{exitCode: 1, stderr: "qt.qpa.xcb: could not connect to display", err: errors.New("exit 1")}
				}
				return fatalDialogExecResult{}
			}, &fb)
		if !shown || !slices.Equal(tried, []string{"/usr/bin/kdialog", "/usr/bin/zenity"}) {
			t.Fatalf("shown=%v tried=%v", shown, tried)
		}
	})

	t.Run("timeout_falls_back_to_stderr", func(t *testing.T) {
		var fb bytes.Buffer
		shown := showFatalDialogWith("MyApp", "hung", 10*time.Millisecond,
			envMap(map[string]string{"DISPLAY": ":0"}),
			bothTools,
			func(context.Context, string, []string) fatalDialogExecResult {
				return fatalDialogExecResult{timedOut: true, err: context.DeadlineExceeded}
			}, &fb)
		if shown {
			t.Fatal("timed out dialog should return false")
		}
		if !strings.Contains(fb.String(), "MyApp: hung") {
			t.Fatalf("stderr fallback = %q", fb.String())
		}
	})

	t.Run("dismissed_with_exit_1_counts_as_shown", func(t *testing.T) {
		var fb bytes.Buffer
		shown := showFatalDialogWith("MyApp", "closed", time.Second,
			envMap(map[string]string{"DISPLAY": ":0"}),
			bothTools,
			func(context.Context, string, []string) fatalDialogExecResult {
				return fatalDialogExecResult{exitCode: 1, err: errors.New("exit status 1")}
			}, &fb)
		if !shown || fb.Len() != 0 {
			t.Fatalf("shown=%v fb=%q", shown, fb.String())
		}
	})

	t.Run("kdialog_flag_injection_nul_and_richtext_escaping", func(t *testing.T) {
		var gotArgs []string
		var fb bytes.Buffer
		shown := showFatalDialogWith("--bad\x00title", "-msg <nil> <b>&</b>\nline2\x00", time.Second,
			envMap(map[string]string{"WAYLAND_DISPLAY": "wayland-0", "XDG_CURRENT_DESKTOP": "KDE"}),
			bothTools,
			func(_ context.Context, _ string, args []string) fatalDialogExecResult {
				gotArgs = slices.Clone(args)
				return fatalDialogExecResult{}
			}, &fb)
		if !shown {
			t.Fatal("expected kdialog to succeed")
		}
		want := []string{
			"--title=--badtitle",
			"--error=<p>-msg &lt;nil&gt; &lt;b&gt;&amp;&lt;/b&gt;<br>line2</p>",
		}
		if !slices.Equal(gotArgs, want) {
			t.Fatalf("kdialog args = %v, want %v", gotArgs, want)
		}
	})

	t.Run("extended_display_failures_trigger_fallback_and_stderr", func(t *testing.T) {
		for _, stderr := range []string{
			"Authorization required, but no authorization protocol specified",
			"No protocol specified\nUnable to init server",
			"qt.qpa.plugin: Could not load the Qt platform plugin \"wayland\"",
			"Gtk-WARNING **: cannot initialize GTK",
			"Failed to create wl_display (No such file or directory)",
		} {
			var fb bytes.Buffer
			calls := 0
			shown := showFatalDialogWith("App", "failed", time.Second,
				envMap(map[string]string{"DISPLAY": ":0"}),
				bothTools,
				func(context.Context, string, []string) fatalDialogExecResult {
					calls++
					return fatalDialogExecResult{exitCode: 1, stderr: stderr, err: errors.New("exit 1")}
				}, &fb)
			if shown || calls != 2 || !strings.Contains(fb.String(), "App: failed") {
				t.Fatalf("stderr=%q: shown=%v calls=%d fb=%q, want false/2/fallback", stderr, shown, calls, fb.String())
			}
		}
	})

	t.Run("limited_buffer_caps_stderr_at_cap_and_cap_plus_1", func(t *testing.T) {
		lb := &limitedBuffer{max: 8}
		if n, err := lb.Write([]byte("12345678")); err != nil || n != 8 {
			t.Fatalf("Write(cap) = (%d, %v), want (8, nil)", n, err)
		}
		if lb.String() != "12345678" {
			t.Fatalf("at cap = %q, want 12345678", lb.String())
		}
		if n, err := lb.Write([]byte("9")); err != nil || n != 1 {
			t.Fatalf("Write(cap+1) = (%d, %v), want (1, nil)", n, err)
		}
		if lb.String() != "12345678" {
			t.Fatalf("past cap = %q, want truncated 12345678", lb.String())
		}
		lb2 := &limitedBuffer{max: 4}
		if n, err := lb2.Write([]byte("abcdef")); err != nil || n != 6 {
			t.Fatalf("Write(overflow) = (%d, %v), want (6, nil)", n, err)
		}
		if lb2.String() != "abcd" {
			t.Fatalf("overflow slice = %q, want abcd", lb2.String())
		}
	})
}
