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
	defer hostRuntime.Shutdown(context.Background())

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

func TestMeasureCompiledFootprint(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled footprint measurement in short mode")
	}

	ctx := context.Background()

	measure := func(label string, source []byte) {
		wasmRuntime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true))
		runtime.GC()
		runtime.GC()

		var before runtime.MemStats
		runtime.ReadMemStats(&before)

		start := time.Now()
		compiled, err := wasmRuntime.CompileModule(ctx, source)
		compileDuration := time.Since(start)
		if err != nil {
			t.Fatalf("%s: compile: %v", label, err)
		}

		runtime.GC()
		runtime.GC()

		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		delta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		t.Logf("%s: source=%d bytes compiled=%d bytes ratio=%.1fx compile=%s", label, len(source), delta, float64(delta)/float64(len(source)), compileDuration)
		_ = compiled.Close(ctx)
		_ = wasmRuntime.Close(ctx)
	}

	measure("sdkguest", guestBytes(t, "sdkguest"))
	measure("hand", handModule([]byte(`{"result":null}`)))
	measure("hand-other", handModule([]byte(`{"result":1}`)))
}
