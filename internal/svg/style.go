package svg

import (
	"cmp"
	"fmt"
	"iter"
	"strings"
)

const (
	maxCSSRules        = 2048 // Count each selector in a group across all style blocks.
	maxCSSDeclarations = 256
)

type cssSpec struct {
	ids     int
	classes int
	tags    int
}

func (a cssSpec) compare(b cssSpec) int {
	if a.ids != b.ids {
		return cmp.Compare(a.ids, b.ids)
	}
	if a.classes != b.classes {
		return cmp.Compare(a.classes, b.classes)
	}
	return cmp.Compare(a.tags, b.tags)
}

type cssSelector struct {
	tag     string
	id      string
	classes []string
	spec    cssSpec
}

type cssDecl struct {
	prop      string
	val       string
	important bool
}

type cssRule struct {
	sel   cssSelector
	decls []cssDecl
}

// isSupportedCSSProp restricts <style> declarations to static presentation and
// clipping properties covered by the safe SVG subset.
func isSupportedCSSProp(prop string) bool {
	switch prop {
	case "fill", "stroke", "stroke-width", "stroke-linecap", "stroke-linejoin",
		"stroke-miterlimit", "stroke-dasharray", "stroke-dashoffset",
		"fill-rule", "fill-opacity", "stroke-opacity", "opacity",
		"display", "visibility", "color", "clip-path", "clip-rule", "overflow":
		return true
	default:
		return false
	}
}

// parseStyleSheet parses a static CSS text block into ordered rules for simple
// selectors (tag, .class, #id, simple compound selectors, and comma-separated
// selector lists). At-rules (@import, @media, @keyframes, ...), complex
// combinators, pseudo-classes, and declarations containing external url(...)
// references are safely skipped.
func parseStyleSheet(cssText string, count int) ([]cssRule, int, error) {
	cleaned := stripCSSComments(cssText)
	var rules []cssRule
	i := 0
	n := len(cleaned)

	for i < n {
		for i < n && isCSSSpace(cleaned[i]) {
			i++
		}
		if i >= n {
			break
		}
		if cleaned[i] == '@' {
			i = skipCSSAtRule(cleaned, i)
			continue
		}

		// Read selector list up to '{' (respecting quotes).
		selStart := i
		bracePos := -1
		for i < n {
			ch := cleaned[i]
			if ch == '"' || ch == '\'' {
				i = skipCSSString(cleaned, i)
				continue
			}
			if ch == '{' {
				bracePos = i
				break
			}
			if ch == '}' {
				// Stray closing brace; skip past it and resync.
				i++
				selStart = i
				continue
			}
			i++
		}
		if bracePos < 0 {
			break
		}
		selText := cleaned[selStart:bracePos]
		i = bracePos + 1

		// Read declaration block up to matching '}'.
		declStart := i
		depth := 1
		for i < n && depth > 0 {
			ch := cleaned[i]
			if ch == '"' || ch == '\'' {
				i = skipCSSString(cleaned, i)
				continue
			}
			if ch == '{' {
				depth++
			} else if ch == '}' {
				depth--
				if depth == 0 {
					break
				}
			}
			i++
		}
		declEnd := i
		if i < n && cleaned[i] == '}' {
			i++
		}
		if depth != 0 {
			// Unclosed declaration block; stop safely.
			break
		}

		var decls []cssDecl
		declCount := 0
		for raw := range splitCSSList(cleaned[declStart:declEnd], ';') {
			declCount++
			if declCount > maxCSSDeclarations {
				return nil, 0, fmt.Errorf("%w: CSS rule exceeds %d declarations", ErrInvalidSVG, maxCSSDeclarations)
			}
			if d, ok := parseCSSDecl(raw); ok && !hasExternalCSSURL(d.val) {
				decls = append(decls, d)
			}
		}
		for raw := range splitCSSList(selText, ',') {
			count++
			if count > maxCSSRules {
				return nil, 0, fmt.Errorf("%w: exceeded %d CSS rules", ErrInvalidSVG, maxCSSRules)
			}
			if len(decls) == 0 {
				continue
			}
			if sel, ok := parseSimpleSelector(raw); ok {
				rules = append(rules, cssRule{sel: sel, decls: decls})
			}
		}
	}
	return rules, count, nil
}

