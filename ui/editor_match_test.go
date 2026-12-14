package ui

import (
	"fmt"
	"strings"
	"testing"
)

// describeMatches renders items as "label[start:end,...]" words.
func describeMatches(items []Completion) string {
	var out []string
	for _, it := range items {
		var ms []string
		for _, m := range it.Matched {
			ms = append(ms, fmt.Sprintf("%d:%d", m.Start, m.End))
		}
		out = append(out, it.Label+"["+strings.Join(ms, ",")+"]")
	}
	return strings.Join(out, " ")
}

func labels(ls ...string) []Completion {
	items := make([]Completion, len(ls))
	for i, l := range ls {
		items[i] = Completion{Label: l}
	}
	return items
}

func TestFilterCompletions(t *testing.T) {
	for _, c := range []struct {
		query string
		items []Completion
		want  string
	}{
		// Equal, prefix, word starts, contains; same case first per kind.
		{"group", labels("regroup", "GROUP BY", "group_concat", "Group", "g_r_o_u_p", "count"),
			"Group[0:5] group_concat[0:5] GROUP BY[0:5] g_r_o_u_p[0:1,2:3,4:5,6:7,8:9] regroup[2:7]"},
		{"Or", labels("or", "Or", "ORDER BY", "FROM"), "Or[0:2] or[0:2] ORDER BY[0:2]"},
		// Word starts; two characters never match with gaps.
		{"gb", labels("debug", "GROUP BY", "gob", "histogram(bucket)"), "GROUP BY[0:1,6:7]"},
		{"ad", labels("avg", "approx_distinct", "approxDistinct", "add"),
			"add[0:2] approx_distinct[0:1,7:8] approxDistinct[0:1,6:7]"},
		// One character matches only at the start.
		{"c", labels("count(*)", "avg", "CASE", "ac"), "count(*)[0:1] CASE[0:1]"},
		// Gaps from three characters; contains beats gaps; order kept.
		{"lms", labels("latency_ms", "elms", "lims", "slm"), "elms[1:4] latency_ms[0:1,8:10] lims[0:1,2:4]"},
		// Byte offsets with non-ASCII text, Unicode case folding.
		{"订单", labels("超时订单", "订单服务", "订"), "订单服务[0:6] 超时订单[6:12]"},
		{"time", labels("⏱ timeout"), "⏱ timeout[4:8]"},
		{"éco", labels("École", "eco"), "École[0:4]"},
		// Same-case substrings win even after an earlier folded match.
		// Folded ties retain input order and the original label's byte ranges.
		{"ßé", labels("中ẞÉy", "xẞÉ", "DẞÉßé", "xSSé", "xßé"),
			"DẞÉßé[6:10] xßé[1:5] 中ẞÉy[3:8] xẞÉ[1:6]"},
		{"ix", labels("xİX", "xIX", "xıX"), "xIX[1:3]"},
		// The overlapping prefix itself needs simple folding (K, k and K).
		{"KKkn", labels("中KKKKN"), "中KKKKN[4:12]"},
	} {
		if got := describeMatches(FilterCompletions(c.query, c.items)); got != c.want {
			t.Errorf("FilterCompletions(%q)\n got: %s\nwant: %s", c.query, got, c.want)
		}
	}
	items := labels("b", "a")
	if got := FilterCompletions("", items); describeMatches(got) != "b[] a[]" {
		t.Errorf("empty query: %s", describeMatches(got))
	}
}

func TestCompletionMatchRepeatedPrefix(t *testing.T) {
	query := strings.Repeat("a", 1<<14) + "b"
	prefix := strings.Repeat("A", 1<<16)
	got := FilterCompletions(query, labels(prefix, prefix+"B"))
	want := TextRange{len(prefix) + 1 - len(query), len(prefix) + 1}
	if len(got) != 1 || got[0].Label != prefix+"B" || len(got[0].Matched) != 1 || got[0].Matched[0] != want {
		t.Fatalf("expected only the final suffix to match at %v", want)
	}
}

func TestMatchedSpans(t *testing.T) {
	red := RGB(0xd01010)
	mark := func(s TextSpan) TextSpan { return s.TextColor(red) }
	render := func(spans []TextSpan) string {
		var b strings.Builder
		for _, s := range spans {
			if s.hasColor {
				b.WriteString("[" + s.text + "]")
			} else {
				b.WriteString(s.text)
			}
		}
		return fmt.Sprintf("%s (%d)", b.String(), len(spans))
	}
	for _, c := range []struct {
		label   string
		matched []TextRange
		want    string
	}{
		{"GROUP BY", []TextRange{{6, 7}, {0, 1}, {0, 2}, {9, 12}}, "[GR]OUP [B]Y (4)"},
		{"GROUP BY", nil, "GROUP BY (1)"},
		{"订单", []TextRange{{0, 1}, {3, 6}}, "订[单] (2)"}, // {0, 1} splits 订
		{"ab", []TextRange{{0, 2}}, "[ab] (1)"},
		{"", nil, " (1)"},
	} {
		if got := render(MatchedSpans(c.label, c.matched, mark)); got != c.want {
			t.Errorf("MatchedSpans(%q, %v) = %s, want %s", c.label, c.matched, got, c.want)
		}
	}
}
