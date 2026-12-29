package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func spirvCrossReflectArgs() []string {
	return []string{"-", "--reflect"}
}

func spirvCrossHLSLArgs() []string {
	return []string{"-", "--hlsl", "--shader-model", "50"}
}

type reflectEntryPoint struct {
	Name string `json:"name"`
	Mode string `json:"mode"`
}

type reflectStageVar struct {
	Type     string  `json:"type"`
	Name     string  `json:"name"`
	Location *uint32 `json:"location"`
}

type reflectResource struct {
	Type               string   `json:"type"`
	Name               string   `json:"name"`
	BlockSize          *uint32  `json:"block_size"`
	Set                *uint32  `json:"set"`
	Binding            *uint32  `json:"binding"`
	Array              []uint32 `json:"array"`
	ArraySizeIsLiteral []bool   `json:"array_size_is_literal"`
}

type spirvCrossReflectJSON struct {
	Types               json.RawMessage     `json:"types"`
	EntryPoints         []reflectEntryPoint `json:"entryPoints"`
	Inputs              []reflectStageVar   `json:"inputs"`
	Outputs             []reflectStageVar   `json:"outputs"`
	UBOs                []reflectResource   `json:"ubos"`
	SSBOs               []json.RawMessage   `json:"ssbos"`
	SubpassInputs       []json.RawMessage   `json:"subpass_inputs"`
	StorageImages       []json.RawMessage   `json:"storage_images"`
	Textures            []json.RawMessage   `json:"textures"`
	Images              []json.RawMessage   `json:"images"`
	SeparateImages      []reflectResource   `json:"separate_images"`
	SeparateSamplers    []reflectResource   `json:"separate_samplers"`
	AtomicCounters      []json.RawMessage   `json:"atomic_counters"`
	Counters            []json.RawMessage   `json:"counters"`
	AccelerationStruct  []json.RawMessage   `json:"acceleration_structures"`
	PushConstantBuffers []json.RawMessage   `json:"push_constant_buffers"`
	PushConstants       []json.RawMessage   `json:"push_constants"`
	Tensors             []json.RawMessage   `json:"tensors"`
}

func decodeReflectJSONStrict(key string, data []byte) (spirvCrossReflectJSON, error) {
	var doc spirvCrossReflectJSON
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return spirvCrossReflectJSON{}, fmt.Errorf("%s: decode spirv-cross --reflect JSON: %w", key, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return spirvCrossReflectJSON{}, fmt.Errorf("%s: trailing token after spirv-cross --reflect JSON", key)
	}
	return doc, nil
}

// validateLayer1Reflection checks the raw JSON emitted by `spirv-cross - --reflect`
// against the exact module contract and extracts the canonical unique reflectName
// for every binding so Layer 2 (DXBC RDEF) can match without guessing anonymous names.
func validateLayer1Reflection(contract moduleContract, reflectData []byte) ([]reflectedBinding, error) {
	doc, err := decodeReflectJSONStrict(contract.canonicalKey(), reflectData)
	if err != nil {
		return nil, err
	}
	if err := checkReflectEntryAndInputs(contract, &doc); err != nil {
		return nil, err
	}
	if err := checkReflectUnexpectedResources(contract.canonicalKey(), &doc); err != nil {
		return nil, err
	}
	return matchReflectedBindings(contract, &doc)
}

