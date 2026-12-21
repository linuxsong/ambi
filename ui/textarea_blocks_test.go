package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/gofont/goregular"
)

// Benchmark fixture generators below match internal/loads/textedit/data.go and
// internal/text/blocks_bench_test.go byte for byte (ADR-094 §6.2).
var (
	blockDocZHClauses = [...]string{"界面框架要在每一帧之内完成布局", "文字排版要处理中英文混排", "滚动时只重绘可见的区域",
		"输入法组合期间不提交文本", "光标移到行尾以后继续向下", "选择范围跨越多行时要正确高亮", "测试应当可以无人值守地运行",
		"性能目标以判定机上的测量为准", "每次编辑之后重新计算换行", "长文档的编辑延迟不应超过一帧", "字体回退按文字选择合适的字形",
		"标点挤压遵循中文排版的习惯", "行高和基线在混排时保持一致", "撤销与重做记录每一次提交", "粘贴之前先把剪贴板内容规范化",
		"窗口缩放时文字重新排版", "表格的列宽随内容自动调整", "菜单打开后焦点留在第一项", "对话框关闭后焦点回到原处",
		"动画在后台窗口里暂停"}
	blockDocENWords = [...]string{"the", "frame", "layout", "caret", "selection", "paragraph", "glyph", "shaping", "renderer",
		"budget", "wraps", "moves", "measures", "draws", "keeps", "line", "text", "window", "scroll", "input",
		"each", "after", "before", "every", "edit", "cache", "width", "height", "font", "fallback", "cluster",
		"break", "word", "space", "visible", "region", "commit", "undo", "redo", "and", "with", "of", "to", "in"}
	blockDocTerms = [...]string{"TextArea", "GPU", "P95", "Unicode 15.1", "UTF-8", "120 Hz", "ADR-009", "frames.csv",
		"HarfBuzz", "Go 1.24", "8.33 ms", "Agent", "macOS", "Windows", "Linux", "API", "CJK", "2026 年"}
	blockDocZHPunct = [...]string{"，", "；", "："}
)

func blockDocEnglish(r *rand.Rand, b *strings.Builder) {
	for w := range 4 + r.IntN(12) {
		word := blockDocENWords[r.IntN(len(blockDocENWords))]
		if w == 0 {
			b.WriteString(strings.ToUpper(word[:1]))
			b.WriteString(word[1:])
			continue
		}
		b.WriteByte(' ')
		b.WriteString(word)
	}
	b.WriteByte('.')
}

func blockDocChinese(r *rand.Rand, b *strings.Builder, mixed bool) {
	clauses := 1 + r.IntN(3)
	for c := range clauses {
		if c > 0 {
			b.WriteString(blockDocZHPunct[r.IntN(len(blockDocZHPunct))])
		}
		if mixed && r.IntN(2) == 0 {
			b.WriteString("在 ")
			b.WriteString(blockDocTerms[r.IntN(len(blockDocTerms))])
			b.WriteString(" 里")
		}
		b.WriteString(blockDocZHClauses[r.IntN(len(blockDocZHClauses))])
	}
	b.WriteString("。")
}

func makeMixedBlocksDoc(seed uint64, lines int) string {
	r := rand.New(rand.NewPCG(seed, 0x74657874))
	var b strings.Builder
	section := 0
	for i := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		switch k := r.IntN(20); {
		case k < 3:
			// A blank line between paragraphs.
		case k == 3:
			section++
			b.WriteString("## 第 ")
			b.WriteString(strconv.Itoa(section))
			b.WriteString(" 节 Section ")
			b.WriteString(strconv.Itoa(section))
		case k < 9:
			for s := range 1 + r.IntN(3) {
				if s > 0 {
					b.WriteByte(' ')
				}
				blockDocEnglish(r, &b)
			}
		case k < 14:
			for range 1 + r.IntN(3) {
				blockDocChinese(r, &b, false)
			}
		default:
			for range 1 + r.IntN(3) {
				blockDocChinese(r, &b, true)
			}
		}
	}
	return b.String()
}

func makeASCIIBlocksDoc(seed uint64, minBytes int) string {
	r := rand.New(rand.NewPCG(seed, 0x74657874))
	var b strings.Builder
	for i := 0; b.Len() < minBytes; i++ {
		if i > 0 {
			b.WriteByte('\n')
		}
		if r.IntN(5) == 0 {
			continue
		}
		for s := range 1 + r.IntN(3) {
			if s > 0 {
				b.WriteByte(' ')
			}
			blockDocEnglish(r, &b)
		}
	}
	return b.String()
}

func makeSingleParagraphDoc(size int) string {
	s := strings.ReplaceAll(makeMixedBlocksDoc(1, 5000), "\n", " ")
	if len(s) > size {
		for !utf8.RuneStart(s[size]) {
			size--
		}
		return s[:size]
	}
	return s
}

func areaCacheSnapshot(h *Headless, id string) (blk *text.Blocks, rev uint64, reshaped, rebroken int, shapeCalls uint64) {
	h.do(func() {
		shapeCalls = h.w.app.fonts.ShapeCalls()
		if st := h.w.states[id]; st != nil && st.area != nil {
			blk = st.area.blocks
			rev = st.area.rev
			if blk != nil {
				reshaped, rebroken = blk.Counts()
			}
		}
	})
	return blk, rev, reshaped, rebroken, shapeCalls
}

func assertAreaMatchesFreshBlocks(t *testing.T, h *Headless, id string) {
	t.Helper()
	h.do(func() {
		n := h.w.presented.byID.get(id)
		if n == nil {
			t.Fatalf("missing node %q", id)
		}
		if n.para != nil {
			t.Fatalf("%s unexpectedly retains n.para", id)
		}
		st := h.w.states[id]
		if st == nil || st.area == nil || st.area.blocks == nil {
			t.Fatalf("%s missing elemState.area.blocks", id)
		}
		got := st.area.blocks
		committed := h.w.resolvedFieldText(n)
		wantText := committed
		a, c, preLen := -1, -1, 0
		if ed := st.edit; ed != nil && sameStringStorage(ed.text, committed) {
			if pre, pc := h.w.preeditIn(n); pre != "" {
				wantText, _, _ = withPreedit(ed, pre, pc)
				a, c = ed.selRange()
				preLen = len(pre)
			}
		}
		b := &builder{w: h.w, th: h.w.app.theme, fonts: h.w.app.fonts, scale: h.w.scale}
		runs, _ := editorRuns(h.w.editorDecorations(n, committed), a, c, preLen)
		optSt, opt := b.areaTextOptions(n, n.layoutContent(h.w.scale).Width)
		want := h.w.app.fonts.NewBlocks(wantText, runs, optSt, opt)
		if got.Text() != want.Text() {
			t.Fatalf("%s Blocks.Text mismatch: got len=%d want len=%d", id, len(got.Text()), len(want.Text()))
		}
		if got.Paragraphs() != want.Paragraphs() || got.LineCount() != want.LineCount() ||
			got.Width() != want.Width() || got.Height() != want.Height() ||
			got.LineHeight() != want.LineHeight() || got.Baseline() != want.Baseline() ||
			got.EmptyRightToLeft() != want.EmptyRightToLeft() {
			t.Fatalf("%s Blocks summary mismatch: got=(p=%d l=%d w=%v h=%v lh=%v) want=(p=%d l=%d w=%v h=%v lh=%v)",
				id, got.Paragraphs(), got.LineCount(), got.Width(), got.Height(), got.LineHeight(),
				want.Paragraphs(), want.LineCount(), want.Width(), want.Height(), want.LineHeight())
		}
		for k := range want.Paragraphs() {
			gp, gs, gt := got.Paragraph(k)
			wp, ws, wt := want.Paragraph(k)
			if gs != ws || gt != wt || len(gp.Lines) != len(wp.Lines) || gp.Width != wp.Width || gp.Height != wp.Height {
				t.Fatalf("%s paragraph %d mismatch: got=(start=%d top=%v lines=%d) want=(start=%d top=%v lines=%d)",
					id, k, gs, gt, len(gp.Lines), ws, wt, len(wp.Lines))
			}
			for li := range wp.Lines {
				gl, wl := &gp.Lines[li], &wp.Lines[li]
				if gl.Start != wl.Start || gl.End != wl.End || gl.Width != wl.Width ||
					gl.Height != wl.Height || gl.Baseline != wl.Baseline || gl.RightToLeft != wl.RightToLeft ||
					len(gl.Glyphs) != len(wl.Glyphs) {
					t.Fatalf("%s paragraph %d line %d mismatch: got=%+v want=%+v", id, k, li, *gl, *wl)
				}
				for gi := range wl.Glyphs {
					if gl.Glyphs[gi] != wl.Glyphs[gi] {
						t.Fatalf("%s paragraph %d line %d glyph %d mismatch: got=%+v want=%+v", id, k, li, gi, gl.Glyphs[gi], wl.Glyphs[gi])
					}
				}
			}
		}
	})
}

