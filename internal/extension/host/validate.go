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

// validateImports checks the binary import section before compilation so that
// unsupported imports are refused without compiling the module. Function
// signatures are checked again after compilation.
func validateImports(source []byte) error {
	if len(source) < 8 || string(source[0:4]) != "\x00asm" {
		return hostError(KindInvalidModule, "open", "module is not a WebAssembly binary")
	}

	if binary.LittleEndian.Uint32(source[4:8]) != 1 {
		return hostError(KindInvalidModule, "open", "unsupported WebAssembly binary version")
	}

	offset := 8
	for offset < len(source) {
		sectionID := source[offset]
		offset++
		size, n, ok := readULEB32(source[offset:])
		if !ok || uint64(offset+n)+uint64(size) > uint64(len(source)) {
			return hostError(KindInvalidModule, "open", "malformed WebAssembly section")
		}

		offset += n
		section := source[offset : offset+int(size)]
		offset += int(size)

		if sectionID != 2 {
			continue
		}

		return validateImportSection(section)
	}

	return nil
}

func validateImportSection(section []byte) error {
	count, n, ok := readULEB32(section)
	if !ok {
		return hostError(KindInvalidModule, "open", "malformed import section")
	}

	offset := n
	for i := uint32(0); i < count; i++ {
		moduleName, used, ok := readName(section[offset:])
		if !ok {
			return hostError(KindInvalidModule, "open", "malformed import module name")
		}

		offset += used
		fieldName, used, ok := readName(section[offset:])
		if !ok {
			return hostError(KindInvalidModule, "open", "malformed import field name")
		}

		offset += used
		if offset >= len(section) {
			return hostError(KindInvalidModule, "open", "truncated import entry")
		}

		kind := section[offset]
		offset++
		switch kind {
		case 0:
			_, used, ok := readULEB32(section[offset:])
			if !ok {
				return hostError(KindInvalidModule, "open", "malformed function import")
			}

			offset += used
			if err := checkFunctionImport(moduleName, fieldName); err != nil {
				return err
			}
		case 1, 2, 3:
			return hostError(KindImport, "open", "module imports %s.%s; only WASI preview 1 functions and %s.%s are available", moduleName, fieldName, abi.HostModule, abi.HostFunction)
		default:
			return hostError(KindInvalidModule, "open", "unknown import kind %d", kind)
		}
	}

	return nil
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
