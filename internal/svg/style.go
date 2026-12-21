package svg

import (
	"cmp"
	"fmt"
	"iter"
	"slices"
	"strings"
)

const (
	maxCSSRules        = 2048 // Count each selector in a group across all style blocks.
	maxCSSDeclarations = 256
	numCSSProps        = 18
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

// cssPropIDOf maps supported static presentation and clipping properties to a
// dense slot index in [0, numCSSProps).
func cssPropIDOf(prop string) (int, bool) {
	switch prop {
	case "fill":
		return 0, true
	case "stroke":
		return 1, true
	case "stroke-width":
		return 2, true
	case "stroke-linecap":
		return 3, true
	case "stroke-linejoin":
		return 4, true
	case "stroke-miterlimit":
		return 5, true
	case "stroke-dasharray":
		return 6, true
	case "stroke-dashoffset":
		return 7, true
	case "fill-rule":
		return 8, true
	case "fill-opacity":
		return 9, true
	case "stroke-opacity":
		return 10, true
	case "opacity":
		return 11, true
	case "display":
		return 12, true
	case "visibility":
		return 13, true
	case "color":
		return 14, true
	case "clip-path":
		return 15, true
	case "clip-rule":
		return 16, true
	case "overflow":
		return 17, true
	default:
		return -1, false
	}
}

// isSupportedCSSProp restricts <style> declarations to static presentation and
// clipping properties covered by the safe SVG subset.
func isSupportedCSSProp(prop string) bool {
	_, ok := cssPropIDOf(prop)
	return ok
}

// parseCSSDeclarations parses a comment-stripped declaration list and collapses
// duplicate properties immediately so each block retains at most numCSSProps
// declarations. When limit > 0, exceeding limit non-empty entries returns
// ErrInvalidSVG.
func parseCSSDeclarations(rawDecls string, limit int, filterExternalURL bool) ([]cssDecl, error) {
	var decls []cssDecl
	var slot [numCSSProps]int
	for i := range slot {
		slot[i] = -1
	}
	declCount := 0
	for raw := range splitCSSList(rawDecls, ';') {
		declCount++
		if limit > 0 && declCount > limit {
			return nil, fmt.Errorf("%w: CSS rule exceeds %d declarations", ErrInvalidSVG, limit)
		}
		d, ok := parseCSSDecl(raw)
		if !ok || (filterExternalURL && hasExternalCSSURL(d.val)) {
			continue
		}
		pid, ok := cssPropIDOf(d.prop)
		if !ok {
			continue
		}
		if idx := slot[pid]; idx >= 0 {
			if d.important || !decls[idx].important {
				decls[idx] = d
			}
			continue
		}
		slot[pid] = len(decls)
		decls = append(decls, d)
	}
	return decls, nil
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

		decls, err := parseCSSDeclarations(cleaned[declStart:declEnd], maxCSSDeclarations, true)
		if err != nil {
			return nil, 0, err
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

func (sel cssSelector) matches(tag, id string, classes []string, classSet map[string]struct{}) bool {
	if sel.tag != "" && sel.tag != tag {
		return false
	}
	if sel.id != "" && sel.id != id {
		return false
	}
	if classSet != nil {
		for _, want := range sel.classes {
			if _, ok := classSet[want]; !ok {
				return false
			}
		}
		return true
	}
	for _, want := range sel.classes {
		if !slices.Contains(classes, want) {
			return false
		}
	}
	return true
}

type cssSelectorKey struct {
	tag     string
	id      string
	classes string
	spec    cssSpec
}

type cssDeclVer struct {
	val       string
	order     int
	important bool
	set       bool
}

type mergedCSSRule struct {
	sel   cssSelector
	props [numCSSProps]cssDeclVer
}

// cssIndex merges rules with identical normalized selectors so repeated
// selector/declaration pairs collapse to at most numCSSProps slots per unique
// selector, while preserving exact CSS cascade order via (spec, order).
type cssIndex struct {
	rules   []mergedCSSRule
	byID    map[string][]int
	byClass map[string][]int
	byTag   map[string][]int
}

func selectorKey(sel cssSelector) (cssSelectorKey, []string) {
	var canon []string
	var joined string
	switch len(sel.classes) {
	case 0:
	case 1:
		canon = sel.classes
		joined = sel.classes[0]
	default:
		canon = slices.Clone(sel.classes)
		slices.Sort(canon)
		canon = slices.Compact(canon)
		joined = strings.Join(canon, "\x00")
	}
	return cssSelectorKey{tag: sel.tag, id: sel.id, classes: joined, spec: sel.spec}, canon
}

func buildCSSIndex(rules []cssRule) *cssIndex {
	if len(rules) == 0 {
		return nil
	}
	idx := &cssIndex{}
	seen := make(map[cssSelectorKey]int, min(len(rules), 64))
	for order, r := range rules {
		if len(r.decls) == 0 {
			continue
		}
		key, canon := selectorKey(r.sel)
		ruleIdx, exists := seen[key]
		if !exists {
			sel := r.sel
			sel.classes = canon
			ruleIdx = len(idx.rules)
			idx.rules = append(idx.rules, mergedCSSRule{sel: sel})
			seen[key] = ruleIdx
			idx.bucketRule(ruleIdx, sel)
		}
		mr := &idx.rules[ruleIdx]
		for _, d := range r.decls {
			pid, ok := cssPropIDOf(d.prop)
			if !ok {
				continue
			}
			cur := mr.props[pid]
			if !cur.set || d.important || !cur.important {
				mr.props[pid] = cssDeclVer{val: d.val, order: order, important: d.important, set: true}
			}
		}
	}
	if len(idx.rules) == 0 {
		return nil
	}
	return idx
}

func (idx *cssIndex) bucketRule(ruleIdx int, sel cssSelector) {
	switch {
	case sel.id != "":
		if idx.byID == nil {
			idx.byID = make(map[string][]int)
		}
		idx.byID[sel.id] = append(idx.byID[sel.id], ruleIdx)
	case len(sel.classes) > 0:
		if idx.byClass == nil {
			idx.byClass = make(map[string][]int)
		}
		idx.byClass[sel.classes[0]] = append(idx.byClass[sel.classes[0]], ruleIdx)
	default:
		if idx.byTag == nil {
			idx.byTag = make(map[string][]int)
		}
		idx.byTag[sel.tag] = append(idx.byTag[sel.tag], ruleIdx)
	}
}

type cssResolvedProp struct {
	normalVal   string
	normalSpec  cssSpec
	normalOrder int
	hasNormal   bool
	impVal      string
	impSpec     cssSpec
	impOrder    int
	hasImp      bool
}

func beatsCSSDecl(candSpec cssSpec, candOrder int, curSpec cssSpec, curOrder int) bool {
	if c := candSpec.compare(curSpec); c != 0 {
		return c > 0
	}
	return candOrder > curOrder
}

var cssPropNames = [numCSSProps]string{
	"fill", "stroke", "stroke-width", "stroke-linecap", "stroke-linejoin",
	"stroke-miterlimit", "stroke-dasharray", "stroke-dashoffset",
	"fill-rule", "fill-opacity", "stroke-opacity", "opacity",
	"display", "visibility", "color", "clip-path", "clip-rule", "overflow",
}

func (idx *cssIndex) visitBucket(
	bucket []int, tag, id string, classes []string, classSet map[string]struct{},
	resolved *[numCSSProps]cssResolvedProp,
) bool {
	matched := false
	for _, ruleIdx := range bucket {
		mr := &idx.rules[ruleIdx]
		if !mr.sel.matches(tag, id, classes, classSet) {
			continue
		}
		matched = true
		for pid := range numCSSProps {
			dv := mr.props[pid]
			if !dv.set {
				continue
			}
			rp := &resolved[pid]
			if dv.important {
				if !rp.hasImp || beatsCSSDecl(mr.sel.spec, dv.order, rp.impSpec, rp.impOrder) {
					rp.impVal, rp.impSpec, rp.impOrder, rp.hasImp = dv.val, mr.sel.spec, dv.order, true
				}
				continue
			}
			if !rp.hasNormal || beatsCSSDecl(mr.sel.spec, dv.order, rp.normalSpec, rp.normalOrder) {
				rp.normalVal, rp.normalSpec, rp.normalOrder, rp.hasNormal = dv.val, mr.sel.spec, dv.order, true
			}
		}
	}
	return matched
}

func (idx *cssIndex) apply(attrs map[string]string, tag, id, classAttr string) map[string]bool {
	if idx == nil {
		return nil
	}
	var classes []string
	var classSet map[string]struct{}
	if classAttr != "" {
		classes = strings.Fields(classAttr)
		if len(classes) > 16 {
			classSet = make(map[string]struct{}, len(classes))
			for _, cls := range classes {
				classSet[cls] = struct{}{}
			}
		}
	}
	var resolved [numCSSProps]cssResolvedProp
	anyMatched := false
	if tag != "" {
		anyMatched = idx.visitBucket(idx.byTag[tag], tag, id, classes, classSet, &resolved) || anyMatched
	}
	if id != "" {
		anyMatched = idx.visitBucket(idx.byID[id], tag, id, classes, classSet, &resolved) || anyMatched
	}
	if len(classes) > 0 && len(idx.byClass) > 0 {
		if classSet != nil {
			for cls := range classSet {
				anyMatched = idx.visitBucket(idx.byClass[cls], tag, id, classes, classSet, &resolved) || anyMatched
			}
		} else {
			for i, cls := range classes {
				if slices.Contains(classes[:i], cls) {
					continue
				}
				anyMatched = idx.visitBucket(idx.byClass[cls], tag, id, classes, nil, &resolved) || anyMatched
			}
		}
	}
	if !anyMatched {
		return nil
	}
	var impSet map[string]bool
	for pid := range numCSSProps {
		rp := &resolved[pid]
		name := cssPropNames[pid]
		if rp.hasImp {
			if impSet == nil {
				impSet = make(map[string]bool)
			}
			impSet[name] = true
			attrs[name] = rp.impVal
		} else if rp.hasNormal {
			attrs[name] = rp.normalVal
		}
	}
	return impSet
}
