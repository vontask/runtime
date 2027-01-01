package host

import (
	"encoding/binary"
	"fmt"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

const wasiModule = "wasi_snapshot_preview1"

// wasiFunctions lists the WASI preview 1 functions that a backend may import.
// Socket functions are deliberately absent because backends have no sockets.
var wasiFunctions = map[string]struct{}{
	"args_get":                {},
	"args_sizes_get":          {},
	"environ_get":             {},
	"environ_sizes_get":       {},
	"clock_res_get":           {},
	"clock_time_get":          {},
	"fd_advise":               {},
	"fd_allocate":             {},
	"fd_close":                {},
	"fd_datasync":             {},
	"fd_fdstat_get":           {},
	"fd_fdstat_set_flags":     {},
	"fd_fdstat_set_rights":    {},
	"fd_filestat_get":         {},
	"fd_filestat_set_size":    {},
	"fd_filestat_set_times":   {},
	"fd_pread":                {},
	"fd_prestat_get":          {},
	"fd_prestat_dir_name":     {},
	"fd_pwrite":               {},
	"fd_read":                 {},
	"fd_readdir":              {},
	"fd_renumber":             {},
	"fd_seek":                 {},
	"fd_sync":                 {},
	"fd_tell":                 {},
	"fd_write":                {},
	"path_create_directory":   {},
	"path_filestat_get":       {},
	"path_filestat_set_times": {},
	"path_link":               {},
	"path_open":               {},
	"path_readlink":           {},
	"path_remove_directory":   {},
	"path_rename":             {},
	"path_symlink":            {},
	"path_unlink_file":        {},
	"poll_oneoff":             {},
	"proc_exit":               {},
	"proc_raise":              {},
	"sched_yield":             {},
	"random_get":              {},
}

var socketFunctions = map[string]struct{}{
	"sock_accept":   {},
	"sock_recv":     {},
	"sock_send":     {},
	"sock_shutdown": {},
}

// validateModule checks the binary sections before compilation so that
// unsupported imports and oversized module shapes are refused without compiling
// the module. It returns the source to compile, which has each table's
// maximum lowered to the table entry limit so that table.grow cannot reserve
// host memory outside the guest memory budget. Function signatures are checked
// again after compilation.
func validateModule(source []byte) ([]byte, bool, error) {
	if len(source) < 8 || string(source[0:4]) != "\x00asm" {
		return nil, false, hostError(KindInvalidModule, "open", "module is not a WebAssembly binary")
	}

	if binary.LittleEndian.Uint32(source[4:8]) != 1 {
		return nil, false, hostError(KindInvalidModule, "open", "unsupported WebAssembly binary version")
	}

	offset := 8
	var importedFuncs, definedFuncs uint32
	hasTable := false
	patched := append([]byte(nil), source[:8]...)

	for offset < len(source) {
		sectionStart := offset
		sectionID := source[offset]
		offset++
		size, n, ok := readULEB32(source[offset:])
		if !ok || uint64(offset+n)+uint64(size) > uint64(len(source)) {
			return nil, false, hostError(KindInvalidModule, "open", "malformed WebAssembly section")
		}

		offset += n
		section := source[offset : offset+int(size)]
		offset += int(size)

		switch sectionID {
		case 1:
			if err := checkSectionCount(section, "type", MaxModuleTypes); err != nil {
				return nil, false, err
			}
		case 2:
			if err := checkSectionCount(section, "import", MaxModuleImports); err != nil {
				return nil, false, err
			}

			count, err := validateImportSection(section)

			if err != nil {
				return nil, false, err
			}

			importedFuncs = count
		case 3:
			count, err := sectionCount(section, "function")

			if err != nil {
				return nil, false, err
			}

			if count > MaxModuleFunctions {
				return nil, false, hostError(KindLimit, "open", "module defines %d functions, exceeding the limit of %d", count, MaxModuleFunctions)
			}

			definedFuncs = count
		case 4:
			table, err := patchTableSection(section)

			if err != nil {
				return nil, false, err
			}

			hasTable = true
			patched = appendSection(patched, 4, table)

			continue
		case 5:
			count, err := sectionCount(section, "memory")

			if err != nil {
				return nil, false, err
			}

			if count > 1 {
				return nil, false, hostError(KindInvalidModule, "open", "module declares %d memories; only one is supported", count)
			}
		case 6:
			if err := checkSectionCount(section, "global", MaxModuleGlobals); err != nil {
				return nil, false, err
			}
		case 7:
			if err := checkSectionCount(section, "export", MaxModuleExports); err != nil {
				return nil, false, err
			}
		case 9:
			if err := checkSectionCount(section, "element", MaxModuleElementSegments); err != nil {
				return nil, false, err
			}

			if len(section) > MaxModuleElementBytes {
				return nil, false, hostError(KindLimit, "open", "element section of %d bytes exceeds the limit of %d bytes", len(section), MaxModuleElementBytes)
			}
		case 10:
			if err := checkSectionCount(section, "code", MaxModuleFunctions); err != nil {
				return nil, false, err
			}
		case 11:
			if err := checkSectionCount(section, "data", MaxModuleDataSegments); err != nil {
				return nil, false, err
			}
		}

		patched = append(patched, source[sectionStart:offset]...)
	}

	if uint64(importedFuncs)+uint64(definedFuncs) > MaxModuleFunctions {
		return nil, false, hostError(KindLimit, "open", "module has %d functions, exceeding the limit of %d", uint64(importedFuncs)+uint64(definedFuncs), MaxModuleFunctions)
	}

	return patched, hasTable, nil
}

func sectionCount(section []byte, name string) (uint32, error) {
	count, _, ok := readULEB32(section)
	if !ok {
		return 0, hostError(KindInvalidModule, "open", "malformed %s section", name)
	}

	return count, nil
}

func checkSectionCount(section []byte, name string, maximum uint32) error {
	count, err := sectionCount(section, name)
	if err != nil {
		return err
	}

	if count > maximum {
		return hostError(KindLimit, "open", "%s section has %d entries, exceeding the limit of %d", name, count, maximum)
	}

	return nil
}

func patchTableSection(section []byte) ([]byte, error) {
	count, n, ok := readULEB32(section)
	if !ok {
		return nil, hostError(KindInvalidModule, "open", "malformed table section")
	}

	if count > MaxModuleTables {
		return nil, hostError(KindLimit, "open", "module declares %d tables, exceeding the limit of %d", count, MaxModuleTables)
	}

	offset := n
	var total uint64
	patched := appendULEB32(nil, count)

	for i := uint32(0); i < count; i++ {
		if offset+2 > len(section) {
			return nil, hostError(KindInvalidModule, "open", "malformed table entry")
		}

		reference := section[offset]
		flags := section[offset+1]
		offset += 2

		if flags != 0 && flags != 1 {
			return nil, hostError(KindInvalidModule, "open", "unsupported table limits flags %d", flags)
		}

		minimum, used, ok := readULEB32(section[offset:])
		if !ok {
			return nil, hostError(KindInvalidModule, "open", "malformed table minimum")
		}

		offset += used
		total += uint64(minimum)

		if total > MaxModuleTableEntries {
			return nil, hostError(KindLimit, "open", "module tables require %d entries, exceeding the limit of %d", total, MaxModuleTableEntries)
		}

		maximum := uint32(MaxModuleTableEntries)

		if flags == 1 {
			declared, used, ok := readULEB32(section[offset:])
			if !ok {
				return nil, hostError(KindInvalidModule, "open", "malformed table maximum")
			}

			offset += used

			if declared < minimum {
				return nil, hostError(KindInvalidModule, "open", "table maximum %d is below its minimum %d", declared, minimum)
			}

			if declared < MaxModuleTableEntries {
				maximum = declared
			}
		}

		patched = append(patched, reference, 0x01)
		patched = appendULEB32(patched, minimum)
		patched = appendULEB32(patched, maximum)
	}

	return patched, nil
}

func appendULEB32(output []byte, value uint32) []byte {
	for {
		current := byte(value & 0x7f)
		value >>= 7

		if value != 0 {
			current |= 0x80
		}

		output = append(output, current)

		if value == 0 {
			return output
		}
	}
}

func appendSection(output []byte, sectionID byte, content []byte) []byte {
	output = append(output, sectionID)
	output = appendULEB32(output, uint32(len(content)))

	return append(output, content...)
}

func validateImportSection(section []byte) (uint32, error) {
	count, n, ok := readULEB32(section)
	if !ok {
		return 0, hostError(KindInvalidModule, "open", "malformed import section")
	}

	offset := n
	var functions uint32

	for i := uint32(0); i < count; i++ {
		moduleName, used, ok := readName(section[offset:])
		if !ok {
			return 0, hostError(KindInvalidModule, "open", "malformed import module name")
		}

		offset += used
		fieldName, used, ok := readName(section[offset:])
		if !ok {
			return 0, hostError(KindInvalidModule, "open", "malformed import field name")
		}

		offset += used
		if offset >= len(section) {
			return 0, hostError(KindInvalidModule, "open", "truncated import entry")
		}

		kind := section[offset]
		offset++
		switch kind {
		case 0:
			_, used, ok := readULEB32(section[offset:])
			if !ok {
				return 0, hostError(KindInvalidModule, "open", "malformed function import")
			}

			offset += used
			functions++

			if err := checkFunctionImport(moduleName, fieldName); err != nil {
				return 0, err
			}
		case 1, 2, 3:
			return 0, hostError(KindImport, "open", "module imports %s.%s; only WASI preview 1 functions and %s.%s are available", moduleName, fieldName, abi.HostModule, abi.HostFunction)
		default:
			return 0, hostError(KindInvalidModule, "open", "unknown import kind %d", kind)
		}
	}

	return functions, nil
}

func checkFunctionImport(moduleName, fieldName string) error {
	switch moduleName {
	case wasiModule:
		if _, socket := socketFunctions[fieldName]; socket {
			return hostError(KindImport, "open", "module imports %s.%s; WASI sockets are not available", moduleName, fieldName)
		}

		if _, allowed := wasiFunctions[fieldName]; !allowed {
			return hostError(KindImport, "open", "module imports %s.%s, which is not a supported WASI preview 1 function", moduleName, fieldName)
		}
	case abi.HostModule:
		if fieldName != abi.HostFunction {
			return hostError(KindImport, "open", "module imports %s.%s; only %s.%s is available", moduleName, fieldName, abi.HostModule, abi.HostFunction)
		}
	default:
		return hostError(KindImport, "open", "module imports %s.%s; only WASI preview 1 and %s.%s are available", moduleName, fieldName, abi.HostModule, abi.HostFunction)
	}

	return nil
}

func validateCompiled(compiled wazero.CompiledModule, wasi map[string]api.FunctionDefinition) error {
	exports := compiled.ExportedFunctions()
	if err := checkSignature(exports, abi.ExportInitialize, nil, nil); err != nil {
		return err
	}

	if err := checkSignature(exports, abi.ExportAlloc, []api.ValueType{api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}); err != nil {
		return err
	}

	if err := checkSignature(exports, abi.ExportHandle, []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI64}); err != nil {
		return err
	}

	for name := range exports {
		if name != abi.ExportInitialize && name != abi.ExportAlloc && name != abi.ExportHandle {
			return hostError(KindExport, "open", "module exports unexpected function %q; the ABI requires %s, %s and %s", name, abi.ExportInitialize, abi.ExportAlloc, abi.ExportHandle)
		}
	}

	if _, ok := compiled.ExportedMemories()[abi.ExportMemory]; !ok {
		return hostError(KindExport, "open", "module does not export memory %q", abi.ExportMemory)
	}

	for _, definition := range compiled.ImportedFunctions() {
		moduleName, fieldName, imported := definition.Import()
		if !imported {
			continue
		}

		if moduleName == wasiModule {
			expected, ok := wasi[fieldName]
			if !ok {
				return hostError(KindImport, "open", "module imports %s.%s, which is not a supported WASI preview 1 function", moduleName, fieldName)
			}

			if !sameTypes(definition.ParamTypes(), expected.ParamTypes()) ||
				!sameTypes(definition.ResultTypes(), expected.ResultTypes()) {
				return hostError(KindImport, "open", "import %s.%s has signature %s -> %s, want %s -> %s", moduleName, fieldName, typeNames(definition.ParamTypes()), typeNames(definition.ResultTypes()), typeNames(expected.ParamTypes()), typeNames(expected.ResultTypes()))
			}

			continue
		}

		if moduleName != abi.HostModule || fieldName != abi.HostFunction {
			return hostError(KindImport, "open", "module imports %s.%s; only WASI preview 1 and %s.%s are available", moduleName, fieldName, abi.HostModule, abi.HostFunction)
		}

		if !sameTypes(definition.ParamTypes(), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}) ||
			!sameTypes(definition.ResultTypes(), []api.ValueType{api.ValueTypeI64}) {
			return hostError(KindImport, "open", "import %s.%s must have signature (i32, i32) -> i64", abi.HostModule, abi.HostFunction)
		}
	}

	return nil
}

