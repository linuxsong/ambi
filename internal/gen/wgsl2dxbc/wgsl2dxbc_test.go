package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func buildTestDXBC(chunks []struct {
	fourCC string
	data   []byte
}) []byte {
	hdrLen := dxbcHeaderSize + len(chunks)*4
	total := hdrLen
	for _, ch := range chunks {
		total += 8 + len(ch.data)
	}
	out := make([]byte, total)
	copy(out[:4], dxbcMagic)
	binary.LittleEndian.PutUint32(out[20:24], 1)
	binary.LittleEndian.PutUint32(out[24:28], uint32(total))
	binary.LittleEndian.PutUint32(out[28:32], uint32(len(chunks)))
	off := hdrLen
	for i, ch := range chunks {
		binary.LittleEndian.PutUint32(out[dxbcHeaderSize+i*4:], uint32(off))
		copy(out[off:off+4], ch.fourCC)
		binary.LittleEndian.PutUint32(out[off+4:off+8], uint32(len(ch.data)))
		copy(out[off+8:], ch.data)
		off += 8 + len(ch.data)
	}
	return out
}

func buildTestSigChunk(elems []sigElement) []byte {
	tableLen := 8 + len(elems)*24
	var strBuf bytes.Buffer
	offsets := make([]uint32, len(elems))
	for i, el := range elems {
		offsets[i] = uint32(tableLen + strBuf.Len())
		strBuf.WriteString(el.SemanticName)
		strBuf.WriteByte(0)
	}
	for strBuf.Len()%4 != 0 {
		strBuf.WriteByte(0)
	}
	out := make([]byte, tableLen+strBuf.Len())
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(elems)))
	binary.LittleEndian.PutUint32(out[4:8], 8)
	for i, el := range elems {
		base := 8 + i*24
		binary.LittleEndian.PutUint32(out[base:base+4], offsets[i])
		binary.LittleEndian.PutUint32(out[base+4:base+8], el.SemanticIndex)
		binary.LittleEndian.PutUint32(out[base+8:base+12], el.SystemValueType)
		binary.LittleEndian.PutUint32(out[base+12:base+16], el.ComponentType)
		binary.LittleEndian.PutUint32(out[base+16:base+20], el.Register)
		out[base+20] = el.Mask
		out[base+21] = el.ReadWriteMask
	}
	copy(out[tableLen:], strBuf.Bytes())
	return out
}

func buildTestSHEX(progType uint32, body []uint32) []byte {
	words := make([]uint32, 2+len(body))
	words[0] = (progType << 16) | (5 << 4)
	words[1] = uint32(len(words))
	copy(words[2:], body)
	out := make([]byte, len(words)*4)
	for i, w := range words {
		binary.LittleEndian.PutUint32(out[i*4:], w)
	}
	return out
}

func makeDeclInst(op, opType, dim, reg uint32, extra ...uint32) []uint32 {
	// Operand token: indexDim in bits [21:20], operandType in bits [19:12], idx0Rep=0 (imm32).
	opTok := (dim << 20) | (opType << 12)
	length := uint32(3 + len(extra))
	tok0 := (length << 24) | op
	if op == d3d10OpcodeDclResource {
		tok0 |= d3d10SBResourceDimTexture2D << 11
	}
	inst := make([]uint32, 0, length)
	inst = append(inst, tok0, opTok, reg)
	inst = append(inst, extra...)
	return inst
}

func makeRawDeclInst(op, flags, opType, reg uint32, extra ...uint32) []uint32 {
	opTok := (uint32(1) << 20) | (opType << 12)
	length := uint32(3 + len(extra))
	tok0 := (length << 24) | (flags << 11) | op
	inst := make([]uint32, 0, length)
	inst = append(inst, tok0, opTok, reg)
	inst = append(inst, extra...)
	return inst
}

type testRDEFCB struct {
	name  string
	bytes uint32
}

type testRDEFBind struct {
	name      string
	inType    uint32
	retType   uint32
	dim       uint32
	bindPoint uint32
	bindNum   uint32
	flags     uint32
}

type testRDEFOpts struct {
	progType       uint16
	cbOff          uint32
	bindOff        uint32
	bindStructSize uint32
	cbs            []testRDEFCB
	binds          []testRDEFBind
}

func buildTestRDEFEx(opts testRDEFOpts) []byte {
	bindStructSize := opts.bindStructSize
	if bindStructSize == 0 {
		bindStructSize = rdefBindSizeSM50
	}
	cbOff := opts.cbOff
	if cbOff == 0 && len(opts.cbs) > 0 {
		cbOff = rdefHeaderSizeSM50
	}
	bindOff := opts.bindOff
	if bindOff == 0 {
		bindOff = max(cbOff+uint32(len(opts.cbs))*rdefBufferSizeSM50, rdefHeaderSizeSM50)
	}
	strOff := max(cbOff+uint32(len(opts.cbs))*rdefBufferSizeSM50, bindOff+uint32(len(opts.binds))*bindStructSize, rdefHeaderSizeSM50)
	var strs bytes.Buffer
	cbNameOffs := make([]uint32, len(opts.cbs))
	for i, cb := range opts.cbs {
		cbNameOffs[i] = strOff + uint32(strs.Len())
		strs.WriteString(cb.name)
		strs.WriteByte(0)
	}
	bindNameOffs := make([]uint32, len(opts.binds))
	for i, b := range opts.binds {
		bindNameOffs[i] = strOff + uint32(strs.Len())
		strs.WriteString(b.name)
		strs.WriteByte(0)
	}
	for strs.Len()%4 != 0 {
		strs.WriteByte(0)
	}
	out := make([]byte, int(strOff)+strs.Len())
	binary.LittleEndian.PutUint32(out[0:4], uint32(len(opts.cbs)))
	binary.LittleEndian.PutUint32(out[4:8], cbOff)
	binary.LittleEndian.PutUint32(out[8:12], uint32(len(opts.binds)))
	binary.LittleEndian.PutUint32(out[12:16], bindOff)
	out[16] = 0
	out[17] = 5
	binary.LittleEndian.PutUint16(out[18:20], opts.progType)
	copy(out[28:32], rd11Magic)
	binary.LittleEndian.PutUint32(out[32:36], rdefHeaderSizeSM50)
	binary.LittleEndian.PutUint32(out[36:40], rdefBufferSizeSM50)
	binary.LittleEndian.PutUint32(out[40:44], bindStructSize)
	binary.LittleEndian.PutUint32(out[44:48], 40)
	binary.LittleEndian.PutUint32(out[48:52], 36)
	for i, cb := range opts.cbs {
		base := cbOff + uint32(i)*rdefBufferSizeSM50
		binary.LittleEndian.PutUint32(out[base:base+4], cbNameOffs[i])
		binary.LittleEndian.PutUint32(out[base+12:base+16], cb.bytes)
	}
	for i, b := range opts.binds {
		base := bindOff + uint32(i)*bindStructSize
		binary.LittleEndian.PutUint32(out[base:base+4], bindNameOffs[i])
		binary.LittleEndian.PutUint32(out[base+4:base+8], b.inType)
		binary.LittleEndian.PutUint32(out[base+8:base+12], b.retType)
		binary.LittleEndian.PutUint32(out[base+12:base+16], b.dim)
		binary.LittleEndian.PutUint32(out[base+20:base+24], b.bindPoint)
		binary.LittleEndian.PutUint32(out[base+24:base+28], b.bindNum)
		binary.LittleEndian.PutUint32(out[base+28:base+32], b.flags)
	}
	copy(out[strOff:], strs.Bytes())
	return out
}

