// Command state-style-audit runs the ADR-095 stage 0 audit (D3562): the
// share of state style callbacks (hover, press, focus, dragging, drag-over)
// that change layout-level style fields rather than only the fields a
// repaint frame may change (paintCompatible).
//
//	go run ./internal/cmd/state-style-audit [-out dir] [-reuse] [packages]
//
// It runs the tests of packages (default ./examples/... ./internal/loads/...)
// in an ambi_metrics build with AMBI_STATE_STYLE_AUDIT set: every element
// with an ID that the tests build evaluates each state callback on its own
// against the element's style without that state (ui/state_style_audit_on.go)
// and records the callback's source site. The summary counts each callback
// site and state once, layout-level if any built element saw a layout-level
// change, and groups sites by their source: Gallery, other examples, loads,
// built-in control defaults in ui, test fixtures and the rest. Only elements
// the tests build are covered. Records and the test log stay in -out (a
// temporary directory by default); -reuse summarizes the records in -out
// again without running the tests. It exits 1 if the tests failed, after
// printing the summary of the records they wrote.
package main

import (
	"bufio"
	"cmp"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func main() {
	out := flag.String("out", "", "directory for records and the test log (default: a temporary directory)")
	reuse := flag.Bool("reuse", false, "summarize the records in -out without running the tests")
	flag.Parse()
	pkgs := flag.Args()
	if len(pkgs) == 0 {
		pkgs = []string{"./examples/...", "./internal/loads/..."}
	}
	dir := *out
	if *reuse && dir == "" {
		fatal(fmt.Errorf("-reuse needs -out"))
	}
	if dir == "" {
		d, err := os.MkdirTemp("", "state-style-audit-")
		if err != nil {
			fatal(err)
		}
		dir = d
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		fatal(err)
	}
	var testErr error
	if !*reuse {
		testErr = runTests(dir, pkgs)
	}
	records, err := readRecords(dir)
	if err != nil {
		fatal(err)
	}
	writeSummary(os.Stdout, summarize(records))
	fmt.Fprintf(os.Stderr, "records: %s\n", dir)
	if testErr != nil {
		fmt.Fprintf(os.Stderr, "state-style-audit: tests failed (%v), see %s\n", testErr, filepath.Join(dir, "go-test.log"))
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "state-style-audit:", err)
	os.Exit(1)
}

func runTests(dir string, pkgs []string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	old, err := recordFiles(dir)
	if err != nil {
		return err
	}
	for _, f := range old {
		if err := os.Remove(f); err != nil {
			return err
		}
	}
	log, err := os.Create(filepath.Join(dir, "go-test.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command("go", append([]string{"test", "-tags", "ambi_metrics", "-count=1"}, pkgs...)...)
	cmd.Env = append(os.Environ(), "AMBI_STATE_STYLE_AUDIT="+dir)
	cmd.Stdout, cmd.Stderr = log, log
	return cmd.Run()
}

// record is one line written by ui/state_style_audit_on.go.
type record struct {
	site, name, kind, state, class, fields string
}

// Treat -out as a literal directory, even if its name contains glob syntax.
func recordFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && strings.HasPrefix(name, "audit-") && strings.HasSuffix(name, ".tsv") {
			files = append(files, filepath.Join(dir, name))
		}
	}
	return files, nil
}

func readRecords(dir string) ([]record, error) {
	files, err := recordFiles(dir)
	if err != nil {
		return nil, err
	}
	var records []record
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return nil, err
		}
		rs, err := parseRecords(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		records = append(records, rs...)
	}
	return records, nil
}

func parseRecords(r io.Reader) ([]record, error) {
	var records []record
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 6 {
			return nil, fmt.Errorf("malformed record %q", sc.Text())
		}
		records = append(records, record{f[0], f[1], f[2], f[3], f[4], f[5]})
	}
	return records, sc.Err()
}

var classRank = map[string]int{"none": 0, "paint": 1, "layout": 2}

// unit is one callback site in one state and element category.
type unit struct {
	site, group, category, state, class string
	fields                              []string
}

// groupOf names the source of a callback site.
func groupOf(site string) string {
	file, _, _ := strings.Cut(site, ":")
	switch {
	case strings.HasSuffix(file, "_test.go"):
		return "测试夹具"
	case strings.HasPrefix(file, "examples/gallery/"):
		return "Gallery"
	case strings.HasPrefix(file, "examples/"):
		return "其他示例"
	case strings.HasPrefix(file, "internal/loads/"):
		return "负载"
	case strings.HasPrefix(file, "ui/"):
		return "ui 内置控件默认"
	}
	return "其他"
}

