//go:build darwin && !ios && arm64

package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func observeWin(t *testing.T, a *app, winID string) agent.ObserveResult {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if w, err := a.c.Wait(agent.WaitParams{Window: winID, Idle: true, TimeoutMS: 2000}); err == nil {
			obs, err := a.c.Observe(agent.ObserveParams{Window: winID})
			if err == nil && obs.Frame > 0 && obs.Rev == w.Rev && !obs.Busy && obs.Tree != nil {
				return obs
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("window %q did not present an idle frame", winID)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func actWin(t *testing.T, a *app, winID, target, op string, val json.RawMessage) agent.ActResult {
	t.Helper()
	const maxStaleRetries = 6
	for attempt := 0; ; attempt++ {
		obs := observeWin(t, a, winID)
		res, err := a.c.Act(agent.ActParams{
			Window: winID,
			Rev:    obs.Rev,
			Target: target,
			Op:     op,
			Value:  val,
		})
		if err == nil {
			return res
		}
		var ae *agent.Error
		if !errors.As(err, &ae) || ae.Code != agent.ErrStale || attempt >= maxStaleRetries {
			t.Fatalf("act(%s on %s): %v", target, winID, err)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func expectActDisabled(t *testing.T, a *app, winID, target string) error {
	t.Helper()
	const maxStaleRetries = 6
	for attempt := 0; ; attempt++ {
		obs := observeWin(t, a, winID)
		_, err := a.c.Act(agent.ActParams{
			Window: winID,
			Rev:    obs.Rev,
			Target: target,
			Op:     agent.OpActivate,
		})
		if err == nil {
			t.Fatalf("expected ErrDisabled pressing %s on %s, got nil", target, winID)
		}
		var ae *agent.Error
		if errors.As(err, &ae) && ae.Code == agent.ErrDisabled {
			return err
		}
		if errors.As(err, &ae) && ae.Code == agent.ErrStale && attempt < maxStaleRetries {
			time.Sleep(30 * time.Millisecond)
			continue
		}
		t.Fatalf("expected ErrDisabled pressing %s on %s, got %v", target, winID, err)
		return err
	}
}

func waitWindowByTitle(t *testing.T, a *app, title string, wantPresent bool) agent.WindowInfo {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		res, err := a.c.Hello(agent.HelloParams{Client: "e2e-modal", Capabilities: []string{agent.CapMutate}})
		if err == nil {
			var found agent.WindowInfo
			present := false
			for _, w := range res.Windows {
				if w.Title == title {
					found = w
					present = true
					break
				}
			}
			if present == wantPresent {
				return found
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for window %q present=%v", title, wantPresent)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func waitWindowHidden(t *testing.T, a *app, title string, wantHidden bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		res, err := a.c.Hello(agent.HelloParams{Client: "e2e-modal", Capabilities: []string{agent.CapMutate}})
		if err == nil {
			for _, w := range res.Windows {
				if w.Title == title && w.Hidden == wantHidden {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for window %q hidden=%v", title, wantHidden)
		}
		time.Sleep(40 * time.Millisecond)
	}
}

func assertScreenshotPNG(t *testing.T, a *app, winID string) {
	t.Helper()
	res, err := a.c.Screenshot(agent.ScreenshotParams{Window: winID})
	if err != nil {
		t.Fatalf("screenshot(%s): %v", winID, err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(res.PNG))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("screenshot(%s) invalid PNG %dx%d: %v", winID, cfg.Width, cfg.Height, err)
	}
}

func TestGUIModalMultiWindowAndRenderThreads(t *testing.T) {
	bin := build(t, "e2e/testdata/modal")

	for _, tc := range []struct {
		name  string
		value string
	}{
		{name: "inline", value: "0"},
		{name: "threaded", value: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "modal-events.txt")
			stderr := &lockedBuffer{}
			cmd := exec.Command(bin, "-marker", marker)
			cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio", "AMBI_RENDER_THREAD="+tc.value)
			cmd.Stderr = io.MultiWriter(os.Stderr, stderr)
			a := launch(t, cmd)
			a.hello(t)

			doc1 := waitWindowByTitle(t, a, "Doc 1", true)
			doc2 := waitWindowByTitle(t, a, "Doc 2", true)
			observeWin(t, a, doc1.ID)
			observeWin(t, a, doc2.ID)
			assertScreenshotPNG(t, a, doc1.ID)
			assertScreenshotPNG(t, a, doc2.ID)
			if s := stderr.String(); strings.Contains(s, "fallback") || !strings.Contains(s, "mode="+tc.name) {
				t.Fatalf("unexpected render executor log for %s:\n%s", tc.name, s)
			}

			// 1. Open window-modal Sheet on Doc 1: Doc 1 is blocked, Doc 2 stays interactive.
			actWin(t, a, doc1.ID, "w1/open-sheet", agent.OpActivate, nil)
			sheet := waitWindowByTitle(t, a, "Doc 1 Sheet", true)
			if sheet.Parent != doc1.ID || sheet.Modal != "window" || sheet.Kind != "dialog" {
				t.Fatalf("sheet WindowInfo = %+v, want parent=%s modal=window kind=dialog", sheet, doc1.ID)
			}
			disabledErr := expectActDisabled(t, a, doc1.ID, "w1/bump")
			if !strings.Contains(disabledErr.Error(), sheet.ID) {
				t.Errorf("blocked error %q does not identify sheet %q", disabledErr.Error(), sheet.ID)
			}
			observeWin(t, a, doc1.ID)
			assertScreenshotPNG(t, a, doc1.ID)

			actWin(t, a, doc2.ID, "w2/bump", agent.OpActivate, nil)
			if st := observeWin(t, a, doc2.ID).Tree.Find("w2/status"); st == nil || !strings.HasPrefix(st.Label, "count:1 ") {
				t.Fatalf("unrelated Doc 2 did not update while Doc 1 sheet open: %+v", st)
			}

			actWin(t, a, sheet.ID, "sheet/input", agent.OpSetValue, json.RawMessage(`"ok"`))
			assertScreenshotPNG(t, a, sheet.ID)
			actWin(t, a, sheet.ID, "sheet/close", agent.OpActivate, nil)
			waitWindowByTitle(t, a, "Doc 1 Sheet", false)

			// Doc 1 is unblocked once sheet closes.
			actWin(t, a, doc1.ID, "w1/bump", agent.OpActivate, nil)
			if st := observeWin(t, a, doc1.ID).Tree.Find("w1/status"); st == nil || !strings.HasPrefix(st.Label, "count:1 ") {
				t.Fatalf("Doc 1 did not respond after sheet closed: %+v", st)
			}

			// 2. Application-modal dialog blocks both Doc 1 and Doc 2.
			actWin(t, a, doc1.ID, "w1/open-app-modal", agent.OpActivate, nil)
			appModal := waitWindowByTitle(t, a, "App Modal", true)
			if appModal.Modal != "application" || appModal.Kind != "dialog" {
				t.Fatalf("appModal WindowInfo = %+v, want modal=application kind=dialog", appModal)
			}
			expectActDisabled(t, a, doc1.ID, "w1/bump")
			expectActDisabled(t, a, doc2.ID, "w2/bump")
			actWin(t, a, appModal.ID, "appmodal/close", agent.OpActivate, nil)
			waitWindowByTitle(t, a, "App Modal", false)
			actWin(t, a, doc1.ID, "w1/bump", agent.OpActivate, nil)

			// 3. Non-modal child + floating utility + hide/show coupling + dual file panels.
			actWin(t, a, doc1.ID, "w1/open-child", agent.OpActivate, nil)
			child := waitWindowByTitle(t, a, "Doc 1 Child", true)
			if child.Parent != doc1.ID || child.Kind != "dialog" || child.Modal != "" {
				t.Fatalf("child WindowInfo = %+v", child)
			}
			actWin(t, a, doc1.ID, "w1/open-utility", agent.OpActivate, nil)
			util := waitWindowByTitle(t, a, "Floating Utility", true)
			if util.Kind != "utility" || util.Parent != "" {
				t.Fatalf("utility WindowInfo = %+v, want kind=utility parent=\"\"", util)
			}

			actWin(t, a, util.ID, "util/hide-w1", agent.OpActivate, nil)
			waitWindowHidden(t, a, "Doc 1", true)
			waitWindowHidden(t, a, "Doc 1 Child", true)
			actWin(t, a, util.ID, "util/show-w1", agent.OpActivate, nil)
			waitWindowHidden(t, a, "Doc 1", false)
			waitWindowHidden(t, a, "Doc 1 Child", false)

			// Simultaneous parented OpenFiles (Doc 1) and SaveFile (Doc 2) sheets do not collide,
			// block their own owning windows, and leave Floating Utility interactive.
			actWin(t, a, util.ID, "util/open-panels", agent.OpActivate, nil)
			deadline := time.Now().Add(5 * time.Second)
			for {
				st := observeWin(t, a, util.ID).Tree.Find("util/status")
				if st != nil && st.Label == "open1:open save2:open" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("concurrent file panels status = %+v, want open1:open save2:open", st)
				}
				time.Sleep(40 * time.Millisecond)
			}
			expectActDisabled(t, a, doc1.ID, "w1/bump")
			expectActDisabled(t, a, doc2.ID, "w2/bump")
			actWin(t, a, util.ID, "util/cancel-panels", agent.OpActivate, nil)
			deadline = time.Now().Add(5 * time.Second)
			for {
				st := observeWin(t, a, util.ID).Tree.Find("util/status")
				if st != nil && st.Label == "open1:err:canceled save2:err:canceled" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("file panels cancel status = %+v, want \"open1:err:canceled save2:err:canceled\"", st)
				}
				time.Sleep(40 * time.Millisecond)
			}
			actWin(t, a, doc1.ID, "w1/bump", agent.OpActivate, nil)
			actWin(t, a, doc2.ID, "w2/bump", agent.OpActivate, nil)

			// 3b. Hidden parent + default-visible WindowModalityWindow sheet does not deadlock Activate.
			actWin(t, a, util.ID, "util/open-hidden-pair", agent.OpActivate, nil)
			hDoc := waitWindowByTitle(t, a, "Hidden Doc", true)
			hSheet := waitWindowByTitle(t, a, "Hidden Doc Sheet", true)
			if !hDoc.Hidden || !hSheet.Hidden {
				t.Fatalf("expected hidden parent and deferred modal sheet initially hidden: doc=%+v sheet=%+v", hDoc, hSheet)
			}
			actWin(t, a, util.ID, "util/activate-hidden-sheet", agent.OpActivate, nil)
			waitWindowHidden(t, a, "Hidden Doc Sheet", true)
			actWin(t, a, util.ID, "util/activate-hidden-doc", agent.OpActivate, nil)
			waitWindowHidden(t, a, "Hidden Doc", false)
			waitWindowHidden(t, a, "Hidden Doc Sheet", false)
			expectActDisabled(t, a, hDoc.ID, "hdoc/bump")
			actWin(t, a, util.ID, "util/close-hidden-doc", agent.OpActivate, nil)
			waitWindowByTitle(t, a, "Hidden Doc Sheet", false)
			waitWindowByTitle(t, a, "Hidden Doc", false)

			// 4. Close Doc 1 cascades to Doc 1 Child (child before parent), then closing Doc 2
			// quits the application even while Floating Utility stays open.
			actWin(t, a, util.ID, "util/close-w1", agent.OpActivate, nil)
			waitWindowByTitle(t, a, "Doc 1 Child", false)
			waitWindowByTitle(t, a, "Doc 1", false)

			// Send close-w2 via utility; after Doc 2 closes, utility alone must not hold the process.
			for attempt := 0; ; attempt++ {
				obs := observeWin(t, a, util.ID)
				_, err := a.c.Act(agent.ActParams{
					Window: util.ID,
					Rev:    obs.Rev,
					Target: "util/close-w2",
					Op:     agent.OpActivate,
				})
				if err == nil {
					break
				}
				var ae *agent.Error
				if errors.As(err, &ae) && ae.Code == agent.ErrStale && attempt < 5 {
					time.Sleep(30 * time.Millisecond)
					continue
				}
				if !errors.As(err, &ae) && (errors.Is(err, io.EOF) || strings.Contains(err.Error(), "closed")) {
					break
				}
				t.Fatalf("util/close-w2 unexpected error: %v", err)
			}

			waitErr, exited := a.wait(10 * time.Second)
			if !exited {
				t.Fatal("application did not exit when only a utility window remained open")
			}
			if waitErr != nil {
				t.Fatalf("application exited with %v\nstderr:\n%s", waitErr, stderr.String())
			}
			s := stderr.String()
			if strings.Contains(s, "ambi:") || strings.Contains(s, "ERROR ") || strings.Contains(s, "panic:") ||
				strings.Contains(s, "fallback") || !strings.Contains(s, "mode="+tc.name) {
				t.Fatalf("unexpected stderr/mode for %s:\n%s", tc.name, s)
			}

			raw, readErr := os.ReadFile(marker)
			if readErr != nil {
				t.Fatalf("reading marker: %v", readErr)
			}
			logStr := string(raw)
			childIdx := strings.Index(logStr, "closed:child")
			w1Idx := strings.Index(logStr, "closed:w1")
			quitIdx := strings.Index(logStr, "quit")
			utilIdx := strings.Index(logStr, "closed:utility")
			w2Idx := strings.Index(logStr, "closed:w2")
			if childIdx < 0 || w1Idx < 0 || quitIdx < 0 || utilIdx < 0 || w2Idx < 0 ||
				!(childIdx < w1Idx && w1Idx < quitIdx && quitIdx < utilIdx && utilIdx < w2Idx) {
				t.Fatalf("unexpected close/quit order in marker:\n%s", logStr)
			}
		})
	}
}