func TestAreaZeroReshapeOnSelectionMoveScrollRepaint(t *testing.T) {
	var lines []string
	for i := range 60 {
		lines = append(lines, "Paragraph "+strconv.Itoa(i)+" holds wrapped English and 中文 内容 for testing zero-reshape queries.")
	}
	doc := strings.Join(lines, "\n")
	for _, verify := range []bool{false, true} {
		for _, isEditor := range []bool{false, true} {
			name := "TextArea"
			if isEditor {
				name = "Editor"
			}
			if verify {
				name += "/verify-incremental"
			} else {
				name += "/shape-calls"
			}
			t.Run(name, func(t *testing.T) {
				if !verify {
					// Verifier oracles run extra full builds against the shared FontSystem.
					t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
					t.Setenv("AMBI_VERIFY_NOTIFY", "")
				}
				value := doc
				root := newView(func(*Cx) Element {
					var field Element
					if isEditor {
						field = Editor("doc", value).OnChange(func(_ *Cx, s string) { value = s }).
							Decorations(func(s string) []Decoration {
								return []Decoration{Decorate(0, min(9, len(s))).Bold(), Decorate(10, min(20, len(s))).Italic()}
							}).Rows(4).MaxRows(8).Width(220)
					} else {
						field = TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).
							Width(220).Height(120)
					}
					return Div().ID("root").Column().Child(field, Spinner())
				})
				h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 300, ManualClock: true, verifyIncremental: verify})
				defer h.Close()
				noErrors(t, h)
				id := "root/doc"
				h.Focus(id)
				_, baseRev, baseShaped, baseBroken, baseCalls := areaCacheSnapshot(h, id)
				if baseShaped != 60 {
					t.Fatalf("initial reshaped = %d, want 60", baseShaped)
				}

				assertUnchanged := func(step string) {
					t.Helper()
					_, rev, shaped, broken, calls := areaCacheSnapshot(h, id)
					if rev != baseRev || shaped != baseShaped || broken != baseBroken || (!verify && calls != baseCalls) {
						t.Fatalf("%s triggered unexpected work: rev=%d->%d shaped=%d->%d broken=%d->%d shapeCalls=%d->%d",
							step, baseRev, rev, baseShaped, shaped, baseBroken, broken, baseCalls, calls)
					}
				}

				// 1. Caret moves.
				for _, key := range []string{"home", "right", "down", "down", "pagedown", "end", "up", "pageup", "left"} {
					must(t, h.Press(key))
					assertUnchanged("caret:" + key)
				}

				// 2. Selection (keyboard + pointer drag + select all).
				for _, key := range []string{"shift-right", "shift-down", "shift-down", "mod-a"} {
					must(t, h.Press(key))
					assertUnchanged("select:" + key)
				}
				cb := contentOf(h, id)
				h.PressAt(cb.X+8, cb.Y+8)
				h.MoveAt(cb.X+60, cb.Y+48)
				h.ReleaseAt(cb.X+60, cb.Y+48)
				assertUnchanged("select:drag")

				// 3. Scroll and repaint / indicator animation ticks.
				must(t, h.Scroll(id, 48))
				assertUnchanged("scroll:48")
				must(t, h.Scroll(id, 0))
				assertUnchanged("scroll:0")
				h.Advance(300 * time.Millisecond)
				assertUnchanged("repaint:spinner")
				h.do(func() { h.w.markDirty() })
				noErrors(t, h)
				assertUnchanged("dirty-rebuild")
			})
		}
	}
}

func TestAreaIncrementalEditWidthPreeditAndExternalChange(t *testing.T) {
	paras := make([]string, 12)
	for i := range paras {
		paras[i] = "Line " + strconv.Itoa(i) + " alpha beta gamma delta"
	}

	for _, verify := range []bool{false, true} {
		mode := "shape-calls"
		if verify {
			mode = "verify-incremental"
		}
		t.Run(mode, func(t *testing.T) {
			if !verify {
				// Verifier oracles run extra full builds against the shared FontSystem.
				t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				t.Setenv("AMBI_VERIFY_NOTIFY", "")
			}
			edValue := strings.Join(paras, "\n")
			passiveValue := strings.Join(paras, "\n")
			width := float32(220)
			decoBoldEnd := 4

			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Editor("ed", edValue).OnChange(func(_ *Cx, s string) { edValue = s }).
						Decorations(func(s string) []Decoration {
							if len(s) >= decoBoldEnd && decoBoldEnd > 0 {
								return []Decoration{Decorate(0, decoBoldEnd).Bold()}
							}
							return nil
						}).Rows(3).MaxRows(6).Width(width),
					TextArea("passive", passiveValue).OnChange(func(_ *Cx, s string) { passiveValue = s }).Width(width).Height(90),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 420, Height: 420, verifyIncremental: verify})
			defer h.Close()
			noErrors(t, h)

			const edID = "root/ed"
			const passiveID = "root/passive"

			step := func(label, id string, wantShaped, wantCalls int, fn func()) {
				t.Helper()
				_, _, s0, _, c0 := areaCacheSnapshot(h, id)
				fn()
				noErrors(t, h)
				_, _, s1, _, c1 := areaCacheSnapshot(h, id)
				if s1-s0 != wantShaped || (!verify && int(c1-c0) != wantCalls) {
					t.Fatalf("%s shaped=%d calls=%d, want %d/%d", label, s1-s0, c1-c0, wantShaped, wantCalls)
				}
				assertAreaMatchesFreshBlocks(t, h, id)
			}

			// 1. Typing in paragraph 5 reshapes only that 1 paragraph.
			h.Focus(edID)
			offsetPara5 := 0
			for i := range 5 {
				offsetPara5 += len(paras[i]) + 1
			}
			offsetPara5 += 7
			h.do(func() { h.w.selectText(offsetPara5, offsetPara5) })
			step("typing 1 char in middle paragraph", edID, 1, 1, func() {
				h.Type("!")
			})

			// 2. Unfocused external value change via changedRange only shapes the touched paragraph(s).
			pLines := strings.Split(passiveValue, "\n")
			pLines[9] = pLines[9] + " [updated]"
			step("external 1-paragraph change", passiveID, 1, 1, func() {
				update(h, root, func() { passiveValue = strings.Join(pLines, "\n") })
			})

			// 3. Width change only rebreaks lines with zero HarfBuzz shaping calls.
			_, _, edShaped0, edBroken0, calls0 := areaCacheSnapshot(h, edID)
			_, _, pShaped0, pBroken0, _ := areaCacheSnapshot(h, passiveID)
			update(h, root, func() { width = 140 })
			noErrors(t, h)
			_, _, edShaped1, edBroken1, calls1 := areaCacheSnapshot(h, edID)
			_, _, pShaped1, pBroken1, _ := areaCacheSnapshot(h, passiveID)
			if edShaped1 != edShaped0 || pShaped1 != pShaped0 || (!verify && calls1 != calls0) {
				t.Fatalf("width change reshaped paragraphs: ed=%d p=%d calls=%d, want 0",
					edShaped1-edShaped0, pShaped1-pShaped0, calls1-calls0)
			}
			if edBroken1 <= edBroken0 || pBroken1 <= pBroken0 {
				t.Fatalf("width change did not rebreak: ed=%d p=%d", edBroken1-edBroken0, pBroken1-pBroken0)
			}
			assertAreaMatchesFreshBlocks(t, h, edID)
			assertAreaMatchesFreshBlocks(t, h, passiveID)

			// 4. IME composition lifecycle: enter -> update -> move caret -> editorRows no ping-pong -> cancel -> commit.
			h.do(func() { h.w.selectText(offsetPara5, offsetPara5) })
			noErrors(t, h)
			step("entering preedit", edID, 1, 1, func() {
				h.do(func() { h.w.preeditInput("n", 1) })
			})
			step("updating preedit", edID, 1, 1, func() {
				h.do(func() { h.w.preeditInput("ni", 2) })
			})
			_, _, s2, b2, c2 := areaCacheSnapshot(h, edID)
			h.do(func() { h.w.preeditInput("ni", 1) })
			noErrors(t, h)
			_, _, s3, b3, c3 := areaCacheSnapshot(h, edID)
			if s3 != s2 || b3 != b2 || (!verify && c3 != c2) {
				t.Fatalf("moving preedit caret reshaped/rebroken: shaped=%d broken=%d calls=%d", s3-s2, b3-b2, c3-c2)
			}
			h.do(func() {
				ac := h.w.states[edID].area
				if ac == nil || !ac.preActive || !ac.rowsValid || ac.blocks.Paragraphs() != 12 {
					t.Fatalf("unexpected preedit/editorRows cache state: %+v", ac)
				}
			})
			step("canceling preedit", edID, 1, 1, func() {
				h.do(func() { h.w.preeditInput("", 0) })
			})

			// Re-enter and commit on the same paragraph.
			step("re-entering preedit", edID, 1, 1, func() {
				h.do(func() { h.w.preeditInput("hao", 3) })
			})
			step("committing preedit", edID, 1, 1, func() {
				h.do(func() {
					h.w.preeditInput("", 0)
					h.w.textInput("好")
				})
			})

			// 5. Clearing all text to empty keeps placeholder working, and typing again stays incremental.
			must(t, h.Press("mod-a"))
			must(t, h.Press("backspace"))
			noErrors(t, h)
			if edValue != "" {
				t.Fatalf("value after clear = %q, want empty", edValue)
			}
			assertAreaMatchesFreshBlocks(t, h, edID)
			h.Type("abc")
			noErrors(t, h)
			assertAreaMatchesFreshBlocks(t, h, edID)

			// 6. Changing decoration on paragraph 0 only reshapes paragraph 0.
			update(h, root, func() { edValue = strings.Join(paras, "\n") })
			step("decoration change on 1 paragraph", edID, 1, 1, func() {
				update(h, root, func() { decoBoldEnd = 2 })
			})
		})
	}
}

