//go:build linux && !android && (amd64 || arm64) && ambi_wayland_test

package wayland

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestWaylandCompositorModalAndForeign(t *testing.T) {
	p := protocolClient(t)

	_, parent := openGeomCompositorWindow(t, p, platform.WindowOptions{
		Title: "compositor-modal-owner", Width: 520, Height: 380, Resizable: true,
	})

	_, dlg := openGeomCompositorWindow(t, p, platform.WindowOptions{
		Title: "compositor-modal-dialog", Width: 300, Height: 180, Resizable: true,
		Parent: parent, Kind: platform.WindowKindDialog, Modal: platform.WindowModalityWindow,
		TitleBar: platform.TitleBarOverlay,
	})

	_, util := openGeomCompositorWindow(t, p, platform.WindowOptions{
		Title: "compositor-utility", Width: 220, Height: 150,
		Parent: parent, Kind: platform.WindowKindUtility,
		TitleBar: platform.TitleBarOverlay,
	})

	if err := protocolCall(t, p, func() error {
		if p.err != nil {
			return fmt.Errorf("compositor protocol error after opening parent/dialog/utility: %w", p.err)
		}
		if dlg.appliedParent != parent.top || dlg.appliedParent == 0 {
			return fmt.Errorf("dialog appliedParent = %d, want parent.top=%d", dlg.appliedParent, parent.top)
		}
		if util.appliedParent != parent.top || util.appliedParent == 0 {
			return fmt.Errorf("utility appliedParent = %d, want parent.top=%d", util.appliedParent, parent.top)
		}
		if dlg.State() != platform.WindowStateNormal || util.State() != platform.WindowStateNormal {
			return fmt.Errorf("Dialog/Utility state = %v/%v, want Normal", dlg.State(), util.State())
		}
		if dlg.current.csd {
			left, right, _ := dlg.DrawnControls()
			for _, ctrl := range append(slices.Clone(left), right...) {
				if ctrl == platform.WindowControlMinimize || ctrl == platform.WindowControlMaximize {
					return fmt.Errorf("compositor Dialog CSD controls leaked %v", ctrl)
				}
			}
		}
		parent.SetModalBlocked(true)
		parent.SetModalBlocked(false)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Test zxdg_exporter_v2 parent handle export against the real compositor when advertised,
	// or clean empty fallback when the compositor omits zxdg_exporter_v2 (e.g. headless weston).
	exportCh := make(chan struct {
		res linuxdesktop.ParentWindowResult
		err error
	}, 1)
	hasExporter := protocolCall(t, p, func() bool {
		has := p.xdgExporter != 0
		p.Services.ResolveParentWindow(context.Background(), parent, func(res linuxdesktop.ParentWindowResult, err error) {
			exportCh <- struct {
				res linuxdesktop.ParentWindowResult
				err error
			}{res, err}
		})
		return has
	})
	select {
	case out := <-exportCh:
		if out.err != nil {
			t.Fatalf("ResolveParentWindow(parent) failed: %v", out.err)
		}
		t.Logf("compositor xdgExporter=%v portalID=%q", hasExporter, out.res.PortalID)
		if hasExporter {
			if !strings.HasPrefix(out.res.PortalID, "wayland:") || len(out.res.PortalID) <= len("wayland:") {
				t.Errorf("zxdg_exporter_v2 active but PortalID = %q", out.res.PortalID)
			}
			if out.res.Release != nil {
				protocolCall(t, p, func() int {
					out.res.Release()
					return 0
				})
			}
		} else if out.res.PortalID != "" {
			t.Errorf("unexpected PortalID without zxdg_exporter_v2: %q", out.res.PortalID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ResolveParentWindow result")
	}

	// Verify Hide -> Activate remap of parent re-attaches live children cleanly without protocol errors.
	protocolCall(t, p, func() int {
		parent.Hide()
		return 0
	})
	awaitClient(t, p, "parent unmap did not settle", func() bool {
		return parent.hidden && !parent.unmapPending()
	})
	protocolCall(t, p, func() int {
		parent.Activate()
		return 0
	})
	awaitClient(t, p, "parent remap did not receive configure", func() bool {
		return !parent.hidden && parent.top != 0 && parent.pacing.configured
	})
	if err := protocolCall(t, p, func() error {
		var err error
		if p.err != nil {
			err = fmt.Errorf("compositor protocol error after parent Hide->Activate: %w", p.err)
		} else if dlg.appliedParent != parent.top {
			err = fmt.Errorf("dialog appliedParent after parent remap = %d, want %d", dlg.appliedParent, parent.top)
		}
		util.Close()
		dlg.Close()
		parent.Close()
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
