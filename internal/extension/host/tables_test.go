package host

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

func tableGrowModule(delta int32) []byte {
	var out []byte
	out = append(out, 0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00)
	// Types.
	types := []byte{0x03, 0x60, 0x00, 0x00}
	types = append(types, 0x60, 0x01, 0x7f, 0x01, 0x7f)
	types = append(types, 0x60, 0x02, 0x7f, 0x7f, 0x01, 0x7e)
	out = append(out, encodeSection(1, types)...)
	// Functions.
	out = append(out, encodeSection(3, []byte{0x03, 0x00, 0x01, 0x02})...)
	// Table: one funcref table, minimum 1, no maximum.
	out = append(out, encodeSection(4, []byte{0x01, 0x70, 0x00, 0x01})...)
	// Memory: one page.
	out = append(out, encodeSection(5, []byte{0x01, 0x00, 0x01})...)
	// Exports.
	exports := encodeName("_initialize")
	exports = append(exports, 0x00, 0x00)
	exports = append(exports, encodeName("vontask_alloc")...)
	exports = append(exports, 0x00, 0x01)
	exports = append(exports, encodeName("vontask_handle")...)
	exports = append(exports, 0x00, 0x02)
	exports = append(exports, encodeName("memory")...)
	exports = append(exports, 0x02, 0x00)
	exportSection := append(encodeULEB(4), exports...)
	out = append(out, encodeSection(7, exportSection)...)
	// Code.
	initBody := []byte{0x00, 0xd0, 0x70, 0x41}
	initBody = append(initBody, encodeSLEB32(delta)...)
	initBody = append(initBody, 0xfc, 0x0f, 0x00, 0x41, 0x7f, 0x47, 0x04, 0x40, 0x00, 0x0b, 0x0b)
	allocBody := appendOps([]byte{0x00}, opI32Const(16), []byte{0x0b})
	handleBody := appendOps([]byte{0x00}, opI64Const(int64(packU32(2048, 15))), []byte{0x0b})
	code := encodeULEB(3)
	for _, body := range [][]byte{initBody, allocBody, handleBody} {
		code = append(code, encodeULEB(uint32(len(body)))...)
		code = append(code, body...)
	}
	out = append(out, encodeSection(10, code)...)
	// Data: {"result":null}
	data := []byte{0x01, 0x00, 0x41}
	data = append(data, encodeSLEB32(2048)...)
	data = append(data, 0x0b)
	data = append(data, encodeULEB(15)...)
	data = append(data, []byte(`{"result":null}`)...)
	out = append(out, encodeSection(11, data)...)
	return out
}

func TestTableGrowthIsBounded(t *testing.T) {
	host := newTestRuntime(t, Config{})
	module, err := host.Open(context.Background(), tableGrowModule(1<<20), DefaultLimits())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = module.Close(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	result, err := module.Invoke(ctx, abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: []byte(`{}`)}, newTestCaller())
	runtime.ReadMemStats(&after)
	t.Logf("invoke elapsed=%v err=%v result=%s totalAllocDelta=%d heapDelta=%d", time.Since(start), err, result, after.TotalAlloc-before.TotalAlloc, int64(after.HeapAlloc)-int64(before.HeapAlloc))
	if err != nil {
		t.Fatalf("table.grow beyond the limit was not refused: %v", err)
	}
	if deltaAlloc := after.TotalAlloc - before.TotalAlloc; deltaAlloc > 4<<20 {
		t.Fatalf("table.grow allocated %d bytes", deltaAlloc)
	}
}