func TestAreaViewportCullsOffscreenLines(t *testing.T) {
	lines := make([]string, 500)
	for i := range lines {
		lines[i] = "Row " + strconv.Itoa(i) + " abcd"
	}
	value := strings.Join(lines, "\n")
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(240).Rows(6).Padding(4).FontSize(14).LineHeight(1.2),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220})
	defer h.Close()
	noErrors(t, h)
	const id = "root/doc"
	h.Focus(id)
	must(t, h.Press("mod-a"))

	var glyphs, selQuads, totalGlyphs int
	h.do(func() {
		sc := h.w.presented.scene
		glyphs = len(sc.Glyphs)
		selColor := toSceneColor(h.w.app.theme.Selection, 1)
		for _, q := range sc.Quads {
			if q.Fill == selColor {
				selQuads++
			}
		}
		blk := h.w.states[id].area.blocks
		for bl := range blk.LinesFrom(0, 0) {
			totalGlyphs += len(bl.Line.Glyphs)
		}
	})
	if glyphs == 0 || glyphs >= totalGlyphs/10 {
		t.Fatalf("expected viewport culling to draw small fraction of glyphs: drawn=%d total=%d", glyphs, totalGlyphs)
	}
	if selQuads == 0 || selQuads > 20 {
		t.Fatalf("expected viewport culling on selection quads: quads=%d", selQuads)
	}
}

func TestEditDiffRingBoundaries(t *testing.T) {
	// Direct ring unit tests at cap (8), cap+1 (9), overlap, and invalidate.
	t.Run("ring-cap-and-overflow", func(t *testing.T) {
		var ed editState
		ed.text = "0123456789abcdefghijklmnopqrstuvwxyz"
		base := ed.text
		for i := range editDiffRingCap {
			off := i * 2
			ed.replace(off, off+1, "X")
		}
		s, oe, ne, ok := ed.diff.combinedSince(0)
		if !ok {
			t.Fatal("combinedSince(0) at cap returned ok=false, want true")
		}
		if base[:s]+ed.text[s:ne]+base[oe:] != ed.text {
			t.Fatalf("combined cap range (%d,%d,%d) failed to reconstruct text", s, oe, ne)
		}
		// cap + 1 overflows the ring for baseRev=0 and keeps working from baseRev=1.
		ed.replace(0, 1, "Y")
		if _, _, _, ok := ed.diff.combinedSince(0); ok {
			t.Fatal("combinedSince(0) at cap+1 returned ok=true, want false overflow fallback")
		}
		if s1, oe1, ne1, ok := ed.diff.combinedSince(1); !ok || s1 < 0 || oe1 < s1 || ne1 < s1 {
			t.Fatalf("combinedSince(1) after overflow failed: ok=%v (%d,%d,%d)", ok, s1, oe1, ne1)
		}
		// Overwriting from right-to-left and middle overlaps preserves exact span math.
		var ed2 editState
		ed2.text = "abcdef\nghi\njkl"
		base2 := ed2.text
		r2Start := ed2.diff.rev
		ed2.replace(7, 10, "HELLO WORLD") // mid
		ed2.replace(2, 4, "ZZ")           // before
		ed2.replace(9, 13, "!!")          // overlaps inside first edit + extends into rest
		ds, doe, dne, ok := ed2.diff.combinedSince(r2Start)
		if !ok || base2[:ds]+ed2.text[ds:dne]+base2[doe:] != ed2.text {
			t.Fatalf("overlapping combinedSince mismatch: ok=%v (%d,%d,%d)", ok, ds, doe, dne)
		}
		// Invalidate resets validMin cleanly, then subsequent edits resume O(1) diffs.
		ed2.diff.invalidate()
		if _, _, _, ok := ed2.diff.combinedSince(r2Start); ok {
			t.Fatal("combinedSince before invalidate unexpectedly succeeded")
		}
		afterInv := ed2.diff.rev
		ed2.replace(1, 2, "q")
		if s, oe, ne, ok := ed2.diff.combinedSince(afterInv); !ok || s != 1 || oe != 2 || ne != 2 {
			t.Fatalf("combinedSince after invalidate returned ok=%v (%d,%d,%d)", ok, s, oe, ne)
		}
	})

	// End-to-end headless checks forcing both cap (fast) and cap+1 (changedRange fallback) paths.
	for _, edits := range []int{editDiffRingCap, editDiffRingCap + 1} {
		name := "fast-cap"
		if edits > editDiffRingCap {
			name = "slow-cap+1"
		}
		t.Run(name, func(t *testing.T) {
			value := "para 0 alpha\npara 1 beta gamma\npara 2 delta\npara 3 epsilon"
			root := newView(func(*Cx) Element {
				return Div().ID("root").Child(TextArea("doc", value).OnChange(func(_ *Cx, s string) { value = s }).Width(240).Height(140))
			})
			h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
			defer h.Close()
			const id = "root/doc"
			h.Focus(id)
			_, rev0, shaped0, _, _ := areaCacheSnapshot(h, id)

			h.do(func() {
				n := h.w.presented.byID.get(id)
				ed := h.w.fieldEdit(n)
				// Perform `edits` distinct edits in separate paragraphs before rendering one frame.
				ed.record(editTyping)
				for i := range edits {
					pos := min(len(ed.text), 13+(i%2)*10)
					ed.replace(pos, pos, strconv.Itoa(i%10))
				}
				ed.caret = len(ed.text)
				ed.anchor = ed.caret
				h.w.fieldChanged(n, ed)
			})
			noErrors(t, h)
			assertAreaMatchesFreshBlocks(t, h, id)
			_, rev1, shaped1, _, _ := areaCacheSnapshot(h, id)
			if rev1 <= rev0 || shaped1 <= shaped0 {
				t.Fatalf("burst edits=%d did not update blocks cache: rev %d->%d shaped %d->%d", edits, rev0, rev1, shaped0, shaped1)
			}
			// Undo also keeps Blocks consistent (with multi-change step > cap triggering fallback).
			must(t, h.Press("mod-z"))
			noErrors(t, h)
			assertAreaMatchesFreshBlocks(t, h, id)
		})
	}
}

