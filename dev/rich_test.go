package dev_test

import (
	"errors"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessRichTextEndToEndWithOracle(t *testing.T) {
	isPrivate := core.NewState(false)
	showExtra := core.NewState(false)
	narrow := core.NewState(false)
	dark := core.NewState(false)
	scrollCtrl := core.NewScrollController()

	linkClicks := 0
	ovClicks := 0
	parentSpaces := 0
	var reported []error

	root := core.Func(func(cx *core.Cx) core.Element {
		width := float32(280)
		maxLines := 0
		if narrow.Get(cx) {
			width = 40
			maxLines = 1
		}
		st := core.NewStyle().Width(width).Build()
		if maxLines > 0 {
			st = core.NewStyle().Width(width).MaxLines(maxLines).Build()
		}
		spans := []core.TextSpan{
			core.Span("Read ").AlternativeText("Read "),
			core.Span("guide").Bold().SemanticRole(core.SpanRoleStrong).
				Background(core.ColorSurface).Border(1, core.ColorBorder).Radius(4).PaddingX(3).
				Link(func(*core.Cx) { linkClicks++ }).Href("https://example.com/guide"),
		}
		if showExtra.Get(cx) {
			spans = append(spans,
				core.Span(" and "),
				core.Span("spec").Mono().SemanticRole(core.SpanRoleCode).Href("https://example.com/spec"),
			)
		}
		richEl := core.Rich(spans...).Style(st).ID("doc")
		if isPrivate.Get(cx) {
			richEl = richEl.Private()
		}
		var theme *core.Theme
		if dark.Get(cx) {
			theme = core.DarkTheme()
		} else {
			theme = core.LightTheme()
		}
		return core.WithTheme(theme,
			core.OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
				if ev.Key == core.KeySpace {
					parentSpaces++
					return true
				}
				return false
			}, core.Column(
				core.ScrollView(core.ScrollViewSpec{
					Axis:       core.ScrollAxisVertical,
					Controller: scrollCtrl,
					Child: core.Column(
						core.Div().Style(core.NewStyle().Width(280).Height(20).Build()),
						richEl,
						core.Div().Style(core.NewStyle().Width(280).Height(160).Build()),
					),
				}).Style(core.NewStyle().Width(300).Height(90).Build()),
				core.Overlay(core.OverlaySpec{
					Position: &core.Point{X: 20, Y: 110},
					Content: func(*core.Cx) core.Element {
						return core.Div().Style(core.NewStyle().Width(140).Height(60).Background(core.ColorSurface).Build()).Child(
							core.Rich(
								core.Span("Overlay "),
								core.Span("multi word wrapped link").Link(func(*core.Cx) { ovClicks++ }),
							).Style(core.NewStyle().Width(110).Build()).ID("ov-doc"),
						)
					},
				}),
			)),
		)
	})

	h := dev.NewHeadless(root,
		dev.WithSize(360, 220),
		dev.WithManualClock(),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()
	h.App().OnError(func(err error) { reported = append(reported, err) })

	// 1. SemanticTree and AccessibilityTree projection.
	docSem, ok := h.Find("doc")
	if !ok || docSem.Label() != "Read guide" || docSem.InlineSemanticCount() != 1 {
		t.Fatalf("initial doc sem mismatch: ok=%v label=%q inline=%d", ok, docSem.Label(), docSem.InlineSemanticCount())
	}
	linkSem, ok := h.Find("doc/link0")
	if !ok || linkSem.Role() != core.RoleLink || linkSem.Value() != "https://example.com/guide" {
		t.Fatalf("doc/link0 sem mismatch: ok=%v role=%v val=%q", ok, linkSem.Role(), linkSem.Value())
	}
	ax := h.AccessibilityTree()
	if ax == nil || ax.Find("doc/link0") == nil {
		t.Fatal("expected doc/link0 in AccessibilityTree")
	}

	// 2. Tab + Enter activates link; Space does not activate and bubbles.
	h.Press(core.KeyTab)
	h.Press(core.KeySpace)
	if linkClicks != 0 || parentSpaces != 1 {
		t.Fatalf("KeySpace on link mismatch: clicks=%d spaces=%d", linkClicks, parentSpaces)
	}
	h.Press(core.KeyEnter)
	if linkClicks != 1 {
		t.Fatalf("KeyEnter on link mismatch: clicks=%d", linkClicks)
	}

	// 3. Scroll + click link inside active overlay.
	h.Scroll(60, 40, 0, 12)
	ovLinkSem, ok := h.Find("ov-doc/link0")
	if !ok || ovLinkSem.Bounds().Empty() {
		t.Fatal("expected visible ov-doc/link0 in active overlay")
	}
	h.ClickAt(ovLinkSem.Bounds().Center())
	if ovClicks != 1 {
		t.Fatalf("overlay link click = %d, want 1", ovClicks)
	}

	// 4. Add second href-only span + switch theme + activate href link (ErrUnsupported).
	showExtra.Set(true)
	dark.Set(true)
	h.Frame()
	specLink, ok := h.Find("doc/link1")
	if !ok || specLink.Value() != "https://example.com/spec" {
		t.Fatalf("doc/link1 mismatch: ok=%v val=%q", ok, specLink.Value())
	}
	if err := h.ClickPath("doc/link1"); err != nil {
		t.Fatalf("ClickPath(doc/link1) failed: %v", err)
	}
	if len(reported) == 0 || !errors.Is(reported[len(reported)-1], core.ErrUnsupported) {
		t.Fatalf("expected core.ErrUnsupported from href-only link, got %v", reported)
	}

	// 5. Dynamic Private toggle + Redacted() COW verification.
	isPrivate.Set(true)
	h.Frame()
	origSem := h.SemanticTree()
	redSem := origSem.Redacted()
	redDoc, _ := redSem.Find("doc")
	origDoc, _ := origSem.Find("doc")
	if redDoc.Label() != "" || redDoc.InlineSemanticCount() != 0 {
		t.Fatalf("Redacted doc must clear label and inlineSemantics: label=%q count=%d", redDoc.Label(), redDoc.InlineSemanticCount())
	}
	if origDoc.InlineSemanticCount() != 2 {
		t.Fatalf("original immutable SemanticTree mutated by Redacted(): count=%d", origDoc.InlineSemanticCount())
	}

	// 6. Narrow + MaxLines(1) truncation collapses links, restoring width revives them cleanly.
	narrow.Set(true)
	h.Frame()
	if _, found := h.Find("doc/link1"); found {
		t.Fatal("truncated doc/link1 must disappear from SemanticTree")
	}
	narrow.Set(false)
	h.Frame()
	if _, found := h.Find("doc/link1"); !found {
		t.Fatal("restored doc/link1 must reappear in SemanticTree")
	}
}