func stripCSSComments(s string) string {
	if !strings.Contains(s, "/*") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		if s[i] == '"' || s[i] == '\'' {
			end := skipCSSString(s, i)
			b.WriteString(s[i:end])
			i = end
			continue
		}
		if i+1 < n && s[i] == '/' && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			b.WriteByte(' ')
			i = i + 2 + end + 2
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func skipCSSString(s string, pos int) int {
	quote := s[pos]
	i := pos + 1
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		i++
	}
	return len(s)
}

func skipCSSAtRule(s string, pos int) int {
	i := pos + 1
	n := len(s)
	for i < n {
		ch := s[i]
		if ch == '"' || ch == '\'' {
			i = skipCSSString(s, i)
			continue
		}
		if ch == ';' {
			return i + 1
		}
		if ch == '{' {
			i++
			depth := 1
			for i < n && depth > 0 {
				c := s[i]
				if c == '"' || c == '\'' {
					i = skipCSSString(s, i)
					continue
				}
				if c == '{' {
					depth++
				} else if c == '}' {
					depth--
				}
				i++
			}
			return i
		}
		i++
	}
	return n
}

// splitCSSList yields nonempty entries outside quotes so callers can stop at the limit.
func splitCSSList(s string, sep byte) iter.Seq[string] {
	return func(yield func(string) bool) {
		start := 0
		for i := 0; i < len(s); i++ {
			if s[i] == '"' || s[i] == '\'' {
				i = skipCSSString(s, i) - 1
				continue
			}
			if s[i] == sep {
				if item := strings.TrimSpace(s[start:i]); item != "" && !yield(item) {
					return
				}
				start = i + 1
			}
		}
		if item := strings.TrimSpace(s[start:]); item != "" {
			yield(item)
		}
	}
}

func parseSimpleSelector(raw string) (cssSelector, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return cssSelector{}, false
	}
	var sel cssSelector
	i := 0
	n := len(s)
	// Optional leading type (element) selector.
	if i < n && s[i] != '.' && s[i] != '#' {
		start := i
		for i < n && isCSSIdentChar(s[i]) {
			i++
		}
		if i == start || !isValidCSSIdentStart(s[start]) {
			return cssSelector{}, false
		}
		sel.tag = strings.ToLower(s[start:i])
		sel.spec.tags = 1
	}
	for i < n {
		switch s[i] {
		case '.':
			i++
			start := i
			for i < n && isCSSIdentChar(s[i]) {
				i++
			}
			if i == start {
				return cssSelector{}, false
			}
			sel.classes = append(sel.classes, s[start:i])
			sel.spec.classes++
		case '#':
			i++
			start := i
			for i < n && isCSSIdentChar(s[i]) {
				i++
			}
			if i == start {
				return cssSelector{}, false
			}
			id := s[start:i]
			if sel.id != "" && sel.id != id {
				// Contradictory #id1#id2 never matches anything.
				return cssSelector{}, false
			}
			sel.id = id
			sel.spec.ids++
		default:
			// Reject combinators (space, >, +, ~), pseudo-classes (:), attribute
			// selectors ([), universal selector (*), or invalid punctuation.
			return cssSelector{}, false
		}
	}
	if sel.tag == "" && sel.id == "" && len(sel.classes) == 0 {
		return cssSelector{}, false
	}
	return sel, true
}

func isCSSSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

func isValidCSSIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '-'
}

func isCSSIdentChar(b byte) bool {
	return isValidCSSIdentStart(b) || (b >= '0' && b <= '9')
}

func parseCSSDecl(decl string) (cssDecl, bool) {
	colon := strings.IndexByte(decl, ':')
	if colon <= 0 {
		return cssDecl{}, false
	}
	k := strings.ToLower(strings.TrimSpace(decl[:colon]))
	v := strings.TrimSpace(decl[colon+1:])
	if !isSupportedCSSProp(k) || v == "" {
		return cssDecl{}, false
	}
	important := false
	if bang := strings.LastIndexByte(v, '!'); bang >= 0 {
		if strings.EqualFold(strings.TrimSpace(v[bang+1:]), "important") {
			important = true
			v = strings.TrimSpace(v[:bang])
			if v == "" {
				return cssDecl{}, false
			}
		}
	}
	return cssDecl{prop: k, val: v, important: important}, true
}

