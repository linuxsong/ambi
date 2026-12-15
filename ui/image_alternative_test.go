package ui

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/scene"
)

type alternativeImageGate struct {
	fs.FS
	firstError error
	opened     chan struct{}
	release    chan struct{}
	opens      atomic.Int32
}

func (g *alternativeImageGate) Open(name string) (fs.File, error) {
	if g.opens.Add(1) == 1 {
		close(g.opened)
		<-g.release
		if g.firstError != nil {
			return nil, g.firstError
		}
	}
	return g.FS.Open(name)
}

func gatedAlternativeImage(t *testing.T, width, height int, firstError error) (*alternativeImageGate, func()) {
	t.Helper()
	var data bytes.Buffer
	must(t, png.Encode(&data, liveRepaintPixels(width, height, 155)))
	g := &alternativeImageGate{
		FS:         fstest.MapFS{"sample.png": {Data: data.Bytes()}},
		firstError: firstError, opened: make(chan struct{}), release: make(chan struct{}),
	}
	release := sync.OnceFunc(func() { close(g.release) })
	t.Cleanup(release)
	return g, release
}

func (g *alternativeImageGate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("image read did not start")
	}
}

func TestImageSourceAlternatives(t *testing.T) {
	for _, mode := range []struct {
		name                string
		incremental, notify bool
	}{{"plain", false, false}, {"incremental", true, false}, {"notify", true, true}} {
		t.Run(mode.name, func(t *testing.T) {
			first, releaseFirst := gatedAlternativeImage(t, 36, 18, fs.ErrNotExist)
			next, releaseNext := gatedAlternativeImage(t, 30, 30, nil)
			source := ImageResource(first, "sample.png")
			newSource := ImageResource(next, "sample.png")
			swatch := NewImage(liveRepaintPixels(20, 10, 200))

			var outerRef, placeholderRef, retryRef Ref
			var shown, spinner, showPrevious bool
			var retries int
			picture := newView(func(*Cx) Element {
				if !shown {
					return Div()
				}
				var pending Element = Image(swatch).ID("placeholder").Ref(&placeholderRef)
				if spinner {
					pending = Spinner().ID("spinner").Label("Loading")
				}
				if showPrevious {
					pending = ImageFromSource(source.WithVersion("retry")).ID("previous")
				}
				current := source
				if retries != 0 {
					current = source.WithVersion("retry")
				}
				if showPrevious {
					current = newSource
				}
				return ImageFromSource(current).ID("preview").Ref(&outerRef).Label("Photo").
					Width(120).Height(72).Padding(4).Border(2, blue).Fit(FitContain).
					Column().AlignItems(Center).JustifyContent(Center).OverflowHidden().
					Placeholder(pending).
					Fallback(Div().Column().AlignItems(Center).Child(
						Text("Photo unavailable").ID("reason"),
						Button("retry", "Retry").Ref(&retryRef).OnClick(func(*Cx) { retries++ }),
					))
			})
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Padding(10).AlignItems(Start).Child(
					Button("before", "Before"), Embed(picture),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 180, verifyIncremental: mode.incremental, verifyNotify: mode.notify})
			defer h.Close()

			const preview = "root/preview"
			const retry = preview + "/retry"
			checkBox := func(role Role) *SemNode {
				t.Helper()
				n := h.Find(preview)
				if n == nil || n.Role != string(role) || n.Label != "Photo" || n.Bounds[2] != 120 || n.Bounds[3] != 72 || outerRef.ID() != preview {
					t.Fatalf("preview: %+v, ref %q", n, outerRef.ID())
				}
				return n
			}
			update(h, picture, func() { shown = true })
			first.wait(t)
			box := checkBox(RoleGroup)
			wantPlaceholder := [4]float32{box.Bounds[0] + 50, box.Bounds[1] + 31, 20, 10}
			placeholder := h.Find(preview + "/placeholder")
			if placeholder == nil || placeholder.Role != string(RoleImage) || placeholder.Bounds != wantPlaceholder ||
				placeholderRef.ID() != preview+"/placeholder" || h.Find(retry) != nil || retryRef.ID() != "" {
				t.Fatalf("image placeholder: %+v, want %v", placeholder, wantPlaceholder)
			}

			update(h, picture, func() { spinner = true })
			if n := h.Find(preview + "/spinner"); n == nil || n.Role != string(RoleProgressBar) || placeholderRef.ID() != "" {
				t.Fatalf("spinner placeholder: %+v, old Ref %q", n, placeholderRef.ID())
			}
			releaseFirst()
			h.Settle()
			checkBox(RoleGroup)
			if h.Find(preview+"/spinner") != nil || h.Find(preview+"/reason") == nil || retryRef.ID() != retry {
				t.Fatal("failed preview did not replace the spinner with fallback content")
			}

			h.Focus("root/before")
			must(t, h.Press("tab"))
			if h.Focused() != retry {
				t.Fatalf("Tab focused %q, want %q", h.Focused(), retry)
			}
			point, err := h.center(retry)
			must(t, err)
			h.PressAt(point.X, point.Y)
			h.do(func() {
				if h.w.interact.captureID() != retry {
					t.Errorf("retry button did not capture the press: %q", h.w.interact.captureID())
				}
			})
			client := hello(t, h, agent.CapMutate)
			must(t, act(t, h, client, retry, agent.OpActivate))
			h.Settle()
			box = checkBox(RoleImage)
			if retryRef.ID() != "" || h.Find(retry) != nil || h.Focused() != "" {
				t.Fatalf("departed fallback: ref %q, focus %q", retryRef.ID(), h.Focused())
			}
			h.do(func() {
				if h.w.interact.captureID() != "" || retries != 1 {
					t.Errorf("capture %q, retry handler count %d", h.w.interact.captureID(), retries)
				}
				// 120x72 minus padding and border is 108x60. FitContain
				// centers the 2:1 decoded image in that content box.
				want := scene.Rect{X: box.Bounds[0] + 6, Y: box.Bounds[1] + 9, W: 108, H: 54}
				images := h.w.presented.scene.Images
				if len(images) != 1 || images[0].Bounds != want {
					t.Errorf("FitContain image: %+v, want %+v", images, want)
				}
			})
			h.ReleaseAt(point.X, point.Y)

			update(h, picture, func() { showPrevious = true })
			next.wait(t)
			checkBox(RoleGroup)
			previous := h.Find(preview + "/previous")
			if previous == nil || previous.Role != string(RoleImage) || previous.Bounds[2] != 36 || previous.Bounds[3] != 18 || first.opens.Load() != 2 {
				t.Fatalf("previous source placeholder: %+v, file opened %d times", previous, first.opens.Load())
			}
			releaseNext()
			h.Settle()
			checkBox(RoleImage)
			if h.Find(preview+"/previous") != nil {
				t.Fatal("previous source was still mounted after the new image arrived")
			}
			noErrors(t, h)
		})
	}
}

