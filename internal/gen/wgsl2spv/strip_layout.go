package main

import (
	"fmt"
	"slices"
)

// SPIR-V opcodes, decorations, and storage classes used by the fail-closed
// explicit-layout decoration normalizer (D4582). Remove this file once
// upstream gfx-rs/wgpu#11173 ships in a locked naga release.
const (
	spvOpUndef              uint32 = 1
	spvOpTypeArray          uint32 = 28
	spvOpTypeRuntimeArray   uint32 = 29
	spvOpTypeStruct         uint32 = 30
	spvOpTypePointer        uint32 = 32
	spvOpTypeFunction       uint32 = 33
	spvOpConstantNull       uint32 = 46
	spvOpFunctionParameter  uint32 = 55
	spvOpVariable           uint32 = 59
	spvOpAccessChain        uint32 = 65
	spvOpInBoundsAccess     uint32 = 66
	spvOpPtrAccessChain     uint32 = 67
	spvOpDecorate           uint32 = 71
	spvOpMemberDecorate     uint32 = 72
	spvOpDecorationGroup    uint32 = 73
	spvOpGroupDecorate      uint32 = 74
	spvOpGroupMemberDeco    uint32 = 75
	spvOpDecorateId         uint32 = 332

	spvDecoBlock        uint32 = 2
	spvDecoBufferBlock  uint32 = 3
	spvDecoRowMajor     uint32 = 4
	spvDecoColMajor     uint32 = 5
	spvDecoArrayStride  uint32 = 6
	spvDecoMatrixStride uint32 = 7
	spvDecoOffset       uint32 = 35

	spvSCUniformConstant       uint32 = 0
	spvSCInput                 uint32 = 1
	spvSCUniform               uint32 = 2
	spvSCOutput                uint32 = 3
	spvSCWorkgroup             uint32 = 4
	spvSCPrivate               uint32 = 6
	spvSCFunction              uint32 = 7
	spvSCPushConstant          uint32 = 9
	spvSCStorageBuffer         uint32 = 12
	spvSCPhysicalStorageBuffer uint32 = 5349
)

type spirvPtrType struct {
	storageClass uint32
	pointee      uint32
}

type spirvLayoutGraph struct {
	structMembers map[uint32][]uint32
	arrayElems    map[uint32]uint32
	ptrTypes      map[uint32]spirvPtrType
	blockTypes    map[uint32]bool
	explicitRoots map[uint32]bool
	implicitRoots map[uint32]bool
}

func newSPIRVLayoutGraph() *spirvLayoutGraph {
	return &spirvLayoutGraph{
		structMembers: make(map[uint32][]uint32),
		arrayElems:    make(map[uint32]uint32),
		ptrTypes:      make(map[uint32]spirvPtrType),
		blockTypes:    make(map[uint32]bool),
		explicitRoots: make(map[uint32]bool),
		implicitRoots: make(map[uint32]bool),
	}
}

func (g *spirvLayoutGraph) isAggregate(id uint32) bool {
	if _, ok := g.structMembers[id]; ok {
		return true
	}
	_, ok := g.arrayElems[id]
	return ok
}

// stripNonExplicitLayoutDecorations removes illegal explicit-layout decorations
// emitted unconditionally by naga 29.0.3 (writer.rs:2108,2151,3456-3470) from
// aggregate types not reachable from explicit-layout storage classes or Block /
// BufferBlock roots. It fails closed on shared explicit/implicit aggregate IDs,
// Block-decorated implicit types, indirect decoration groups, or unknown
// storage classes (D4582).
func stripNonExplicitLayoutDecorations(stage, entry string, words []uint32) ([]uint32, error) {
	label := stage + ":" + entry
	if err := validateSPIRVHeader(label, words); err != nil {
		return nil, err
	}
	g, err := scanSPIRVLayoutGraph(label, words)
	if err != nil {
		return nil, err
	}

	explicitTypes := expandAggregateClosure(g.explicitRoots, g)
	implicitTypes := expandAggregateClosure(g.implicitRoots, g)

	if err := checkLayoutGraphConflicts(label, g, explicitTypes, implicitTypes); err != nil {
		return nil, err
	}

	out := make([]uint32, 0, len(words))
	out = append(out, words[:5]...)
	for i := 5; i < len(words); {
		wc := int(words[i] >> 16)
		ins := words[i : i+wc]
		if !shouldStripLayoutDecoration(ins, explicitTypes) {
			out = append(out, ins...)
		}
		i += wc
	}
	return out, nil
}

