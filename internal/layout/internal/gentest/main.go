// Command gentest converts Taffy's Chrome-generated fixtures into the
// JSON test data used by the layout package tests.
//
// At the pinned Taffy commit (0064bd5) the fixtures live in
// tests/xml/<suite>/*.xml (generated from test_fixtures/<suite>/*.html by Taffy's
// gentest tool, and executed by tests/xml.rs). This tool keeps the raw CSS
// attribute strings; interpreting them (and deciding which fixtures are out
// of scope) is the job of the Go test, so that skip reasons are reported
// where the tests run.
//
// Usage (from the repository root):
//
//	go run ./internal/layout/internal/gentest \
//		-taffy /path/to/taffy-0064bd54cbe38bf1d8bcd6ec6ab0704d45fb048a \
//		-suite flex \
//		-out internal/layout/testdata/flex_fixtures.json
package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const taffyCommit = "0064bd54cbe38bf1d8bcd6ec6ab0704d45fb048a"

// xmlElement is a generic XML element.
type xmlElement struct {
	XMLName  xml.Name
	Attrs    []xml.Attr   `xml:",any,attr"`
	Children []xmlElement `xml:",any"`
	Text     string       `xml:",chardata"`
}

func (e *xmlElement) attr(name string) (string, bool) {
	for _, a := range e.Attrs {
		if a.Name.Local == name {
			return a.Value, true
		}
	}
	return "", false
}

func (e *xmlElement) child(name string) *xmlElement {
	for i := range e.Children {
		if e.Children[i].XMLName.Local == name {
			return &e.Children[i]
		}
	}
	return nil
}

// Fixture is one converted test case.
type Fixture struct {
	Name     string `json:"name"`
	Rounding bool   `json:"rounding"`
	// Viewport holds the raw available space ("max-content", "100px", ...).
	Viewport [2]string `json:"viewport"`
	Root     *Node     `json:"root"`
}

// Node is an input node merged with its expected layout.
type Node struct {
	// Style holds the raw CSS attributes of the node.
	Style map[string]string `json:"style,omitempty"`
	// Text is the trimmed text content of a leaf, if it has any.
	Text *string `json:"text,omitempty"`
	// Expect is the expected [x, y, width, height].
	Expect [4]float64 `json:"expect"`
	// Scroll is the expected [scroll_width, scroll_height], if any.
	Scroll   []float64 `json:"scroll,omitempty"`
	Children []*Node   `json:"children,omitempty"`
}

func main() {
	taffyDir := flag.String("taffy", "", "path to an extracted Taffy source tree at commit "+taffyCommit)
	suite := flag.String("suite", "flex", "fixture suite under tests/xml (e.g. flex, grid)")
	out := flag.String("out", "internal/layout/testdata/flex_fixtures.json", "output file")
	flag.Parse()
	if *taffyDir == "" {
		log.Fatal("gentest: -taffy is required")
	}

	dir := filepath.Join(*taffyDir, "tests", "xml", *suite)
	files, err := filepath.Glob(filepath.Join(dir, "*.xml"))
	if err != nil {
		log.Fatal(err)
	}
	if len(files) == 0 {
		log.Fatalf("gentest: no fixtures in %s", dir)
	}
	sort.Strings(files)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "{\"taffyCommit\":%q,\"source\":\"tests/xml/%s\",\"fixtures\":[\n", taffyCommit, *suite)
	for i, path := range files {
		f, err := convert(path)
		if err != nil {
			log.Fatalf("gentest: %s: %v", path, err)
		}
		line, err := json.Marshal(f)
		if err != nil {
			log.Fatal(err)
		}
		buf.Write(line)
		if i < len(files)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("]}\n")
	if err := os.WriteFile(*out, buf.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	log.Printf("gentest: wrote %d fixtures to %s", len(files), *out)
}

func convert(path string) (*Fixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root xmlElement
	if err := xml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	name, _ := root.attr("name")
	f := &Fixture{Name: name, Rounding: true, Viewport: [2]string{"max-content", "max-content"}}
	if v, ok := root.attr("use-rounding"); ok {
		f.Rounding = v == "true"
	}
	viewport := root.child("viewport")
	input := root.child("input")
	expectations := root.child("expectations")
	if viewport == nil || input == nil || expectations == nil || len(input.Children) != 1 || len(expectations.Children) != 1 {
		return nil, fmt.Errorf("unexpected document structure")
	}
	if v, ok := viewport.attr("width"); ok {
		f.Viewport[0] = v
	}
	if v, ok := viewport.attr("height"); ok {
		f.Viewport[1] = v
	}
	f.Root, err = convertNode(&input.Children[0], &expectations.Children[0])
	return f, err
}

// convertNode mirrors construct_tree in Taffy's tests/xml.rs: a node with
// element children is a container; otherwise it is a leaf whose (trimmed)
// text content, if any, is measured with the Ahem test font.
func convertNode(in, exp *xmlElement) (*Node, error) {
	n := &Node{}
	if len(in.Attrs) > 0 {
		n.Style = make(map[string]string, len(in.Attrs))
		for _, a := range in.Attrs {
			n.Style[a.Name.Local] = a.Value
		}
	}
	for i, key := range [4]string{"x", "y", "width", "height"} {
		v, ok := exp.attr(key)
		if !ok {
			return nil, fmt.Errorf("expectation is missing %q", key)
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, err
		}
		n.Expect[i] = f
	}
	sw, okW := exp.attr("scroll_width")
	sh, okH := exp.attr("scroll_height")
	if okW && okH {
		w, errW := strconv.ParseFloat(sw, 64)
		h, errH := strconv.ParseFloat(sh, 64)
		if errW == nil && errH == nil {
			n.Scroll = []float64{w, h}
		}
	}

	if len(in.Children) == 0 {
		// roxmltree's text() is None for an element without text.
		if in.Text != "" {
			text := strings.TrimSpace(in.Text)
			n.Text = &text
		}
		return n, nil
	}
	if len(in.Children) != len(exp.Children) {
		return nil, fmt.Errorf("input has %d children but expectation has %d", len(in.Children), len(exp.Children))
	}
	for i := range in.Children {
		c, err := convertNode(&in.Children[i], &exp.Children[i])
		if err != nil {
			return nil, err
		}
		n.Children = append(n.Children, c)
	}
	return n, nil
}
