package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	reRegisterSpace = regexp.MustCompile(`(?i)\bregister\s*\([^)]*\bspace\s*[0-9]+`)
	reSamplerArray  = regexp.MustCompile(`(?i)\bSampler(?:Comparison)?State\s+\w+\s*\[`)
	reSamplerDecl   = regexp.MustCompile(`(?i)\bSampler(?:Comparison)?State\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRegisterBind  = regexp.MustCompile(`(?i)\bregister\s*\(\s*([btus][0-9]+)\s*\)`)
	reMainEntry     = regexp.MustCompile(`\bmain\s*\(`)
	reCrossInput    = regexp.MustCompile(`(?s)struct\s+SPIRV_Cross_Input\s*\{([^}]*)\}`)
	reTexCoordSem   = regexp.MustCompile(`\bTEXCOORD([0-9]+)\b`)
	reLeadingIdent  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)
)

// validateHLSLSM50 enforces the SM 5.0 syntax, resource binding, register-set,
// and vertex-input contracts on transpiled HLSL before emission and during -check.
func validateHLSLSM50(contract moduleContract, hlslRaw []byte) error {
	key := contract.canonicalKey()
	spliced := spliceHLSLLineContinuations(string(hlslRaw))
	noComments := stripHLSLComments(spliced)
	stripped, err := stripHLSLPreprocessorLines(key, noComments)
	if err != nil {
		return err
	}
	lower := strings.ToLower(stripped)
	if reRegisterSpace.MatchString(stripped) {
		return fmt.Errorf("%s: disallowed register space qualifier in HLSL SM 5.0", key)
	}
	if strings.Contains(lower, "nagasamplerheap") {
		return fmt.Errorf("%s: disallowed nagaSamplerHeap in HLSL SM 5.0", key)
	}
	if reSamplerArray.MatchString(stripped) {
		return fmt.Errorf("%s: disallowed SamplerState array in HLSL SM 5.0", key)
	}
	if err := checkSamplerIndexing(key, stripped); err != nil {
		return err
	}
	if strings.Contains(lower, "sv_instanceid") {
		return fmt.Errorf("%s: disallowed SV_InstanceID semantic", key)
	}
	if !reMainEntry.MatchString(stripped) {
		return fmt.Errorf("%s: missing entry point main(", key)
	}
	if err := validateTopLevelHLSLResources(key, stripped); err != nil {
		return err
	}
	gotRegs, err := extractHLSLRegisters(key, stripped)
	if err != nil {
		return err
	}
	wantRegs := contract.expectedRegisters()
	if !slices.Equal(gotRegs, wantRegs) {
		return fmt.Errorf("%s: HLSL register set mismatch: got %v, want %v", key, gotRegs, wantRegs)
	}
	if contract.Stage == stageVertex {
		return validateVertexInputSemantics(key, stripped, contract.AttrCount)
	}
	return nil
}

func checkSamplerIndexing(key, stripped string) error {
	for _, m := range reSamplerDecl.FindAllStringSubmatch(stripped, -1) {
		name := m[1]
		idxRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*\[`)
		if idxRe.MatchString(stripped) {
			return fmt.Errorf("%s: disallowed sampler indexing on %q in HLSL SM 5.0", key, name)
		}
	}
	return nil
}

// spliceHLSLLineContinuations implements HLSL translation Phase 2: remove
// backslashes immediately followed by LF or CRLF without trimming trailing spaces.
func spliceHLSLLineContinuations(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); {
		if src[i] == '\\' && i+1 < len(src) && src[i+1] == '\n' {
			i += 2
			continue
		}
		if src[i] == '\\' && i+2 < len(src) && src[i+1] == '\r' && src[i+2] == '\n' {
			i += 3
			continue
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

func stripHLSLComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	atLineStart := true
	inDirective := false
	for i := 0; i < len(src); {
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '/' {
			i = skipLineComment(src, i+2)
			continue
		}
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
			var sawNewline bool
			i, sawNewline = skipBlockComment(src, i+2, &b, !inDirective)
			if sawNewline {
				atLineStart = true
			}
			continue
		}
		ch := src[i]
		b.WriteByte(ch)
		i++
		atLineStart, inDirective = advanceCommentLineState(ch, atLineStart, inDirective)
	}
	return b.String()
}

func skipLineComment(src string, i int) int {
	for i < len(src) && src[i] != '\n' {
		i++
	}
	return i
}

func advanceCommentLineState(ch byte, atLineStart, inDirective bool) (bool, bool) {
	switch ch {
	case '\n':
		return true, false
	case ' ', '\t', '\r':
		return atLineStart, inDirective
	case '#':
		return false, inDirective || atLineStart
	default:
		return false, inDirective
	}
}

