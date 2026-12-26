package main

import (
	"bufio"
	"errors"
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type coverBlock struct {
	file      string
	startLine int
	startCol  int
	endLine   int
	endCol    int
	numStmt   int
	count     int
}

type requiredCoverBranch struct {
	name   string
	file   string
	fnName string
	anchor string
}

var requiredCoverBranches = []requiredCoverBranch{
	{name: "hlsl_reject_register_space", file: "hlsl_gen.go", fnName: "validateHLSLSM50", anchor: "disallowed register space qualifier"},
	{name: "hlsl_reject_sampler_heap", file: "hlsl_gen.go", fnName: "validateHLSLSM50", anchor: "disallowed nagaSamplerHeap"},
	{name: "hlsl_reject_sampler_array", file: "hlsl_gen.go", fnName: "validateHLSLSM50", anchor: "disallowed SamplerState array"},
	{name: "hlsl_reject_instance_id", file: "hlsl_gen.go", fnName: "validateHLSLSM50", anchor: "disallowed SV_InstanceID semantic"},
	{name: "hlsl_reject_missing_main", file: "hlsl_gen.go", fnName: "validateHLSLSM50", anchor: "missing entry point main("},
	{name: "hlsl_reject_unbound_resource", file: "hlsl_gen.go", fnName: "validateTopLevelHLSLResources", anchor: "missing register binding"},
	{name: "hlsl_reject_bad_registers", file: "hlsl_gen.go", fnName: "validateHLSLSM50", anchor: "register set mismatch"},
	{name: "hlsl_reject_missing_vs_input", file: "hlsl_gen.go", fnName: "validateVertexInputSemantics", anchor: "missing SPIRV_Cross_Input struct"},
	{name: "hlsl_reject_bad_vs_count", file: "hlsl_gen.go", fnName: "validateVertexInputSemantics", anchor: "TEXCOORD inputs, want"},
	{name: "hlsl_reject_bad_vs_indices", file: "hlsl_gen.go", fnName: "validateVertexInputSemantics", anchor: "vertex input semantics"},
	{name: "hlsl_reject_spv_digest", file: "hlsl_gen.go", fnName: "extractSPVFromRepo", anchor: "SPIR-V SHA-256 mismatch"},

	{name: "validate_slot_factory1", file: "abi_spec.go", fnName: "validateRequiredSlotHits", anchor: "did not hit EnumAdapters1"},
	{name: "validate_slot_factory4", file: "abi_spec.go", fnName: "validateRequiredSlotHits", anchor: "did not hit EnumWarpAdapter"},
	{name: "adapter_query_desc_fail_release", file: "probe_core.go", fnName: "selectAndCreateDevice", anchor: "queryAdapterDesc1: %w"},
	{name: "adapter_warp_factory4_fallback", file: "probe_core.go", fnName: "fallbackCreateWarpDevice", anchor: "factory4_warp_adapter"},
	{name: "adapter_warp_null_fallback", file: "probe_core.go", fnName: "fallbackCreateWarpDevice", anchor: "null_adapter_warp"},
	{name: "dcomp_v1_null_hr_ok_reject", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "dcomp v1 returned non-negative HRESULT"},
	{name: "dcomp_v1_post_create_hard_fail", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "dcomp v1 post-creation failure"},
	{name: "dcomp_v2_null_hr_ok_reject", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "dcomp v2 returned non-negative HRESULT"},
	{name: "dcomp_v2_invalidarg_fallback", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "v2_desktop_device"},
	{name: "dcomp_v2_post_create_hard_fail", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "dcomp v2 post-creation failure"},
	{name: "dcomp_unavailable_headless", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "unavailable_headless"},
	{name: "dcomp_required_hard_fail", file: "probe_core.go", fnName: "probeDirectComposition", anchor: "dcomp creation failed with requireDComp=true"},
	{name: "dxbc_nondeterministic_reject", file: "probe_core.go", fnName: "compileAllDXBC", anchor: "DXBC non-deterministic between runs"},
	{name: "pipeline_blank_top_reject", file: "probe_core.go", fnName: "drawAndVerifyPipelines", anchor: "produced blank top half"},
	{name: "pipeline_yflip_reject", file: "probe_core.go", fnName: "drawAndVerifyPipelines", anchor: "unexpected pixels in bottom half"},
	{name: "readback_rowpitch_check", file: "probe_core.go", fnName: "countTopAndBottomNonZero", anchor: "rowPitch %d < width*bpp"},
}

func checkCoverProfile(profilePath, pkgDir string) error {
	absProfile, err := filepath.Abs(profilePath)
	if err != nil {
		return err
	}
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(absProfile)), filepath.Base(absProfile))
	if err != nil {
		return fmt.Errorf("read coverprofile %s: %w", profilePath, err)
	}
	blocks, err := parseCoverProfile(string(raw))
	if err != nil {
		return err
	}
	dirFS := os.DirFS(pkgDir)
	for _, req := range requiredCoverBranches {
		line, err := findAnchorLine(dirFS, req.file, req.fnName, req.anchor)
		if err != nil {
			return fmt.Errorf("cover branch %s: %w", req.name, err)
		}
		hit, found := isLineCovered(blocks, req.file, line)
		if !found {
			return fmt.Errorf("cover branch %s (%s:%d) not found in coverprofile", req.name, req.file, line)
		}
		if !hit {
			return fmt.Errorf("cover branch %s (%s:%d) has 0 hits", req.name, req.file, line)
		}
	}
	return nil
}

