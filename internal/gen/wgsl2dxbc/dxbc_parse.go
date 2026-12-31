package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	dxbcMagic      = "DXBC"
	dxbcHeaderSize = 32
	rd11Magic      = "RD11"

	rdefHeaderSizeSM50 = 60
	rdefBindSizeSM50   = 32
	rdefBufferSizeSM50 = 24
	rdefProgramVS      = 0xFFFE
	rdefProgramPS      = 0xFFFF

	shexProgramPS = 0
	shexProgramVS = 1

	// D3D10/D3D11 SM 5.0 shader input types (D3D_SHADER_INPUT_TYPE).
	d3dSITBuffer  uint32 = 0 // D3D_SIT_CBUFFER
	d3dSITTexture uint32 = 2 // D3D_SIT_TEXTURE
	d3dSITSampler uint32 = 3 // D3D_SIT_SAMPLER

	// SM 5.0 RDEF texture return type, SRV dimension, and input binding flags.
	d3dReturnTypeFloat      uint32 = 5   // D3D_RETURN_TYPE_FLOAT
	d3dSRVDimTexture2D      uint32 = 4   // D3D_SRV_DIMENSION_TEXTURE2D
	d3dSIFComparisonSampler uint32 = 0x2 // D3D_SIF_COMPARISON_SAMPLER

	// SM 5.0 SHEX declaration field encodings.
	d3d10SBResourceDimTexture2D uint32 = 3
	d3d10SBSamplerModeDefault   uint32 = 0
	// Four channels of D3D10_SB_RETURN_TYPE_FLOAT (5) packed in 4-bit nibbles.
	d3d10SBReturnTypeFloat4 uint32 = 0x5555

	// D3D_NAME system value types.
	d3dNameUndefined  uint32 = 0
	d3dNamePosition   uint32 = 1
	d3dNameVertexID   uint32 = 6
	d3dNameInstanceID uint32 = 8

	// D3D_REGISTER_COMPONENT_TYPE.
	d3dComponentUint32  uint32 = 1
	d3dComponentFloat32 uint32 = 3

	// Authoritative WDK / RenderDoc v1.36 dxbc_bytecode.h SM 5.0 SHEX opcodes.
	d3d10OpcodeCustomData           uint32 = 53 // 0x35
	d3d10OpcodeDclResource          uint32 = 88 // 0x58
	d3d10OpcodeDclConstantBuffer    uint32 = 89 // 0x59
	d3d10OpcodeDclSampler           uint32 = 90 // 0x5a
	d3d11OpcodeDclUAVTyped          uint32 = 156
	d3d11OpcodeDclUAVRaw            uint32 = 157
	d3d11OpcodeDclUAVStructured     uint32 = 158
	d3d11OpcodeDclTGSMRaw           uint32 = 159
	d3d11OpcodeDclTGSMStructured    uint32 = 160
	d3d11OpcodeDclResourceRaw       uint32 = 161
	d3d11OpcodeDclResourceStructure uint32 = 162

	// Highest defined SM 5.0 / D3D11.2 opcode (CHECK_ACCESS_FULLY_MAPPED = 215).
	maxValidSM50Opcode uint32 = 215

	// Operand types (D3D10_SB_OPERAND_TYPE).
	d3d10OperandTypeSampler  uint32 = 6
	d3d10OperandTypeResource uint32 = 7
	d3d10OperandTypeCBuffer  uint32 = 8

	// Operand index representation (D3D10_SB_OPERAND_INDEX_REPRESENTATION).
	d3d10OperandIndexImm32 uint32 = 0
)

type dxbcChunk struct {
	fourCC string
	offset uint32
	data   []byte
}

type dxbcContainer struct {
	chunks []dxbcChunk
}

func (c *dxbcContainer) findOnly(fourCC string) ([]byte, error) {
	var found []byte
	count := 0
	for _, ch := range c.chunks {
		if ch.fourCC == fourCC {
			found = ch.data
			count++
		}
	}
	if count != 1 {
		return nil, fmt.Errorf("expected exactly 1 %s chunk, found %d", fourCC, count)
	}
	return found, nil
}

