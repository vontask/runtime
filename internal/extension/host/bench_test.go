package host

import (
	"context"
	"encoding/json"
	"runtime"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

func BenchmarkInvokeSDKGuest(b *testing.B) {
	source := guestBytes(b, "sdkguest")
	hostRuntime, err := NewRuntime(context.Background(), Config{})
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		_ = hostRuntime.Shutdown(context.Background())
	}()

	module, err := hostRuntime.Open(context.Background(), source, DefaultLimits())
	if err != nil {
		b.Fatal(err)
	}
	defer module.Close(context.Background())

	payload, err := json.Marshal(abi.HTTPRequest{Method: "GET", Path: "/counter"})
	if err != nil {
		b.Fatal(err)
	}

	request := abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: payload}
	caller := newTestCaller()
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if _, err := module.Invoke(ctx, request, caller); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCompiledFootprint measures the retained Go heap of a compiled Go
// guest and hand-written module with fresh wazero runtimes.
func BenchmarkCompiledFootprint(b *testing.B) {
	source := guestBytes(b, "sdkguest")
	ctx := context.Background()

	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		start := time.Now()
		wasmRuntime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true))
		runtime.GC()
		runtime.GC()

		var before runtime.MemStats
		runtime.ReadMemStats(&before)

		compiled, err := wasmRuntime.CompileModule(ctx, source)
		if err != nil {
			b.Fatal(err)
		}

		compileDuration := time.Since(start)
		runtime.GC()
		runtime.GC()

		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		b.Logf("sdkguest: source=%d bytes compiled=%d bytes ratio=%.1fx compile=%s", len(source), int64(after.HeapAlloc)-int64(before.HeapAlloc), float64(int64(after.HeapAlloc)-int64(before.HeapAlloc))/float64(len(source)), compileDuration)
		_ = compiled.Close(ctx)
		_ = wasmRuntime.Close(ctx)
	}
}