func parseCoverProfile(content string) ([]coverBlock, error) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	if !scanner.Scan() || !strings.HasPrefix(scanner.Text(), "mode:") {
		return nil, errors.New("invalid coverprofile header")
	}
	var blocks []coverBlock
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid coverprofile line %q", line)
		}
		colon := strings.LastIndexByte(fields[0], ':')
		if colon < 0 {
			return nil, fmt.Errorf("invalid coverprofile position %q", fields[0])
		}
		fileName := filepath.Base(fields[0][:colon])
		span := fields[0][colon+1:]
		startStr, endStr, ok := strings.Cut(span, ",")
		if !ok {
			return nil, fmt.Errorf("invalid coverprofile span %q", span)
		}
		sl, sc, err := parseLineCol(startStr)
		if err != nil {
			return nil, err
		}
		el, ec, err := parseLineCol(endStr)
		if err != nil {
			return nil, err
		}
		numStmt, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, err
		}
		count, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, coverBlock{
			file:      fileName,
			startLine: sl,
			startCol:  sc,
			endLine:   el,
			endCol:    ec,
			numStmt:   numStmt,
			count:     count,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return blocks, nil
}

func parseLineCol(s string) (line, col int, err error) {
	lStr, cStr, ok := strings.Cut(s, ".")
	if !ok {
		return 0, 0, fmt.Errorf("invalid line.col %q", s)
	}
	line, err = strconv.Atoi(lStr)
	if err != nil {
		return 0, 0, err
	}
	col, err = strconv.Atoi(cStr)
	if err != nil {
		return 0, 0, err
	}
	return line, col, nil
}

func findAnchorLine(fsys fs.FS, fileName, fnName, anchor string) (int, error) {
	src, err := fs.ReadFile(fsys, fileName)
	if err != nil {
		return 0, err
	}
	fset := gotoken.NewFileSet()
	file, err := goparser.ParseFile(fset, fileName, src, 0)
	if err != nil {
		return 0, err
	}
	var target *ast.FuncDecl
	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if ok && fd.Name.Name == fnName {
			target = fd
			break
		}
	}
	if target == nil || target.Body == nil {
		return 0, fmt.Errorf("function %s not found in %s", fnName, fileName)
	}
	foundLine := 0
	ast.Inspect(target.Body, func(n ast.Node) bool {
		if foundLine != 0 || n == nil {
			return false
		}
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.STRING {
			return true
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		if strings.Contains(val, anchor) {
			foundLine = fset.Position(lit.Pos()).Line
			return false
		}
		return true
	})
	if foundLine == 0 {
		return 0, fmt.Errorf("anchor %q not found in %s:%s", anchor, fileName, fnName)
	}
	return foundLine, nil
}

func isLineCovered(blocks []coverBlock, fileName string, line int) (hit, found bool) {
	bestSpan := int(^uint(0) >> 1)
	for _, b := range blocks {
		if b.file != fileName {
			continue
		}
		if line < b.startLine || line > b.endLine {
			continue
		}
		span := b.endLine - b.startLine
		if !found || span < bestSpan {
			found = true
			bestSpan = span
			hit = b.count > 0
		} else if span == bestSpan && b.count > 0 {
			hit = true
		}
	}
	return hit, found
}