// parseDXBCContainer validates the container header, 4-byte alignment, total
// length, non-overlapping chunk bounds, and returns all chunks in file order.
func parseDXBCContainer(raw []byte) (*dxbcContainer, error) {
	if len(raw) < dxbcHeaderSize {
		return nil, fmt.Errorf("DXBC too short: %d bytes", len(raw))
	}
	if string(raw[:4]) != dxbcMagic {
		return nil, fmt.Errorf("invalid DXBC magic %q", string(raw[:4]))
	}
	totalSize := binary.LittleEndian.Uint32(raw[24:28])
	chunkCount := binary.LittleEndian.Uint32(raw[28:32])
	if uint64(totalSize) != uint64(len(raw)) {
		return nil, fmt.Errorf("DXBC totalSize=%d != actual len=%d", totalSize, len(raw))
	}
	if totalSize%4 != 0 {
		return nil, fmt.Errorf("DXBC totalSize=%d is not 4-byte aligned", totalSize)
	}
	tableEnd := uint64(dxbcHeaderSize) + uint64(chunkCount)*4
	if tableEnd > uint64(len(raw)) {
		return nil, fmt.Errorf("DXBC chunk table overflows buffer (count=%d, len=%d)", chunkCount, len(raw))
	}
	chunks := make([]dxbcChunk, 0, chunkCount)
	type span struct{ start, end uint64 }
	spans := make([]span, 0, chunkCount)
	for i := range chunkCount {
		off := binary.LittleEndian.Uint32(raw[dxbcHeaderSize+i*4:])
		if off%4 != 0 {
			return nil, fmt.Errorf("DXBC chunk[%d] offset=%d is not 4-byte aligned", i, off)
		}
		if uint64(off) < tableEnd || uint64(off)+8 > uint64(len(raw)) {
			return nil, fmt.Errorf("DXBC chunk[%d] offset=%d out of bounds", i, off)
		}
		fourCC := string(raw[off : off+4])
		sz := binary.LittleEndian.Uint32(raw[off+4 : off+8])
		end := uint64(off) + 8 + uint64(sz)
		if end > uint64(len(raw)) {
			return nil, fmt.Errorf("DXBC chunk %q overflows container (%d > %d)", fourCC, end, len(raw))
		}
		if sz%4 != 0 {
			return nil, fmt.Errorf("DXBC chunk %q size=%d is not 4-byte aligned", fourCC, sz)
		}
		chunks = append(chunks, dxbcChunk{
			fourCC: fourCC,
			offset: off,
			data:   raw[off+8 : end],
		})
		spans = append(spans, span{start: uint64(off), end: end})
	}
	slices.SortFunc(spans, func(a, b span) int {
		if a.start < b.start {
			return -1
		}
		if a.start > b.start {
			return 1
		}
		return 0
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start < spans[i-1].end {
			return nil, errors.New("DXBC chunks overlap")
		}
	}
	if len(spans) > 0 && spans[len(spans)-1].end != uint64(len(raw)) {
		return nil, fmt.Errorf("DXBC trailing unreferenced bytes: last chunk ends at %d, len=%d", spans[len(spans)-1].end, len(raw))
	}
	return &dxbcContainer{chunks: chunks}, nil
}

type sigElement struct {
	SemanticName    string
	SemanticIndex   uint32
	SystemValueType uint32
	ComponentType   uint32
	Register        uint32
	Mask            uint8
	ReadWriteMask   uint8
}

func readCString(data []byte, offset uint32) (string, error) {
	if uint64(offset) >= uint64(len(data)) {
		return "", fmt.Errorf("string offset %d out of range (%d)", offset, len(data))
	}
	rest := data[offset:]
	before, _, found := bytes.Cut(rest, []byte{0})
	if !found {
		return "", fmt.Errorf("unterminated C string at offset %d", offset)
	}
	return string(before), nil
}

func parseSignatureChunk(data []byte, chunkName string) ([]sigElement, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("%s chunk too short: %d", chunkName, len(data))
	}
	count := binary.LittleEndian.Uint32(data[0:4])
	tableEnd := uint64(8) + uint64(count)*24
	if tableEnd > uint64(len(data)) {
		return nil, fmt.Errorf("%s element table overflows chunk (count=%d, len=%d)", chunkName, count, len(data))
	}
	elems := make([]sigElement, 0, count)
	for i := range count {
		base := 8 + int(i)*24
		nameOff := binary.LittleEndian.Uint32(data[base : base+4])
		name, err := readCString(data, nameOff)
		if err != nil {
			return nil, fmt.Errorf("%s[%d] semantic name: %w", chunkName, i, err)
		}
		elems = append(elems, sigElement{
			SemanticName:    name,
			SemanticIndex:   binary.LittleEndian.Uint32(data[base+4 : base+8]),
			SystemValueType: binary.LittleEndian.Uint32(data[base+8 : base+12]),
			ComponentType:   binary.LittleEndian.Uint32(data[base+12 : base+16]),
			Register:        binary.LittleEndian.Uint32(data[base+16 : base+20]),
			Mask:            data[base+20],
			ReadWriteMask:   data[base+21],
		})
	}
	return elems, nil
}