func buildTestRDEF(progType uint16, cbName string, cbBytes uint32, bindName string, bindType, bindPoint, bindCount uint32, bindStructSize uint32) []byte {
	var cbs []testRDEFCB
	if cbName != "" {
		cbs = []testRDEFCB{{name: cbName, bytes: cbBytes}}
	}
	return buildTestRDEFEx(testRDEFOpts{
		progType:       progType,
		bindStructSize: bindStructSize,
		cbs:            cbs,
		binds: []testRDEFBind{{
			name:      bindName,
			inType:    bindType,
			bindPoint: bindPoint,
			bindNum:   bindCount,
		}},
	})
}

func TestLayer1ReflectionValidationAndNegatives(t *testing.T) {
	contract := expectedModuleContracts["vertex:vs_glyph"]
	valid := []byte(`{
		"types": {"_16": {"name": "Params", "members": []}},
		"entryPoints": [{"name":"vs_glyph","mode":"vert"}],
		"inputs": [
			{"type":"vec4","name":"a","location":0},
			{"type":"vec4","name":"b","location":1},
			{"type":"vec4","name":"c","location":2}
		],
		"ubos": [{"type":"_16","name":"_16_15","block_size":16,"set":0,"binding":0}]
	}  `)
	bindings, err := validateLayer1Reflection(contract, valid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(bindings) != 1 || bindings[0].ReflectName != "_16_15" || bindings[0].Register != "b0" {
		t.Fatalf("unexpected bindings: %+v", bindings)
	}

	psContract := expectedModuleContracts["fragment:fs_image"]
	validPS := []byte(`{
		"types": {},
		"entryPoints": [{"name":"fs_image","mode":"frag"}],
		"outputs": [{"type":"vec4","name":"out0","location":0}],
		"separate_images": [
			{"type":"texture2D","name":"_14","set":0,"binding":1},
			{"type":"texture2D","name":"_16","set":1,"binding":0}
		],
		"separate_samplers": [
			{"type":"sampler","name":"_17","set":1,"binding":1}
		]
	}`)
	if _, err := validateLayer1Reflection(psContract, validPS); err != nil {
		t.Fatalf("valid PS reflect JSON rejected: %v", err)
	}

	negatives := []struct {
		name     string
		contract moduleContract
		json     string
		want     string
	}{
		{"wrong_entry", contract, `{"entryPoints":[{"name":"other","mode":"vert"}]}`, "unexpected entry point"},
		{"wrong_input_count", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[]}`, "inputs len=0"},
		{"unexpected_ssbo", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ssbos":[{"name":"s"}]}`, "unexpected ssbos"},
		{"unexpected_images", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"images":[{"name":"i"}]}`, "unexpected images"},
		{"unexpected_storage_image_with_format", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"storage_images":[{"type":"image2D","name":"si","format":"rgba8","set":0,"binding":1}]}`, "unexpected storage_images"},
		{"unexpected_push_constants", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"push_constants":[{"name":"p"}]}`, "unexpected push_constants"},
		{"unexpected_counters", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"counters":[{"name":"c"}]}`, "unexpected counters"},
		{"unexpected_tensors", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"tensors":[{"name":"t"}]}`, "unexpected tensors"},
		{"small_cb", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ubos":[{"name":"_16_15","block_size":8,"set":0,"binding":0}]}`, "block_size=8"},
		{"empty_name", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ubos":[{"name":"","block_size":16,"set":0,"binding":0}]}`, "empty reflect name"},
		{"wrong_slot", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ubos":[{"name":"_16_15","block_size":16,"set":0,"binding":9}]}`, "missing expected resource"},
		{"unknown_top_field", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"unknown_section":[]}`, "unknown field"},
		{"trailing_token", contract, string(valid) + ` {}`, "trailing token"},
		{"trailing_garbage", contract, string(valid) + ` garbage`, "trailing token"},
		{"ubo_array_resource", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ubos":[{"name":"_16_15","block_size":16,"set":0,"binding":0,"array":[2]}]}`, "must not be a resource array"},
		{"image_array_resource", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4","location":0}],"separate_images":[{"type":"texture2D","name":"_14","set":0,"binding":1,"array":[2]},{"type":"texture2D","name":"_16","set":1,"binding":0}],"separate_samplers":[{"type":"sampler","name":"_17","set":1,"binding":1}]}`, "must not be a resource array"},
		{"sampler_array_resource", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4","location":0}],"separate_images":[{"type":"texture2D","name":"_14","set":0,"binding":1},{"type":"texture2D","name":"_16","set":1,"binding":0}],"separate_samplers":[{"type":"sampler","name":"_17","set":1,"binding":1,"array":[2]}]}`, "must not be a resource array"},
		{"array_size_is_literal", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4","location":0}],"separate_images":[{"type":"texture2D","name":"_14","set":0,"binding":1,"array_size_is_literal":[true]},{"type":"texture2D","name":"_16","set":1,"binding":0}],"separate_samplers":[{"type":"sampler","name":"_17","set":1,"binding":1}]}`, "must not be a resource array"},
		{"ps_missing_outputs", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}]}`, "reflect outputs="},
		{"ps_two_outputs", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4","location":0},{"type":"vec4","location":1}]}`, "reflect outputs="},
		{"ps_wrong_output_location", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4","location":1}]}`, "reflect outputs="},
		{"ps_wrong_output_type", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec3","location":0}]}`, "reflect outputs="},
		{"vs_input_missing_location", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4"},{"type":"vec4","location":1},{"type":"vec4","location":2}]}`, "missing location"},
		{"ps_output_missing_location", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4"}]}`, "reflect outputs="},
		{"ubo_missing_set_binding", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ubos":[{"name":"_16_15","block_size":16}]}`, "missing set/binding"},
		{"ubo_missing_block_size", contract, `{"entryPoints":[{"name":"vs_glyph","mode":"vert"}],"inputs":[{"type":"vec4","location":0},{"type":"vec4","location":1},{"type":"vec4","location":2}],"ubos":[{"name":"_16_15","set":0,"binding":0}]}`, "missing block_size"},
		{"ps_wrong_sampler_type", psContract, `{"entryPoints":[{"name":"fs_image","mode":"frag"}],"outputs":[{"type":"vec4","location":0}],"separate_images":[{"type":"texture2D","name":"_14","set":0,"binding":1},{"type":"texture2D","name":"_16","set":1,"binding":0}],"separate_samplers":[{"type":"sampler_comparison","name":"_17","set":1,"binding":1}]}`, "want sampler"},
	}
	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateLayer1Reflection(tc.contract, []byte(tc.json))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestSHEXDecoderCustomDataAndForbiddenOpcodes(t *testing.T) {
	contract := expectedModuleContracts["vertex:vs_glyph"]
	var body []uint32
	// CUSTOMDATA=53 with length=4 (includes payload words).
	body = append(body, d3d10OpcodeCustomData, 4, 0x1234, 0x5678)
	// dcl_constantbuffer cb0[1] (dim=2, opType=6, reg=0, size=1).
	body = append(body, makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0, 1)...)
	// ret (opcode 62, len 1)
	body = append(body, (1<<24)|62)

	regs, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, body))
	if err != nil {
		t.Fatalf("valid SHEX failed: %v", err)
	}
	if !slices.Equal(regs, []string{"b0"}) {
		t.Fatalf("got regs %v, want [b0]", regs)
	}

	// All 7 forbidden resource declaration opcodes (156..162) must fail closed.
	for op := d3d11OpcodeDclUAVTyped; op <= d3d11OpcodeDclResourceStructure; op++ {
		bad := append([]uint32{(1 << 24) | op}, (1<<24)|62)
		_, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, bad))
		if err == nil || !strings.Contains(err.Error(), "forbidden SHEX") {
			t.Fatalf("opcode %d: got err=%v, want forbidden SHEX error", op, err)
		}
	}

	// Verify PS SHEX header and dcl_resource/dcl_sampler decoding too.
	psContract := expectedModuleContracts["fragment:fs_image"]
	var psBody []uint32
	psBody = append(psBody, makeDeclInst(d3d10OpcodeDclResource, d3d10OperandTypeResource, 1, 0, d3d10SBReturnTypeFloat4)...)
	psBody = append(psBody, makeDeclInst(d3d10OpcodeDclResource, d3d10OperandTypeResource, 1, 1, d3d10SBReturnTypeFloat4)...)
	psBody = append(psBody, makeDeclInst(d3d10OpcodeDclSampler, d3d10OperandTypeSampler, 1, 1)...)
	psBody = append(psBody, (1<<24)|62)
	psRegs, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, psBody))
	if err != nil {
		t.Fatalf("valid PS SHEX failed: %v", err)
	}
	if !slices.Equal(psRegs, []string{"s1", "t0", "t1"}) {
		t.Fatalf("got PS regs %v, want [s1 t0 t1]", psRegs)
	}

	// dcl_resource dimension, return type, length, dcl_sampler mode, and short constant buffer must fail closed.
	badResDim := append(makeRawDeclInst(d3d10OpcodeDclResource, 2, d3d10OperandTypeResource, 0, d3d10SBReturnTypeFloat4), (1<<24)|62)
	if _, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, badResDim)); err == nil || !strings.Contains(err.Error(), "invalid dimension") {
		t.Fatalf("expected non-TEXTURE2D dcl_resource rejection, got %v", err)
	}
	shortRes := append(makeRawDeclInst(d3d10OpcodeDclResource, d3d10SBResourceDimTexture2D, d3d10OperandTypeResource, 0), (1<<24)|62)
	if _, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, shortRes)); err == nil || !strings.Contains(err.Error(), "invalid return type") {
		t.Fatalf("expected 3-word dcl_resource rejection, got %v", err)
	}
	badResRet := append(makeRawDeclInst(d3d10OpcodeDclResource, d3d10SBResourceDimTexture2D, d3d10OperandTypeResource, 0, 0x4444), (1<<24)|62)
	if _, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, badResRet)); err == nil || !strings.Contains(err.Error(), "invalid return type") {
		t.Fatalf("expected non-float4 dcl_resource rejection, got %v", err)
	}
	badSampMode := append(makeRawDeclInst(d3d10OpcodeDclSampler, 1, d3d10OperandTypeSampler, 1), (1<<24)|62)
	if _, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, badSampMode)); err == nil || !strings.Contains(err.Error(), "invalid mode") {
		t.Fatalf("expected non-DEFAULT dcl_sampler rejection, got %v", err)
	}
	overlongCB := append(makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0, 1, 99), (1<<24)|62)
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, overlongCB)); err == nil || !strings.Contains(err.Error(), "invalid size encoding") {
		t.Fatalf("expected overlong dcl_constantbuffer rejection, got %v", err)
	}
	overlongRes := append(makeRawDeclInst(d3d10OpcodeDclResource, d3d10SBResourceDimTexture2D, d3d10OperandTypeResource, 0, d3d10SBReturnTypeFloat4, 99), (1<<24)|62)
	if _, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, overlongRes)); err == nil || !strings.Contains(err.Error(), "invalid return type") {
		t.Fatalf("expected overlong dcl_resource rejection, got %v", err)
	}
	overlongSamp := append(makeRawDeclInst(d3d10OpcodeDclSampler, 0, d3d10OperandTypeSampler, 1, 99), (1<<24)|62)
	if _, err := decodeSHEXRegisters(psContract, buildTestSHEX(shexProgramPS, overlongSamp)); err == nil || !strings.Contains(err.Error(), "unexpected trailing words") {
		t.Fatalf("expected overlong dcl_sampler rejection, got %v", err)
	}
	shortCBContract := contract
	shortCBContract.Resources = slices.Clone(contract.Resources)
	shortCBContract.Resources[0].MinCBBytes = 32
	if _, err := decodeSHEXRegisters(shortCBContract, buildTestSHEX(shexProgramVS, body)); err == nil || !strings.Contains(err.Error(), "size=16 bytes < min 32") {
		t.Fatalf("expected short SHEX cbuffer rejection, got %v", err)
	}

	// Unknown opcode > maxValidSM50Opcode must fail closed.
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, []uint32{(1 << 24) | (maxValidSM50Opcode + 1)})); err == nil || !strings.Contains(err.Error(), "unknown SM 5.0 opcode") {
		t.Fatalf("expected unknown opcode failure, got %v", err)
	}

	// Truncated CUSTOMDATA length and overflowing CUSTOMDATA must fail closed.
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, []uint32{d3d10OpcodeCustomData})); err == nil || !strings.Contains(err.Error(), "truncated CUSTOMDATA") {
		t.Fatalf("expected truncated CUSTOMDATA error, got %v", err)
	}
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, []uint32{d3d10OpcodeCustomData, 1})); err == nil || !strings.Contains(err.Error(), "invalid CUSTOMDATA") {
		t.Fatalf("expected invalid CUSTOMDATA error, got %v", err)
	}
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, []uint32{d3d10OpcodeCustomData, 99})); err == nil || !strings.Contains(err.Error(), "overflows SHEX") {
		t.Fatalf("expected overflow error, got %v", err)
	}

	// idx0Rep=4 (IMMEDIATE64_PLUS_RELATIVE) must not be truncated by a 2-bit mask.
	badIdx0OpTok := (uint32(2) << 20) | (d3d10OperandTypeCBuffer << 12) | (uint32(4) << 22)
	badIdx0 := []uint32{(4 << 24) | d3d10OpcodeDclConstantBuffer, badIdx0OpTok, 0, 1, (1 << 24) | 62}
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, badIdx0)); err == nil || !strings.Contains(err.Error(), "unsupported index encoding") {
		t.Fatalf("expected idx0Rep=4 rejection, got %v", err)
	}

	// dcl_constantbuffer must reject non-imm32 idx1Rep, missing size word, and zero size.
	badIdx1OpTok := (uint32(2) << 20) | (d3d10OperandTypeCBuffer << 12) | (uint32(1) << 25)
	badIdx1 := []uint32{(4 << 24) | d3d10OpcodeDclConstantBuffer, badIdx1OpTok, 0, 1, (1 << 24) | 62}
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, badIdx1)); err == nil || !strings.Contains(err.Error(), "invalid size encoding") {
		t.Fatalf("expected idx1Rep!=0 rejection, got %v", err)
	}
	missingSize := append(makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0), (1<<24)|62)
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, missingSize)); err == nil || !strings.Contains(err.Error(), "invalid size encoding") {
		t.Fatalf("expected missing cb size word rejection, got %v", err)
	}
	zeroSize := append(makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0, 0), (1<<24)|62)
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, zeroSize)); err == nil || !strings.Contains(err.Error(), "invalid size encoding") {
		t.Fatalf("expected zero cb size rejection, got %v", err)
	}

	// Duplicate register declaration (e.g. b0 declared twice) must fail closed.
	dupDecl := append(makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0, 1),
		makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0, 1)...)
	dupDecl = append(dupDecl, (1<<24)|62)
	if _, err := decodeSHEXRegisters(contract, buildTestSHEX(shexProgramVS, dupDecl)); err == nil || !strings.Contains(err.Error(), "duplicate SHEX declaration") {
		t.Fatalf("expected duplicate register declaration rejection, got %v", err)
	}
}

