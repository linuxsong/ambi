// Command ambi-dependencies installs, verifies, caches, and locates external
// native runtime dependencies pinned by ambi (wgpu-native, AccessKit, WebView2).
//
// Usage:
//
//	ambi-dependencies install [-target <goos-goarch|all>] [-components <csv>] [-from <dir|file>] [-dir <root>] [-force] [-dry-run] [-offline]
//	ambi-dependencies download [-target <goos-goarch|all>] [-components <csv>] [-o <cache-dir>] [-from <dir|file>] [-dry-run]
//	ambi-dependencies verify [-target <goos-goarch|all>] [-components <csv>] [-dir <root>]
//	ambi-dependencies path [-target <goos-goarch>] [-components <component>] [-dir <root>] [-verify=false]
//	ambi-dependencies list [-target <goos-goarch|all>] [-components <csv>] [-dir <root>] [-json]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/nativedeps"
)

func main() {
	if err := runCLI(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "ambi-dependencies:", err)
		os.Exit(1)
	}
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printUsage(stderr)
		return errors.New("missing subcommand (expected install, download, verify, path, or list)")
	}
	sub := args[0]
	if sub == "-h" || sub == "--help" || sub == "help" {
		if len(args) > 1 {
			return fmt.Errorf("unexpected positional arguments: %v", args[1:])
		}
		printUsage(stdout)
		return nil
	}
	rest := args[1:]
	switch sub {
	case "install":
		return runInstall(ctx, rest, stdout, stderr)
	case "download":
		return runDownload(ctx, rest, stdout, stderr)
	case "verify":
		return runVerify(rest, stdout, stderr)
	case "path":
		return runPath(rest, stdout, stderr)
	case "list":
		return runList(rest, stdout, stderr)
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q", sub)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: ambi-dependencies <subcommand> [flags]

Subcommands:
  install    Fetch, verify SHA-256, and install pinned native libraries
  download   Pre-fetch and verify archives for offline or mirrored installs
  verify     Check installed files in third_party/ against pinned SHA-256 digests
  path       Print the installed primary library path for a component and target
  list       Show pinned dependencies, versions, URLs, and install status

Environment:
  AMBI_DEPENDENCIES_CACHE   Cache/offline directory (default: user cache dir; "" disables cache)
  AMBI_DEPENDENCIES_MIRROR  Base URL mirror (<mirror>/<component>/<version>/<file>)
  HTTPS_PROXY / NO_PROXY    Standard HTTP proxy configuration`)
}

type commonFlags struct {
	target     string
	components string
	dir        string
}

// Validate the actual host target after parsing so an explicit -target can
// still select a supported platform on a host with no native packages.
var hostTarget = runtime.GOOS + "/" + runtime.GOARCH

func addCommonFlags(fs *flag.FlagSet, cf *commonFlags, allowAllTargets bool) {
	targetDesc := "target platform (darwin-arm64, linux-amd64, linux-arm64, windows-amd64)"
	if allowAllTargets {
		targetDesc = "target platform or 'all' (darwin-arm64, linux-amd64, linux-arm64, windows-amd64)"
	}
	fs.StringVar(&cf.target, "target", hostTarget, targetDesc)
	fs.StringVar(&cf.components, "components", "", "comma-separated components (wgpu,accesskit,webview2; default: all required by target)")
	fs.StringVar(&cf.dir, "dir", "", "workspace root containing third_party/ (default: nearest go.mod ancestor or .)")
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}
	return nil
}
func resolveRootDir(flagDir string) (string, error) {
	if flagDir != "" {
		return filepath.Abs(flagDir)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		if _, err := os.Stat(filepath.Join(dir, "third_party")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return cwd, nil
		}
		dir = parent
	}
}

func resolvePackages(targetSpec, compSpec string) ([]nativedeps.Package, error) {
	var targets []string
	if strings.EqualFold(strings.TrimSpace(targetSpec), "all") {
		targets = nativedeps.Targets()
	} else {
		norm, err := nativedeps.NormalizeTarget(targetSpec)
		if err != nil {
			return nil, err
		}
		targets = []string{norm}
	}

	var wantedComps []string
	if strings.TrimSpace(compSpec) != "" {
		for _, part := range strings.Split(compSpec, ",") {
			comp := strings.TrimSpace(part)
			if comp == "" {
				continue
			}
			if !slices.Contains(nativedeps.Components(), comp) {
				return nil, fmt.Errorf("unknown component %q (want %s)", comp, strings.Join(nativedeps.Components(), ", "))
			}
			if !slices.Contains(wantedComps, comp) {
				wantedComps = append(wantedComps, comp)
			}
		}
	}

	var pkgs []nativedeps.Package
	for _, t := range targets {
		if len(wantedComps) == 0 {
			forTarget, err := nativedeps.ForTarget(t)
			if err != nil {
				return nil, err
			}
			pkgs = append(pkgs, forTarget...)
			continue
		}
		for _, c := range wantedComps {
			p, ok := nativedeps.Lookup(c, t)
			if !ok {
				// Skip non-applicable (component, target) pairs cleanly when target=all or multiple components are listed.
				if len(targets) > 1 || len(wantedComps) > 1 {
					continue
				}
				return nil, fmt.Errorf("component %q is not applicable to target %s", c, t)
			}
			pkgs = append(pkgs, p)
		}
	}
	return pkgs, nil
}

var packageResolver = resolvePackages

func runInstall(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var from string
	var force, dryRun, offline bool
	addCommonFlags(fs, &cf, true)
	fs.StringVar(&from, "from", "", "local directory or archive file for offline installation")
	fs.BoolVar(&force, "force", false, "reinstall even when existing files already match pinned SHA-256 digests")
	fs.BoolVar(&dryRun, "dry-run", false, "print planned actions without writing files")
	fs.BoolVar(&offline, "offline", false, "do not access network (require cache or -from)")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	rootDir, err := resolveRootDir(cf.dir)
	if err != nil {
		return err
	}
	pkgs, err := packageResolver(cf.target, cf.components)
	if err != nil {
		return err
	}
	cfg := managerConfig{
		RootDir:    rootDir,
		CacheDir:   defaultCacheDir(),
		MirrorURL:  strings.TrimSpace(os.Getenv("AMBI_DEPENDENCIES_MIRROR")),
		FromPath:   from,
		Force:      force,
		DryRun:     dryRun,
		DisableNet: offline,
		Stdout:     stdout,
		Stderr:     stderr,
	}
	defer cfg.close()
	for _, pkg := range pkgs {
		if err := cfg.installPackage(ctx, pkg); err != nil {
			return err
		}
	}
	return nil
}

func runDownload(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var outDir, from string
	var dryRun, offline bool
	addCommonFlags(fs, &cf, true)
	fs.StringVar(&outDir, "o", defaultCacheDir(), "output directory for verified offline archives")
	fs.StringVar(&from, "from", "", "existing local directory or archive file to copy/verify from")
	fs.BoolVar(&dryRun, "dry-run", false, "print planned downloads without writing files")
	fs.BoolVar(&offline, "offline", false, "do not access network")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if outDir == "" {
		return errors.New("no output directory specified (pass -o or set AMBI_DEPENDENCIES_CACHE)")
	}
	pkgs, err := packageResolver(cf.target, cf.components)
	if err != nil {
		return err
	}
	cfg := managerConfig{
		CacheDir:   defaultCacheDir(),
		MirrorURL:  strings.TrimSpace(os.Getenv("AMBI_DEPENDENCIES_MIRROR")),
		FromPath:   from,
		DryRun:     dryRun,
		DisableNet: offline,
		Stdout:     stdout,
		Stderr:     stderr,
	}
	defer cfg.close()
	for _, pkg := range pkgs {
		if err := cfg.downloadPackage(ctx, pkg, outDir); err != nil {
			return err
		}
	}
	return nil
}

func runVerify(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	addCommonFlags(fs, &cf, true)
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	rootDir, err := resolveRootDir(cf.dir)
	if err != nil {
		return err
	}
	pkgs, err := packageResolver(cf.target, cf.components)
	if err != nil {
		return err
	}
	for _, pkg := range pkgs {
		dir := nativedeps.InstallDir(rootDir, pkg)
		if err := nativedeps.VerifyInstalled(rootDir, pkg); err != nil {
			return fmt.Errorf("%w (install with: %s)", err, nativedeps.CLIHint(pkg.Target, pkg.Component))
		}
		fmt.Fprintf(stdout, "verified %s (%s) %s at %s\n", pkg.Component, pkg.Target, pkg.Version, dir)
	}
	return nil
}

func runPath(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("path", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var verify bool
	addCommonFlags(fs, &cf, false)
	fs.BoolVar(&verify, "verify", true, "verify all installed manifest files (library, headers, version, and licenses) before printing the primary library path")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	comp := strings.TrimSpace(cf.components)
	if comp == "" {
		comp = nativedeps.ComponentWGPU
	}
	if strings.Contains(comp, ",") {
		return errors.New("path subcommand accepts a single component in -components")
	}
	rootDir, err := resolveRootDir(cf.dir)
	if err != nil {
		return err
	}
	target, err := nativedeps.NormalizeTarget(cf.target)
	if err != nil {
		return err
	}
	pkgs, err := packageResolver(target, comp)
	if err != nil {
		return err
	}
	if len(pkgs) == 0 {
		return fmt.Errorf("component %q is not applicable to target %s", comp, target)
	}
	pkg := pkgs[0]
	dir := nativedeps.InstallDir(rootDir, pkg)
	p := filepath.Join(dir, filepath.FromSlash(pkg.PrimaryFile))
	if verify {
		if err := nativedeps.VerifyInstalled(rootDir, pkg); err != nil {
			return fmt.Errorf("%w (install with: %s)", err, nativedeps.CLIHint(pkg.Target, pkg.Component))
		}
	} else if _, err := os.Stat(p); err != nil {
		return err
	}
	fmt.Fprintln(stdout, p)
	return nil
}

func runList(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var asJSON bool
	addCommonFlags(fs, &cf, true)
	fs.BoolVar(&asJSON, "json", false, "output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	rootDir, err := resolveRootDir(cf.dir)
	if err != nil {
		return err
	}
	pkgs, err := packageResolver(cf.target, cf.components)
	if err != nil {
		return err
	}
	type listEntry struct {
		Component   string `json:"component"`
		Target      string `json:"target"`
		Version     string `json:"version"`
		InstallDir  string `json:"installDir"`
		PrimaryFile string `json:"primaryFile"`
		ArchiveURL  string `json:"archiveURL"`
		ArchiveSHA  string `json:"archiveSHA256"`
		Installed   bool   `json:"installed"`
		Verified    bool   `json:"verified"`
	}
	var entries []listEntry
	for _, pkg := range pkgs {
		dir := nativedeps.InstallDir(rootDir, pkg)
		_, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(pkg.PrimaryFile)))
		verifyErr := nativedeps.VerifyInstalled(rootDir, pkg)
		entries = append(entries, listEntry{
			Component:   pkg.Component,
			Target:      pkg.Target,
			Version:     pkg.Version,
			InstallDir:  dir,
			PrimaryFile: pkg.PrimaryFile,
			ArchiveURL:  pkg.Archive.URL,
			ArchiveSHA:  pkg.Archive.SHA256,
			Installed:   statErr == nil,
			Verified:    verifyErr == nil,
		})
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	for _, e := range entries {
		status := "missing"
		if e.Verified {
			status = "verified"
		} else if e.Installed {
			status = "unverified"
		}
		fmt.Fprintf(stdout, "%-10s %-14s %-14s %-10s %s\n", e.Component, e.Target, e.Version, status, e.InstallDir)
	}
	return nil
}
