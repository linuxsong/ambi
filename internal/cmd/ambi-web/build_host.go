//go:build !js

package main

import (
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
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: unexpected arguments: %v\n", fs.Args())
		return 2
	}

	files, err := prepareBundle(*pkg, *title, *wasmPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: %v\n", err)
		return 1
	}
	if err := WriteBundle(*out, files); err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web build: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "built web bundle at %s\n", *out)
	return 0
}

func runServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ambi-web serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:0", "listen address")
	dir := fs.String("dir", "", "existing bundle directory to serve")
	pkg := fs.String("pkg", "", "Go package to compile and serve directly")
	title := fs.String("title", "ambi", "HTML document title when building from -pkg")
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

	var files BundleFiles
	var err error
	if *dir != "" {
		files, err = LoadBundle(*dir)
	} else {
		files, err = prepareBundle(*pkg, *title, "")
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web serve: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serveBundle(ctx, *addr, files, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "ambi-web serve: %v\n", err)
		return 1
	}
	return 0
}

func serveBundle(ctx context.Context, addr string, files BundleFiles, stdout io.Writer) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	srv := &http.Server{
		Handler:           NewHandler(files),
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

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	}
}

func prepareBundle(pkg, title, wasmPath string) (BundleFiles, error) {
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
	if wasmPath != "" {
		appWasm, err = os.ReadFile(wasmPath)
		if err != nil {
			return BundleFiles{}, fmt.Errorf("read precompiled wasm: %w", err)
		}
	} else {
		appWasm, err = compileWasm(pkg)
		if err != nil {
			return BundleFiles{}, err
		}
	}
	return AssembleBundle(title, wasmExecBytes, appWasm), nil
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

func compileWasm(pkg string) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "ambi-web-build-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	outPath := filepath.Join(tmpDir, "app.wasm")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", outPath, pkg)
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("go build %s (js/wasm): %w: %s", pkg, err, strings.TrimSpace(string(out)))
	}
	return os.ReadFile(outPath)
}
