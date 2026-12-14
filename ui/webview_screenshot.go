package ui

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type webShot struct {
	id         string
	quad       int
	capture    bool
	opacity    float32
	transition int // index of the Live fallback image, or -1
}

// markWebShot leaves an invisible slot in the exact paint order, so that
// a screenshot can insert host pixels below menus without rebuilding UI.
func (b *builder) markWebShot(sc *scene.Scene, n *node, opacity float32) *webShot {
	s := n.wv.spec
	if s.Clip.Empty() {
		return nil
	}
	composited := b.w.hostIsComposited(s.Kind)
	partial := s.Mode == platform.HostSnapshot && s.Occlude != s.Clip
	capture := !b.redacting && !composited && b.w.plat != nil && b.w.supportsHost(s.Kind) &&
		(s.Mode == platform.HostLive || partial)
	if !b.redacting && !capture {
		return nil
	}
	// The clip is in window space: undo the scene's transform.
	bounds := sc.Transform().InverseRect(b.phys(Rect{X: s.Clip.X, Y: s.Clip.Y, Width: s.Clip.W, Height: s.Clip.H}))
	fill := toSceneColor(b.th.Surface, 0)
	index := len(sc.Quads)
	sc.AddQuad(scene.Quad{Bounds: bounds, Fill: fill})
	if len(sc.Quads) != index {
		if sc.LayerDepth() > 0 {
			_ = sc.Pos()
		}
		b.f.webShots = append(b.f.webShots, webShot{id: n.id, quad: index, capture: capture, opacity: opacity, transition: -1})
		return &b.f.webShots[len(b.f.webShots)-1]
	}
	return nil
}

func (w *windowRuntime) screenshotFrame(f *frame, done func(*frame)) {
	if len(f.webShots) == 0 && !slices.ContainsFunc(f.scene.Images, func(img scene.Image) bool { return img.HostPrivate }) {
		done(f)
		return
	}
	out := *f
	out.scene = f.scene.Clone()
	// Redact private native snapshots even for sensitive sessions. Other
	// images already carry immutable pixels for their specific versions.
	for i := range out.scene.Images {
		im := &out.scene.Images[i]
		if im.HostPrivate {
			im.Src, im.Opacity = nil, 0
		}
	}

	pixels := make(map[int]scene.Image)
	pending := 0
	finished := false
	finish := func() {
		if finished {
			return
		}
		finished = true
		out.scene.Cmds = webShotCommands(f.scene.Cmds, out.scene, f.webShots, pixels)
		done(&out)
	}
	capturer, _ := w.plat.(platform.HostCapture)
	captures := make([]webShot, 0, len(f.webShots))
	for _, shot := range f.webShots {
		if shot.capture && capturer != nil {
			captures = append(captures, shot)
		}
	}
	if len(captures) == 0 {
		finish()
		return
	}
	pending = len(captures)
	cancelTimeout := w.app.after(2*time.Second, finish)
	for _, shot := range captures {
		capturer.CaptureHost(shot.id, func(host platform.HostImage) {
			if finished {
				return
			}
			if host.Pixels != nil {
				img := NewImage(host.Pixels)
				pixels[shot.quad] = scene.Image{
					Bounds: out.scene.Quads[shot.quad].Bounds,
					Src:    img.rgba, Key: img.key, Version: img.version, Opacity: shot.opacity, Host: true,
				}
			}
			pending--
			if pending == 0 {
				cancelTimeout()
				finish()
			}
		})
	}
}

func webShotCommands(cmds []scene.Cmd, sc *scene.Scene, shots []webShot, pixels map[int]scene.Image) []scene.Cmd {
	out := make([]scene.Cmd, 0, len(cmds)+2*len(shots))
	transition := -1
	for _, cmd := range cmds {
		// The transition image immediately follows the slot, so it starts
		// its image batch. Keep any later images in the same batch.
		if cmd.Kind == scene.CmdImages && cmd.Start == transition {
			cmd.Start++
			if cmd.Start == cmd.End {
				continue
			}
		}
		if cmd.Kind != scene.CmdQuads {
			out = append(out, cmd)
			continue
		}
		start := cmd.Start
		for len(shots) != 0 && shots[0].quad < cmd.End {
			shot := shots[0]
			transition = shot.transition
			i := shot.quad
			shots = shots[1:]
			im, ok := pixels[i]
			if !ok || im.Src == nil {
				sc.Quads[i].Fill.A = shot.opacity // capture unavailable or private host
				continue
			}
			if start < i {
				out = append(out, scene.Cmd{Kind: scene.CmdQuads, Start: start, End: i})
			}
			at := len(sc.Images)
			sc.Images = append(sc.Images, im)
			out = append(out, scene.Cmd{Kind: scene.CmdImages, Start: at, End: at + 1})
			start = i + 1
		}
		if start < cmd.End {
			out = append(out, scene.Cmd{Kind: scene.CmdQuads, Start: start, End: cmd.End})
		}
	}
	return out
}