func validateVertexISGN(key string, isgn []sigElement, attrCount int) error {
	seenTex := make(map[uint32]bool, attrCount)
	vertexIDCount := 0
	for _, el := range isgn {
		upper := strings.ToUpper(el.SemanticName)
		if el.SystemValueType == d3dNameInstanceID || upper == "SV_INSTANCEID" {
			return fmt.Errorf("%s: disallowed SV_InstanceID input in ISGN", key)
		}
		if el.SystemValueType == d3dNameVertexID && upper == "SV_VERTEXID" {
			if el.SemanticIndex != 0 || el.ComponentType != d3dComponentUint32 || el.Mask != 0x1 {
				return fmt.Errorf("%s: SV_VertexID = (idx=%d comp=%d mask=%#x), want (idx=0 uint32(%d) mask=0x1)",
					key, el.SemanticIndex, el.ComponentType, el.Mask, d3dComponentUint32)
			}
			vertexIDCount++
			continue
		}
		if upper != "TEXCOORD" || el.SystemValueType != d3dNameUndefined || el.ComponentType != d3dComponentFloat32 {
			return fmt.Errorf("%s: unexpected VS ISGN element %s%d (sv=%d comp=%d)",
				key, el.SemanticName, el.SemanticIndex, el.SystemValueType, el.ComponentType)
		}
		if el.Mask != 0xF {
			return fmt.Errorf("%s: VS ISGN TEXCOORD%d mask=%#x, want 0xf", key, el.SemanticIndex, el.Mask)
		}
		if seenTex[el.SemanticIndex] {
			return fmt.Errorf("%s: duplicate TEXCOORD%d in VS ISGN", key, el.SemanticIndex)
		}
		seenTex[el.SemanticIndex] = true
	}
	if vertexIDCount != 1 {
		return fmt.Errorf("%s: VS ISGN SV_VertexID count=%d, want 1", key, vertexIDCount)
	}
	if len(seenTex) != attrCount {
		return fmt.Errorf("%s: VS ISGN TEXCOORD count=%d, want %d", key, len(seenTex), attrCount)
	}
	for i := range uint32(attrCount) {
		if !seenTex[i] {
			return fmt.Errorf("%s: VS ISGN missing TEXCOORD%d", key, i)
		}
	}
	return nil
}

func validateFragmentOSGN(key string, osgn []sigElement) error {
	if len(osgn) != 1 {
		return fmt.Errorf("%s: PS OSGN len=%d, want 1", key, len(osgn))
	}
	el := osgn[0]
	if !strings.EqualFold(el.SemanticName, "SV_Target") ||
		el.SemanticIndex != 0 ||
		el.SystemValueType != d3dNameUndefined ||
		el.ComponentType != d3dComponentFloat32 ||
		el.Register != 0 ||
		el.Mask != 0xF {
		return fmt.Errorf("%s: unexpected PS OSGN element %s%d (sv=%d comp=%d reg=%d mask=%#x), want SV_Target0 (sv=0 comp=3 reg=0 mask=0xf)",
			key, el.SemanticName, el.SemanticIndex, el.SystemValueType, el.ComponentType, el.Register, el.Mask)
	}
	return nil
}

