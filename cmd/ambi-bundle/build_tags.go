package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// quotedSplit mirrors cmd/internal/quoted.Split from the Go toolchain.
func quotedSplit(s string) ([]string, error) {
	var fields []string
	for len(s) > 0 {
		for len(s) > 0 && isSpaceByte(s[0]) {
			s = s[1:]
		}
		if len(s) == 0 {
			break
		}
		if s[0] == '"' || s[0] == '\'' {
			quote := s[0]
			s = s[1:]
			i := strings.IndexByte(s, quote)
			if i < 0 {
				return nil, fmt.Errorf("unterminated %c string", quote)
			}
			fields = append(fields, s[:i])
			s = s[i+1:]
			continue
		}
		i := 0
		for i < len(s) && !isSpaceByte(s[i]) {
			i++
		}
		fields = append(fields, s[:i])
		s = s[i:]
	}
	return fields, nil
}

// parseTagsFlagValue mirrors cmd/go/internal/work.tagsFlag.Set.
func parseTagsFlagValue(s string) ([]string, error) {
	if strings.ContainsAny(s, " '") {
		return quotedSplit(s)
	}
	var tags []string
	for tag := range strings.SplitSeq(s, ",") {
		if tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags, nil
}

func isValidGOFLAGSToken(token string) bool {
	if !strings.HasPrefix(token, "-") {
		return false
	}
	trimmed := strings.TrimPrefix(strings.TrimPrefix(token, "-"), "-")
	return trimmed != "" && !strings.HasPrefix(trimmed, "-") && !strings.HasPrefix(trimmed, "=")
}

// parseGOFLAGSTags extracts the effective -tags values from GOFLAGS using Go's
// flag-splitting and last-wins rules, failing closed on malformed entries.
func parseGOFLAGSTags(goflags string) ([]string, error) {
	tokens, err := quotedSplit(goflags)
	if err != nil {
		return nil, fmt.Errorf("parse GOFLAGS: %w", err)
	}
	var tags []string
	for _, token := range tokens {
		if !isValidGOFLAGSToken(token) {
			return nil, fmt.Errorf("parse GOFLAGS: invalid flag token %q", token)
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(token, "-"), "-")
		name, value, hasValue := strings.Cut(trimmed, "=")
		if name != "tags" {
			continue
		}
		if !hasValue {
			return nil, fmt.Errorf("parse GOFLAGS: flag %q needs an argument (use -tags=...)", token)
		}
		parsed, err := parseTagsFlagValue(value)
		if err != nil {
			return nil, fmt.Errorf("parse GOFLAGS %q: %w", token, err)
		}
		tags = parsed
	}
	return tags, nil
}

// mergeGOFLAGSTags combines caller GOFLAGS -tags values with bundle-injected
// tags, skipping empty entries and deduplicating while preserving order.
func mergeGOFLAGSTags(goflags string, injected []string) ([]string, error) {
	callerTags, err := parseGOFLAGSTags(goflags)
	if err != nil {
		return nil, err
	}
	merged := make([]string, 0, len(callerTags)+len(injected))
	seen := make(map[string]struct{}, len(callerTags)+len(injected))
	appendUnique := func(tags []string) {
		for _, tag := range tags {
			if tag == "" {
				continue
			}
			if _, ok := seen[tag]; ok {
				continue
			}
			seen[tag] = struct{}{}
			merged = append(merged, tag)
		}
	}
	appendUnique(callerTags)
	appendUnique(injected)
	return merged, nil
}

// formatBuildTags encodes tags for Go's -tags flag so cmd/go's tagsFlag.Set
// round-trips the exact tag list without splitting embedded commas.
func formatBuildTags(tags []string) (string, error) {
	if len(tags) == 0 {
		return "", nil
	}
	useQuoted := slices.ContainsFunc(tags, func(tag string) bool {
		return strings.ContainsAny(tag, ", \t\n\r'\"")
	})
	if !useQuoted {
		return strings.Join(tags, ","), nil
	}
	joined, err := quotedJoin(tags)
	if err != nil {
		return "", err
	}
	if !strings.ContainsAny(joined, " '") {
		joined += " "
	}
	return joined, nil
}

func quotedJoin(args []string) (string, error) {
	var buf strings.Builder
	for i, arg := range args {
		if i > 0 {
			buf.WriteByte(' ')
		}
		encoded, err := quoteSplitField(arg)
		if err != nil {
			return "", err
		}
		buf.WriteString(encoded)
	}
	return buf.String(), nil
}

func quoteSplitField(arg string) (string, error) {
	needsQuote := strings.ContainsAny(arg, " \t\n\r") || strings.HasPrefix(arg, "'") || strings.HasPrefix(arg, `"`)
	if !needsQuote {
		return arg, nil
	}
	hasSingle := strings.ContainsRune(arg, '\'')
	hasDouble := strings.ContainsRune(arg, '"')
	if hasSingle && hasDouble {
		return "", fmt.Errorf("build tag %q contains both single and double quotes and cannot be encoded for -tags", arg)
	}
	if !hasSingle {
		return "'" + arg + "'", nil
	}
	return `"` + arg + `"`, nil
}

func lookupEnvLast(env []string, key string) (string, bool) {
	return lookupEnvLastCase(env, key, runtime.GOOS == "windows")
}

func lookupEnvLastCase(env []string, key string, caseInsensitive bool) (string, bool) {
	for _, entry := range slices.Backward(env) {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if k == key || (caseInsensitive && strings.EqualFold(k, key)) {
			return v, true
		}
	}
	return "", false
}

// resolveGOFLAGS returns the effective GOFLAGS value from env, falling back to
// "go env GOFLAGS" when unset or empty in env (matching cmd/go's cfg.Getenv).
func resolveGOFLAGS(env []string) (string, error) {
	if v, ok := lookupEnvLast(env, "GOFLAGS"); ok && v != "" {
		return v, nil
	}
	cmd := exec.CommandContext(context.Background(), "go", "env", "GOFLAGS")
	cmd.Env = env
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env GOFLAGS: %w", err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// resolveBuildTagsArg resolves the single -tags flag argument passed to go
// build and go list when ambi-bundle injects build tags.
func resolveBuildTagsArg(env, injected []string) (string, error) {
	if len(injected) == 0 {
		return "", nil
	}
	goflags, err := resolveGOFLAGS(env)
	if err != nil {
		return "", err
	}
	merged, err := mergeGOFLAGSTags(goflags, injected)
	if err != nil {
		return "", err
	}
	return formatBuildTags(merged)
}

func appendBuildTagsArg(args []string, tagsFlag string) []string {
	if tagsFlag == "" {
		return args
	}
	return append(args, "-tags", tagsFlag)
}