func TestImageSourceAlternativePrivate(t *testing.T) {
	root := newView(func(*Cx) Element {
		invalid := ImageSource{}
		return Div().ID("root").Column().Padding(20).AlignItems(Start).Gap(12).Child(
			ImageFromSource(invalid).ID("private").Label("Private image").
				Size(48).OverflowHidden().Private().
				Fallback(Div().ID("ink").Absolute().Left(-10).Top(-10).Size(68).Background(red).
					Child(Text("Private hint").ID("hint").Margin(20))),
			ImageFromSource(invalid).Fallback(Text("Unwrapped notice").ID("notice")),
			ImageFromSource(invalid).Label("Automatic dimensions").
				Fallback(Text("Fallback").ID("natural").Width(80).Height(20)),
		)
	})
	h := headless(t, root)
	h.Run(func(a *App) { a.SetAgentCapability(Sensitive) })
	h.Settle()
	noErrors(t, h)
	low := hello(t, h, agent.CapRead)
	high := hello(t, h, agent.CapSensitive)
	redacted, err := low.Observe(agent.ObserveParams{})
	must(t, err)
	full, err := high.Observe(agent.ObserveParams{})
	must(t, err)
	group := full.Tree.Find("root/private")
	hint := full.Tree.Find("root/private/ink/hint")
	if group == nil || group.Role != string(RoleGroup) || group.Label != "Private image" || !group.Private ||
		hint == nil || hint.Label != "Private hint" || !hint.Private {
		t.Fatalf("private alternate group: %+v, hint: %+v", group, hint)
	}
	for _, id := range []string{"root/private", "root/private/ink", "root/private/ink/hint"} {
		if n := redacted.Tree.Find(id); n == nil || !n.Private || n.Label != "" {
			t.Fatalf("public semantic node %q: %+v", id, n)
		}
	}
	rootNode := full.Tree.Find("root")
	if len(rootNode.Children) != 3 || rootNode.Children[1].ID != "root/notice" || rootNode.Children[1].Role != string(RoleText) {
		t.Fatalf("unnamed image should splice its fallback into the parent: %+v", rootNode)
	}
	if n := rootNode.Children[2]; n.ID != "" || n.Role != string(RoleGroup) || n.Label != "Automatic dimensions" ||
		n.Bounds[2] != 80 || n.Bounds[3] != 20 {
		t.Fatalf("label-only image should use the fallback's natural size: %+v", n)
	}

	t.Run("screenshot", func(t *testing.T) {
		screenshot := func(client *agent.Client) (data []byte) {
			t.Helper()
			shot, err := client.Screenshot(agent.ScreenshotParams{})
			if err != nil && strings.Contains(err.Error(), ErrNoRenderer.Error()) {
				t.Skip(err)
			}
			must(t, err)
			return shot.PNG
		}
		hidden, err := decodePNG(screenshot(low))
		must(t, err)
		visible, err := decodePNG(screenshot(high))
		must(t, err)
		th := LightTheme()
		redaction := color.RGBA{R: uint8(th.Text.R*255 + 0.5), G: uint8(th.Text.G*255 + 0.5), B: uint8(th.Text.B*255 + 0.5), A: 255}
		if got := hidden.RGBAAt(24, 24); got != redaction {
			t.Errorf("redacted image bounds = %v, want %v", got, redaction)
		}
		if got := visible.RGBAAt(24, 24); got != (color.RGBA{R: 255, A: 255}) {
			t.Errorf("visible alternate ink = %v", got)
		}
		if want := visible.RGBAAt(4, 4); hidden.RGBAAt(15, 35) != want || visible.RGBAAt(15, 35) != want {
			t.Errorf("alternate ink escaped the image clip: read %v, sensitive %v, want %v", hidden.RGBAAt(15, 35), visible.RGBAAt(15, 35), want)
		}
	})
}