// validatePipelineSignatureLink verifies PS ISGN ⊆ VS OSGN: every pixel shader
// input must be produced by the paired vertex shader with matching semantic,
// index, system-value type, component type, and covering write mask.
func validatePipelineSignatureLink(pipeName string, vsOSGN, psISGN []sigElement) error {
	for _, ps := range psISGN {
		psName := strings.ToUpper(ps.SemanticName)
		matched := false
		for _, vs := range vsOSGN {
			if !strings.EqualFold(vs.SemanticName, psName) {
				continue
			}
			if vs.SemanticIndex != ps.SemanticIndex || vs.SystemValueType != ps.SystemValueType || vs.ComponentType != ps.ComponentType {
				continue
			}
			if (vs.Mask & ps.Mask) == ps.Mask {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("pipeline %s: PS ISGN %s%d (sv=%d comp=%d mask=%#x) not covered by VS OSGN",
				pipeName, ps.SemanticName, ps.SemanticIndex, ps.SystemValueType, ps.ComponentType, ps.Mask)
		}
	}
	return nil
}

// validateUnstrippedRDEF validates an unstripped SM 5.0 DXBC container's RDEF
// chunk against the exact contract and Layer 1 unique reflectName bindings.
func validateUnstrippedRDEF(contract moduleContract, bindings []reflectedBinding, raw []byte) error {
	key := contract.canonicalKey()
	c, err := parseDXBCContainer(raw)
	if err != nil {
		return fmt.Errorf("%s unstripped DXBC: %w", key, err)
	}
	rdef, err := c.findOnly("RDEF")
	if err != nil {
		return fmt.Errorf("%s unstripped DXBC: %w", key, err)
	}
	if len(rdef) < 60 {
		return fmt.Errorf("%s: RDEF too short (%d < 60)", key, len(rdef))
	}
	if err := checkRDEFHeader(contract, rdef); err != nil {
		return err
	}
	cbSizes, err := parseRDEFCBMap(key, rdef)
	if err != nil {
		return err
	}
	return matchRDEFBindings(contract, bindings, rdef, cbSizes)
}

func checkRDEFHeader(contract moduleContract, rdef []byte) error {
	key := contract.canonicalKey()
	minor := rdef[16]
	major := rdef[17]
	progType := binary.LittleEndian.Uint16(rdef[18:20])
	if major != 5 || minor != 0 {
		return fmt.Errorf("%s: RDEF shader model=%d.%d, want 5.0", key, major, minor)
	}
	wantProg := uint16(rdefProgramVS)
	if contract.Stage == stageFragment {
		wantProg = rdefProgramPS
	}
	if progType != wantProg {
		return fmt.Errorf("%s: RDEF programType=%#x, want %#x", key, progType, wantProg)
	}
	if string(rdef[28:32]) != rd11Magic {
		return fmt.Errorf("%s: RDEF missing RD11 magic (got %q)", key, string(rdef[28:32]))
	}
	headerSize := binary.LittleEndian.Uint32(rdef[32:36])
	cbSize := binary.LittleEndian.Uint32(rdef[36:40])
	bindSize := binary.LittleEndian.Uint32(rdef[40:44])
	if headerSize != rdefHeaderSizeSM50 {
		return fmt.Errorf("%s: RDEF headerSize=%d, want %d", key, headerSize, rdefHeaderSizeSM50)
	}
	if cbSize != rdefBufferSizeSM50 {
		return fmt.Errorf("%s: RDEF cbStructSize=%d, want %d", key, cbSize, rdefBufferSizeSM50)
	}
	if bindSize != rdefBindSizeSM50 {
		return fmt.Errorf("%s: RDEF resBindStructSize=%d, want SM 5.0 %d", key, bindSize, rdefBindSizeSM50)
	}
	return nil
}

func parseRDEFCBMap(key string, rdef []byte) (map[string]uint32, error) {
	cbCount := binary.LittleEndian.Uint32(rdef[0:4])
	cbOff := binary.LittleEndian.Uint32(rdef[4:8])
	if cbCount != 0 && cbOff < rdefHeaderSizeSM50 {
		return nil, fmt.Errorf("%s: RDEF CB table offset=%d overlaps header (< %d)", key, cbOff, rdefHeaderSizeSM50)
	}
	tableEnd := uint64(cbOff) + uint64(cbCount)*rdefBufferSizeSM50
	if tableEnd > uint64(len(rdef)) {
		return nil, fmt.Errorf("%s: RDEF CB table overflows chunk", key)
	}
	sizes := make(map[string]uint32, cbCount)
	for i := range cbCount {
		base := cbOff + i*rdefBufferSizeSM50
		nameOff := binary.LittleEndian.Uint32(rdef[base : base+4])
		name, err := readCString(rdef, nameOff)
		if err != nil {
			return nil, fmt.Errorf("%s: RDEF CB[%d] name: %w", key, i, err)
		}
		if _, dup := sizes[name]; dup {
			return nil, fmt.Errorf("%s: RDEF duplicate constant buffer name %q", key, name)
		}
		sz := binary.LittleEndian.Uint32(rdef[base+12 : base+16])
		sizes[name] = sz
	}
	return sizes, nil
}

func matchRDEFBindings(contract moduleContract, bindings []reflectedBinding, rdef []byte, cbSizes map[string]uint32) error {
	key := contract.canonicalKey()
	bindCount := binary.LittleEndian.Uint32(rdef[8:12])
	bindOff := binary.LittleEndian.Uint32(rdef[12:16])
	if bindCount != 0 && bindOff < rdefHeaderSizeSM50 {
		return fmt.Errorf("%s: RDEF bind table offset=%d overlaps header (< %d)", key, bindOff, rdefHeaderSizeSM50)
	}
	tableEnd := uint64(bindOff) + uint64(bindCount)*rdefBindSizeSM50
	if tableEnd > uint64(len(rdef)) {
		return fmt.Errorf("%s: RDEF bind table overflows chunk", key)
	}
	if int(bindCount) != len(bindings) {
		return fmt.Errorf("%s: RDEF binding count=%d, want %d", key, bindCount, len(bindings))
	}
	byName := make(map[string]reflectedBinding, len(bindings))
	expectedCBCount := 0
	for _, b := range bindings {
		byName[b.ReflectName] = b
		if b.Kind == resKindCBuffer {
			expectedCBCount++
		}
	}
	if len(cbSizes) != expectedCBCount {
		return fmt.Errorf("%s: RDEF constant buffer count=%d, want %d (cbMap=%v)", key, len(cbSizes), expectedCBCount, cbSizes)
	}
	matched := make(map[string]bool, len(bindings))
	for i := range bindCount {
		base := bindOff + i*rdefBindSizeSM50
		nameOff := binary.LittleEndian.Uint32(rdef[base : base+4])
		name, err := readCString(rdef, nameOff)
		if err != nil {
			return fmt.Errorf("%s: RDEF bind[%d] name: %w", key, i, err)
		}
		if matched[name] {
			return fmt.Errorf("%s: RDEF duplicate binding name %q", key, name)
		}
		if err := checkRDEFBindingEntry(key, rdef[base:base+rdefBindSizeSM50], name, byName, cbSizes); err != nil {
			return err
		}
		matched[name] = true
	}
	return nil
}

func checkRDEFBindingEntry(key string, entry []byte, name string, byName map[string]reflectedBinding, cbSizes map[string]uint32) error {
	inType := binary.LittleEndian.Uint32(entry[4:8])
	retType := binary.LittleEndian.Uint32(entry[8:12])
	dim := binary.LittleEndian.Uint32(entry[12:16])
	bindPoint := binary.LittleEndian.Uint32(entry[20:24])
	bindNum := binary.LittleEndian.Uint32(entry[24:28])
	flags := binary.LittleEndian.Uint32(entry[28:32])
	exp, ok := byName[name]
	if !ok {
		return fmt.Errorf("%s: RDEF unexpected binding name %q (type=%d slot=%d)", key, name, inType, bindPoint)
	}
	wantType := d3dInputTypeForKind(exp.Kind)
	if inType != wantType || bindPoint != exp.BindPoint || bindNum != 1 {
		return fmt.Errorf("%s: RDEF binding %q = (type=%d point=%d count=%d), want (type=%d point=%d count=1)",
			key, name, inType, bindPoint, bindNum, wantType, exp.BindPoint)
	}
	if exp.Kind == resKindCBuffer {
		cbSz, hasCB := cbSizes[name]
		if !hasCB || cbSz < exp.MinCBBytes {
			return fmt.Errorf("%s: RDEF cbuffer %q size=%d (present=%t) < min %d (cbMap=%v)",
				key, name, cbSz, hasCB, exp.MinCBBytes, cbSizes)
		}
	}
	if exp.Kind == resKindTexture && (retType != d3dReturnTypeFloat || dim != d3dSRVDimTexture2D) {
		return fmt.Errorf("%s: RDEF texture %q = (retType=%d dim=%d), want (FLOAT(%d) TEXTURE2D(%d))",
			key, name, retType, dim, d3dReturnTypeFloat, d3dSRVDimTexture2D)
	}
	if exp.Kind == resKindSampler && (flags&d3dSIFComparisonSampler) != 0 {
		return fmt.Errorf("%s: RDEF sampler %q must not set D3D_SIF_COMPARISON_SAMPLER (flags=%#x)", key, name, flags)
	}
	return nil
}

func d3dInputTypeForKind(kind resourceKind) uint32 {
	switch kind {
	case resKindCBuffer:
		return d3dSITBuffer
	case resKindTexture:
		return d3dSITTexture
	case resKindSampler:
		return d3dSITSampler
	default:
		return ^uint32(0)
	}
}

// validateStrippedDXBC enforces the positive chunk allowlist (exactly ISGN,
// SHEX, OSGN), validates VS ISGN, decodes SHEX using RenderDoc v1.36 / WDK
// constants, and returns ISGN/OSGN and declared registers for cross-checks.
func validateStrippedDXBC(contract moduleContract, raw []byte) (isgn, osgn []sigElement, regs []string, err error) {
	key := contract.canonicalKey()
	c, err := parseDXBCContainer(raw)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", key, err)
	}
	if len(c.chunks) != 3 {
		names := make([]string, len(c.chunks))
		for i, ch := range c.chunks {
			names[i] = ch.fourCC
		}
		return nil, nil, nil, fmt.Errorf("%s: stripped DXBC must contain exactly [ISGN SHEX OSGN], got %v", key, names)
	}
	isgnRaw, err := c.findOnly("ISGN")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", key, err)
	}
	shexRaw, err := c.findOnly("SHEX")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", key, err)
	}
	osgnRaw, err := c.findOnly("OSGN")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", key, err)
	}
	isgn, err = parseSignatureChunk(isgnRaw, key+" ISGN")
	if err != nil {
		return nil, nil, nil, err
	}
	osgn, err = parseSignatureChunk(osgnRaw, key+" OSGN")
	if err != nil {
		return nil, nil, nil, err
	}
	if contract.Stage == stageVertex {
		if err := validateVertexISGN(key, isgn, contract.AttrCount); err != nil {
			return nil, nil, nil, err
		}
	} else if err := validateFragmentOSGN(key, osgn); err != nil {
		return nil, nil, nil, err
	}
	regs, err = decodeSHEXRegisters(contract, shexRaw)
	if err != nil {
		return nil, nil, nil, err
	}
	wantRegs := contract.expectedRegisters()
	if !slices.Equal(regs, wantRegs) {
		return nil, nil, nil, fmt.Errorf("%s: SHEX declared registers %v != contract %v", key, regs, wantRegs)
	}
	return isgn, osgn, regs, nil
}