func asciiLower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func asciiEqualFold(s, lowerTarget string) bool {
	if len(s) != len(lowerTarget) {
		return false
	}
	for i := 0; i < len(lowerTarget); i++ {
		if asciiLower(s[i]) != lowerTarget[i] {
			return false
		}
	}
	return true
}

func asciiHasPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	return asciiEqualFold(s[:len(lowerPrefix)], lowerPrefix)
}

func indexASCIIFold(s, lowerNeedle string) int {
	n := len(lowerNeedle)
	if n == 0 {
		return 0
	}
	if len(s) < n {
		return -1
	}
	first := lowerNeedle[0]
	for i := 0; i <= len(s)-n; i++ {
		if asciiLower(s[i]) != first {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			if asciiLower(s[i+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

// hasExternalCSSURL reports whether v contains a url(...) function whose target
// is anything other than a local #fragment.
func hasExternalCSSURL(v string) bool {
	pos := 0
	for {
		idx := indexASCIIFold(v[pos:], "url(")
		if idx < 0 {
			return false
		}
		start := pos + idx + 4
		end := strings.IndexByte(v[start:], ')')
		if end < 0 {
			return true
		}
		ref := strings.TrimSpace(v[start : start+end])
		ref = trimMatchingQuotes(ref)
		if !strings.HasPrefix(ref, "#") || len(ref) <= 1 {
			return true
		}
		pos = start + end + 1
	}
}

func trimMatchingQuotes(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// parseURLFragment parses a CSS/SVG url(...) reference. It returns (id, true, nil)
// for a valid local url(#id) reference, ("", false, ErrUnsafeXML) for external
// URIs, or ("", false, ErrInvalidSVG) for malformed syntax.
func parseURLFragment(raw string) (string, bool, error) {
	s := strings.TrimSpace(raw)
	if !asciiHasPrefixFold(s, "url(") {
		return "", false, fmt.Errorf("%w: expected url(...), got %q", ErrInvalidSVG, raw)
	}
	closeIdx := strings.IndexByte(s[4:], ')')
	if closeIdx < 0 {
		return "", false, fmt.Errorf("%w: malformed url(...) %q", ErrInvalidSVG, raw)
	}
	inner := trimMatchingQuotes(s[4 : 4+closeIdx])
	id, ok, err := parseLocalHashRef(inner)
	if err != nil {
		return "", false, err
	}
	return id, ok, nil
}

// parseLocalHashRef validates an href/url inner reference. Local "#id" returns
// (id, true, nil); empty string returns ("", false, nil); non-local external
// URIs return ErrUnsafeXML.
func parseLocalHashRef(raw string) (string, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, nil
	}
	if !strings.HasPrefix(s, "#") {
		return "", false, fmt.Errorf("%w: external URI reference %q is forbidden", ErrUnsafeXML, raw)
	}
	id := s[1:]
	if id == "" {
		return "", false, nil
	}
	return id, true, nil
}

func (sel cssSelector) matches(tag, id string, classes []string) bool {
	if sel.tag != "" && sel.tag != tag {
		return false
	}
	if sel.id != "" && sel.id != id {
		return false
	}
	for _, want := range sel.classes {
		found := false
		for _, got := range classes {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func applyMatchedRules(attrs map[string]string, rules []cssRule, tag, id, classAttr string) map[string]bool {
	if len(rules) == 0 {
		return nil
	}
	var classes []string
	if classAttr != "" {
		classes = strings.Fields(classAttr)
	}
	var impSet map[string]bool
	for _, r := range rules {
		if !r.sel.matches(tag, id, classes) {
			continue
		}
		for _, d := range r.decls {
			if d.important {
				if impSet == nil {
					impSet = make(map[string]bool)
				}
				impSet[d.prop] = true
				attrs[d.prop] = d.val
			} else if !impSet[d.prop] {
				attrs[d.prop] = d.val
			}
		}
	}
	return impSet
}