func TestAreaSizesAndCacheOwnership(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
		if got := unsafe.Sizeof(elemState{}); got > 160 {
			t.Fatalf("elemState grew to %d bytes (> 160 class)", got)
		}
		if got := unsafe.Sizeof(node{}); got != 232 {
			t.Fatalf("node size = %d, want 232", got)
		}
		if got := unsafe.Sizeof(Style{}); got != 312 {
			t.Fatalf("Style size = %d, want 312", got)
		}
	}

	// Editing a multi-paragraph multi-line document must not put whole documents into
	// FontSystem's shared Paragraph LRU and evict short static Text entries.
	const probeText = "static probe label"
	doc := makeMixedBlocksDoc(7, 250)
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Text(probeText).ID("probe"),
			TextArea("doc", doc).OnChange(func(_ *Cx, s string) { doc = s }).Width(240).Height(120),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240})
	defer h.Close()
	noErrors(t, h)

	h.Focus("root/doc")
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		h.Type(s)
		noErrors(t, h)
	}
	h.do(func() {
		probeNode := h.w.presented.byID.get("root/probe")
		if probeNode == nil || probeNode.para == nil {
			t.Fatal("missing probe paragraph")
		}
		probeNode.para = nil // force re-lookup via FontSystem's shared LRU
		callsBefore := h.w.app.fonts.ShapeCalls()
		b := &builder{w: h.w, fonts: h.w.app.fonts, scale: h.w.scale}
		_ = b.paragraph(probeNode)
		if h.w.app.fonts.ShapeCalls() != callsBefore {
			t.Fatalf("multi-line edits evicted cached probe paragraph from FontSystem LRU")
		}
	})
}

// Verify platform.TextLines still lines up paragraph starts/ends after incremental updates.
func TestAreaAccessibilityBlocksSnapshot(t *testing.T) {
	value := "alpha paragraph\nbeta wrapped words that cross one line at least\ngamma last line\n"
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(TextArea("log", value).OnChange(func(_ *Cx, s string) { value = s }).Width(160).Height(100))
	})
	h := headless(t, root)
	const id = "root/log"
	h.Focus(id)
	pos := strings.Index(value, "beta") + 5
	h.do(func() { h.w.selectText(pos, pos) })
	h.Type("INSERT ")
	var snap platform.AccessibleText
	var ok bool
	h.do(func() { snap, ok = (*platformHandler)(h.w).TextLines(id) })
	if !ok || snap.Text != value || snap.LineCount() < 3 {
		t.Fatalf("TextLines ok=%v count=%d len=%d", ok, snap.LineCount(), len(snap.Text))
	}
	offset := 0
	for i := range snap.LineCount() {
		l := snap.Line(i)
		if l.Start != offset || l.End <= l.Start {
			t.Fatalf("line %d discontinuous: [%d,%d) want start %d", i, l.Start, l.End, offset)
		}
		offset = l.End
	}
	if offset != len(snap.Text) {
		t.Fatalf("lines ended at %d, want %d", offset, len(snap.Text))
	}
}

func TestAreaBlocksFixtureAlignment(t *testing.T) {
	lines5000 := makeMixedBlocksDoc(1, 5000)
	const want5000Len = 654742
	const want5000SHA = "16537a08557c3f15310085961b0944832678931f4548b29951a34f207a37a8de"
	sum5000 := sha256.Sum256([]byte(lines5000))
	if len(lines5000) != want5000Len || hex.EncodeToString(sum5000[:]) != want5000SHA {
		t.Fatalf("makeMixedBlocksDoc(1, 5000): %d bytes sha256=%x, want %d bytes %s",
			len(lines5000), sum5000, want5000Len, want5000SHA)
	}
	mixed1MiB := makeMixedBlocksDoc(1, 8107)
	if len(mixed1MiB) < 1<<20 {
		t.Fatalf("makeMixedBlocksDoc(1, 8107) = %d bytes, want >= 1 MiB", len(mixed1MiB))
	}
	ascii1MiB := makeASCIIBlocksDoc(1, 1<<20)
	if len(ascii1MiB) < 1<<20 {
		t.Fatalf("makeASCIIBlocksDoc(1, 1<<20) = %d bytes, want >= 1 MiB", len(ascii1MiB))
	}
	para := makeSingleParagraphDoc(256 << 10)
	if strings.ContainsRune(para, '\n') || len(para) > 256<<10 || len(para) <= (256<<10)-4 {
		t.Fatalf("makeSingleParagraphDoc(256KiB) len=%d hasNewline=%v", len(para), strings.ContainsRune(para, '\n'))
	}
}