func isForbiddenSHEXDecl(op uint32) bool {
	return op >= d3d11OpcodeDclUAVTyped && op <= d3d11OpcodeDclResourceStructure
}

func decodeSHEXRegisters(contract moduleContract, data []byte) ([]string, error) {
	key := contract.canonicalKey()
	if len(data) < 8 || len(data)%4 != 0 {
		return nil, fmt.Errorf("%s: invalid SHEX byte length %d", key, len(data))
	}
	words := make([]uint32, len(data)/4)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(data[i*4:])
	}
	ver := words[0]
	minor := ver & 0xF
	major := (ver >> 4) & 0xF
	progType := (ver >> 16) & 0xFFFF
	wantProg := uint32(shexProgramVS)
	if contract.Stage == stageFragment {
		wantProg = shexProgramPS
	}
	if major != 5 || minor != 0 || progType != wantProg {
		return nil, fmt.Errorf("%s: SHEX header sm=%d.%d prog=%d, want sm=5.0 prog=%d", key, major, minor, progType, wantProg)
	}
	if int(words[1]) != len(words) {
		return nil, fmt.Errorf("%s: SHEX declared length=%d words != actual %d words", key, words[1], len(words))
	}
	regs, cbSizes, err := walkSHEXInstructions(key, words)
	if err != nil {
		return nil, err
	}
	if err := checkSHEXMinCBBytes(contract, cbSizes); err != nil {
		return nil, err
	}
	return regs, nil
}