func skipBlockComment(src string, i int, b *strings.Builder, preserveNewlines bool) (int, bool) {
	sawNewline := false
	for i < len(src) {
		if i+1 < len(src) && src[i] == '*' && src[i+1] == '/' {
			if !sawNewline {
				b.WriteByte(' ')
			}
			return i + 2, sawNewline
		}
		if preserveNewlines && src[i] == '\n' {
			sawNewline = true
			b.WriteByte('\n')
		}
		i++
	}
	if !sawNewline {
		b.WriteByte(' ')
	}
	return len(src), sawNewline
}

// stripHLSLPreprocessorLines implements Phase 4 after physical line splicing and
// comment removal: only single-line #pragma and #line directives are allowed.
func stripHLSLPreprocessorLines(key, src string) (string, error) {
	lines := strings.Split(src, "\n")
	for i, line := range lines {
		trimmedLeft := strings.TrimLeft(line, " \t\r")
		if !strings.HasPrefix(trimmedLeft, "#") {
			continue
		}
		dir := reLeadingIdent.FindString(strings.TrimLeft(trimmedLeft[1:], " \t"))
		if dir != "pragma" && dir != "line" {
			return "", fmt.Errorf("%s: disallowed HLSL preprocessor directive #%s", key, dir)
		}
		lines[i] = ""
	}
	return strings.Join(lines, "\n"), nil
}

func topLevelHLSLStatements(src string) []string {
	var stmts []string
	var cur strings.Builder
	braceDepth := 0
	parenDepth := 0
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			stmts = append(stmts, s)
		}
		cur.Reset()
	}
	for i := range len(src) {
		ch := src[i]
		switch ch {
		case '(':
			parenDepth++
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
		case ')':
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
			if parenDepth > 0 {
				parenDepth--
			}
		case '{':
			if braceDepth == 0 && parenDepth == 0 {
				flush()
			}
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case ';':
			if braceDepth == 0 && parenDepth == 0 {
				flush()
			}
		default:
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
		}
	}
	flush()
	return stmts
}

func stripLeadingHLSLQualifiers(stmt string) string {
	for {
		stmt = strings.TrimSpace(stmt)
		tok := reLeadingIdent.FindString(stmt)
		switch strings.ToLower(tok) {
		case "uniform", "globallycoherent", "extern", "row_major", "column_major", "precise", "groupshared":
			stmt = stmt[len(tok):]
		default:
			return stmt
		}
	}
}

func isHLSLResourceDecl(stmt string) bool {
	stmt = stripLeadingHLSLQualifiers(stmt)
	tok := reLeadingIdent.FindString(stmt)
	if tok == "" {
		return false
	}
	lower := strings.ToLower(tok)
	switch lower {
	case "cbuffer", "tbuffer", "buffer", "structuredbuffer",
		"byteaddressbuffer", "appendstructuredbuffer", "consumestructuredbuffer":
		return true
	}
	return strings.HasPrefix(lower, "texture") ||
		strings.HasPrefix(lower, "sampler") ||
		strings.HasPrefix(lower, "rw")
}

func validateTopLevelHLSLResources(key, stripped string) error {
	for _, stmt := range topLevelHLSLStatements(stripped) {
		if !isHLSLResourceDecl(stmt) {
			continue
		}
		if !reRegisterBind.MatchString(stmt) {
			return fmt.Errorf("%s: top-level resource declaration missing register binding: %q", key, stmt)
		}
	}
	return nil
}

func extractHLSLRegisters(key, hlsl string) ([]string, error) {
	matches := reRegisterBind.FindAllStringSubmatch(hlsl, -1)
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		reg := strings.ToLower(m[1])
		if seen[reg] {
			return nil, fmt.Errorf("%s: duplicate HLSL register binding %s", key, reg)
		}
		seen[reg] = true
		out = append(out, reg)
	}
	slices.Sort(out)
	return out, nil
}

func validateVertexInputSemantics(key, hlsl string, attrCount int) error {
	m := reCrossInput.FindStringSubmatch(hlsl)
	if m == nil {
		return fmt.Errorf("%s: missing SPIRV_Cross_Input struct", key)
	}
	sems := reTexCoordSem.FindAllStringSubmatch(m[1], -1)
	if len(sems) != attrCount {
		return fmt.Errorf("%s: got %d TEXCOORD inputs, want %d", key, len(sems), attrCount)
	}
	indices := make([]int, 0, len(sems))
	for _, s := range sems {
		idx, err := strconv.Atoi(s[1])
		if err != nil {
			return fmt.Errorf("%s: invalid TEXCOORD index %q: %w", key, s[1], err)
		}
		indices = append(indices, idx)
	}
	slices.Sort(indices)
	for i := range attrCount {
		if indices[i] != i {
			return fmt.Errorf("%s: vertex input semantics %v != expected 0..%d", key, indices, attrCount-1)
		}
	}
	return nil
}