func checkSignature(exports map[string]api.FunctionDefinition, name string, params, results []api.ValueType) error {
	definition, ok := exports[name]
	if !ok {
		return hostError(KindExport, "open", "module does not export %q", name)
	}

	if !sameTypes(definition.ParamTypes(), params) || !sameTypes(definition.ResultTypes(), results) {
		return hostError(KindExport, "open", "export %q has signature %s -> %s, want %s -> %s", name, typeNames(definition.ParamTypes()), typeNames(definition.ResultTypes()), typeNames(params), typeNames(results))
	}

	return nil
}

func sameTypes(actual, expected []api.ValueType) bool {
	if len(actual) != len(expected) {
		return false
	}

	for i := range actual {
		if actual[i] != expected[i] {
			return false
		}
	}

	return true
}

func typeNames(types []api.ValueType) string {
	names := make([]string, len(types))
	for i, value := range types {
		names[i] = fmt.Sprintf("%v", value)
	}

	return fmt.Sprintf("%v", names)
}

func readULEB32(data []byte) (uint32, int, bool) {
	var value uint32
	var shift uint

	for i := 0; i < len(data) && i < 5; i++ {
		current := data[i]
		value |= uint32(current&0x7f) << shift
		if current&0x80 == 0 {
			return value, i + 1, true
		}

		shift += 7
	}

	return 0, 0, false
}

func readName(data []byte) (string, int, bool) {
	length, n, ok := readULEB32(data)
	if !ok || uint64(n)+uint64(length) > uint64(len(data)) {
		return "", 0, false
	}

	return string(data[n : n+int(length)]), n + int(length), true
}
