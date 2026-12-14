//go:build ambi_metrics

package ui

import (
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestStateStyleAuditClassify(t *testing.T) {
	var base Style
	base.Background(RGB(0x112233)).Padding(4)
	for _, tc := range []struct {
		name          string
		refine        func(*Style)
		class, fields string
	}{
		{"same", func(s *Style) { s.Background(RGB(0x112233)) }, "none", ""},
		{"paint", func(s *Style) { s.Background(RGB(0x445566)).TextColor(RGB(0x778899)).Cursor(CursorPointer) }, "paint", ""},
		{"layout", func(s *Style) { s.Background(RGB(0x445566)).Padding(8).FontWeight(Bold) }, "layout", "padding,weight"},
		{"hidden", func(s *Style) { s.Hidden(true) }, "layout", "hidden"},
		{"opacity", func(s *Style) { s.Opacity(0.5) }, "layout", "opacity"},
		{"opacity zero", func(s *Style) { s.Opacity(0) }, "layout", "opacity0"},
		{"declaration only", func(s *Style) { s.Margin(0) }, "layout", "set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Style
			tc.refine(&r)
			after := base
			after.apply(&r)
			class, fields := classifyStateStyle(base, after)
			if class != tc.class || fields != tc.fields {
				t.Errorf("classifyStateStyle = %q %q, want %q %q", class, fields, tc.class, tc.fields)
			}
		})
	}
}

func TestStateStyleAuditSite(t *testing.T) {
	_, _, line, _ := runtime.Caller(0)
	fn := func(s *Style) { s.Background(Black) }
	site, name := stateStyleSite(fn)
	if want := "ui/state_style_audit_test.go:" + strconv.Itoa(line+1); site != want {
		t.Errorf("site = %q, want %q", site, want)
	}
	if !strings.Contains(name, "TestStateStyleAuditSite") {
		t.Errorf("name = %q, want the test's closure", name)
	}
}
