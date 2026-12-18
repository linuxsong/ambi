package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("structcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseRef := fs.String("base", "origin/main", "git ref for merge-base comparison")
	baseRev := fs.String("base-rev", "", "explicit git base commit revision")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	seenBase := false
	seenRev := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "base":
			seenBase = true
		case "base-rev":
			seenRev = true
		}
	})
	if seenBase && seenRev {
		_, _ = fmt.Fprintln(stderr, "structcheck: --base and --base-rev are mutually exclusive")
		return 2
	}
	if seenBase && *baseRef == "" {
		_, _ = fmt.Fprintln(stderr, "structcheck: --base must not be empty")
		return 2
	}
	if seenRev && *baseRev == "" {
		_, _ = fmt.Fprintln(stderr, "structcheck: --base-rev must not be empty")
		return 2
	}

	cwd, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "structcheck: getwd: %v\n", err)
		return 1
	}
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = resolved
	}
	repoRoot, err := resolveRepoRoot(ctx, cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "structcheck: %v\n", err)
		return 1
	}
	baseSHA, err := resolveBaseCommit(ctx, repoRoot, *baseRef, *baseRev)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "structcheck: resolve base: %v\n", err)
		return 1
	}
	filter, err := buildTargetFilter(ctx, repoRoot, cwd, fs.Args())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "structcheck: %v\n", err)
		return 1
	}
	candidates, err := listModifiedGoFiles(ctx, repoRoot, baseSHA, filter)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "structcheck: list modified files: %v\n", err)
		return 1
	}
	rep, err := analyzeCandidates(ctx, repoRoot, baseSHA, candidates)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "structcheck: %v\n", err)
		return 1
	}
	writeReport(stdout, rep)
	if rep.failures > 0 {
		return 1
	}
	return 0
}
