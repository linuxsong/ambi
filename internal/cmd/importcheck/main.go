package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, ".", defaultLoadMatrix, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, dir string, load matrixLoader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	results, err := load(ctx, dir, buildLoadSpecs())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "importcheck: %v\n", err)
		return 1
	}
	violations := checkMatrix(results)
	if len(violations) == 0 {
		return 0
	}
	writeViolations(stdout, violations)
	return 1
}

func writeViolations(w io.Writer, violations []violation) {
	var lastHeader string
	for _, v := range violations {
		header := fmt.Sprintf("[%s %s] import rule violated (%s):", v.target, v.tags, v.rule)
		if header != lastHeader {
			_, _ = fmt.Fprintln(w, header)
			lastHeader = header
		}
		if v.detail == "" {
			_, _ = fmt.Fprintf(w, "  %s\n", v.pkg)
			continue
		}
		_, _ = fmt.Fprintf(w, "  %s -> %s\n", v.pkg, v.detail)
	}
}
