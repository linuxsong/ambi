package main

import (
	"strconv"
	"strings"
)

// Kind is the type of a Markdown block.
type Kind int

// Block kinds of the supported Markdown subset.
const (
	Para Kind = iota
	Heading
	List
	Quote
	Code
	Rule
)

// Block is a parsed Markdown block.
type Block struct {
	Kind     Kind
	Level    int      // Heading: 1-6
	Inlines  []Inline // Para, Heading
	Ordered  bool     // List
	Start    int      // List: number of the first ordered item
	Items    [][]Block
	Children []Block // Quote
	Text     string  // Code
	Lang     string  // Code: info string of the fence
}

// Inline is a run of text with one style.
type Inline struct {
	Text         string
	Bold, Italic bool
	Code         bool
	Link         bool
	URL          string
}

// Parse parses a small Markdown subset: ATX headings, paragraphs, bullet and
// ordered lists (nested by indentation), block quotes, fenced code blocks
// and horizontal rules; inline **bold**, *italic*, `code` and
// [links](url) with backslash escapes.
func Parse(src string) []Block {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\t", "    ")
	return parseBlocks(strings.Split(src, "\n"))
}

func parseBlocks(lines []string) []Block {
	var out []Block
	for i := 0; i < len(lines); {
		line := lines[i]
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			i++
		case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
			fence := t[:3]
			indent := len(line) - len(strings.TrimLeft(line, " "))
			var body []string
			i++
			for i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), fence) {
				body = append(body, trimIndent(lines[i], indent))
				i++
			}
			i++ // closing fence
			out = append(out, Block{Kind: Code, Text: strings.Join(body, "\n"), Lang: strings.TrimSpace(t[3:])})
		case heading(t) > 0:
			n := heading(t)
			text := strings.TrimRight(strings.TrimSpace(t[n:]), "#")
			out = append(out, Block{Kind: Heading, Level: n, Inlines: parseInline(strings.TrimSpace(text))})
			i++
		case isRule(t):
			out = append(out, Block{Kind: Rule})
			i++
		case strings.HasPrefix(t, ">"):
			var body []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				s := strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")
				body = append(body, strings.TrimPrefix(s, " "))
				i++
			}
			out = append(out, Block{Kind: Quote, Children: parseBlocks(body)})
		case listMarker(line) != nil:
			var b Block
			b, i = parseList(lines, i)
			out = append(out, b)
		default:
			var text []string
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if t == "" || (len(text) > 0 && startsBlock(lines[i])) {
					break
				}
				text = append(text, t)
				i++
			}
			out = append(out, Block{Kind: Para, Inlines: parseInline(strings.Join(text, " "))})
		}
	}
	return out
}

// startsBlock reports whether a line interrupts a paragraph.
func startsBlock(line string) bool {
	t := strings.TrimSpace(line)
	return heading(t) > 0 || isRule(t) || strings.HasPrefix(t, ">") || strings.HasPrefix(t, "```") ||
		strings.HasPrefix(t, "~~~") || listMarker(line) != nil
}

func heading(t string) int {
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || (n < len(t) && t[n] != ' ') {
		return 0
	}
	return n
}

func isRule(t string) bool {
	s := strings.ReplaceAll(t, " ", "")
	if len(s) < 3 {
		return false
	}
	for _, c := range []string{"-", "*", "_"} {
		if strings.Trim(s, c) == "" {
			return true
		}
	}
	return false
}

// marker is a list item marker: its indentation, the column where the item
// content starts, ordered or not and the number.
type marker struct {
	indent, content int
	ordered         bool
	num             int
}

func listMarker(line string) *marker {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	rest := line[indent:]
	if len(rest) >= 2 && strings.ContainsRune("-*+", rune(rest[0])) && rest[1] == ' ' {
		if isRule(strings.TrimSpace(line)) {
			return nil
		}
		return &marker{indent: indent, content: indent + 2}
	}
	d := 0
	for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d+1 < len(rest) && (rest[d] == '.' || rest[d] == ')') && rest[d+1] == ' ' {
		n, _ := strconv.Atoi(rest[:d])
		return &marker{indent: indent, content: indent + d + 2, ordered: true, num: n}
	}
	return nil
}

