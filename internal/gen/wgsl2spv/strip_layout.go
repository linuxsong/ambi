package main

import (
	"fmt"
	"slices"
)

// SPIR-V opcodes, decorations, and storage classes used by the fail-closed
// explicit-layout decoration normalizer (D4582). Remove this file once
// upstream gfx-rs/wgpu#11173 ships in a locked naga release.
const (
	spvOpTypeArray          uint32 = 28
	spvOpTypeRuntimeArray   uint32 = 29
	spvOpTypeStruct         uint32 = 30
	spvOpTypePointer        uint32 = 32
	spvOpTypeForwardPointer uint32 = 39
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
	spvOpMemberDecorateId   uint32 = 5127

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
	id           uint32
	storageClass uint32
	pointee      uint32
}

type spirvVarRef struct {
	resultType   uint32
	storageClass uint32
}

type spirvLayoutGraph struct {
	structMembers map[uint32][]uint32
	arrayElems    map[uint32]uint32
	ptrTypes      map[uint32]spirvPtrType
	ptrOrder      []spirvPtrType
	explicitPtrs  map[uint32]bool
	blockTypes    map[uint32]bool
	explicitRoots map[uint32]bool
	implicitRoots map[uint32]bool
}

func newSPIRVLayoutGraph() *spirvLayoutGraph {
	return &spirvLayoutGraph{
		structMembers: make(map[uint32][]uint32),
		arrayElems:    make(map[uint32]uint32),
		ptrTypes:      make(map[uint32]spirvPtrType),
		explicitPtrs:  make(map[uint32]bool),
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
// BufferBlock roots. It preserves decorations on explicit-layout pointers and
// fails closed on shared explicit/implicit aggregate IDs, Block-decorated
// implicit types, indirect decoration groups, forward pointers, malformed
// instruction arities/IDs, undeclared pointer uses, or unknown storage classes
// (D4582).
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
		if !shouldStripLayoutDecoration(ins, explicitTypes, g.explicitPtrs) {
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

func validateSPIRVID(label string, id, bound uint32) error {
	if id == 0 || id >= bound {
		return fmt.Errorf("%s: SPIR-V id %d out of range (0, %d)", label, id, bound)
	}
	return nil
}

func validateIDs(label string, bound uint32, ids ...uint32) error {
	for _, id := range ids {
		if err := validateSPIRVID(label, id, bound); err != nil {
			return err
		}
	}
	return nil
}

func scanSPIRVLayoutGraph(label string, words []uint32) (*spirvLayoutGraph, error) {
	bound := words[3]
	g := newSPIRVLayoutGraph()
	var varRefs []spirvVarRef
	var accessPtrTypes []uint32

	for i := 5; i < len(words); {
		wc := int(words[i] >> 16)
		op := words[i] & 0xffff
		if wc < 1 || i+wc > len(words) {
			return nil, fmt.Errorf("%s: invalid instruction wordCount=%d at word %d (len=%d)", label, wc, i, len(words))
		}
		ins := words[i : i+wc]
		vr, ap, hasVR, hasAP, err := recordLayoutInstruction(label, op, i, bound, ins, g)
		if err != nil {
			return nil, err
		}
		if hasVR {
			varRefs = append(varRefs, vr)
		}
		if hasAP {
			accessPtrTypes = append(accessPtrTypes, ap)
		}
		i += wc
	}

	// Classify OpTypePointer declarations in scan order so errors on multiple
	// unknown storage classes stay deterministic.
	for _, ptr := range g.ptrOrder {
		isExplicit, err := classifyStorageRoot(label, ptr.storageClass, ptr.pointee, g)
		if err != nil {
			return nil, err
		}
		if isExplicit {
			g.explicitPtrs[ptr.id] = true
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
	for _, ptrID := range accessPtrTypes {
		if _, ok := g.ptrTypes[ptrID]; !ok {
			return nil, fmt.Errorf("%s: access chain result type %d is not a declared OpTypePointer", label, ptrID)
		}
	}
	return g, nil
}

func recordLayoutInstruction(label string, op uint32, wordIdx int, bound uint32, ins []uint32, g *spirvLayoutGraph) (vr spirvVarRef, accessPtr uint32, hasVR, hasAP bool, err error) {
	wc := len(ins)
	switch op {
	case spvOpDecorationGroup, spvOpGroupDecorate, spvOpGroupMemberDeco, spvOpDecorateId, spvOpMemberDecorateId:
		return vr, 0, false, false, fmt.Errorf("%s: unsupported indirect SPIR-V decoration opcode %d at word %d", label, op, wordIdx)
	case spvOpTypeForwardPointer:
		return vr, 0, false, false, fmt.Errorf("%s: unsupported OpTypeForwardPointer opcode %d at word %d", label, op, wordIdx)
	case spvOpDecorate:
		if wc < 3 {
			return vr, 0, false, false, fmt.Errorf("%s: OpDecorate at word %d must have wordCount>=3, got %d", label, wordIdx, wc)
		}
		if err := validateSPIRVID(label, ins[1], bound); err != nil {
			return vr, 0, false, false, err
		}
		if ins[2] == spvDecoBlock || ins[2] == spvDecoBufferBlock {
			g.blockTypes[ins[1]] = true
			g.explicitRoots[ins[1]] = true
		}
	case spvOpMemberDecorate:
		if wc < 4 {
			return vr, 0, false, false, fmt.Errorf("%s: OpMemberDecorate at word %d must have wordCount>=4, got %d", label, wordIdx, wc)
		}
		return vr, 0, false, false, validateSPIRVID(label, ins[1], bound)
	case spvOpTypeStruct:
		if wc < 2 {
			return vr, 0, false, false, fmt.Errorf("%s: OpTypeStruct at word %d must have wordCount>=2, got %d", label, wordIdx, wc)
		}
		if err := validateIDs(label, bound, ins[1:]...); err != nil {
			return vr, 0, false, false, err
		}
		g.structMembers[ins[1]] = slices.Clone(ins[2:])
	case spvOpTypeArray:
		if wc != 4 {
			return vr, 0, false, false, fmt.Errorf("%s: OpTypeArray at word %d must have wordCount=4, got %d", label, wordIdx, wc)
		}
		if err := validateIDs(label, bound, ins[1], ins[2], ins[3]); err != nil {
			return vr, 0, false, false, err
		}
		g.arrayElems[ins[1]] = ins[2]
	case spvOpTypeRuntimeArray:
		if wc != 3 {
			return vr, 0, false, false, fmt.Errorf("%s: OpTypeRuntimeArray at word %d must have wordCount=3, got %d", label, wordIdx, wc)
		}
		if err := validateIDs(label, bound, ins[1], ins[2]); err != nil {
			return vr, 0, false, false, err
		}
		g.arrayElems[ins[1]] = ins[2]
	case spvOpTypePointer:
		if wc != 4 {
			return vr, 0, false, false, fmt.Errorf("%s: OpTypePointer at word %d must have wordCount=4, got %d", label, wordIdx, wc)
		}
		if err := validateIDs(label, bound, ins[1], ins[3]); err != nil {
			return vr, 0, false, false, err
		}
		ptr := spirvPtrType{id: ins[1], storageClass: ins[2], pointee: ins[3]}
		g.ptrTypes[ptr.id] = ptr
		g.ptrOrder = append(g.ptrOrder, ptr)
	case spvOpVariable:
		if wc < 4 {
			return vr, 0, false, false, fmt.Errorf("%s: OpVariable at word %d must have wordCount>=4, got %d", label, wordIdx, wc)
		}
		if err := validateIDs(label, bound, ins[1], ins[2]); err != nil {
			return vr, 0, false, false, err
		}
		return spirvVarRef{resultType: ins[1], storageClass: ins[3]}, 0, true, false, nil
	case spvOpAccessChain, spvOpInBoundsAccess, spvOpPtrAccessChain:
		if wc < 4 {
			return vr, 0, false, false, fmt.Errorf("%s: access chain opcode %d at word %d must have wordCount>=4, got %d", label, op, wordIdx, wc)
		}
		if err := validateIDs(label, bound, ins[1], ins[2], ins[3]); err != nil {
			return vr, 0, false, false, err
		}
		return vr, ins[1], false, true, nil
	}
	return vr, 0, false, false, nil
}

func classifyStorageRoot(label string, storageClass, pointee uint32, g *spirvLayoutGraph) (bool, error) {
	switch storageClass {
	case spvSCUniform, spvSCPushConstant, spvSCStorageBuffer, spvSCPhysicalStorageBuffer:
		g.explicitRoots[pointee] = true
		return true, nil
	case spvSCUniformConstant, spvSCInput, spvSCOutput, spvSCWorkgroup, spvSCPrivate, spvSCFunction:
		g.implicitRoots[pointee] = true
		return false, nil
	default:
		return false, fmt.Errorf("%s: unsupported SPIR-V storage class %d for layout normalization", label, storageClass)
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

func shouldStripLayoutDecoration(ins []uint32, explicitTypes, explicitPtrs map[uint32]bool) bool {
	op := ins[0] & 0xffff
	if op != spvOpDecorate && op != spvOpMemberDecorate {
		return false
	}
	target := ins[1]
	if explicitTypes[target] || explicitPtrs[target] {
		return false
	}
	if op == spvOpDecorate {
		return ins[2] == spvDecoArrayStride || ins[2] == spvDecoMatrixStride
	}
	switch ins[3] {
	case spvDecoOffset, spvDecoMatrixStride, spvDecoRowMajor, spvDecoColMajor:
		return true
	}
	return false
}