func TestAreaPreeditWidthChangeZeroReshape(t *testing.T) {
	runCase := func(t *testing.T, name, initial string, selStart, selEnd int, trailingCase bool, verify bool) {
		t.Run(name, func(t *testing.T) {
			if !verify {
				t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
				t.Setenv("AMBI_VERIFY_NOTIFY", "")
			}
			val := initial
			width := float32(280)
			root := newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Editor("ed", val).
						OnChange(func(_ *Cx, s string) { val = s }).
						Decorations(func(s string) []Decoration {
							var out []Decoration
							if idx := strings.Index(s, "bold"); idx >= 0 {
								out = append(out, Decorate(idx, idx+len("bold")).Bold())
							}
							if idx := strings.Index(s, "italic"); idx >= 0 {
								out = append(out, Decorate(idx, idx+len("italic")).Italic())
							}
							return out
						}).
						Width(width).
						Rows(1).
						MaxRows(12).
						FontSize(14).
						LineHeight(1.25),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 500, verifyIncremental: verify})
			defer h.Close()
			const edID = "root/ed"
			h.Focus(edID)
			h.do(func() { h.w.selectText(selStart, selEnd) })

			freshCommittedRows := func() int {
				var rows int
				h.do(func() {
					n := h.w.presented.byID.get(edID)
					b := &builder{w: h.w, th: h.w.app.theme, fonts: h.w.app.fonts, scale: h.w.scale}
					segs := h.w.editorDecorations(n, val)
					st, opt := b.areaTextOptions(n, n.layoutContent(h.w.scale).Width)
					runs, _ := editorRuns(segs, -1, -1, 0)
					blk := h.w.app.fonts.NewBlocks(val, runs, st, opt)
					rows = blocksRows(blk)
				})
				return rows
			}

			// Enter active IME composition.
			h.do(func() { h.w.preeditInput("nihao", 5) })
			assertAreaMatchesFreshBlocks(t, h, edID)

			h1 := h.Find(edID).Bounds[3]
			rowsW1 := freshCommittedRows()
			_, _, shaped0, _, calls0 := areaCacheSnapshot(h, edID)

			// Shrink width while keeping preedit active: zero shaping!
			update(h, root, func() { width = 130 })
			noErrors(t, h)

			blk1, _, shaped1, _, calls1 := areaCacheSnapshot(h, edID)
			if !verify && (shaped1 != shaped0 || calls1 != calls0) {
				t.Fatalf("shrinking width during preedit reshaped: shaped %d->%d, shapeCalls %d->%d",
					shaped0, shaped1, calls0, calls1)
			}
			assertAreaMatchesFreshBlocks(t, h, edID)
			rowsW2 := freshCommittedRows()
			if rowsW2 <= rowsW1 && !trailingCase {
				t.Fatalf("expected committed rows to grow when narrowing from 280 (%d) to 130 (%d)", rowsW1, rowsW2)
			}
			h2 := h.Find(edID).Bounds[3]
			if !trailingCase && !(h2 > h1) {
				t.Fatalf("Editor MaxRows height did not grow on narrow width during preedit: %.1f -> %.1f", h1, h2)
			}
			h.do(func() {
				if ac := h.w.states[edID].area; !ac.rowsValid || ac.rowsCount != rowsW2 {
					t.Fatalf("editorRows cache count = %d (valid=%v), want %d", ac.rowsCount, ac.rowsValid, rowsW2)
				}
			})
			if blk1.Text() == val {
				t.Fatalf("preedit text was unexpectedly stripped from active Blocks")
			}

			// Update composition with a long preedit string that wraps more lines than
			// committed text, then widen back to 280: zero shaping and accurate committed rows.
			longPre := "longpreedit phrase that wraps across lines without changing committed rows"
			h.do(func() { h.w.preeditInput(longPre, len(longPre)) })
			assertAreaMatchesFreshBlocks(t, h, edID)

			_, _, shaped2, _, calls2 := areaCacheSnapshot(h, edID)
			update(h, root, func() { width = 280 })
			noErrors(t, h)
			blk3, _, shaped3, _, calls3 := areaCacheSnapshot(h, edID)
			if !verify && (shaped3 != shaped2 || calls3 != calls2) {
				t.Fatalf("widening after preedit update reshaped: shaped %d->%d, shapeCalls %d->%d",
					shaped2, shaped3, calls2, calls3)
			}
			assertAreaMatchesFreshBlocks(t, h, edID)
			h.do(func() {
				ac := h.w.states[edID].area
				if !ac.rowsValid || ac.rowsCount != rowsW1 {
					t.Fatalf("editorRows after restore = %d, want %d", ac.rowsCount, rowsW1)
				}
				if selStart == selEnd && blk3.LineCount() <= ac.rowsCount {
					t.Fatalf("expected active preedit lines (%d) > committed rows (%d)", blk3.LineCount(), ac.rowsCount)
				}
			})

			// Cancel composition cleanly, then re-verify multi-paragraph restoration after committed edits.
			h.do(func() { h.w.preeditInput("", 0) })
			assertAreaMatchesFreshBlocks(t, h, edID)
			if selStart < selEnd {
				// Re-enter composition right after pasting committed newlines to exercise real multi-paragraph shifts.
				h.do(func() {
					n := h.w.presented.byID.get(edID)
					ed := h.w.fieldEdit(n)
					ed.record(editOther)
					ed.replace(0, 0, "pasted line A\npasted line B\n")
					ed.caret = len("pasted line A\npasted line B\n")
					ed.anchor = ed.caret
					h.w.fieldChanged(n, ed)
				})
				noErrors(t, h)
				h.do(func() { h.w.preeditInput("composed", len("composed")) })
				assertAreaMatchesFreshBlocks(t, h, edID)
				_, _, shaped4, _, calls4 := areaCacheSnapshot(h, edID)
				update(h, root, func() { width = 130 })
				noErrors(t, h)
				_, _, shaped5, _, calls5 := areaCacheSnapshot(h, edID)
				if !verify && (shaped5 != shaped4 || calls5 != calls4) {
					t.Fatalf("narrowing after pasted multi-paragraph preedit reshaped: shaped %d->%d, shapeCalls %d->%d",
						shaped4, shaped5, calls4, calls5)
				}
				assertAreaMatchesFreshBlocks(t, h, edID)
				rowsPastedNarrow := freshCommittedRows()
				h.do(func() {
					if ac := h.w.states[edID].area; !ac.rowsValid || ac.rowsCount != rowsPastedNarrow {
						t.Fatalf("editorRows after pasted multi-paragraph resize = %d (valid=%v), want %d",
							ac.rowsCount, ac.rowsValid, rowsPastedNarrow)
					}
				})
				h.do(func() { h.w.preeditInput("", 0) })
				assertAreaMatchesFreshBlocks(t, h, edID)
			}
		})
	}

	middleDoc := "bold prefix paragraph wraps across width\nmiddle target words for preedit wrapping test\nitalic suffix paragraph wraps too"
	midPos := strings.Index(middleDoc, "target")
	runCase(t, "middleZeroReshape", middleDoc, midPos, midPos, false, false)
	runCase(t, "middleVerify", middleDoc, midPos, midPos, false, true)
	crossDoc := "bold prefix wraps across width\nsecond alpha paragraph\nthird beta paragraph wraps well\nitalic tail wraps too"
	crossA := strings.Index(crossDoc, "alpha")
	crossC := strings.Index(crossDoc, "beta")
	runCase(t, "crossParagraphSelection", crossDoc, crossA, crossC, false, false)
	runCase(t, "trailingLF", "bold line one\n", len("bold line one\n"), len("bold line one\n"), true, false)
	crDoc := "first line\rsecond line wraps well here"
	runCase(t, "afterCR", crDoc, len("first line\r"), len("first line\r"), false, false)
}