func checkSHEXMinCBBytes(contract moduleContract, cbSizes map[string]uint64) error {
	key := contract.canonicalKey()
	for _, exp := range contract.Resources {
		if exp.Kind != resKindCBuffer {
			continue
		}
		if got, ok := cbSizes[exp.Register]; ok && got < uint64(exp.MinCBBytes) {
			return fmt.Errorf("%s: SHEX cbuffer %s size=%d bytes < min %d", key, exp.Register, got, exp.MinCBBytes)
		}
	}
	return nil
}

func walkSHEXInstructions(key string, words []uint32) ([]string, map[string]uint64, error) {
	seen := make(map[string]bool)
	cbSizes := make(map[string]uint64)
	regs := make([]string, 0, 4)
	for pc := 2; pc < len(words); {
		tok0 := words[pc]
		op := tok0 & 0x7FF
		instLen, err := shexInstructionLen(words, pc, op)
		if err != nil {
			return nil, nil, fmt.Errorf("%s at pc=%d: %w", key, pc, err)
		}
		if isForbiddenSHEXDecl(op) {
			return nil, nil, fmt.Errorf("%s: forbidden SHEX resource declaration opcode %d at pc=%d", key, op, pc)
		}
		if op > maxValidSM50Opcode {
			return nil, nil, fmt.Errorf("%s: unknown SM 5.0 opcode %d at pc=%d", key, op, pc)
		}
		if op == d3d10OpcodeDclResource || op == d3d10OpcodeDclConstantBuffer || op == d3d10OpcodeDclSampler {
			reg, cbBytes, err := parseSHEXDeclRegister(op, words[pc:pc+int(instLen)])
			if err != nil {
				return nil, nil, fmt.Errorf("%s at pc=%d: %w", key, pc, err)
			}
			if seen[reg] {
				return nil, nil, fmt.Errorf("%s: duplicate SHEX declaration for register %s at pc=%d", key, reg, pc)
			}
			seen[reg] = true
			if cbBytes > 0 {
				cbSizes[reg] = cbBytes
			}
			regs = append(regs, reg)
		}
		pc += int(instLen)
	}
	slices.Sort(regs)
	return regs, cbSizes, nil
}

