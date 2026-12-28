package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	reRegisterSpace     = regexp.MustCompile(`(?i)\bregister\s*\([^)]*\bspace\s*[0-9]+`)
	reAnyRegister       = regexp.MustCompile(`(?i)\bregister\s*\(`)
	reSamplerComparison = regexp.MustCompile(`(?i)\bSamplerComparisonState\b`)
	reSharedQualifier   = regexp.MustCompile(`(?i)\bshared\b`)
	reRasterizerOrdered = regexp.MustCompile(`(?i)\brasterizerordered\w*`)
	reSamplerArray      = regexp.MustCompile(`(?i)\bSamplerState\s+\w+\s*\[`)
	reSamplerDecl       = regexp.MustCompile(`(?i)\bSamplerState\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRegisterBind      = regexp.MustCompile(`(?i)\bregister\s*\(\s*([btus][0-9]+)\s*\)`)
	reMainEntry         = regexp.MustCompile(`\bmain\s*\(`)
	reCrossInput        = regexp.MustCompile(`(?s)struct\s+SPIRV_Cross_Input\s*\{([^}]*)\}`)
	reTexCoordSem       = regexp.MustCompile(`\bTEXCOORD([0-9]+)\b`)
	reLeadingIdent      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)
)

// validateHLSLSM50 enforces canonical ASCII HLSL without preprocessing, SM 5.0
// syntax, resource binding, register-set, and vertex-input contracts.
func validateHLSLSM50(contract moduleContract, hlslRaw []byte) error {
	key := contract.canonicalKey()
	hlsl := string(hlslRaw)
	if err := validateCanonicalHLSL(hlsl); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if err := validateDisallowedHLSLConstructs(key, hlsl); err != nil {
		return err
	}
	if err := validateTopLevelHLSLResources(key, hlsl); err != nil {
		return err
	}
	gotRegs, err := extractHLSLRegisters(key, hlsl)
	if err != nil {
		return err
	}
	wantRegs := contract.expectedRegisters()
	if !slices.Equal(gotRegs, wantRegs) {
		return fmt.Errorf("%s: HLSL register set mismatch: got %v, want %v", key, gotRegs, wantRegs)
	}
	allInputs := reCrossInput.FindAllStringSubmatch(hlsl, -1)
	if len(allInputs) > 1 {
		return fmt.Errorf("%s: expected at most 1 SPIRV_Cross_Input struct, got %d", key, len(allInputs))
	}
	if contract.Stage == stageVertex {
		return validateVertexInputSemantics(key, allInputs, contract.AttrCount)
	}
	return nil
}

// validateCanonicalHLSL restricts HLSL input to plain printable ASCII (plus LF/TAB)
// without preprocessor directives, comments, strings, digraphs, or trigraphs,
// so d3dcompiler_47.dll translation phases 1-4 act as the identity mapping.
func validateCanonicalHLSL(hlsl string) error {
	for i := range len(hlsl) {
		b := hlsl[i]
		if !isAllowedCanonicalByte(b) {
			return fmt.Errorf("disallowed byte %#02x at offset %d", b, i)
		}
		if b == '#' || b == '\\' || b == '"' || b == '\'' {
			return fmt.Errorf("disallowed token character %q at offset %d", b, i)
		}
		if i+1 < len(hlsl) && isDisallowedTwoByteSeq(b, hlsl[i+1]) {
			return fmt.Errorf("disallowed sequence %q at offset %d", hlsl[i:i+2], i)
		}
	}
	return nil
}

func isAllowedCanonicalByte(b byte) bool {
	return (b >= 0x20 && b <= 0x7E) || b == '\n' || b == '\t'
}

func isDisallowedTwoByteSeq(a, b byte) bool {
	switch a {
	case '/':
		return b == '/' || b == '*'
	case '*':
		return b == '/'
	case '?':
		return b == '?'
	case '%':
		return b == ':'
	default:
		return false
	}
}

func validateDisallowedHLSLConstructs(key, hlsl string) error {
	lower := strings.ToLower(hlsl)
	switch {
	case reRegisterSpace.MatchString(hlsl):
		return fmt.Errorf("%s: disallowed register space qualifier in HLSL SM 5.0", key)
	case strings.Contains(lower, "nagasamplerheap"):
		return fmt.Errorf("%s: disallowed nagaSamplerHeap in HLSL SM 5.0", key)
	case reSamplerComparison.MatchString(hlsl):
		return fmt.Errorf("%s: disallowed SamplerComparisonState in HLSL SM 5.0", key)
	case reSharedQualifier.MatchString(hlsl):
		return fmt.Errorf("%s: disallowed shared qualifier in HLSL SM 5.0", key)
	case reRasterizerOrdered.MatchString(hlsl):
		return fmt.Errorf("%s: disallowed RasterizerOrdered resource in HLSL SM 5.0", key)
	case reSamplerArray.MatchString(hlsl):
		return fmt.Errorf("%s: disallowed SamplerState array in HLSL SM 5.0", key)
	case strings.Contains(lower, "sv_instanceid"):
		return fmt.Errorf("%s: disallowed SV_InstanceID semantic", key)
	case !reMainEntry.MatchString(hlsl):
		return fmt.Errorf("%s: missing entry point main(", key)
	}
	return checkSamplerIndexing(key, hlsl)
}

func checkSamplerIndexing(key, hlsl string) error {
	for _, m := range reSamplerDecl.FindAllStringSubmatch(hlsl, -1) {
		name := m[1]
		idxRe := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*\[`)
		if idxRe.MatchString(hlsl) {
			return fmt.Errorf("%s: disallowed sampler indexing on %q in HLSL SM 5.0", key, name)
		}
	}
	return nil
}

