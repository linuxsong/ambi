package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordFilesStayInLiteralOutputDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "run[1]")
	neighbor := filepath.Join(root, "run1")
	for _, d := range []string{dir, neighbor, filepath.Join(dir, "audit-subdir.tsv")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	want := filepath.Join(dir, "audit-1.tsv")
	for path, data := range map[string]string{
		want:                                   "ui/button.go:7\tui.h\tdiv\tpress\tnone\t\n",
		filepath.Join(dir, "audit-1.tsv.bak"):  "backup",
		filepath.Join(neighbor, "audit-1.tsv"): "neighbor",
	} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := recordFiles(dir)
	if err != nil || len(files) != 1 || files[0] != want {
		t.Fatalf("files selected for removal = %v, %v; want only %s", files, err, want)
	}
	records, err := readRecords(dir)
	if err != nil || len(records) != 1 || records[0].site != "ui/button.go:7" {
		t.Fatalf("readRecords = %v, %v", records, err)
	}
}

func TestSummarizeMergesSites(t *testing.T) {
	in := strings.Join([]string{
		"examples/gallery/forms.go:10\tmain.f.func1\tdiv\thover\tpaint\t",
		"examples/gallery/forms.go:10\tmain.f.func1\tdiv\thover\tlayout\tpadding",
		"examples/gallery/forms.go:10\tmain.f.func1\ttext\thover\tlayout\tweight",
		"examples/gallery/forms.go:10\tmain.f.func1\tcontrol\thover\tpaint\t",
		"internal/loads/hover/tree.go:5\thover.g\tdiv\thover\tpaint\t",
		"ui/button.go:7\tui.h\tdiv\tpress\tnone\t",
		"examples/todo/todo_test.go:3\tmain.k\tdiv\tfocus\tlayout\thidden",
	}, "\n") + "\n"
	records, err := parseRecords(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	units := summarize(records)
	want := []unit{
		// Category names sort by code point: 整 before 普.
		{site: "examples/gallery/forms.go:10", group: "Gallery", category: control, state: "hover", class: "paint"},
		{site: "examples/gallery/forms.go:10", group: "Gallery", category: plain, state: "hover", class: "layout", fields: []string{"padding", "weight"}},
		{site: "examples/todo/todo_test.go:3", group: "测试夹具", category: plain, state: "focus", class: "layout", fields: []string{"hidden"}},
		{site: "internal/loads/hover/tree.go:5", group: "负载", category: plain, state: "hover", class: "paint"},
		{site: "ui/button.go:7", group: "ui 内置控件默认", category: plain, state: "press", class: "none"},
	}
	if len(units) != len(want) {
		t.Fatalf("units = %+v, want %+v", units, want)
	}
	for i, u := range units {
		w := want[i]
		if u.site != w.site || u.group != w.group || u.category != w.category || u.state != w.state || u.class != w.class ||
			strings.Join(u.fields, ",") != strings.Join(w.fields, ",") {
			t.Errorf("unit %d = %+v, want %+v", i, u, w)
		}
	}
	var b strings.Builder
	writeSummary(&b, units)
	for _, line := range []string{
		"| 合计，不含测试夹具（普通 Div 与文本） | 3 | 1 | 1 | 1 | 50% |",
		"| 测试夹具（普通 Div 与文本） | 1 | 1 | 0 | 0 | 100% |",
		"| padding | 1 |",
	} {
		if !strings.Contains(b.String(), line) {
			t.Errorf("summary lacks %q:\n%s", line, b.String())
		}
	}
}

func TestParseRecordsRejectsMalformed(t *testing.T) {
	if _, err := parseRecords(strings.NewReader("a\tb\n")); err == nil {
		t.Fatal("parseRecords accepted a record with two fields")
	}
}