func TestDXBCContainerAllowlistRDEFAndSignatureLink(t *testing.T) {
	vsContract := expectedModuleContracts["vertex:vs_glyph"]
	isgn := buildTestSigChunk([]sigElement{
		{SemanticName: "TEXCOORD", SemanticIndex: 0, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0xF},
		{SemanticName: "TEXCOORD", SemanticIndex: 1, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0xF},
		{SemanticName: "TEXCOORD", SemanticIndex: 2, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0xF},
		{SemanticName: "SV_VertexID", SemanticIndex: 0, SystemValueType: d3dNameVertexID, ComponentType: d3dComponentUint32, Mask: 0x1},
	})
	osgn := buildTestSigChunk([]sigElement{
		{SemanticName: "TEXCOORD", SemanticIndex: 0, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0xF},
		{SemanticName: "SV_Position", SemanticIndex: 0, SystemValueType: d3dNamePosition, ComponentType: d3dComponentFloat32, Mask: 0xF},
	})
	shex := buildTestSHEX(shexProgramVS, append(makeDeclInst(d3d10OpcodeDclConstantBuffer, d3d10OperandTypeCBuffer, 2, 0, 1), (1<<24)|62))

	validDXBC := buildTestDXBC([]struct {
		fourCC string
		data   []byte
	}{
		{"ISGN", isgn},
		{"OSGN", osgn},
		{"SHEX", shex},
	})
	gotISGN, gotOSGN, gotRegs, err := validateStrippedDXBC(vsContract, validDXBC)
	if err != nil {
		t.Fatalf("valid stripped DXBC rejected: %v", err)
	}
	if !slices.Equal(gotRegs, []string{"b0"}) || len(gotISGN) != 4 || len(gotOSGN) != 2 {
		t.Fatalf("unexpected decoded DXBC result: regs=%v isgn=%d osgn=%d", gotRegs, len(gotISGN), len(gotOSGN))
	}

	// Extra RDEF/STAT chunk violates strict [ISGN SHEX OSGN] allowlist.
	extraChunk := buildTestDXBC([]struct {
		fourCC string
		data   []byte
	}{
		{"RDEF", buildTestRDEF(rdefProgramVS, "_16_15", 16, "_16_15", d3dSITBuffer, 0, 1, rdefBindSizeSM50)},
		{"ISGN", isgn},
		{"OSGN", osgn},
		{"SHEX", shex},
	})
	if _, _, _, err := validateStrippedDXBC(vsContract, extraChunk); err == nil || !strings.Contains(err.Error(), "ISGN SHEX OSGN") {
		t.Fatalf("expected chunk allowlist rejection, got %v", err)
	}

	// Unstripped RDEF validation matches reflectName and rejects mismatched name or SM 5.1 bindSize.
	bindings := []reflectedBinding{{Set: 0, Binding: 0, Role: "viewport", Kind: resKindCBuffer, Register: "b0", BindPoint: 0, ReflectName: "_16_15", MinCBBytes: 16}}
	if err := validateUnstrippedRDEF(vsContract, bindings, extraChunk); err != nil {
		t.Fatalf("valid RDEF rejected: %v", err)
	}
	badRDEF := buildTestDXBC([]struct {
		fourCC string
		data   []byte
	}{
		{"RDEF", buildTestRDEF(rdefProgramVS, "_wrong", 16, "_wrong", d3dSITBuffer, 0, 1, rdefBindSizeSM50)},
	})
	if err := validateUnstrippedRDEF(vsContract, bindings, badRDEF); err == nil || !strings.Contains(err.Error(), "unexpected binding name") {
		t.Fatalf("expected reflectName mismatch rejection, got %v", err)
	}

	// SV_InstanceID, nonzero SV_VertexID index, widened SV_VertexID mask, and narrowed TEXCOORD mask must be rejected in VS ISGN.
	instISGN := []sigElement{{SemanticName: "SV_InstanceID", SystemValueType: d3dNameInstanceID, ComponentType: d3dComponentUint32, Mask: 0x1}}
	if err := validateVertexISGN("vertex:vs_glyph", instISGN, 0); err == nil || !strings.Contains(err.Error(), "SV_InstanceID") {
		t.Fatalf("expected SV_InstanceID rejection, got %v", err)
	}
	badVidIdx := []sigElement{{SemanticName: "SV_VertexID", SemanticIndex: 1, SystemValueType: d3dNameVertexID, ComponentType: d3dComponentUint32, Mask: 0x1}}
	if err := validateVertexISGN("vertex:vs_glyph", badVidIdx, 0); err == nil || !strings.Contains(err.Error(), "idx=1") {
		t.Fatalf("expected nonzero SV_VertexID SemanticIndex rejection, got %v", err)
	}
	badVidMask := []sigElement{{SemanticName: "SV_VertexID", SystemValueType: d3dNameVertexID, ComponentType: d3dComponentUint32, Mask: 0x3}}
	if err := validateVertexISGN("vertex:vs_glyph", badVidMask, 0); err == nil || !strings.Contains(err.Error(), "mask=0x3") {
		t.Fatalf("expected SV_VertexID mask rejection, got %v", err)
	}
	badTexMask := []sigElement{
		{SemanticName: "TEXCOORD", SemanticIndex: 0, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0x7},
		{SemanticName: "SV_VertexID", SystemValueType: d3dNameVertexID, ComponentType: d3dComponentUint32, Mask: 0x1},
	}
	if err := validateVertexISGN("vertex:vs_glyph", badTexMask, 1); err == nil || !strings.Contains(err.Error(), "TEXCOORD0 mask=0x7") {
		t.Fatalf("expected TEXCOORD mask rejection, got %v", err)
	}

	// Fragment OSGN validation through validateStrippedDXBC.
	psContract := expectedModuleContracts["fragment:fs_atlas"]
	psISGN := buildTestSigChunk([]sigElement{
		{SemanticName: "TEXCOORD", SemanticIndex: 0, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0x3},
	})
	psSHEX := buildTestSHEX(shexProgramPS, append(makeDeclInst(d3d10OpcodeDclResource, d3d10OperandTypeResource, 1, 0, d3d10SBReturnTypeFloat4), (1<<24)|62))
	makePSDXBC := func(elems []sigElement) []byte {
		return buildTestDXBC([]struct {
			fourCC string
			data   []byte
		}{
			{"ISGN", psISGN},
			{"OSGN", buildTestSigChunk(elems)},
			{"SHEX", psSHEX},
		})
	}
	goodTarget := sigElement{SemanticName: "SV_Target", SemanticIndex: 0, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Register: 0, Mask: 0xF}
	if _, _, _, err := validateStrippedDXBC(psContract, makePSDXBC([]sigElement{goodTarget})); err != nil {
		t.Fatalf("valid stripped PS DXBC rejected: %v", err)
	}
	psOSGNBad := []struct {
		name  string
		elems []sigElement
		want  string
	}{
		{"empty_osgn", nil, "PS OSGN len=0"},
		{"two_targets", []sigElement{goodTarget, {SemanticName: "SV_Target", SemanticIndex: 1, ComponentType: d3dComponentFloat32, Register: 1, Mask: 0xF}}, "PS OSGN len=2"},
		{"wrong_semantic", []sigElement{{SemanticName: "SV_Depth", ComponentType: d3dComponentFloat32, Mask: 0xF}}, "unexpected PS OSGN"},
		{"wrong_index", []sigElement{{SemanticName: "SV_Target", SemanticIndex: 1, ComponentType: d3dComponentFloat32, Mask: 0xF}}, "unexpected PS OSGN"},
		{"wrong_sv", []sigElement{{SemanticName: "SV_Target", SystemValueType: d3dNamePosition, ComponentType: d3dComponentFloat32, Mask: 0xF}}, "unexpected PS OSGN"},
		{"wrong_comp", []sigElement{{SemanticName: "SV_Target", ComponentType: d3dComponentUint32, Mask: 0xF}}, "unexpected PS OSGN"},
		{"wrong_reg", []sigElement{{SemanticName: "SV_Target", ComponentType: d3dComponentFloat32, Register: 1, Mask: 0xF}}, "unexpected PS OSGN"},
		{"wrong_mask", []sigElement{{SemanticName: "SV_Target", ComponentType: d3dComponentFloat32, Mask: 0x7}}, "unexpected PS OSGN"},
	}
	for _, tc := range psOSGNBad {
		t.Run("ps_osgn_"+tc.name, func(t *testing.T) {
			if _, _, _, err := validateStrippedDXBC(psContract, makePSDXBC(tc.elems)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}

	// PS ISGN subset check: succeeds when covered, fails when missing or under-masked.
	psGood := []sigElement{{SemanticName: "TEXCOORD", SemanticIndex: 0, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0x3}}
	if err := validatePipelineSignatureLink("quad", gotOSGN, psGood); err != nil {
		t.Fatalf("subset PS ISGN rejected: %v", err)
	}
	psMissing := []sigElement{{SemanticName: "TEXCOORD", SemanticIndex: 9, SystemValueType: d3dNameUndefined, ComponentType: d3dComponentFloat32, Mask: 0x1}}
	if err := validatePipelineSignatureLink("quad", gotOSGN, psMissing); err == nil || !strings.Contains(err.Error(), "not covered by VS OSGN") {
		t.Fatalf("expected missing semantic link failure, got %v", err)
	}
}

func TestParseDisassemblyRegisters(t *testing.T) {
	asm := `
// Generated by Microsoft HLSL Shader Compiler
ps_5_0
dcl_constantbuffer CB0[1], immediateIndexed
dcl_sampler s1, mode_default
dcl_resource_texture2d (float,float,float,float) t0
dcl_resource_texture2d (float,float,float,float) t1
ret
`
	regs, err := parseDisassemblyRegisters(asm)
	if err != nil {
		t.Fatalf("parseDisassemblyRegisters failed: %v", err)
	}
	if !slices.Equal(regs, []string{"b0", "s1", "t0", "t1"}) {
		t.Fatalf("got %v, want [b0 s1 t0 t1]", regs)
	}
	if _, err := parseDisassemblyRegisters("dcl_uav_typed_texture2d (float,float,float,float) u0\n"); err == nil {
		t.Fatal("expected forbidden declaration rejection")
	}
}

func loadRepoAssetsMapFS(t *testing.T, root string) fstest.MapFS {
	t.Helper()
	m := make(fstest.MapFS)
	addFile := func(rel string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		m[rel] = &fstest.MapFile{Data: data}
	}
	addDir := func(rel string) {
		t.Helper()
		dir := filepath.Join(root, filepath.FromSlash(rel))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", rel, err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			addFile(rel + "/" + e.Name())
		}
	}
	addFile("internal/gpu/pipeline.go")
	addFile(spvDigestFileRel)
	addFile(spvSourceFileRel)
	addFile(dxbcDigestGenRel)
	addFile(hlslManifestRel)
	addFile(dxbcManifestRel)
	addDir(hlslOutDirRel)
	addDir(dxbcOutDirRel)
	return m
}

func cloneMapFS(src fstest.MapFS) fstest.MapFS {
	dst := make(fstest.MapFS, len(src))
	for k, v := range src {
		dst[k] = &fstest.MapFile{Data: bytes.Clone(v.Data)}
	}
	return dst
}

func TestCheckDXBCSyncRealRepoAssetsIfPresent(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dxbcManifestRel))); os.IsNotExist(err) {
		t.Skip("dxbc_manifest.json not yet generated")
	}
	base := loadRepoAssetsMapFS(t, root)
	if err := checkDXBCSync(base); err != nil {
		t.Fatalf("checkDXBCSync failed: %v", err)
	}

	// [P1-6] Tampering a single SPIR-V word in shaders_spv_linux_gen.go must fail checkDXBCSync.
	t.Run("tampered_spv_word", func(t *testing.T) {
		fsys := cloneMapFS(base)
		orig := string(fsys[spvSourceFileRel].Data)
		mut := strings.Replace(orig, "0x07230203", "0x07230204", 1)
		if mut == orig {
			t.Fatal("failed to locate SPIR-V magic word to mutate")
		}
		fsys[spvSourceFileRel].Data = []byte(mut)
		if err := checkDXBCSync(fsys); err == nil || !strings.Contains(err.Error(), "SPIR-V SHA-256 mismatch") {
			t.Fatalf("expected SPIR-V mismatch, got %v", err)
		}
	})

	// [P1-7] HLSL manifest metadata tampering must fail checkDXBCSync.
	hlslCases := []struct {
		name   string
		mutate func(*hlslManifest)
		want   string
	}{
		{"schema_version", func(m *hlslManifest) { m.SchemaVersion = 2 }, "schema_version"},
		{"empty_revision", func(m *hlslManifest) { m.SpirvCrossRevision = "" }, "spirv_cross_revision"},
		{"bad_binary_sha", func(m *hlslManifest) { m.SpirvCrossBinarySHA = "XYZ" }, "spirv_cross_binary_sha256"},
		{"missing_module", func(m *hlslManifest) { m.Modules = m.Modules[:len(m.Modules)-1] }, "module count"},
		{"duplicate_module", func(m *hlslManifest) { m.Modules[1] = m.Modules[0] }, "duplicate module"},
		{"tampered_binding_role", func(m *hlslManifest) { m.Modules[0].Bindings[0].Role = "wrong" }, "metadata mismatch"},
	}
	for _, tc := range hlslCases {
		t.Run("hlsl_"+tc.name, func(t *testing.T) {
			fsys := cloneMapFS(base)
			var m hlslManifest
			if err := json.Unmarshal(fsys[hlslManifestRel].Data, &m); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&m)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			fsys[hlslManifestRel].Data = raw
			if err := checkDXBCSync(fsys); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}

	// [P1-7] DXBC manifest metadata tampering must fail checkDXBCSync.
	dxbcCases := []struct {
		name   string
		mutate func(*dxbcBuildReport)
		want   string
	}{
		{"schema_version", func(r *dxbcBuildReport) { r.SchemaVersion = 9 }, "schema_version"},
		{"compile_opt_flags", func(r *dxbcBuildReport) { r.CompileOptFlags = 0 }, "compile_opt_flags"},
		{"empty_dll_path", func(r *dxbcBuildReport) { r.CompilerDLLPath = "" }, "compiler DLL metadata"},
		{"bad_bytes", func(r *dxbcBuildReport) { r.Modules[0].Bytes++ }, "bytes="},
		{"bad_attr_count", func(r *dxbcBuildReport) { r.Modules[0].AttrCount = 7 }, "attr_count="},
	}
	for _, tc := range dxbcCases {
		t.Run("dxbc_"+tc.name, func(t *testing.T) {
			fsys := cloneMapFS(base)
			var r dxbcBuildReport
			if err := json.Unmarshal(fsys[dxbcManifestRel].Data, &r); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&r)
			raw, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			fsys[dxbcManifestRel].Data = raw
			if err := checkDXBCSync(fsys); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
	var _ fs.FS = base

	// [P1-3] Tampering HLSL content (and matching manifest SHA) must still fail validateHLSLSM50 in checkDXBCSync.
	hlslTamperCases := []struct {
		name   string
		mutate func(string) string
		want   string
	}{
		{"register_space", func(s string) string { return strings.Replace(s, "register(s1)", "register(s1, space1)", 1) }, "register space"},
		{"uniform_unbound_resource", func(s string) string { return s + "\nuniform Texture2D<float4> _evil;\n" }, "missing register binding"},
		{"duplicate_register", func(s string) string { return s + "\nSamplerState _dup : register(s1);\n" }, "duplicate HLSL register"},
	}
	for _, tc := range hlslTamperCases {
		t.Run("hlsl_sm50_"+tc.name, func(t *testing.T) {
			fsys := cloneMapFS(base)
			var m hlslManifest
			if err := json.Unmarshal(fsys[hlslManifestRel].Data, &m); err != nil {
				t.Fatal(err)
			}
			var target *hlslModuleSpec
			for i := range m.Modules {
				if m.Modules[i].Stage == stageFragment && m.Modules[i].Entry == "fs_image" {
					target = &m.Modules[i]
					break
				}
			}
			if target == nil {
				t.Fatal("missing fragment:fs_image in hlsl_manifest")
			}
			hlslPath := hlslOutDirRel + "/" + target.File
			mut := []byte(tc.mutate(string(fsys[hlslPath].Data)))
			fsys[hlslPath].Data = mut
			target.SHA256 = sha256Hex(mut)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			fsys[hlslManifestRel].Data = raw
			if err := checkDXBCSync(fsys); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected checkDXBCSync error containing %q, got %v", tc.want, err)
			}
		})
	}

	// Tampering a real DXBC chunk (and updating manifest/digest hashes in MapFS) must fail checkDXBCSync.
	t.Run("dxbc_tampered_ps_osgn_mask", func(t *testing.T) {
		fsys := cloneMapFS(base)
		var r dxbcBuildReport
		if err := json.Unmarshal(fsys[dxbcManifestRel].Data, &r); err != nil {
			t.Fatal(err)
		}
		blobs := make(map[string][]byte, len(r.Modules))
		var target *dxbcModuleSpec
		for i := range r.Modules {
			mod := &r.Modules[i]
			p := dxbcOutDirRel + "/" + mod.File
			data := bytes.Clone(fsys[p].Data)
			if mod.Stage == stageFragment && mod.Entry == "fs_image" {
				c, err := parseDXBCContainer(data)
				if err != nil {
					t.Fatal(err)
				}
				mutated := false
				for _, ch := range c.chunks {
					if ch.fourCC == "OSGN" {
						// Byte 8+20 is element[0].Mask (SV_Target0).
						data[ch.offset+8+8+20] = 0x7
						mutated = true
					}
				}
				if !mutated {
					t.Fatal("OSGN chunk not found in fragment_fs_image.dxbc")
				}
				fsys[p].Data = data
				mod.SHA256 = sha256Hex(data)
				mod.Bytes = len(data)
				target = mod
			}
			blobs[mod.Stage+":"+mod.Entry] = data
		}
		if target == nil {
			t.Fatal("missing fragment:fs_image in dxbc_manifest")
		}
		oldDXBC := r.ExpectedDXBCSHA256
		r.ExpectedDXBCSHA256 = canonicalDXBCSHA256(blobs)
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		fsys[dxbcManifestRel].Data = raw
		digestSrc := strings.Replace(string(fsys[dxbcDigestGenRel].Data), oldDXBC, r.ExpectedDXBCSHA256, 1)
		fsys[dxbcDigestGenRel].Data = []byte(digestSrc)
		if err := checkDXBCSync(fsys); err == nil || !strings.Contains(err.Error(), "unexpected PS OSGN") {
			t.Fatalf("expected PS OSGN rejection from checkDXBCSync, got %v", err)
		}
	})
}

func TestValidateUnstrippedRDEFNegatives(t *testing.T) {
	vsContract := expectedModuleContracts["vertex:vs_glyph"]
	vsBindings := []reflectedBinding{{Set: 0, Binding: 0, Role: "viewport", Kind: resKindCBuffer, Register: "b0", BindPoint: 0, ReflectName: "_16_15", MinCBBytes: 16}}
	psContract := expectedModuleContracts["fragment:fs_atlas"]
	psBindings := []reflectedBinding{{Set: 1, Binding: 0, Role: "tex", Kind: resKindTexture, Register: "t0", BindPoint: 0, ReflectName: "_11"}}
	psImgContract := expectedModuleContracts["fragment:fs_image"]
	psImgBindings := []reflectedBinding{
		{Set: 0, Binding: 1, Role: "mask_tex", Kind: resKindTexture, Register: "t1", BindPoint: 1, ReflectName: "_14"},
		{Set: 1, Binding: 0, Role: "tex", Kind: resKindTexture, Register: "t0", BindPoint: 0, ReflectName: "_16"},
		{Set: 1, Binding: 1, Role: "samp", Kind: resKindSampler, Register: "s1", BindPoint: 1, ReflectName: "_17"},
	}

	wrap := func(rdef []byte) []byte {
		return buildTestDXBC([]struct {
			fourCC string
			data   []byte
		}{{"RDEF", rdef}})
	}

	validVS := buildTestRDEFEx(testRDEFOpts{
		progType: rdefProgramVS,
		cbs:      []testRDEFCB{{name: "_16_15", bytes: 16}},
		binds:    []testRDEFBind{{name: "_16_15", inType: d3dSITBuffer, bindPoint: 0, bindNum: 1}},
	})
	if err := validateUnstrippedRDEF(vsContract, vsBindings, wrap(validVS)); err != nil {
		t.Fatalf("valid VS RDEF rejected: %v", err)
	}
	validPS := buildTestRDEFEx(testRDEFOpts{
		progType: rdefProgramPS,
		binds:    []testRDEFBind{{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 0, bindNum: 1}},
	})
	if err := validateUnstrippedRDEF(psContract, psBindings, wrap(validPS)); err != nil {
		t.Fatalf("valid PS RDEF rejected: %v", err)
	}

	cases := []struct {
		name     string
		contract moduleContract
		bindings []reflectedBinding
		rdef     []byte
		want     string
	}{
		{
			name:     "sm51_bind_size_40",
			contract: vsContract,
			bindings: vsBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramVS, bindStructSize: 40,
				cbs:   []testRDEFCB{{name: "_16_15", bytes: 16}},
				binds: []testRDEFBind{{name: "_16_15", inType: d3dSITBuffer, bindPoint: 0, bindNum: 1}},
			}),
			want: "resBindStructSize=40",
		},
		{
			name:     "cb_off_overlaps_header",
			contract: vsContract,
			bindings: vsBindings,
			rdef: func() []byte {
				b := bytes.Clone(validVS)
				binary.LittleEndian.PutUint32(b[4:8], 40)
				return b
			}(),
			want: "CB table offset=40 overlaps header",
		},
		{
			name:     "duplicate_cb_name",
			contract: vsContract,
			bindings: vsBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramVS,
				cbs:      []testRDEFCB{{name: "_16_15", bytes: 16}, {name: "_16_15", bytes: 16}},
				binds:    []testRDEFBind{{name: "_16_15", inType: d3dSITBuffer, bindPoint: 0, bindNum: 1}},
			}),
			want: "duplicate constant buffer name",
		},
		{
			name:     "bind_off_overlaps_header",
			contract: psContract,
			bindings: psBindings,
			rdef: func() []byte {
				b := bytes.Clone(validPS)
				binary.LittleEndian.PutUint32(b[12:16], 40)
				return b
			}(),
			want: "bind table offset=40 overlaps header",
		},
		{
			name:     "duplicate_bind_name",
			contract: psContract,
			bindings: []reflectedBinding{
				{Set: 1, Binding: 0, Role: "tex", Kind: resKindTexture, Register: "t0", BindPoint: 0, ReflectName: "_11"},
				{Set: 0, Binding: 1, Role: "mask_tex", Kind: resKindTexture, Register: "t1", BindPoint: 1, ReflectName: "_13"},
			},
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				binds: []testRDEFBind{
					{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 0, bindNum: 1},
					{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 1, bindNum: 1},
				},
			}),
			want: "duplicate binding name",
		},
		{
			name:     "orphan_cb_in_ps",
			contract: psContract,
			bindings: psBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				cbs:      []testRDEFCB{{name: "_orphan", bytes: 16}},
				binds:    []testRDEFBind{{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 0, bindNum: 1}},
			}),
			want: "constant buffer count=1, want 0",
		},
		{
			name:     "cb_name_mismatch_missing",
			contract: vsContract,
			bindings: vsBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramVS,
				cbs:      []testRDEFCB{{name: "_other", bytes: 16}},
				binds:    []testRDEFBind{{name: "_16_15", inType: d3dSITBuffer, bindPoint: 0, bindNum: 1}},
			}),
			want: "present=false",
		},
		{
			name:     "short_cb_size",
			contract: vsContract,
			bindings: vsBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramVS,
				cbs:      []testRDEFCB{{name: "_16_15", bytes: 8}},
				binds:    []testRDEFBind{{name: "_16_15", inType: d3dSITBuffer, bindPoint: 0, bindNum: 1}},
			}),
			want: "size=8 (present=true) < min 16",
		},
		{
			name:     "texture_wrong_ret_type",
			contract: psContract,
			bindings: psBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				binds:    []testRDEFBind{{name: "_11", inType: d3dSITTexture, retType: 1, dim: d3dSRVDimTexture2D, bindPoint: 0, bindNum: 1}},
			}),
			want: "retType=1 dim=4",
		},
		{
			name:     "texture_wrong_dim",
			contract: psContract,
			bindings: psBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				binds:    []testRDEFBind{{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: 2, bindPoint: 0, bindNum: 1}},
			}),
			want: "retType=5 dim=2",
		},
		{
			name:     "wrong_bind_count",
			contract: psContract,
			bindings: psBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				binds:    []testRDEFBind{{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 0, bindNum: 2}},
			}),
			want: "count=2",
		},
		{
			name:     "wrong_bind_point",
			contract: psContract,
			bindings: psBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				binds:    []testRDEFBind{{name: "_11", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 3, bindNum: 1}},
			}),
			want: "point=3",
		},
		{
			name:     "comparison_sampler_flag",
			contract: psImgContract,
			bindings: psImgBindings,
			rdef: buildTestRDEFEx(testRDEFOpts{
				progType: rdefProgramPS,
				binds: []testRDEFBind{
					{name: "_14", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 1, bindNum: 1},
					{name: "_16", inType: d3dSITTexture, retType: d3dReturnTypeFloat, dim: d3dSRVDimTexture2D, bindPoint: 0, bindNum: 1},
					{name: "_17", inType: d3dSITSampler, bindPoint: 1, bindNum: 1, flags: d3dSIFComparisonSampler},
				},
			}),
			want: "D3D_SIF_COMPARISON_SAMPLER",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateUnstrippedRDEF(tc.contract, tc.bindings, wrap(tc.rdef))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestValidateHLSLSM50Negatives(t *testing.T) {
	psContract := expectedModuleContracts["fragment:fs_image"]
	validPS := `
Texture2D<float4> _14 : register(t1);
Texture2D<float4> _16 : register(t0);
SamplerState _17 : register(s1);
float4 main() : SV_Target0 { return _16.SampleLevel(_17, float2(0, 0), 0); }
`
	if err := validateHLSLSM50(psContract, []byte(validPS)); err != nil {
		t.Fatalf("valid PS rejected: %v", err)
	}
	// Static helper declarations remain ignored, and all 13 checked-in HLSL assets
	// must satisfy the strict canonical ASCII contract without preprocessing.
	if err := validateHLSLSM50(psContract, []byte("static Texture2D<float4> _local;\n"+validPS)); err != nil {
		t.Fatalf("valid PS with static resource rejected: %v", err)
	}
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	for _, contract := range sortedModuleContracts() {
		p := filepath.Join(root, filepath.FromSlash(hlslOutDirRel+"/"+contract.hlslFileName()))
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if err := validateHLSLSM50(contract, raw); err != nil {
			t.Fatalf("real asset %s rejected: %v", contract.canonicalKey(), err)
		}
	}
	validVS := `
cbuffer _15_14 : register(b0) { float4 v; };
struct SPIRV_Cross_Input { float4 a : TEXCOORD0; float4 b : TEXCOORD1; float4 c : TEXCOORD2; uint id : SV_VertexID; };
float4 main(SPIRV_Cross_Input i) : SV_Position { return i.a; }
`
	vsContract := expectedModuleContracts["vertex:vs_glyph"]
	if err := validateHLSLSM50(vsContract, []byte(validVS)); err != nil {
		t.Fatalf("valid VS rejected: %v", err)
	}
	cases := []struct {
		name     string
		contract moduleContract
		src      string
		want     string
	}{
		{"hash_directive", psContract, "#pragma warning(disable: 1234)\n" + validPS, "disallowed token character '#'"},
		{"define_directive", psContract, "#define FOO 1\n" + validPS, "disallowed token character '#'"},
		{"backslash", psContract, validPS + "\nuniform \\\nTexture2D<float4> _evil;\n", "disallowed token character '\\\\'"},
		{"double_quote", psContract, validPS + "\n#include \"evil.hlsl\"\n", "disallowed token character '#'"},
		{"double_quote_only", psContract, validPS + "\n\"x\"\n", "disallowed token character '\"'"},
		{"single_quote", psContract, validPS + "\n'x'\n", "disallowed token character '\\''"},
		{"line_comment", psContract, "// comment\n" + validPS, "disallowed sequence \"//\""},
		{"block_comment_open", psContract, "/* comment */" + validPS, "disallowed sequence \"/*\""},
		{"block_comment_close", psContract, "*/" + validPS, "disallowed sequence \"*/\""},
		{"trigraph_prefix", psContract, validPS + "\nint a = 1 ?? 2;\n", "disallowed sequence \"??\""},
		{"digraph_hash", psContract, validPS + "\n%:pragma\n", "disallowed sequence \"%:\""},
		{"crlf_byte", psContract, strings.Replace(validPS, "\n", "\r\n", 1), "disallowed byte 0x0d"},
		{"utf8_bom", psContract, "\xef\xbb\xbf" + validPS, "disallowed byte 0xef"},
		{"vtab_byte", psContract, "\v" + validPS, "disallowed byte 0x0b"},
		{"ff_byte", psContract, "\f" + validPS, "disallowed byte 0x0c"},
		{"nul_byte", psContract, "\x00" + validPS, "disallowed byte 0x00"},
		{"non_ascii_byte", psContract, validPS + "\x80", "disallowed byte 0x80"},
		{"unbalanced_rparen", psContract, validPS + "\nvoid f(){ ) }\n", "unbalanced ')'"},
		{"unbalanced_rbrace", psContract, validPS + "\n}\n", "unbalanced '}'"},
		{"unclosed_paren", psContract, validPS + "\nvoid f( {\n", "unclosed delimiter"},
		{"unclosed_brace", psContract, validPS + "\nvoid f() {\n", "unclosed delimiter"},
		{"comma_multi_resource", psContract, validPS + "\nTexture2D<float4> _a, _b : register(t2);\n", "disallowed comma"},
		{"malformed_register", psContract, validPS + "\nSamplerState _bad : register(c0);\n", "missing register binding"},
		{"malformed_register_non_resource", psContract, validPS + "\nint x : register(c0);\n", "malformed register"},
		{"register_space", psContract, strings.Replace(validPS, "register(s1)", "register(s1, space1)", 1), "register space"},
		{"naga_sampler_heap_mixed_case", psContract, validPS + "\nSamplerState NagaSamplerHeap : register(s2);\n", "nagaSamplerHeap"},
		{"sampler_comparison_scalar", psContract, strings.Replace(validPS, "SamplerState _17 : register(s1);", "SamplerComparisonState _17 : register(s1);", 1), "SamplerComparisonState"},
		{"sampler_comparison_array", psContract, strings.Replace(validPS, "SamplerState _17 : register(s1);", "SamplerComparisonState _17[2] : register(s1);", 1), "SamplerComparisonState"},
		{"shared_qualifier", psContract, validPS + "\nshared float4 _s;\n", "shared qualifier"},
		{"rasterizer_ordered", psContract, validPS + "\nRasterizerOrderedTexture2D<float4> _r : register(u0);\n", "RasterizerOrdered"},
		{"sampler_array", psContract, strings.Replace(validPS, "SamplerState _17 : register(s1);", "SamplerState _17[2] : register(s1);", 1), "SamplerState array"},
		{"sampler_dynamic_index", psContract, strings.Replace(validPS, "_16.SampleLevel(_17,", "_16.SampleLevel(_17[0],", 1), "sampler indexing"},
		{"uniform_unbound", psContract, validPS + "\nuniform Texture2D<float4> _u;\n", "missing register binding"},
		{"globallycoherent_unbound", psContract, validPS + "\ngloballycoherent RWTexture2D<float4> _u;\n", "missing register binding"},
		{"extern_row_major_unbound", psContract, validPS + "\nextern row_major cbuffer _u { float4 x; };\n", "missing register binding"},
		{"column_major_precise_groupshared_unbound", psContract, validPS + "\ncolumn_major precise groupshared Buffer<float4> _u;\n", "missing register binding"},
		{"duplicate_register", psContract, validPS + "\nSamplerState _dup : register(s1);\n", "duplicate HLSL register"},
		{"extra_register", psContract, validPS + "\nSamplerState _extra : register(s2);\n", "register set mismatch"},
		{"missing_register", psContract, strings.Replace(validPS, "SamplerState _17 : register(s1);", "", 1), "register set mismatch"},
		{"unbound_resource", psContract, validPS + "\nTexture2D<float4> unbound;\n", "missing register binding"},
		{"missing_main", psContract, strings.Replace(validPS, "main()", "not_main()", 1), "missing entry point"},
		{"sv_instanceid", psContract, validPS + "\nuint id : SV_InstanceID;\n", "SV_InstanceID"},
		{"duplicate_cross_input_ps", psContract, validPS + "\nstruct SPIRV_Cross_Input { float4 a : SV_Position; };\nstruct SPIRV_Cross_Input { float4 b : SV_Position; };\n", "at most 1 SPIRV_Cross_Input"},
		{"missing_cross_input_vs", vsContract, strings.Replace(validVS, "SPIRV_Cross_Input", "OtherInput", 1), "expected exactly 1 SPIRV_Cross_Input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateHLSLSM50(tc.contract, []byte(tc.src))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}