func TestImageSourceAlternativesVirtualRows(t *testing.T) {
	inModesWith(t, HeadlessOptions{verifyNotify: true}, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		gate, release := gatedAlternativeImage(t, 20, 12, fs.ErrNotExist)
		source := ImageResource(gate, "sample.png")
		items := intKeys(64)
		shown, selected := false, -1
		var waitingRef Ref
		v := newView(func(*Cx) Element {
			return List("list", Slice(items, rowKey), func(_ *Cx, row rowItem, _ int) Element {
				switch {
				case row.id == 0 && shown:
					return ImageFromSource(source).ID("preview").HeightFull().
						Placeholder(Button("waiting", "Row 0 loading").Ref(&waitingRef)).
						Fallback(Text("Row 0 failed").ID("stale"))
				case row.id >= 60:
					return ImageFromSource(ImageSource{}).ID("preview").HeightFull().
						Fallback(Button("retry", fmt.Sprintf("Retry row %d", row.id)).OnClick(func(*Cx) { selected = row.id }))
				default:
					return Text("Other row")
				}
			}).RowHeight(40).Height(122)
		})
		h := headless(t, v)
		update(h, v, func() { shown = true })
		gate.wait(t)
		const waiting = "list/0/preview/waiting"
		if waitingRef.ID() != waiting {
			t.Fatalf("loading row ref %q", waitingRef.ID())
		}
		h.Focus(waiting)
		if h.Focused() != waiting {
			t.Fatal("placeholder button did not receive focus")
		}
		must(t, h.Scroll("list", 10000))
		const retry = "list/63/preview/retry"
		if n := h.Find(retry); n == nil || n.Label != "Retry row 63" || waitingRef.ID() != waiting || h.Focused() != waiting || h.Find(waiting) == nil {
			t.Fatalf("reused row: %+v, pinned Ref %q, focus %q", n, waitingRef.ID(), h.Focused())
		}
		must(t, h.Click(retry))
		if selected != 63 || waitingRef.ID() != "" || h.Find(waiting) != nil {
			t.Fatalf("reused fallback activated row %d, detached Ref %q, semantic=%+v", selected, waitingRef.ID(), h.Find(waiting))
		}
		release()
		must(t, h.Scroll("list", -10000))
		h.Settle()
		if n := h.Find("list/0/preview"); n == nil || n.Role != string(RoleImage) ||
			h.Find("list/0/preview/stale") != nil || h.Focused() != retry || h.Find(retry) == nil || gate.opens.Load() != 2 {
			t.Fatalf("row 0 after remount: %+v, focus %q, retry %+v, reads %d", n, h.Focused(), h.Find(retry), gate.opens.Load())
		}
		h.do(func() { h.w.setFocus("", false) })
		if h.Find(retry) != nil {
			t.Fatalf("unfocused offscreen retry still mounted: %+v", h.Find(retry))
		}
		noErrors(t, h)
	})
}
