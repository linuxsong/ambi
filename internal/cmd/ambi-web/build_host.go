//go:build !js

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const externalToolTimeout = 120 * time.Second

// BuildOptions controls js/wasm compilation, optimization, and sidecar generation.
type BuildOptions struct {
	Pkg      string
	Title    string
	WasmPath string
	Mode     BundleMode
	Tags     string
	Debug    bool
	WasmOpt  string // "auto", "off", or explicit executable path
	Compress string // "auto", "gzip", or "off"
	Brotli   string // "auto", "off", or explicit executable path
}

type buildFlags struct {
	mode     *string
	tags     *string
	debug    *bool
	wasmOpt  *string
	compress *string
	brotli   *string
}

func registerBuildFlags(fs *flag.FlagSet) buildFlags {
	return buildFlags{
		mode:     fs.String("mode", string(ModeDev), "bundle mode: dev or prod"),
		tags:     fs.String("tags", "", "optional Go build tags passed to go build"),
		debug:    fs.Bool("debug", false, "preserve debug symbols and skip wasm-opt by default"),
		wasmOpt:  fs.String("wasm-opt", "", "wasm-opt policy: auto, off, or executable path (defaults: dev=off, prod=auto)"),
		compress: fs.String("compress", "", "sidecar compression policy: auto, gzip, or off (defaults: dev=off, prod=auto)"),
		brotli:   fs.String("brotli", "", "brotli policy when compressing: auto, off, or executable path"),
	}
}

func resolveBuildOptions(fs *flag.FlagSet, bf buildFlags, pkg, title, wasmPath string) (BuildOptions, error) {
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	mode, err := parseBundleMode(*bf.mode)
	if err != nil {
		return BuildOptions{}, err
	}

	wasmOpt := *bf.wasmOpt
	if !visited["wasm-opt"] {
		if mode == ModeProd && !*bf.debug {
			wasmOpt = "auto"
		} else {
			wasmOpt = "off"
		}
	}
	if wasmOpt == "" {
		return BuildOptions{}, errors.New("ambi-web: empty -wasm-opt value (expected auto, off, or executable path)")
	}
	if *bf.debug && visited["wasm-opt"] && wasmOpt != "off" {
		return BuildOptions{}, fmt.Errorf("ambi-web: -debug cannot be combined with explicit -wasm-opt=%s", wasmOpt)
	}

	compress := *bf.compress
	if !visited["compress"] {
		if mode == ModeProd {
			compress = "auto"
		} else {
			compress = "off"
		}
	}
	if compress != "auto" && compress != "gzip" && compress != "off" {
		return BuildOptions{}, fmt.Errorf("ambi-web: invalid -compress %q (expected auto, gzip, or off)", compress)
	}

	brotli := *bf.brotli
	if !visited["brotli"] {
		if compress == "auto" {
			brotli = "auto"
		} else {
			brotli = "off"
		}
	}
	if brotli == "" {
		return BuildOptions{}, errors.New("ambi-web: empty -brotli value (expected auto, off, or executable path)")
	}
	if compress != "auto" && visited["brotli"] && brotli != "off" {
		return BuildOptions{}, fmt.Errorf("ambi-web: -brotli=%s requires -compress=auto", brotli)
	}

	return BuildOptions{
		Pkg:      pkg,
		Title:    title,
		WasmPath: wasmPath,
		Mode:     mode,
		Tags:     *bf.tags,
		Debug:    *bf.debug,
		WasmOpt:  wasmOpt,
		Compress: compress,
		Brotli:   brotli,
	}, nil
}

func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: ambi-web <build|serve> [flags]")
		return 2
	}
	switch args[0] {
	case "build":
		return runBuild(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "ambi-web: unknown subcommand %q (expected build or serve)\n", args[0])
		return 2
	}
}

func runBuild(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ambi-web build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	pkg := fs.String("pkg", "./internal/cmd/web-platform-smoke", "Go package to compile for js/wasm")
	out := fs.String("out", "./dist-web", "output directory for the static bundle")
	title := fs.String("title", "ambi", "HTML document title")
	wasmPath := fs.String("wasm", "", "optional path to a precompiled app.wasm")
	bf := registerBuildFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: unexpected arguments: %v\n", fs.Args())
		return 2
	}

	opts, err := resolveBuildOptions(fs, bf, *pkg, *title, *wasmPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: %v\n", err)
		return 2
	}
	files, err := prepareBundleWithOptions(opts, stderr)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: %v\n", err)
		return 1
	}
	if err := WriteBundle(*out, files); err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "built web bundle (%s) at %s\n", opts.Mode, *out)
	return 0
}

func runServe(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runServeContext(ctx, args, stdout, stderr)
}

// ServeOptions configures optional dev-only server bridges.
type ServeOptions struct {
	AgentEnabled bool
	AgentSocket  string
}

func runServeContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ambi-web serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:0", "listen address")
	dir := fs.String("dir", "", "existing bundle directory to serve")
	pkg := fs.String("pkg", "", "Go package to compile and serve directly")
	title := fs.String("title", "ambi", "HTML document title when building from -pkg")
	agentEnabled := fs.Bool("agent", false, "enable dev-only Agent SSE+POST relay (forbidden in prod mode)")
	agentSocket := fs.String("agent-socket", "", "optional Unix socket path bridged to the dev Agent relay (requires -agent)")
	bf := registerBuildFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "ambi-web serve: unexpected arguments: %v\n", fs.Args())
		return 2
	}
	if (*dir == "" && *pkg == "") || (*dir != "" && *pkg != "") {
		_, _ = fmt.Fprintln(stderr, "ambi-web serve: specify exactly one of -dir or -pkg")
		return 2
	}

	mode, err := parseBundleMode(*bf.mode)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web serve: %v\n", err)
		return 2
	}
	if mode == ModeProd && (*agentEnabled || *agentSocket != "") {
		_, _ = fmt.Fprintln(stderr, "ambi-web serve: -agent and -agent-socket are forbidden in -mode=prod")
		return 2
	}
	if *agentSocket != "" && !*agentEnabled {
		_, _ = fmt.Fprintln(stderr, "ambi-web serve: -agent-socket requires -agent")
		return 2
	}

	var files BundleFiles
	if *dir != "" {
		files, err = LoadBundle(*dir)
	} else {
		var opts BuildOptions
		opts, err = resolveBuildOptions(fs, bf, *pkg, *title, "")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "ambi-web serve: %v\n", err)
			return 2
		}
		files, err = prepareBundleWithOptions(opts, stderr)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web serve: %v\n", err)
		return 1
	}

	serveOpts := ServeOptions{
		AgentEnabled: *agentEnabled,
		AgentSocket:  *agentSocket,
	}
	if err := serveBundleWithOptions(ctx, *addr, files, mode, serveOpts, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web serve: %v\n", err)
		return 1
	}
	return 0
}

func serveBundle(ctx context.Context, addr string, files BundleFiles, stdout io.Writer) error {
	return serveBundleWithMode(ctx, addr, files, ModeDev, stdout)
}

func serveBundleWithMode(ctx context.Context, addr string, files BundleFiles, mode BundleMode, stdout io.Writer) error {
	return serveBundleWithOptions(ctx, addr, files, mode, ServeOptions{}, stdout)
}

func serveBundleWithOptions(ctx context.Context, addr string, files BundleFiles, mode BundleMode, opts ServeOptions, stdout io.Writer) error {
	if mode == ModeProd && (opts.AgentEnabled || opts.AgentSocket != "") {
		return errors.New("ambi-web: -agent and -agent-socket are forbidden in prod mode")
	}
	if opts.AgentSocket != "" && !opts.AgentEnabled {
		return errors.New("ambi-web: -agent-socket requires -agent")
	}

	var relay *agentRelay
	var sockCleanup func()
	var agentSocketPath string
	if opts.AgentEnabled {
		var err error
		relay, err = newAgentRelay()
		if err != nil {
			return err
		}
		defer relay.Close()
		if opts.AgentSocket != "" {
			var agentLn net.Listener
			agentLn, sockCleanup, err = listenAgentSocket(opts.AgentSocket)
			if err != nil {
				return err
			}
			defer sockCleanup()
			agentSocketPath = agentLn.Addr().String()
			relay.ServeSocket(ctx, agentLn)
		}
	}

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	srv := &http.Server{
		Handler:           newHandlerWithRelay(files, mode, relay),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	url := fmt.Sprintf("http://%s/", ln.Addr().String())
	if _, err := fmt.Fprintf(stdout, "AMBI_WEB_URL=%s\n", url); err != nil {
		_ = srv.Close()
		return err
	}
	if agentSocketPath != "" {
		if _, err := io.WriteString(stdout, formatAgentSocketReadyLine(agentSocketPath)); err != nil {
			_ = srv.Close()
			return err
		}
	}

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		if relay != nil {
			relay.Close()
		}
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	}
}

func prepareBundle(pkg, title, wasmPath string) (BundleFiles, error) {
	return prepareBundleWithOptions(BuildOptions{
		Pkg:      pkg,
		Title:    title,
		WasmPath: wasmPath,
		Mode:     ModeDev,
		WasmOpt:  "off",
		Compress: "off",
		Brotli:   "off",
	}, io.Discard)
}