func topLevelHLSLStatements(src string) ([]string, error) {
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
			if parenDepth == 0 {
				return nil, fmt.Errorf("unbalanced ')' at offset %d", i)
			}
			if braceDepth == 0 {
				cur.WriteByte(ch)
			}
			parenDepth--
		case '{':
			if braceDepth == 0 && parenDepth == 0 {
				flush()
			}
			braceDepth++
		case '}':
			if braceDepth == 0 {
				return nil, fmt.Errorf("unbalanced '}' at offset %d", i)
			}
			braceDepth--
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
	if parenDepth != 0 || braceDepth != 0 {
		return nil, fmt.Errorf("unclosed delimiter (parenDepth=%d braceDepth=%d)", parenDepth, braceDepth)
	}
	flush()
	return stmts, nil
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

func validateTopLevelHLSLResources(key, src string) error {
	stmts, err := topLevelHLSLStatements(src)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	for _, stmt := range stmts {
		if !isHLSLResourceDecl(stmt) {
			continue
		}
		if strings.Contains(stmt, ",") {
			return fmt.Errorf("%s: disallowed comma in top-level resource declaration: %q", key, stmt)
		}
		if len(reRegisterBind.FindAllString(stmt, -1)) != 1 {
			return fmt.Errorf("%s: top-level resource declaration missing register binding: %q", key, stmt)
		}
	}
	return nil
}

func extractHLSLRegisters(key, hlsl string) ([]string, error) {
	matches := reRegisterBind.FindAllStringSubmatch(hlsl, -1)
	if len(reAnyRegister.FindAllStringIndex(hlsl, -1)) != len(matches) {
		return nil, fmt.Errorf("%s: disallowed or malformed register(...) qualifier", key)
	}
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

func validateVertexInputSemantics(key string, allInputs [][]string, attrCount int) error {
	if len(allInputs) != 1 {
		return fmt.Errorf("%s: expected exactly 1 SPIRV_Cross_Input struct, got %d", key, len(allInputs))
	}
	sems := reTexCoordSem.FindAllStringSubmatch(allInputs[0][1], -1)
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