func validateSPIRVHeader(label string, words []uint32) error {
	if len(words) < 5 {
		return fmt.Errorf("%s: SPIR-V stream too short (%d words)", label, len(words))
	}
	if words[0] != spvMagicNumber {
		return fmt.Errorf("%s: invalid SPIR-V magic %#08x, want %#08x", label, words[0], spvMagicNumber)
	}
	if words[1] != spvVersion15 {
		return fmt.Errorf("%s: invalid SPIR-V version %#08x, want %#08x", label, words[1], spvVersion15)
	}
	if words[3] == 0 {
		return fmt.Errorf("%s: SPIR-V bound must be non-zero", label)
	}
	if words[4] != 0 {
		return fmt.Errorf("%s: SPIR-V reserved word must be 0, got %#08x", label, words[4])
	}
	return nil
}

func scanSPIRVLayoutGraph(label string, words []uint32) (*spirvLayoutGraph, error) {
	g := newSPIRVLayoutGraph()
	type funcTypeRef struct {
		ids []uint32
	}
	var funcRefs []funcTypeRef
	var typeUseIDs []uint32
	type varRef struct {
		resultType   uint32
		storageClass uint32
	}
	var varRefs []varRef

	for i := 5; i < len(words); {
		wc := int(words[i] >> 16)
		op := words[i] & 0xffff
		if wc < 1 || i+wc > len(words) {
			return nil, fmt.Errorf("%s: invalid instruction wordCount=%d at word %d (len=%d)", label, wc, i, len(words))
		}
		ins := words[i : i+wc]
		switch op {
		case spvOpDecorationGroup, spvOpGroupDecorate, spvOpGroupMemberDeco, spvOpDecorateId:
			return nil, fmt.Errorf("%s: unsupported indirect SPIR-V decoration opcode %d at word %d", label, op, i)
		case spvOpDecorate:
			if wc >= 3 && (ins[2] == spvDecoBlock || ins[2] == spvDecoBufferBlock) {
				g.blockTypes[ins[1]] = true
				g.explicitRoots[ins[1]] = true
			}
		case spvOpTypeStruct:
			if wc >= 2 {
				g.structMembers[ins[1]] = slices.Clone(ins[2:])
			}
		case spvOpTypeArray, spvOpTypeRuntimeArray:
			if wc >= 3 {
				g.arrayElems[ins[1]] = ins[2]
			}
		case spvOpTypePointer:
			if wc != 4 {
				return nil, fmt.Errorf("%s: OpTypePointer at word %d must have wordCount=4, got %d", label, i, wc)
			}
			g.ptrTypes[ins[1]] = spirvPtrType{storageClass: ins[2], pointee: ins[3]}
		case spvOpTypeFunction:
			if wc >= 3 {
				funcRefs = append(funcRefs, funcTypeRef{ids: slices.Clone(ins[2:])})
			}
		case spvOpVariable:
			if wc >= 4 {
				varRefs = append(varRefs, varRef{resultType: ins[1], storageClass: ins[3]})
			}
		case spvOpFunctionParameter, spvOpAccessChain, spvOpInBoundsAccess, spvOpPtrAccessChain, spvOpUndef, spvOpConstantNull:
			if wc >= 2 {
				typeUseIDs = append(typeUseIDs, ins[1])
			}
		}
		i += wc
	}

	// Every OpTypePointer determines the storage class of its pointee aggregate.
	// Validating and classifying once here keeps all downstream pointer-use checks
	// single-source (D3613).
	for _, ptr := range g.ptrTypes {
		if err := classifyStorageRoot(label, ptr.storageClass, ptr.pointee, g); err != nil {
			return nil, err
		}
	}
	for _, vr := range varRefs {
		ptr, ok := g.ptrTypes[vr.resultType]
		if !ok {
			return nil, fmt.Errorf("%s: OpVariable result type %d is not a declared OpTypePointer", label, vr.resultType)
		}
		if ptr.storageClass != vr.storageClass {
			return nil, fmt.Errorf("%s: OpVariable storage class %d != pointer storage class %d", label, vr.storageClass, ptr.storageClass)
		}
	}
	// Record any pointer-typed references from function signatures and value/address ops.
	for _, fr := range funcRefs {
		for _, id := range fr.ids {
			if ptr, ok := g.ptrTypes[id]; ok {
				g.recordClassifiedPointee(ptr)
			}
		}
	}
	for _, id := range typeUseIDs {
		if ptr, ok := g.ptrTypes[id]; ok {
			g.recordClassifiedPointee(ptr)
		}
	}
	return g, nil
}