func prepareBundleWithOptions(opts BuildOptions, stderr io.Writer) (BundleFiles, error) {
	if stderr == nil {
		stderr = io.Discard
	}
	goroot, err := resolveGoroot()
	if err != nil {
		return BundleFiles{}, err
	}
	wasmExecPath, err := LocateWasmExec(goroot)
	if err != nil {
		return BundleFiles{}, err
	}
	wasmExecBytes, err := os.ReadFile(wasmExecPath)
	if err != nil {
		return BundleFiles{}, fmt.Errorf("read wasm_exec.js: %w", err)
	}

	var appWasm []byte
	if opts.WasmPath != "" {
		appWasm, err = os.ReadFile(opts.WasmPath)
		if err != nil {
			return BundleFiles{}, fmt.Errorf("read precompiled wasm: %w", err)
		}
	} else {
		appWasm, err = compileWasmWithOptions(opts)
		if err != nil {
			return BundleFiles{}, err
		}
	}

	appWasm, err = maybeRunWasmOpt(appWasm, opts.WasmOpt, stderr)
	if err != nil {
		return BundleFiles{}, err
	}

	files := AssembleBundleWithMode(opts.Title, opts.Mode, wasmExecBytes, appWasm)
	if err := compressBundle(&files, opts.Compress, opts.Brotli, stderr); err != nil {
		return BundleFiles{}, err
	}
	if opts.Mode == ModeProd {
		manifest, err := buildManifest(files, opts.Mode)
		if err != nil {
			return BundleFiles{}, err
		}
		files.Manifest = manifest
	}
	return files, nil
}

func resolveToolPath(policy, defaultName string, stderr io.Writer) (string, bool, error) {
	switch policy {
	case "", "off":
		return "", false, nil
	case "auto":
		if path, err := exec.LookPath(defaultName); err == nil {
			return path, true, nil
		}
		_, _ = fmt.Fprintf(stderr, "ambi-web: warning: %s not found; skipping\n", defaultName)
		return "", false, nil
	default:
		path, err := exec.LookPath(policy)
		if err != nil {
			return "", false, fmt.Errorf("%s executable %q not found: %w", defaultName, policy, err)
		}
		return path, true, nil
	}
}

func maybeRunWasmOpt(wasmBytes []byte, policy string, stderr io.Writer) ([]byte, error) {
	exe, ok, err := resolveToolPath(policy, "wasm-opt", stderr)
	if err != nil || !ok {
		return wasmBytes, err
	}
	tmpDir, err := os.MkdirTemp("", "ambi-web-opt-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	inPath := filepath.Join(tmpDir, "in.wasm")
	outPath := filepath.Join(tmpDir, "out.wasm")
	if err := os.WriteFile(inPath, wasmBytes, 0o600); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), externalToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe,
		"-Oz",
		"--enable-bulk-memory",
		"--enable-mutable-globals",
		"--enable-nontrapping-float-to-int",
		"--enable-sign-ext",
		"-o", outPath,
		inPath,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("wasm-opt failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	optBytes, err := os.ReadFile(outPath)
	if err != nil {
		return nil, fmt.Errorf("read wasm-opt output: %w", err)
	}
	if len(optBytes) == 0 {
		return nil, errors.New("wasm-opt produced empty output")
	}
	return optBytes, nil
}

func compressBundle(files *BundleFiles, compressPolicy, brotliPolicy string, stderr io.Writer) error {
	if compressPolicy == "" || compressPolicy == "off" {
		return nil
	}
	files.Gzip = make(map[string][]byte, len(bundleAssetDefs))
	for _, def := range bundleAssetDefs {
		gz, err := gzipBytes(def.get(files))
		if err != nil {
			return fmt.Errorf("gzip %s: %w", def.name, err)
		}
		files.Gzip[def.name] = gz
	}
	if compressPolicy == "gzip" {
		return nil
	}

	brotliExe, ok, err := resolveToolPath(brotliPolicy, "brotli", stderr)
	if err != nil || !ok {
		return err
	}
	files.Brotli = make(map[string][]byte, len(bundleAssetDefs))
	for _, def := range bundleAssetDefs {
		br, err := runBrotli(brotliExe, def.get(files))
		if err != nil {
			return fmt.Errorf("brotli %s: %w", def.name, err)
		}
		files.Brotli[def.name] = br
	}
	return nil
}

func runBrotli(exe string, raw []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), externalToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-q", "11", "-c")
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() == 0 {
		return nil, errors.New("brotli produced empty output")
	}
	return stdout.Bytes(), nil
}

func resolveGoroot() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "env", "GOROOT").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOROOT: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func wasmBuildArgs(opts BuildOptions, outPath string) []string {
	args := []string{"build"}
	if !opts.Debug {
		args = append(args, "-trimpath", "-ldflags=-s -w")
	}
	if opts.Tags != "" {
		args = append(args, "-tags", opts.Tags)
	}
	return append(args, "-o", outPath, opts.Pkg)
}

func compileWasmWithOptions(opts BuildOptions) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "ambi-web-build-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outPath := filepath.Join(tmpDir, "app.wasm")
	args := wasmBuildArgs(opts, outPath)

	ctx, cancel := context.WithTimeout(context.Background(), externalToolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go build %s (js/wasm): %w: %s", opts.Pkg, err, strings.TrimSpace(string(out)))
	}
	return os.ReadFile(outPath)
}
