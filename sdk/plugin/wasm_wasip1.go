//go:build wasip1

package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

//go:wasmimport vontask_v0alpha1 call
func wasmHostCall(pointer uint32, length uint32) uint64

var (
	activeMu  sync.RWMutex
	activeApp *App
)

// RunApp registers the application that the WASI guest exports serve. Call it
// from an init function in the guest before serving requests.
func RunApp(app *App) {
	activeMu.Lock()
	activeApp = app
	activeMu.Unlock()
}

func currentApp() *App {
	activeMu.RLock()
	defer activeMu.RUnlock()

	return activeApp
}

type wasmHost struct{}

func defaultHost() Host {
	return wasmHost{}
}

func (wasmHost) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if len(params) == 0 {
		params = json.RawMessage("null")
	}

	encoded, err := json.Marshal(abi.HostCall{Method: method, Params: params})
	if err != nil {
		return nil, fmt.Errorf("plugin: encode host call: %w", err)
	}

	buffer := append([]byte(nil), encoded...)
	pointer := uint32(uintptr(unsafe.Pointer(&buffer[0])))
	packed := wasmHostCall(pointer, uint32(len(buffer)))
	runtime.KeepAlive(buffer)

	resultPointer, resultLength := abi.Unpack(packed)
	if resultLength == 0 {
		return nil, fmt.Errorf("plugin: host call %s returned an empty response", method)
	}

	view := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(resultPointer))), resultLength)
	responseBytes := append([]byte(nil), view...)

	var response abi.HostResponse
	if err := json.Unmarshal(responseBytes, &response); err != nil {
		return nil, fmt.Errorf("plugin: decode host call %s response: %w", method, err)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if response.Error != nil {
		return nil, &Error{Code: response.Error.Code, Message: response.Error.Message}
	}

	return response.Result, nil
}

var (
	allocatedRequest []byte
	pinnedResponse   []byte
)

//go:wasmexport vontask_alloc
func wasmAlloc(size uint32) uint32 {
	if size == 0 {
		return 0
	}

	allocatedRequest = make([]byte, size)

	return uint32(uintptr(unsafe.Pointer(&allocatedRequest[0])))
}

//go:wasmexport vontask_handle
func wasmHandle(pointer, length uint32) uint64 {
	var payload []byte
	if length > 0 {
		view := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(pointer))), length)
		payload = append([]byte(nil), view...)
	}

	app := currentApp()
	var response abi.Response

	if app == nil {
		response = abi.Response{Error: &Error{Code: abi.CodeUnavailable, Message: "plugin application is not registered; call plugin.RunApp from an init function"}}
	} else {
		var request abi.Request
		if err := json.Unmarshal(payload, &request); err != nil {
			response = abi.Response{Error: &Error{Code: abi.CodeInvalidRequest, Message: "request is not valid JSON"}}
		} else {
			response = app.HandleRequest(context.Background(), request)
		}
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		encoded = []byte(`{"error":{"code":"internal","message":"cannot encode response"}}`)
	}

	pinnedResponse = encoded

	return abi.Pack(uint32(uintptr(unsafe.Pointer(&pinnedResponse[0]))), uint32(len(pinnedResponse)))
}