func shexInstructionLen(words []uint32, pc int, op uint32) (uint32, error) {
	var instLen uint32
	if op == d3d10OpcodeCustomData {
		if pc+1 >= len(words) {
			return 0, errors.New("truncated CUSTOMDATA length")
		}
		instLen = words[pc+1]
		if instLen < 2 {
			return 0, fmt.Errorf("invalid CUSTOMDATA length %d", instLen)
		}
	} else {
		instLen = (words[pc] >> 24) & 0x7F
		if instLen < 1 {
			return 0, fmt.Errorf("invalid instruction length %d for opcode %d", instLen, op)
		}
	}
	if uint64(pc)+uint64(instLen) > uint64(len(words)) {
		return 0, fmt.Errorf("instruction length %d overflows SHEX (%d words)", instLen, len(words))
	}
	return instLen, nil
}

func parseSHEXDeclRegister(op uint32, inst []uint32) (string, uint64, error) {
	if len(inst) < 3 {
		return "", 0, fmt.Errorf("declaration opcode %d too short (%d words)", op, len(inst))
	}
	idx := 1
	// Skip extended opcode tokens (bit 31 set on tok0, though declarations normally lack them).
	if (inst[0] >> 31) != 0 {
		for idx < len(inst) {
			ext := inst[idx]
			idx++
			if (ext >> 31) == 0 {
				break
			}
		}
	}
	if idx >= len(inst) {
		return "", 0, fmt.Errorf("declaration opcode %d missing operand token", op)
	}
	opTok := inst[idx]
	idx++
	// Skip extended operand tokens.
	if (opTok >> 31) != 0 {
		for idx < len(inst) {
			ext := inst[idx]
			idx++
			if (ext >> 31) == 0 {
				break
			}
		}
	}
	opType := (opTok >> 12) & 0xFF
	indexDim := (opTok >> 20) & 0x3
	idx0Rep := (opTok >> 22) & 0x7
	if idx0Rep != d3d10OperandIndexImm32 || idx >= len(inst) {
		return "", 0, fmt.Errorf("declaration opcode %d unsupported index encoding (dim=%d rep=%d)", op, indexDim, idx0Rep)
	}
	regNum := inst[idx]
	switch op {
	case d3d10OpcodeDclConstantBuffer:
		idx1Rep := (opTok >> 25) & 0x7
		if opType != d3d10OperandTypeCBuffer || indexDim != 2 {
			return "", 0, fmt.Errorf("dcl_constantbuffer invalid operand (type=%d dim=%d)", opType, indexDim)
		}
		if idx1Rep != d3d10OperandIndexImm32 || idx+2 != len(inst) || inst[idx+1] == 0 {
			return "", 0, fmt.Errorf("dcl_constantbuffer invalid size encoding (idx1Rep=%d words=%d)", idx1Rep, len(inst)-idx-1)
		}
		return fmt.Sprintf("b%d", regNum), uint64(inst[idx+1]) * 16, nil
	case d3d10OpcodeDclResource:
		resDim := (inst[0] >> 11) & 0x1F
		if opType != d3d10OperandTypeResource || indexDim != 1 {
			return "", 0, fmt.Errorf("dcl_resource invalid operand (type=%d dim=%d)", opType, indexDim)
		}
		if resDim != d3d10SBResourceDimTexture2D {
			return "", 0, fmt.Errorf("dcl_resource invalid dimension %d, want TEXTURE2D(%d)", resDim, d3d10SBResourceDimTexture2D)
		}
		if idx+2 != len(inst) || inst[idx+1] != d3d10SBReturnTypeFloat4 {
			return "", 0, fmt.Errorf("dcl_resource invalid return type encoding (words=%d)", len(inst)-idx-1)
		}
		return fmt.Sprintf("t%d", regNum), 0, nil
	case d3d10OpcodeDclSampler:
		sampMode := (inst[0] >> 11) & 0xF
		if opType != d3d10OperandTypeSampler || indexDim != 1 {
			return "", 0, fmt.Errorf("dcl_sampler invalid operand (type=%d dim=%d)", opType, indexDim)
		}
		if sampMode != d3d10SBSamplerModeDefault {
			return "", 0, fmt.Errorf("dcl_sampler invalid mode %d, want DEFAULT(%d)", sampMode, d3d10SBSamplerModeDefault)
		}
		if idx+1 != len(inst) {
			return "", 0, fmt.Errorf("dcl_sampler unexpected trailing words (words=%d)", len(inst)-idx-1)
		}
		return fmt.Sprintf("s%d", regNum), 0, nil
	default:
		return "", 0, fmt.Errorf("unexpected declaration opcode %d", op)
	}
}

func validateAllPipelineLinks(sigs map[string]struct{ isgn, osgn []sigElement }) error {
	for _, p := range expectedPipelines {
		vsKey := stageVertex + ":" + p.VertexEntry
		fsKey := stageFragment + ":" + p.FragmentEntry
		vs, ok := sigs[vsKey]
		if !ok {
			return fmt.Errorf("missing vertex module %s for pipeline %s", vsKey, p.Name)
		}
		fs, ok := sigs[fsKey]
		if !ok {
			return fmt.Errorf("missing fragment module %s for pipeline %s", fsKey, p.Name)
		}
		if err := validatePipelineSignatureLink(p.Name, vs.osgn, fs.isgn); err != nil {
			return err
		}
	}
	return nil
}