func checkReflectEntryAndInputs(contract moduleContract, doc *spirvCrossReflectJSON) error {
	key := contract.canonicalKey()
	if len(doc.EntryPoints) != 1 {
		return fmt.Errorf("%s: expected 1 entry point, got %d", key, len(doc.EntryPoints))
	}
	wantMode := "vert"
	if contract.Stage == stageFragment {
		wantMode = "frag"
	}
	ep := doc.EntryPoints[0]
	if ep.Name != contract.Entry || ep.Mode != wantMode {
		return fmt.Errorf("%s: unexpected entry point (%q, mode=%q), want (%q, mode=%q)",
			key, ep.Name, ep.Mode, contract.Entry, wantMode)
	}
	if contract.Stage == stageFragment {
		if len(doc.Outputs) != 1 || doc.Outputs[0].Location == nil || *doc.Outputs[0].Location != 0 || doc.Outputs[0].Type != "vec4" {
			return fmt.Errorf("%s: reflect outputs=%+v, want single (loc=0, type=\"vec4\")", key, doc.Outputs)
		}
		return nil
	}
	if len(doc.Inputs) != contract.AttrCount {
		return fmt.Errorf("%s: reflect inputs len=%d, want %d", key, len(doc.Inputs), contract.AttrCount)
	}
	for i, in := range doc.Inputs {
		if in.Location == nil {
			return fmt.Errorf("%s: reflect input[%d] missing location", key, i)
		}
	}
	sorted := slices.Clone(doc.Inputs)
	slices.SortFunc(sorted, func(a, b reflectStageVar) int {
		return cmp.Compare(*a.Location, *b.Location)
	})
	for i, in := range sorted {
		if int(*in.Location) != i || in.Type != "vec4" {
			return fmt.Errorf("%s: reflect input[%d] = (loc=%d, type=%q), want (loc=%d, type=\"vec4\")",
				key, i, *in.Location, in.Type, i)
		}
	}
	return nil
}

func checkReflectUnexpectedResources(key string, doc *spirvCrossReflectJSON) error {
	checks := []struct {
		name  string
		count int
	}{
		{"ssbos", len(doc.SSBOs)},
		{"subpass_inputs", len(doc.SubpassInputs)},
		{"storage_images", len(doc.StorageImages)},
		{"textures", len(doc.Textures)},
		{"images", len(doc.Images)},
		{"atomic_counters", len(doc.AtomicCounters)},
		{"counters", len(doc.Counters)},
		{"acceleration_structures", len(doc.AccelerationStruct)},
		{"push_constant_buffers", len(doc.PushConstantBuffers)},
		{"push_constants", len(doc.PushConstants)},
		{"tensors", len(doc.Tensors)},
	}
	for _, chk := range checks {
		if chk.count != 0 {
			return fmt.Errorf("%s: unexpected %s count=%d (must be 0)", key, chk.name, chk.count)
		}
	}
	return nil
}

func matchReflectedBindings(contract moduleContract, doc *spirvCrossReflectJSON) ([]reflectedBinding, error) {
	key := contract.canonicalKey()
	type bindKey struct {
		set     uint32
		binding uint32
	}
	got := make(map[bindKey]reflectedBinding, len(doc.UBOs)+len(doc.SeparateImages)+len(doc.SeparateSamplers))
	seenNames := make(map[string]bool)

	add := func(kind resourceKind, res reflectResource) error {
		if res.Set == nil || res.Binding == nil {
			return fmt.Errorf("%s: %s missing set/binding field", key, kind)
		}
		set, binding := *res.Set, *res.Binding
		if kind == resKindCBuffer && res.BlockSize == nil {
			return fmt.Errorf("%s: cbuffer (%d,%d) missing block_size field", key, set, binding)
		}
		if len(res.Array) != 0 || len(res.ArraySizeIsLiteral) != 0 {
			return fmt.Errorf("%s: %s (%d,%d) must not be a resource array (array=%v literal=%v)",
				key, kind, set, binding, res.Array, res.ArraySizeIsLiteral)
		}
		if res.Name == "" {
			return fmt.Errorf("%s: %s (%d,%d) has empty reflect name", key, kind, set, binding)
		}
		if seenNames[res.Name] {
			return fmt.Errorf("%s: duplicate reflect name %q", key, res.Name)
		}
		seenNames[res.Name] = true
		bk := bindKey{set: set, binding: binding}
		if _, dup := got[bk]; dup {
			return fmt.Errorf("%s: duplicate resource at (set=%d, binding=%d)", key, set, binding)
		}
		var minCB uint32
		if res.BlockSize != nil {
			minCB = *res.BlockSize
		}
		got[bk] = reflectedBinding{
			Set:         set,
			Binding:     binding,
			Kind:        kind,
			ReflectName: res.Name,
			MinCBBytes:  minCB,
		}
		return nil
	}

	for _, r := range doc.UBOs {
		if err := add(resKindCBuffer, r); err != nil {
			return nil, err
		}
	}
	for _, r := range doc.SeparateImages {
		if r.Type != "texture2D" {
			return nil, fmt.Errorf("%s: separate_image type=%q, want texture2D", key, r.Type)
		}
		if err := add(resKindTexture, r); err != nil {
			return nil, err
		}
	}
	for _, r := range doc.SeparateSamplers {
		if r.Type != "sampler" {
			return nil, fmt.Errorf("%s: separate_sampler type=%q, want sampler", key, r.Type)
		}
		if err := add(resKindSampler, r); err != nil {
			return nil, err
		}
	}

	if len(got) != len(contract.Resources) {
		return nil, fmt.Errorf("%s: reflected resource count=%d, want %d", key, len(got), len(contract.Resources))
	}

	out := make([]reflectedBinding, 0, len(contract.Resources))
	for _, exp := range contract.Resources {
		bk := bindKey{set: exp.Set, binding: exp.Binding}
		actual, ok := got[bk]
		if !ok {
			return nil, fmt.Errorf("%s: missing expected resource %s at (set=%d, binding=%d)", key, exp.Role, exp.Set, exp.Binding)
		}
		if actual.Kind != exp.Kind {
			return nil, fmt.Errorf("%s: resource %s (%d,%d) kind=%q, want %q", key, exp.Role, exp.Set, exp.Binding, actual.Kind, exp.Kind)
		}
		if exp.Kind == resKindCBuffer && actual.MinCBBytes < exp.MinCBBytes {
			return nil, fmt.Errorf("%s: cbuffer %s block_size=%d < min %d", key, exp.Role, actual.MinCBBytes, exp.MinCBBytes)
		}
		actual.Role = exp.Role
		actual.Register = exp.Register
		actual.BindPoint = exp.BindPoint
		actual.MinCBBytes = exp.MinCBBytes
		out = append(out, actual)
	}
	slices.SortFunc(out, func(a, b reflectedBinding) int {
		return cmp.Compare(a.Register, b.Register)
	})
	return out, nil
}