func TestUnfocusedTextLinesSurvivesFailedFrameResize(t *testing.T) {
	resizeText := "alpha paragraph\n" + strings.Repeat("wrapping words cleanly ", 12) + "boldtail italicword\nomega line"
	weightText := "alpha\n" + strings.Repeat("iiii ", 24) + "targettail\nomega"
	for _, tc := range []struct {
		name       string
		styled     bool
		weightOnly bool
		fontBump   bool
	}{
		{"textarea", false, false, false},
		{"decoratedEditor", true, false, false},
		{"decoratedEditorWeightOnly", true, true, false},
		{"fontGenBump", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			longText := resizeText
			width := float32(240)
			if tc.weightOnly || tc.fontBump {
				longText = weightText
				width = 180
			}
			useBold := false
			reject := false
			root := newView(func(*Cx) Element {
				var field Element
				if tc.styled {
					ed := Editor("doc", longText).
						Decorations(func(s string) []Decoration {
							if tc.weightOnly {
								if !useBold {
									return nil
								}
								if idx := strings.Index(s, "iiii "); idx >= 0 {
									end := strings.Index(s, "targettail")
									return []Decoration{Decorate(idx, end).Bold()}
								}
								return nil
							}
							var out []Decoration
							if idx := strings.Index(s, "boldtail"); idx >= 0 {
								out = append(out, Decorate(idx, idx+len("boldtail")).Bold())
							}
							if idx := strings.Index(s, "italicword"); idx >= 0 {
								out = append(out, Decorate(idx, idx+len("italicword")).Italic())
							}
							return out
						}).
						Width(width).
						Rows(4).
						FontSize(14)
					if tc.weightOnly {
						ed.FontFamily(FontFamilies("WeightShiftFam", FontSansSerif))
					}
					field = ed
				} else {
					ta := TextArea("doc", longText).Width(width).Rows(4).FontSize(14)
					if tc.fontBump {
						ta.FontFamily(FontFamilies("GenShiftFam", FontSansSerif))
					}
					field = ta
				}
				return Div().ID("root").Column().Child(
					field,
					Canvas(func(*Painter) {
						if reject {
							panic("boom after layout")
						}
					}).Size(20),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: true})
			defer h.Close()
			if tc.weightOnly {
				regTTF := renameTTFFamily(t, goregular.TTF, "WeightShiftFam")
				boldTTF := renameTTFFamily(t, gomonobold.TTF, "WeightShiftFam")
				h.Run(func(a *App) {
					if _, err := a.RegisterFont(regTTF); err != nil {
						t.Fatal(err)
					}
					if _, err := a.RegisterFont(boldTTF); err != nil {
						t.Fatal(err)
					}
				})
				h.Settle()
				noErrors(t, h)
			} else if tc.fontBump {
				regTTF := renameTTFFamily(t, goregular.TTF, "GenShiftFam")
				h.Run(func(a *App) {
					if _, err := a.RegisterFont(regTTF); err != nil {
						t.Fatal(err)
					}
				})
				h.Settle()
				noErrors(t, h)
			}
			const id = "root/doc"
			handler := (*platformHandler)(h.w)

			var prevSnapshot platform.UnfocusedText
			var wantLines [][2]int
			var wantPresentedMaxW float32
			var wantContentDelta float32
			var wantPresentedFontGen uint64
			h.do(func() {
				h.w.plat = &axWindow{fakeWindow: fakeWindow{}}
				h.w.markDirty()
				h.w.produceFrame(true)
				var ok bool
				prevSnapshot, ok = handler.UnfocusedTextLines(id, platform.UnfocusedText{})
				if !ok || prevSnapshot.Source == nil || prevSnapshot.Source.Count <= 3 {
					t.Fatalf("initial UnfocusedTextLines ok=%v count=%v", ok, prevSnapshot.Source)
				}
				for i := range prevSnapshot.Source.Count {
					ln := prevSnapshot.Source.At(i)
					wantLines = append(wantLines, [2]int{ln.Start, ln.End})
				}
				n := h.w.presented.byID.get(id)
				wantPresentedFontGen = h.w.presented.fontGen
				b := &builder{w: h.w, th: h.w.app.theme, fonts: h.w.app.fonts, scale: h.w.presented.scale}
				_, opt := b.areaTextOptions(n, n.layoutContent(h.w.presented.scale).Width)
				wantPresentedMaxW = opt.MaxWidth
				wantContentDelta = (width - 110) * h.w.presented.scale
			})
			defer h.do(func() { h.w.plat = nil })

			// Frame N+1 narrows width (240 -> 110), toggles bold decorations, or
			// registers a wider font face, mutating st.area/st.deco before Canvas panics.
			if tc.fontBump {
				wideTTF := renameTTFFamily(t, gomono.TTF, "GenShiftFam")
				h.Run(func(a *App) {
					reject = true
					if _, err := a.RegisterFont(wideTTF); err != nil {
						t.Fatal(err)
					}
				})
				h.Settle()
			} else {
				update(h, root, func() {
					if tc.weightOnly {
						useBold = true
					} else {
						width = 110
					}
					reject = true
				})
			}
			if errs := h.Errors(); len(errs) == 0 {
				t.Fatal("expected Canvas panic error for rejected frame")
			}
			h.mu.Lock()
			h.errs = nil
			h.mu.Unlock()

			assertSameLines := func(label string, got platform.UnfocusedText) {
				t.Helper()
				if got.Source == nil || got.Source.Count != len(wantLines) {
					t.Fatalf("%s: count = %v, want %d", label, got.Source, len(wantLines))
				}
				for i, want := range wantLines {
					ln := got.Source.At(i)
					if ln.Start != want[0] || ln.End != want[1] {
						t.Fatalf("%s: line %d = [%d,%d), want %v", label, i, ln.Start, ln.End, want)
					}
				}
			}

			h.do(func() {
				ac := h.w.states[id].area
				switch {
				case tc.weightOnly:
					if len(ac.runs) == 0 || ac.blocks.LineCount() <= len(wantLines) {
						t.Fatalf("expected failed weight frame to mutate st.area runs (%d) and grow lines (%d > %d)",
							len(ac.runs), ac.blocks.LineCount(), len(wantLines))
					}
				case tc.fontBump:
					if h.w.presented.fontGen != wantPresentedFontGen || ac.fontGen <= wantPresentedFontGen {
						t.Fatalf("expected presented fontGen %d unchanged while failed st.area fontGen=%d",
							wantPresentedFontGen, ac.fontGen)
					}
					if ac.blocks.LineCount() <= len(wantLines) {
						t.Fatalf("expected failed fontBump frame lines %d > presented %d",
							ac.blocks.LineCount(), len(wantLines))
					}
				default:
					wantFailedMaxW := wantPresentedMaxW - wantContentDelta
					if ac.opt.MaxWidth != wantFailedMaxW || ac.opt.MaxWidth == wantPresentedMaxW {
						t.Fatalf("failed frame st.area.opt.MaxWidth = %v, want %v (presented %v)",
							ac.opt.MaxWidth, wantFailedMaxW, wantPresentedMaxW)
					}
					if ac.blocks.LineCount() <= len(wantLines) {
						t.Fatalf("expected failed resize frame line count %d > presented %d",
							ac.blocks.LineCount(), len(wantLines))
					}
				}

				cached, ok := handler.UnfocusedTextLines(id, prevSnapshot)
				if !ok {
					t.Fatal("UnfocusedTextLines(with previous) failed after rejected frame")
				}
				if cached.Source != prevSnapshot.Source {
					t.Fatal("cached previous source was invalidated by failed frame")
				}
				assertSameLines("with previous after failed frame", cached)

				areaPtrBeforeCold := ac.blocks
				areaRevBeforeCold := ac.rev
				areaOptBeforeCold := ac.opt

				// Cold query with empty previous must never reuse the failed st.area or mutate it.
				cold, ok := handler.UnfocusedTextLines(id, platform.UnfocusedText{})
				if !ok {
					t.Fatal("UnfocusedTextLines(cold) failed after rejected frame")
				}
				if !tc.fontBump {
					assertSameLines("cold query after failed frame", cold)
				}

				if ac.blocks != areaPtrBeforeCold || ac.rev != areaRevBeforeCold || ac.opt != areaOptBeforeCold {
					t.Fatalf("cold UnfocusedTextLines mutated st.area: ptr %p->%p rev %d->%d opt %+v->%+v",
						areaPtrBeforeCold, ac.blocks, areaRevBeforeCold, ac.rev, areaOptBeforeCold, ac.opt)
				}
			})

			// Recovery frame commits cleanly; UnfocusedTextLines now reflects the new width/weight/font wrapping.
			update(h, root, func() { reject = false })
			noErrors(t, h)
			h.do(func() {
				updated, ok := handler.UnfocusedTextLines(id, prevSnapshot)
				if !ok || updated.Source == nil || updated.Source.Count <= len(wantLines) {
					t.Fatalf("committed updated UnfocusedTextLines count=%v, want > %d", updated.Source, len(wantLines))
				}
			})
		})
	}
}

func TestAreaUndoRedoIncrementalFastPath(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	var b strings.Builder
	for i := range 20 {
		if i > 0 {
			b.WriteByte('\n')
		}
		if i == 10 {
			b.WriteString("target paragraph ready")
		} else {
			b.WriteString("unchanged line ")
			b.WriteString(strconv.Itoa(i))
		}
	}
	doc := b.String()
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			TextArea("doc", doc).OnChange(func(_ *Cx, s string) { doc = s }).Width(240).Height(180),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240})
	defer h.Close()
	const id = "root/doc"
	h.Focus(id)

	pos := strings.Index(doc, "target") + len("target")
	h.do(func() { h.w.selectText(pos, pos) })
	h.Type("!")
	noErrors(t, h)
	assertAreaMatchesFreshBlocks(t, h, id)

	var revBeforeUndo uint64
	_, _, shapedBeforeUndo, _, callsBeforeUndo := areaCacheSnapshot(h, id)
	h.do(func() {
		revBeforeUndo = h.w.states[id].area.diffRev
	})

	must(t, h.Press("mod-z"))
	noErrors(t, h)
	_, _, shapedAfterUndo, _, callsAfterUndo := areaCacheSnapshot(h, id)
	if shapedAfterUndo-shapedBeforeUndo != 1 || callsAfterUndo-callsBeforeUndo != 1 {
		t.Fatalf("single-step undo reshaped %d paragraphs (%d shapeCalls), want 1",
			shapedAfterUndo-shapedBeforeUndo, callsAfterUndo-callsBeforeUndo)
	}
	assertAreaMatchesFreshBlocks(t, h, id)
	h.do(func() {
		ac := h.w.states[id].area
		ed := h.w.fieldEdit(h.w.presented.byID.get(id))
		if !ac.diffValid || ac.diffRev != ed.diff.rev || revBeforeUndo >= ed.diff.rev {
			t.Fatalf("expected valid incremental diff checkpoint across undo: diffValid=%v rev %d->%d",
				ac.diffValid, revBeforeUndo, ed.diff.rev)
		}
	})

	_, _, shapedBeforeRedo, _, callsBeforeRedo := areaCacheSnapshot(h, id)
	must(t, h.Press("mod-shift-z"))
	noErrors(t, h)
	_, _, shapedAfterRedo, _, callsAfterRedo := areaCacheSnapshot(h, id)
	if shapedAfterRedo-shapedBeforeRedo != 1 || callsAfterRedo-callsBeforeRedo != 1 {
		t.Fatalf("single-step redo reshaped %d paragraphs (%d shapeCalls), want 1",
			shapedAfterRedo-shapedBeforeRedo, callsAfterRedo-callsBeforeRedo)
	}
	assertAreaMatchesFreshBlocks(t, h, id)
}

