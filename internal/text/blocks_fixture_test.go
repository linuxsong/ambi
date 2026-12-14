package text

import (
	"crypto/sha256"
	"encoding/hex"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

// The document generator below is copied from
// internal/loads/textedit/data.go at ec98209cf9b8e9429b35207cf6975b2b2661a4e2
// (unchanged up to 09c41326ebca890a4acc95335c1a18414d79e757): that package
// imports ui, which internal/text must not depend on. newDocument(1, 5000)
// is byte-identical to textedit.NewDoc(1, textedit.Lines).Text(); see
// textEditDocLen and textEditDocSHA256.

var (
	// zhClauses are Chinese clauses a sentence is built from.
	zhClauses = [...]string{"界面框架要在每一帧之内完成布局", "文字排版要处理中英文混排", "滚动时只重绘可见的区域",
		"输入法组合期间不提交文本", "光标移到行尾以后继续向下", "选择范围跨越多行时要正确高亮", "测试应当可以无人值守地运行",
		"性能目标以判定机上的测量为准", "每次编辑之后重新计算换行", "长文档的编辑延迟不应超过一帧", "字体回退按文字选择合适的字形",
		"标点挤压遵循中文排版的习惯", "行高和基线在混排时保持一致", "撤销与重做记录每一次提交", "粘贴之前先把剪贴板内容规范化",
		"窗口缩放时文字重新排版", "表格的列宽随内容自动调整", "菜单打开后焦点留在第一项", "对话框关闭后焦点回到原处",
		"动画在后台窗口里暂停"}
	// enWords are the words of English sentences.
	enWords = [...]string{"the", "frame", "layout", "caret", "selection", "paragraph", "glyph", "shaping", "renderer",
		"budget", "wraps", "moves", "measures", "draws", "keeps", "line", "text", "window", "scroll", "input",
		"each", "after", "before", "every", "edit", "cache", "width", "height", "font", "fallback", "cluster",
		"break", "word", "space", "visible", "region", "commit", "undo", "redo", "and", "with", "of", "to", "in"}
	// terms are the Latin terms and numbers mixed into Chinese sentences.
	terms = [...]string{"TextArea", "GPU", "P95", "Unicode 15.1", "UTF-8", "120 Hz", "ADR-009", "frames.csv",
		"HarfBuzz", "Go 1.24", "8.33 ms", "Agent", "macOS", "Windows", "Linux", "API", "CJK", "2026 年"}
	zhPunct = [...]string{"，", "；", "："}
)

// newDocument returns a document of n lines generated from seed: English,
// Chinese and mixed paragraphs of one to three sentences, section headings
// and blank lines, as long notes in a text area have. Many paragraphs are
// longer than the area is wide and wrap.
func newDocument(seed uint64, n int) string {
	r := rand.New(rand.NewPCG(seed, 0x74657874))
	var b strings.Builder
	section := 0
	for i := range n {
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
				english(r, &b)
			}
		case k < 14:
			for range 1 + r.IntN(3) {
				chinese(r, &b, false)
			}
		default:
			for range 1 + r.IntN(3) {
				chinese(r, &b, true)
			}
		}
	}
	return b.String()
}

// english writes a sentence of 4 to 15 words.
func english(r *rand.Rand, b *strings.Builder) {
	for w := range 4 + r.IntN(12) {
		word := enWords[r.IntN(len(enWords))]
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

// chinese writes a sentence of one to three clauses; mixed puts a Latin
// term between some of them, spaced as mixed Chinese text is.
func chinese(r *rand.Rand, b *strings.Builder, mixed bool) {
	clauses := 1 + r.IntN(3)
	for c := range clauses {
		if c > 0 {
			b.WriteString(zhPunct[r.IntN(len(zhPunct))])
		}
		if mixed && r.IntN(2) == 0 {
			b.WriteString("在 ")
			b.WriteString(terms[r.IntN(len(terms))])
			b.WriteString(" 里")
		}
		b.WriteString(zhClauses[r.IntN(len(zhClauses))])
	}
	b.WriteString("。")
}

// The length and SHA-256 of textedit.NewDoc(1, textedit.Lines).Text() at
// 09c41326ebca890a4acc95335c1a18414d79e757.
const (
	textEditDocLen    = 654742
	textEditDocSHA256 = "16537a08557c3f15310085961b0944832678931f4548b29951a34f207a37a8de"
)

func TestBlocksFixtureDocument(t *testing.T) {
	s := newDocument(1, 5000)
	sum := sha256.Sum256([]byte(s))
	if len(s) != textEditDocLen || hex.EncodeToString(sum[:]) != textEditDocSHA256 {
		t.Errorf("newDocument(1, 5000): %d bytes, SHA-256 %x; want %d, %s", len(s), sum, textEditDocLen, textEditDocSHA256)
	}
}
