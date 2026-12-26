package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	genHLSL := flag.Bool("gen-hlsl", false, "extract SPIR-V from repo and regenerate embedded HLSL SM 5.0 assets")
	checkHLSL := flag.Bool("check-hlsl", false, "verify embedded HLSL SM 5.0 manifest and repo SPIR-V sync")
	checkCover := flag.String("check-cover", "", "path to go test -coverprofile for D3612 named branch verification")
	requireDComp := flag.Bool("require-dcomp", false, "fail if DirectComposition device creation is unavailable")
	flag.Parse()

	if err := runMain(*genHLSL, *checkHLSL, *checkCover, *requireDComp); err != nil {
		fmt.Fprintf(os.Stderr, "d3d11-stage0-spike: %v\n", err)
		os.Exit(1)
	}
}

func runMain(genHLSL, checkHLSL bool, checkCover string, requireDComp bool) error {
	if genHLSL {
		root, err := findRepoRoot()
		if err != nil {
			return err
		}
		if err := generateHLSLAssets(context.Background(), root); err != nil {
			return err
		}
		fmt.Println("d3d11-stage0-spike: generated 13 HLSL SM 5.0 assets")
		return nil
	}
	if checkHLSL {
		root, err := findRepoRoot()
		if err != nil {
			return err
		}
		if err := checkHLSLSync(root); err != nil {
			return err
		}
		fmt.Println("d3d11-stage0-spike: embedded HLSL SM 5.0 assets match repo SPIR-V")
		return nil
	}
	if checkCover != "" {
		root, err := findRepoRoot()
		if err != nil {
			return err
		}
		pkgDir := filepath.Join(root, "internal", "cmd", "d3d11-stage0-spike")
		if err := checkCoverProfile(checkCover, pkgDir); err != nil {
			return err
		}
		fmt.Println("d3d11-stage0-spike: all required D3612 cover branches hit")
		return nil
	}
	report, err := runPlatformSpike(requireDComp)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}