var groupOrder = []string{"Gallery", "其他示例", "负载", "ui 内置控件默认", "其他", "测试夹具"}

const (
	plain   = "普通 Div 与文本"
	control = "整份状态控件"
)

// categoryOf separates plain Divs and text (ADR-095 stage 1) from elements
// that read their whole element state (stage 3).
func categoryOf(kind string) string {
	if kind == "control" {
		return control
	}
	return plain
}

// summarize merges records into units: a unit is layout-level if any record
// of it is, and lists the layout-level fields of all its records.
func summarize(records []record) []unit {
	type key struct{ site, category, state string }
	byKey := map[key]*unit{}
	for _, r := range records {
		k := key{r.site, categoryOf(r.kind), r.state}
		u := byKey[k]
		if u == nil {
			u = &unit{site: r.site, group: groupOf(r.site), category: k.category, state: r.state, class: r.class}
			byKey[k] = u
		}
		if classRank[r.class] > classRank[u.class] {
			u.class = r.class
		}
		if r.class == "layout" {
			for f := range strings.SplitSeq(r.fields, ",") {
				if f != "" && !slices.Contains(u.fields, f) {
					u.fields = append(u.fields, f)
				}
			}
		}
	}
	units := make([]unit, 0, len(byKey))
	for _, u := range byKey {
		slices.Sort(u.fields)
		units = append(units, *u)
	}
	slices.SortFunc(units, func(a, b unit) int {
		return cmp.Or(cmp.Compare(a.site, b.site), cmp.Compare(a.category, b.category), cmp.Compare(a.state, b.state))
	})
	return units
}

type tally struct{ total, layout, paint, none int }

func (t *tally) add(class string) {
	t.total++
	switch class {
	case "layout":
		t.layout++
	case "paint":
		t.paint++
	default:
		t.none++
	}
}

func (t tally) row(name string) string {
	share := "—"
	if changed := t.layout + t.paint; changed > 0 {
		share = fmt.Sprintf("%.0f%%", 100*float64(t.layout)/float64(changed))
	}
	return fmt.Sprintf("| %s | %d | %d | %d | %d | %s |", name, t.total, t.layout, t.paint, t.none, share)
}

const tallyHeader = "| %s | 闭包×状态 | 布局级 | 绘制级 | 无变化 | 布局级占有变化的 |\n| --- | --- | --- | --- | --- | --- |\n"

func writeSummary(w io.Writer, units []unit) {
	fmt.Fprintf(w, tallyHeader, "来源")
	for _, c := range []string{plain, control} {
		var all tally
		for _, g := range groupOrder {
			var t tally
			for _, u := range units {
				if u.group == g && u.category == c {
					t.add(u.class)
					if g != "测试夹具" {
						all.add(u.class)
					}
				}
			}
			if t.total > 0 {
				fmt.Fprintln(w, t.row(g+"（"+c+"）"))
			}
		}
		fmt.Fprintln(w, all.row("合计，不含测试夹具（"+c+"）"))
	}

	fmt.Fprintf(w, "\n"+tallyHeader, "状态（"+plain+"，不含测试夹具）")
	for _, state := range []string{"hover", "press", "focus", "dragging", "dragOver"} {
		var t tally
		for _, u := range units {
			if u.state == state && u.category == plain && u.group != "测试夹具" {
				t.add(u.class)
			}
		}
		if t.total > 0 {
			fmt.Fprintln(w, t.row(state))
		}
	}

	counts := map[string]int{}
	for _, u := range units {
		if u.class == "layout" && u.group != "测试夹具" {
			for _, f := range u.fields {
				counts[f]++
			}
		}
	}
	fields := make([]string, 0, len(counts))
	for f := range counts {
		fields = append(fields, f)
	}
	slices.SortFunc(fields, func(a, b string) int { return cmp.Or(cmp.Compare(counts[b], counts[a]), cmp.Compare(a, b)) })
	fmt.Fprint(w, "\n| 布局级字段（不含测试夹具） | 闭包×状态 |\n| --- | --- |\n")
	for _, f := range fields {
		fmt.Fprintf(w, "| %s | %d |\n", f, counts[f])
	}

	fmt.Fprint(w, "\n| 布局级闭包 | 来源 | 类别 | 状态 | 字段 |\n| --- | --- | --- | --- | --- |\n")
	for _, u := range units {
		if u.class == "layout" {
			fmt.Fprintf(w, "| %s | %s | %s | %s | %s |\n", u.site, u.group, u.category, u.state, strings.Join(u.fields, ", "))
		}
	}
}