func (g *spirvLayoutGraph) recordClassifiedPointee(ptr spirvPtrType) {
	switch ptr.storageClass {
	case spvSCUniform, spvSCPushConstant, spvSCStorageBuffer, spvSCPhysicalStorageBuffer:
		g.explicitRoots[ptr.pointee] = true
	default:
		g.implicitRoots[ptr.pointee] = true
	}
}

func classifyStorageRoot(label string, storageClass, pointee uint32, g *spirvLayoutGraph) error {
	switch storageClass {
	case spvSCUniform, spvSCPushConstant, spvSCStorageBuffer, spvSCPhysicalStorageBuffer:
		g.explicitRoots[pointee] = true
		return nil
	case spvSCUniformConstant, spvSCInput, spvSCOutput, spvSCWorkgroup, spvSCPrivate, spvSCFunction:
		g.implicitRoots[pointee] = true
		return nil
	default:
		return fmt.Errorf("%s: unsupported SPIR-V storage class %d for layout normalization", label, storageClass)
	}
}

func expandAggregateClosure(roots map[uint32]bool, g *spirvLayoutGraph) map[uint32]bool {
	visited := make(map[uint32]bool)
	stack := make([]uint32, 0, len(roots))
	for id := range roots {
		if g.isAggregate(id) && !visited[id] {
			visited[id] = true
			stack = append(stack, id)
		}
	}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if members, ok := g.structMembers[cur]; ok {
			for _, m := range members {
				if g.isAggregate(m) && !visited[m] {
					visited[m] = true
					stack = append(stack, m)
				}
			}
		}
		if elem, ok := g.arrayElems[cur]; ok {
			if g.isAggregate(elem) && !visited[elem] {
				visited[elem] = true
				stack = append(stack, elem)
			}
		}
	}
	return visited
}

func checkLayoutGraphConflicts(label string, g *spirvLayoutGraph, explicitTypes, implicitTypes map[uint32]bool) error {
	var ids []uint32
	for id := range implicitTypes {
		if g.blockTypes[id] || explicitTypes[id] {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	id := ids[0]
	if g.blockTypes[id] {
		return fmt.Errorf("%s: implicit-layout type %d carries Block/BufferBlock decoration", label, id)
	}
	return fmt.Errorf("%s: aggregate type %d is shared between explicit-layout and implicit-layout storage classes", label, id)
}

func shouldStripLayoutDecoration(ins []uint32, explicitTypes map[uint32]bool) bool {
	if len(ins) < 3 {
		return false
	}
	op := ins[0] & 0xffff
	target := ins[1]
	if explicitTypes[target] {
		return false
	}
	switch op {
	case spvOpDecorate:
		return ins[2] == spvDecoArrayStride || ins[2] == spvDecoMatrixStride
	case spvOpMemberDecorate:
		if len(ins) < 4 {
			return false
		}
		switch ins[3] {
		case spvDecoOffset, spvDecoMatrixStride, spvDecoRowMajor, spvDecoColMajor:
			return true
		}
	}
	return false
}
