package main

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

type emptyView struct{}

func (*emptyView) Render(*ui.Cx) ui.Element { return ui.Div() }

func TestImagePairFailureReturnsNonzero(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"6000x4000.jpg", "8000x4000.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("corrupt image"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := ui.NewHeadless(&emptyView{}, ui.HeadlessOptions{ManualClock: true})
	defer h.Close()
	done := make(chan struct{})
	var summary string
	var phaseErr error
	h.Run(func(app *ui.App) {
		stop, err := loads["image-cold"](app, config{
			imagePair: "png", imageFixtures: dir,
			onPhaseError: func(err error) { phaseErr = err },
		})
		if err != nil {
			t.Errorf("setup failed: %v", err)
			close(done)
			return
		}
		app.OnQuit(func() {
			summary = stop()
			close(done)
		})
	})
	select {
	case <-done:
		if !errors.Is(phaseErr, image.ErrFormat) || !strings.Contains(phaseErr.Error(), "large-pair-initial") {
			t.Fatalf("expected initial pair decode failure, got %v", phaseErr)
		}
		if strings.Contains(summary, "warmup reads=0,") || !strings.Contains(summary, "measured reads=0,") {
			t.Fatalf("expected warmup reads only, got %q", summary)
		}
		if report(summary, nil, nil, phaseErr) != 1 {
			t.Fatal("image phase failure should produce a summary and exit code 1")
		}
	case <-time.After(35 * time.Second):
		t.Fatal("image pair failure did not quit")
	}
}