func TestAreaStateDroppedWhenElementKindChanges(t *testing.T) {
	const id = "root/slot"
	doc := makeMixedBlocksDoc(3, 60)
	mode := "area"
	reject := false
	root := newView(func(*Cx) Element {
		var item Element
		switch mode {
		case "area":
			item = TextArea("slot", doc).OnChange(func(_ *Cx, s string) { doc = s }).Width(240).Height(120)
		case "div":
			item = Div().ID("slot").Size(100)
		case "field":
			item = TextField("slot", "single line").Width(240)
		default:
			item = Div().ID("empty").Size(20)
		}
		return Div().ID("root").Column().Child(
			item,
			Canvas(func(*Painter) {
				if reject {
					panic("reject kind switch")
				}
			}).Size(20),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		st := h.w.states[id]
		if st == nil || st.area == nil || st.area.blocks == nil {
			t.Fatalf("expected initialized st.area, got %+v", st)
		}
		if len(h.w.areaIDs) != 1 || h.w.areaIDs[0] != id {
			t.Fatalf("areaIDs = %v, want [%s]", h.w.areaIDs, id)
		}
	})

	// Failed switch to Div must not drop the presented TextArea's cache.
	update(h, root, func() {
		mode = "div"
		reject = true
	})
	if errs := h.Errors(); len(errs) == 0 {
		t.Fatal("expected Canvas panic on failed frame")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()
	h.do(func() {
		if st := h.w.states[id]; st == nil || st.area == nil {
			t.Fatalf("failed switch dropped st.area prematurely: %+v", st)
		}
	})

	// Committed switch to Div with the same ID drops st.area.
	update(h, root, func() {
		mode = "div"
		reject = false
	})
	noErrors(t, h)
	h.do(func() {
		if st := h.w.states[id]; st == nil || st.area != nil {
			t.Fatalf("expected Div reuse to drop st.area, got %+v", st)
		}
		if len(h.w.areaIDs) != 0 {
			t.Fatalf("areaIDs = %v, want empty", h.w.areaIDs)
		}
	})

	// Switch back to TextArea, then to single-line TextField, verifying st.area is recreated and dropped cleanly.
	update(h, root, func() { mode = "area" })
	noErrors(t, h)
	assertAreaMatchesFreshBlocks(t, h, id)
	h.do(func() {
		if st := h.w.states[id]; st == nil || st.area == nil || len(h.w.areaIDs) != 1 {
			t.Fatalf("expected recreated st.area, st=%+v areaIDs=%v", st, h.w.areaIDs)
		}
	})

	update(h, root, func() { mode = "field" })
	noErrors(t, h)
	h.do(func() {
		if st := h.w.states[id]; st == nil || st.area != nil || len(h.w.areaIDs) != 0 {
			t.Fatalf("expected single-line TextField reuse to drop st.area, st=%+v areaIDs=%v", st, h.w.areaIDs)
		}
	})

	// Switch back once more, then unmount the ID completely.
	update(h, root, func() { mode = "area" })
	noErrors(t, h)
	update(h, root, func() { mode = "gone" })
	noErrors(t, h)
	h.do(func() {
		if h.w.states[id] != nil || len(h.w.areaIDs) != 0 {
			t.Fatalf("unmounted element kept state=%+v areaIDs=%v", h.w.states[id], h.w.areaIDs)
		}
	})
}

func TestFailedCandidateEditorDecorationIsolated(t *testing.T) {
	// Failed candidate builds replace e.el with the un-committed panicking tree,
	// whereas subsequent tryPaintFrame/repaintFrame paint w.presented; keep
	// verifyIncremental disabled across the aborted window so shadow full-build
	// replay does not expect a Canvas callback missing from Frame 1's tape.
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	text := "alpha\n" + strings.Repeat("iiii ", 24) + "omega"
	useBold := false
	addPanicCanvas := false
	root := newView(func(*Cx) Element {
		col := Div().ID("root").Column().Child(
			Editor("ed", text).
				Decorations(func(s string) []Decoration {
					if !useBold {
						return nil
					}
					return []Decoration{Decorate(0, len(s)).Bold()}
				}).
				FontFamily(FontFamilies("DecoIsoFam", FontSansSerif)).
				FontSize(14).
				Width(180).
				Rows(4),
			Button("hover", "Hover").Transition(0).HoverStyle(func(s *Style) {
				s.Background(RGB(0xeeeeee))
			}),
			Spinner(),
		)
		if addPanicCanvas {
			col.Child(Canvas(func(*Painter) {
				panic("boom after candidate bold decoration")
			}).Size(20))
		}
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, ManualClock: true})
	defer h.Close()
	regTTF := renameTTFFamily(t, goregular.TTF, "DecoIsoFam")
	boldTTF := renameTTFFamily(t, gomonobold.TTF, "DecoIsoFam")
	h.Run(func(a *App) {
		if _, err := a.RegisterFont(regTTF); err != nil {
			t.Fatal(err)
		}
		if _, err := a.RegisterFont(boldTTF); err != nil {
			t.Fatal(err)
		}
	})
	h.Settle()
	noErrors(t, h)

	const edID = "root/ed"
	h.Focus(edID)

	editorGlyphFaces := func() []uint32 {
		edNode := h.w.presented.byID.get(edID)
		cb := edNode.contentBox()
		var faces []uint32
		for _, g := range h.w.presented.scene.Glyphs {
			if g.X >= cb.X && g.X < cb.X+cb.Width && g.Y >= cb.Y && g.Y < cb.Y+cb.Height {
				faces = append(faces, g.Key.Face)
			}
		}
		return faces
	}

	var regularFaces []uint32
	var regularLines int
	h.do(func() {
		regularFaces = editorGlyphFaces()
		if len(regularFaces) == 0 {
			t.Fatal("expected regular glyphs in presented editor")
		}
		snap, ok := (*platformHandler)(h.w).TextLines(edID)
		if !ok || snap.LineCount() <= 2 {
			t.Fatalf("initial TextLines ok=%v count=%d", ok, snap.LineCount())
		}
		regularLines = snap.LineCount()
	})

	// Failed candidate frame keeps the same Editor ID & text, switches to bold
	// decoration, and appends a panicking Canvas.
	update(h, root, func() {
		useBold = true
		addPanicCanvas = true
	})
	if errs := h.Errors(); len(errs) == 0 {
		t.Fatal("expected Canvas panic error for failed candidate frame")
	}
	h.mu.Lock()
	h.errs = nil
	h.mu.Unlock()

	// 1. Focused TextLines must still reflect the presented regular-weight decoration.
	h.do(func() {
		if c := h.w.states[edID].deco; c == nil || len(c.segs) == 0 {
			t.Fatalf("expected failed candidate to write bold segs into decoCache, got %+v", c)
		} else if c.gen == h.w.gen {
			t.Fatalf("expected failed candidate gen %d to differ from invalidated h.w.gen %d", c.gen, h.w.gen)
		}
		snap, ok := (*platformHandler)(h.w).TextLines(edID)
		if !ok || snap.LineCount() != regularLines {
			t.Fatalf("focused TextLines after failed frame: ok=%v lines=%d, want %d", ok, snap.LineCount(), regularLines)
		}
		if ac := h.w.states[edID].area; len(ac.runs) != 0 {
			t.Fatalf("expected regular plain runs after focused TextLines, got %v", ac.runs)
		}
		if !h.w.views[root].dirty || !h.w.repaintBlocked {
			t.Fatalf("expected dirty root and repaintBlocked after failed frame: dirty=%v blocked=%v", h.w.views[root].dirty, h.w.repaintBlocked)
		}
		if gotFaces := editorGlyphFaces(); !slices.Equal(gotFaces, regularFaces) {
			t.Fatalf("failed frame leaked bold glyphs into presented frame: got faces %v, want %v", gotFaces, regularFaces)
		}
	})

	// 2. Recovery via hover without panicking Canvas commits the bold decoration legitimately.
	h.do(func() { addPanicCanvas = false })
	if err := h.Hover("root/hover"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		snap, ok := (*platformHandler)(h.w).TextLines(edID)
		if !ok || snap.LineCount() <= regularLines {
			t.Fatalf("committed bold TextLines ok=%v lines=%d, want > %d", ok, snap.LineCount(), regularLines)
		}
		gotFaces := editorGlyphFaces()
		if slices.Equal(gotFaces, regularFaces) {
			t.Fatal("expected committed bold frame glyph faces to differ from regular")
		}
	})
}

func TestFailedCandidateEditorDecorationIsolatedRepaintPath(t *testing.T) {
	// Keep verifyIncremental off across the injected panic window so shadow
	// replay does not expect a Canvas callback absent from the presented tape.
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	text := "alpha\n" + strings.Repeat("iiii ", 24) + "omega"
	useBold := false
	failArmed := false
	failHit := false
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Editor("ed", text).
				Decorations(func(s string) []Decoration {
					if !useBold {
						return nil
					}
					return []Decoration{Decorate(0, len(s)).Bold()}
				}).
				FontFamily(FontFamilies("DecoRepaintFam", FontSansSerif)).
				FontSize(14).
				Width(180).
				Rows(4),
			Button("hover", "Hover").Transition(0).HoverStyle(func(s *Style) {
				s.Background(RGB(0xeeeeee))
			}),
			Canvas(func(*Painter) {
				if failArmed {
					failArmed = false
					failHit = true
					panic("boom after candidate bold decoration on repaint path")
				}
			}).Size(20),
			Spinner(),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, ManualClock: true})
	defer h.Close()
	regTTF := renameTTFFamily(t, goregular.TTF, "DecoRepaintFam")
	boldTTF := renameTTFFamily(t, gomonobold.TTF, "DecoRepaintFam")
	h.Run(func(a *App) {
		if _, err := a.RegisterFont(regTTF); err != nil {
			t.Fatal(err)
		}
		if _, err := a.RegisterFont(boldTTF); err != nil {
			t.Fatal(err)
		}
	})
	h.Settle()
	noErrors(t, h)

	const edID = "root/ed"
	h.Focus(edID)
	var appErrs []error
	h.app.OnError(func(err error) { appErrs = append(appErrs, err) })

	editorGlyphFaces := func() []uint32 {
		edNode := h.w.presented.byID.get(edID)
		cb := edNode.contentBox()
		var faces []uint32
		for _, g := range h.w.presented.scene.Glyphs {
			if g.X >= cb.X && g.X < cb.X+cb.Width && g.Y >= cb.Y && g.Y < cb.Y+cb.Height {
				faces = append(faces, g.Key.Face)
			}
		}
		return faces
	}

	var regularFaces []uint32
	var regularLines int
	h.do(func() {
		regularFaces = editorGlyphFaces()
		snap, ok := (*platformHandler)(h.w).TextLines(edID)
		if !ok || snap.LineCount() <= 2 {
			t.Fatalf("initial TextLines ok=%v count=%d", ok, snap.LineCount())
		}
		regularLines = snap.LineCount()
	})

	// Drop only root's build cache (leaving root.dirty == false) so failure leaves
	// repaint path eligible immediately after rollback.
	h.do(func() {
		useBold = true
		failArmed = true
		h.w.dropViewBuild(h.w.views[root])
		h.w.markDirty()
	})
	if !failHit || len(appErrs) != 1 {
		t.Fatalf("expected single panic on candidate build: failHit=%v errs=%v", failHit, appErrs)
	}
	h.do(func() {
		if h.w.views[root].dirty || h.w.repaintBlocked {
			t.Fatalf("expected repaint path open after clean rollback: dirty=%v blocked=%v",
				h.w.views[root].dirty, h.w.repaintBlocked)
		}
		if c := h.w.states[edID].deco; c == nil || len(c.segs) == 0 {
			t.Fatalf("expected failed candidate to write bold segs into decoCache, got %+v", c)
		}
		useBold = false
		snap, ok := (*platformHandler)(h.w).TextLines(edID)
		if !ok || snap.LineCount() != regularLines {
			t.Fatalf("TextLines after failed build ok=%v lines=%d, want %d", ok, snap.LineCount(), regularLines)
		}
		if gotFaces := editorGlyphFaces(); !slices.Equal(gotFaces, regularFaces) {
			t.Fatalf("failed build leaked bold glyphs: got %v want %v", gotFaces, regularFaces)
		}
	})
	if err := h.Hover("root/hover"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		if gotFaces := editorGlyphFaces(); !slices.Equal(gotFaces, regularFaces) {
			t.Fatalf("immediate repaint leaked bold glyphs: got %v want %v", gotFaces, regularFaces)
		}
	})
}

