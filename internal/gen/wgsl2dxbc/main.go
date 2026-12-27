package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
)

func main() {
	genHLSL := flag.Bool("gen-hlsl", false, "extract SPIR-V from repo, run spirv-cross --reflect and --hlsl independently, and write HLSL SM 5.0 assets")
	compileWin := flag.Bool("compile-dxbc-win", false, "compile HLSL SM 5.0 to stripped deterministic DXBC via two independent subprocesses (Windows only)")
	compileOnce := flag.Bool("compile-dxbc-once", false, "internal single-pass DXBC compilation helper")
	genGo := flag.Bool("gen-go", false, "validate VM-compiled DXBC outputs and write d3d11native generated Go assets")
	check := flag.Bool("check", false, "verify WGSL/SPIR-V/DXBC three-digest lock and pure-Go DXBC container/ISGN/OSGN/SHEX invariants")
	hlslDir := flag.String("hlsl-dir", "", "directory holding hlsl_manifest.json and .hlsl files for -compile-dxbc-win")
	outDir := flag.String("out-dir", "", "output directory for -compile-dxbc-win")
	dxbcDir := flag.String("dxbc-dir", "", "input directory holding VM-produced .dxbc files and dxbc_build_report.json for -gen-go")
	flag.Parse()

	if err := dispatch(*genHLSL, *compileWin, *compileOnce, *genGo, *check, *hlslDir, *outDir, *dxbcDir); err != nil {
		fmt.Fprintf(os.Stderr, "wgsl2dxbc: %v\n", err)
		os.Exit(1)
	}
}

func dispatch(genHLSL, compileWin, compileOnce, genGo, check bool, hlslDir, outDir, dxbcDir string) error {
	ctx := context.Background()
	switch {
	case genHLSL:
		root, err := findRepoRoot()
		if err != nil {
			return err
		}
		return generateHLSLAssets(ctx, root)
	case compileWin:
		if hlslDir == "" || outDir == "" {
			return errors.New("-compile-dxbc-win requires -hlsl-dir and -out-dir")
		}
		return compileDXBCWindows(hlslDir, outDir)
	case compileOnce:
		if hlslDir == "" || outDir == "" {
			return errors.New("-compile-dxbc-once requires -hlsl-dir and -out-dir")
		}
		return compileDXBCOnce(hlslDir, outDir)
	case genGo:
		if dxbcDir == "" {
			return errors.New("-gen-go requires -dxbc-dir")
		}
		root, err := findRepoRoot()
		if err != nil {
			return err
		}
		return generateGoAssetsFromDXBC(root, dxbcDir)
	case check:
		root, err := findRepoRoot()
		if err != nil {
			return err
		}
		return checkDXBCSync(os.DirFS(root))
	default:
		return errors.New("specify one of -gen-hlsl, -compile-dxbc-win, -gen-go, or -check")
	}
}
