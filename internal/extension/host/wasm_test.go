package host

import (
	"bytes"
	"encoding/binary"
)

type wasmImport struct {
	module  string
	name    string
	kind    byte
	typeIdx uint32
}

type wasmFunc struct {
	typeIdx uint32
	body    []byte
}

type wasmExport struct {
	name  string
	kind  byte
	index uint32
}

type wasmData struct {
	offset uint32
	data   []byte
}

type wasmBuilder struct {
	types       [][]byte
	imports     []wasmImport
	funcImports int
	funcs       []wasmFunc
	memoryPages uint32
	exports     []wasmExport
	data        []wasmData
}

func (b *wasmBuilder) addType(params, results []byte) uint32 {
	encoded := []byte{0x60, byte(len(params))}
	encoded = append(encoded, params...)
	encoded = append(encoded, byte(len(results)))
	encoded = append(encoded, results...)
	b.types = append(b.types, encoded)

	return uint32(len(b.types) - 1)
}

func (b *wasmBuilder) importFunc(module, name string, params, results []byte) int {
	typeIdx := b.addType(params, results)
	index := b.funcImports
	b.imports = append(b.imports, wasmImport{module: module, name: name, kind: 0, typeIdx: typeIdx})
	b.funcImports++

	return index
}

func (b *wasmBuilder) importMemory(module, name string) {
	b.imports = append(b.imports, wasmImport{module: module, name: name, kind: 2})
}

func (b *wasmBuilder) addFunc(params, results, body []byte) int {
	typeIdx := b.addType(params, results)
	b.funcs = append(b.funcs, wasmFunc{typeIdx: typeIdx, body: body})

	return b.funcImports + len(b.funcs) - 1
}

func (b *wasmBuilder) exportFunc(name string, index int) {
	b.exports = append(b.exports, wasmExport{name: name, kind: 0, index: uint32(index)})
}

func (b *wasmBuilder) exportMemory(name string) {
	b.exports = append(b.exports, wasmExport{name: name, kind: 2, index: 0})
}

func (b *wasmBuilder) addData(offset uint32, data []byte) {
	b.data = append(b.data, wasmData{offset: offset, data: data})
}

func encodeULEB(value uint32) []byte {
	var out []byte
	for {
		current := byte(value & 0x7f)
		value >>= 7
		if value != 0 {
			current |= 0x80
		}

		out = append(out, current)
		if value == 0 {
			return out
		}
	}
}

func encodeSLEB64(value int64) []byte {
	var out []byte
	for {
		current := byte(value & 0x7f)
		value >>= 7
		done := (value == 0 && current&0x40 == 0) || (value == -1 && current&0x40 != 0)
		if !done {
			current |= 0x80
		}

		out = append(out, current)
		if done {
			return out
		}
	}
}

func encodeSLEB32(value int32) []byte {
	var out []byte
	for {
		current := byte(value & 0x7f)
		value >>= 7
		done := (value == 0 && current&0x40 == 0) || (value == -1 && current&0x40 != 0)
		if !done {
			current |= 0x80
		}

		out = append(out, current)
		if done {
			return out
		}
	}
}

func opI32Const(value int32) []byte {
	return append([]byte{0x41}, encodeSLEB32(value)...)
}

func opI64Const(value int64) []byte {
	return append([]byte{0x42}, encodeSLEB64(value)...)
}

func opCall(index int) []byte {
	return append([]byte{0x10}, encodeULEB(uint32(index))...)
}

func appendOps(parts ...[]byte) []byte {
	var out []byte
	for _, part := range parts {
		out = append(out, part...)
	}

	return out
}

func encodeName(name string) []byte {
	out := encodeULEB(uint32(len(name)))

	return append(out, name...)
}

func encodeSection(id byte, content []byte) []byte {
	out := []byte{id}
	out = append(out, encodeULEB(uint32(len(content)))...)
	out = append(out, content...)

	return out
}