func findSpirvCross() (string, error) {
	if runtime.GOOS == "js" {
		return "", errors.New("spirv-cross unavailable on js/wasm")
	}
	if envBin := os.Getenv("AMBI_SPIRV_CROSS_BIN"); envBin != "" {
		info, err := os.Stat(envBin) //nolint:gosec // G703: explicit operator-supplied tool path
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("AMBI_SPIRV_CROSS_BIN %q is not a valid file", envBin)
		}
		return envBin, nil
	}
	if found, err := exec.LookPath("spirv-cross"); err == nil {
		return found, nil
	}
	for _, cand := range []string{"/opt/homebrew/bin/spirv-cross", "/usr/local/bin/spirv-cross", "/usr/bin/spirv-cross"} {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", errors.New("spirv-cross not found (install spirv-cross or set AMBI_SPIRV_CROSS_BIN)")
}

func spirvCrossRevisionAndSHA256(ctx context.Context, bin string) (rev, sum string, err error) {
	if runtime.GOOS == "js" {
		return "", "", errors.New("spirv-cross unavailable on js/wasm")
	}
	cmd := exec.CommandContext(ctx, bin, "--revision")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("spirv-cross --revision failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	rev = strings.TrimSpace(stdout.String())
	if rev == "" {
		rev = strings.TrimSpace(stderr.String())
	}
	if rev == "" {
		return "", "", errors.New("spirv-cross --revision returned empty output")
	}
	absBin, err := filepath.Abs(bin)
	if err != nil {
		return "", "", err
	}
	raw, err := fs.ReadFile(os.DirFS(filepath.Dir(absBin)), filepath.Base(absBin))
	if err != nil {
		return "", "", fmt.Errorf("read spirv-cross binary %s: %w", absBin, err)
	}
	return rev, sha256Hex(raw), nil
}

func runSpirvCross(ctx context.Context, bin string, rawSPV []byte, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = bytes.NewReader(rawSPV)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("spirv-cross %v failed: %w: %s", args, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func wordsToLittleEndianBytes(words []uint32) []byte {
	raw := make([]byte, len(words)*4)
	for i, w := range words {
		binary.LittleEndian.PutUint32(raw[i*4:], w)
	}
	return raw
}