// parseList reads the list starting at lines[i]: items with the same kind of
// marker at the same indentation. Item content is the text after the marker
// plus following lines indented past the marker (parsed as blocks, so lists
// nest).
func parseList(lines []string, i int) (Block, int) {
	first := listMarker(lines[i])
	b := Block{Kind: List, Ordered: first.ordered, Start: first.num}
	for i < len(lines) {
		m := listMarker(lines[i])
		if m == nil || m.indent != first.indent || m.ordered != first.ordered {
			break
		}
		body := []string{strings.TrimSpace(lines[i][m.content:])}
		i++
		for i < len(lines) {
			l := lines[i]
			if strings.TrimSpace(l) == "" {
				// A blank line ends the item unless indented content follows.
				if i+1 < len(lines) && indentOf(lines[i+1]) >= m.content && strings.TrimSpace(lines[i+1]) != "" {
					body = append(body, "")
					i++
					continue
				}
				break
			}
			if indentOf(l) < m.content && (listMarker(l) != nil || startsBlock(l)) {
				break
			}
			body = append(body, trimIndent(l, m.content))
			i++
		}
		b.Items = append(b.Items, parseBlocks(body))
		// Blank lines between items of one list.
		for j := i; j < len(lines) && strings.TrimSpace(lines[j]) == ""; j++ {
			if j+1 < len(lines) {
				if n := listMarker(lines[j+1]); n != nil && n.indent == first.indent && n.ordered == first.ordered {
					i = j + 1
				}
			}
		}
	}
	return b, i
}

func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

// trimIndent removes up to n leading spaces.
func trimIndent(s string, n int) string {
	k := 0
	for k < n && k < len(s) && s[k] == ' ' {
		k++
	}
	return s[k:]
}

// parseInline splits text into styled runs.
func parseInline(s string) []Inline {
	var out []Inline
	parseInto(&out, s, Inline{})
	// Merge neighbors of the same style (escapes split runs).
	merged := out[:0]
	for _, in := range out {
		if k := len(merged) - 1; k >= 0 && sameStyle(merged[k], in) {
			merged[k].Text += in.Text
			continue
		}
		merged = append(merged, in)
	}
	return merged
}

func sameStyle(a, b Inline) bool {
	a.Text, b.Text = "", ""
	return a == b && !a.Link
}

func parseInto(out *[]Inline, s string, st Inline) {
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			in := st
			in.Text = plain.String()
			*out = append(*out, in)
			plain.Reset()
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && strings.ContainsRune("\\`*_[]()#+-.!>", rune(s[i+1])):
			plain.WriteByte(s[i+1])
			i += 2
			continue
		case c == '`':
			if j := strings.IndexByte(s[i+1:], '`'); j >= 0 {
				flush()
				in := st
				in.Code, in.Text = true, s[i+1:i+1+j]
				*out = append(*out, in)
				i += j + 2
				continue
			}
		case c == '[':
			if j := strings.Index(s[i:], "]("); j > 0 {
				if k := strings.IndexByte(s[i+j+2:], ')'); k >= 0 {
					flush()
					in := st
					in.Link, in.URL = true, s[i+j+2:i+j+2+k]
					parseInto(out, s[i+1:i+j], in)
					i += j + 3 + k
					continue
				}
			}
		case c == '*' || c == '_':
			delim := string(c)
			if t := strings.Repeat(delim, 3); strings.HasPrefix(s[i:], t) {
				if j := strings.Index(s[i+3:], t); j > 0 {
					flush()
					in := st
					in.Bold, in.Italic = true, true
					parseInto(out, s[i+3:i+3+j], in)
					i += j + 6
					continue
				}
			}
			if strings.HasPrefix(s[i:], delim+delim) {
				delim += delim
			}
			// Emphasis needs a closing delimiter and no space right inside.
			rest := s[i+len(delim):]
			if j := closing(rest, delim); j > 0 && rest[0] != ' ' && rest[j-1] != ' ' &&
				(c == '*' || i == 0 || !isWord(s[i-1])) {
				flush()
				in := st
				if len(delim) == 2 {
					in.Bold = true
				} else {
					in.Italic = true
				}
				parseInto(out, rest[:j], in)
				i += len(delim)*2 + j
				continue
			}
		}
		plain.WriteByte(c)
		i++
	}
	flush()
}

func isWord(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// closing returns the index of the delimiter closing an emphasis in rest,
// or -1. A single delimiter skips doubled ones (bold inside italics).
func closing(rest, delim string) int {
	if len(delim) == 2 {
		return strings.Index(rest, delim)
	}
	for j := 0; j < len(rest); j++ {
		if rest[j] != delim[0] {
			continue
		}
		if j+1 < len(rest) && rest[j+1] == delim[0] {
			j++ // a doubled delimiter
			continue
		}
		return j
	}
	return -1
}