func (b *wasmBuilder) build() []byte {
	var out bytes.Buffer
	out.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})

	if len(b.types) > 0 {
		section := encodeULEB(uint32(len(b.types)))
		for _, current := range b.types {
			section = append(section, current...)
		}

		out.Write(encodeSection(1, section))
	}

	if len(b.imports) > 0 {
		section := encodeULEB(uint32(len(b.imports)))
		for _, current := range b.imports {
			section = append(section, encodeName(current.module)...)
			section = append(section, encodeName(current.name)...)
			section = append(section, current.kind)
			if current.kind == 0 {
				section = append(section, encodeULEB(current.typeIdx)...)
			} else if current.kind == 2 {
				section = append(section, 0x00, 0x01)
			}
		}

		out.Write(encodeSection(2, section))
	}

	if len(b.funcs) > 0 {
		section := encodeULEB(uint32(len(b.funcs)))
		for _, current := range b.funcs {
			section = append(section, encodeULEB(current.typeIdx)...)
		}

		out.Write(encodeSection(3, section))
	}

	if b.memoryPages > 0 {
		section := []byte{0x01, 0x00}
		section = append(section, encodeULEB(b.memoryPages)...)
		out.Write(encodeSection(5, section))
	}

	if len(b.exports) > 0 {
		section := encodeULEB(uint32(len(b.exports)))
		for _, current := range b.exports {
			section = append(section, encodeName(current.name)...)
			section = append(section, current.kind)
			section = append(section, encodeULEB(current.index)...)
		}

		out.Write(encodeSection(7, section))
	}

	if len(b.funcs) > 0 {
		section := encodeULEB(uint32(len(b.funcs)))
		for _, current := range b.funcs {
			body := append([]byte{0x00}, current.body...)
			section = append(section, encodeULEB(uint32(len(body)))...)
			section = append(section, body...)
		}

		out.Write(encodeSection(10, section))
	}

	if len(b.data) > 0 {
		section := encodeULEB(uint32(len(b.data)))
		for _, current := range b.data {
			section = append(section, 0x00)
			section = append(section, 0x41)
			section = append(section, encodeSLEB32(int32(current.offset))...)
			section = append(section, 0x0b)
			section = append(section, encodeULEB(uint32(len(current.data)))...)
			section = append(section, current.data...)
		}

		out.Write(encodeSection(11, section))
	}

	return out.Bytes()
}

func minimalModule(response []byte) *wasmBuilder {
	builder := &wasmBuilder{memoryPages: 1}
	initFn := builder.addFunc(nil, nil, []byte{0x0b})
	allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
	handleBody := appendOps(opI64Const(int64(packU32(2048, uint32(len(response))))), []byte{0x0b})
	handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, handleBody)

	builder.exportFunc("_initialize", initFn)
	builder.exportFunc("vontask_alloc", allocFn)
	builder.exportFunc("vontask_handle", handleFn)
	builder.exportMemory("memory")

	if len(response) > 0 {
		builder.addData(2048, response)
	}

	return builder
}

func packU32(pointer, length uint32) uint64 {
	return uint64(pointer)<<32 | uint64(length)
}

func handModule(response []byte) []byte {
	return minimalModule(response).build()
}

func resultModule(result string) []byte {
	return handModule([]byte(`{"result":` + result + `}`))
}

func handleOnlyModule(handleParams, handleResults, handleBody []byte) *wasmBuilder {
	builder := &wasmBuilder{memoryPages: 1}
	initFn := builder.addFunc(nil, nil, []byte{0x0b})
	allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
	handleFn := builder.addFunc(handleParams, handleResults, handleBody)

	builder.exportFunc("_initialize", initFn)
	builder.exportFunc("vontask_alloc", allocFn)
	builder.exportFunc("vontask_handle", handleFn)
	builder.exportMemory("memory")

	return builder
}

func hostCallModule(request []byte) *wasmBuilder {
	builder := &wasmBuilder{memoryPages: 1}
	callIndex := builder.importFunc("vontask_v0alpha1", "call", []byte{0x7f, 0x7f}, []byte{0x7e})
	initFn := builder.addFunc(nil, nil, []byte{0x0b})
	allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(4096), []byte{0x0b}))
	handleBody := appendOps(opI32Const(2048), opI32Const(int32(len(request))), opCall(callIndex), []byte{0x0b})
	handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, handleBody)

	builder.exportFunc("_initialize", initFn)
	builder.exportFunc("vontask_alloc", allocFn)
	builder.exportFunc("vontask_handle", handleFn)
	builder.exportMemory("memory")
	builder.addData(2048, request)

	return builder
}

var _ = binary.LittleEndian
