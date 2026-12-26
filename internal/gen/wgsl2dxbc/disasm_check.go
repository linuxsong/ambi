package main

import (
	"fmt"
	"slices"
	"strings"
)

// parseDisassemblyRegisters extracts declared constant buffer (bN), texture
// resource (tN), and sampler (sN) registers from D3DDisassemble SM 5.0 text.
func parseDisassemblyRegisters(asm string) ([]string, error) {
	seen := make(map[string]bool)
	var regs []string
	add := func(prefix, token string) error {
		if !strings.HasPrefix(token, prefix) || len(token) <= len(prefix) {
			return fmt.Errorf("unexpected register token %q (want prefix %q)", token, prefix)
		}
		numPart := token[len(prefix):]
		for i := range len(numPart) {
			if numPart[i] < '0' || numPart[i] > '9' {
				return fmt.Errorf("non-numeric register suffix in %q", token)
			}
		}
		reg := prefix + numPart
		if !seen[reg] {
			seen[reg] = true
			regs = append(regs, reg)
		}
		return nil
	}

	for line := range strings.SplitSeq(asm, "\n") {
		line = strings.TrimSpace(line)
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(fields[0], "dcl_constantbuffer"):
			if len(fields) < 2 {
				return nil, fmt.Errorf("malformed dcl_constantbuffer line: %q", line)
			}
			cbTok := strings.ToLower(fields[1])
			if br := strings.IndexByte(cbTok, '['); br >= 0 {
				cbTok = cbTok[:br]
			}
			cbTok = strings.TrimSuffix(cbTok, ",")
			if err := add("cb", cbTok); err != nil {
				return nil, err
			}
		case strings.HasPrefix(fields[0], "dcl_resource_texture") ||
			strings.HasPrefix(fields[0], "dcl_resource_buffer"):
			// Format: dcl_resource_texture2d (float,float,float,float) t0
			last := strings.ToLower(strings.TrimSuffix(fields[len(fields)-1], ","))
			if err := add("t", last); err != nil {
				return nil, err
			}
		case strings.HasPrefix(fields[0], "dcl_sampler"):
			if len(fields) < 2 {
				return nil, fmt.Errorf("malformed dcl_sampler line: %q", line)
			}
			tok := strings.ToLower(strings.TrimSuffix(fields[1], ","))
			if err := add("s", tok); err != nil {
				return nil, err
			}
		case strings.HasPrefix(fields[0], "dcl_uav_"),
			strings.HasPrefix(fields[0], "dcl_tgsm_"),
			strings.HasPrefix(fields[0], "dcl_resource_raw"),
			strings.HasPrefix(fields[0], "dcl_resource_structured"):
			return nil, fmt.Errorf("disassembly contains forbidden declaration: %q", line)
		}
	}

	out := make([]string, len(regs))
	for i, r := range regs {
		if after, ok := strings.CutPrefix(r, "cb"); ok {
			out[i] = "b" + after
		} else {
			out[i] = r
		}
	}
	slices.Sort(out)
	return out, nil
}