func TestAreaRowsClearedAndUnmountedSubscriberCleanup(t *testing.T) {
	const id = "root/ed"
	text := strings.Repeat("wrapping line content ", 8)
	maxRows := 6
	mounted := true
	asDiv := false
	root := newView(func(*Cx) Element {
		if !mounted {
			return Div().ID("root").Size(100)
		}
		if asDiv {
			return Div().ID("root").Column().Child(Div().ID("ed").Size(40))
		}
		return Div().ID("root").Column().Child(
			Editor("ed", text).
				Decorations(func(s string) []Decoration {
					if s == "" {
						return nil
					}
					return []Decoration{Decorate(0, len(s)).Bold()}
				}).
				OnChange(func(_ *Cx, s string) { text = s }).
				Width(180).
				Rows(1).
				MaxRows(maxRows),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 240, Height: 240})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		ac := h.w.states[id].area
		if !ac.rowsValid || ac.rowsText != text || len(ac.rowsSegs) == 0 {
			t.Fatalf("expected populated rows cache, got valid=%v textLen=%d segs=%d",
				ac.rowsValid, len(ac.rowsText), len(ac.rowsSegs))
		}
	})

	// Disabling auto-grow (maxRows == rows) stops areaEditorRows calls and clears cached rowsText/rowsSegs.
	update(h, root, func() { maxRows = 1 })
	noErrors(t, h)
	h.do(func() {
		ac := h.w.states[id].area
		if ac.rowsValid || ac.rowsText != "" || ac.rowsSegs != nil {
			t.Fatalf("expected rows cache cleared when auto-grow disabled, got valid=%v text=%q segs=%v",
				ac.rowsValid, ac.rowsText, ac.rowsSegs)
		}
	})

	// Re-enable auto-grow, populate cache, then clear text to "" (editorRows short-circuits on empty text).
	update(h, root, func() { maxRows = 6 })
	noErrors(t, h)
	h.do(func() {
		if ac := h.w.states[id].area; !ac.rowsValid || ac.rowsText == "" {
			t.Fatalf("expected repopulated rows cache, got valid=%v text=%q", ac.rowsValid, ac.rowsText)
		}
	})
	update(h, root, func() { text = "" })
	noErrors(t, h)
	h.do(func() {
		ac := h.w.states[id].area
		if ac.rowsValid || ac.rowsText != "" || ac.rowsSegs != nil {
			t.Fatalf("expected rows cache cleared on empty text, got valid=%v text=%q segs=%v",
				ac.rowsValid, ac.rowsText, ac.rowsSegs)
		}
	})

	// Re-populate non-empty cache, replace id with a plain Div (same id, non-textfield node),
	// then unmount completely: commitAreas must clear st.area and prune areaIDs in both cases.
	update(h, root, func() { text = "retained paragraph\nline two" })
	noErrors(t, h)
	update(h, root, func() { asDiv = true })
	noErrors(t, h)
	h.do(func() {
		st := h.w.states[id]
		if st == nil || st.area != nil || len(h.w.areaIDs) != 0 {
			t.Fatalf("expected st.area and areaIDs cleared on kind change, got st=%+v areaIDs=%v", st, h.w.areaIDs)
		}
	})
	update(h, root, func() { asDiv = false })
	noErrors(t, h)
	update(h, root, func() { mounted = false })
	noErrors(t, h)
	h.do(func() {
		if len(h.w.areaIDs) != 0 {
			t.Fatalf("unmounted Editor left areaIDs=%v", h.w.areaIDs)
		}
	})

	// Direct invariant check for commitAreas when f.byID.get(id) == nil but st is still
	// retained in w.states[id] by another reader.
	orphan := &elemState{
		reader: &viewBuildCache{},
		area:   &areaLayoutCache{rowsValid: true, rowsText: "stale", rowsSegs: []Decoration{Decorate(0, 5)}},
	}
	rw := &windowRuntime{
		states:  map[string]*elemState{"orphan": orphan},
		areaIDs: []string{"orphan"},
	}
	rw.commitAreas(&frame{})
	if orphan.area != nil || len(rw.areaIDs) != 0 {
		t.Fatalf("commitAreas kept orphan.area=%+v areaIDs=%v when node absent", orphan.area, rw.areaIDs)
	}
}
