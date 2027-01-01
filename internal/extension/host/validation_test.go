package host

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

func addStandardExports(builder *wasmBuilder) *wasmBuilder {
	initFn := builder.addFunc(nil, nil, []byte{0x0b})
	allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
	handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(int64(packU32(2048, 2))), []byte{0x0b}))

	builder.exportFunc("_initialize", initFn)
	builder.exportFunc("vontask_alloc", allocFn)
	builder.exportFunc("vontask_handle", handleFn)
	builder.exportMemory("memory")

	return builder
}

func TestOpenValidation(t *testing.T) {
	runtime := newTestRuntime(t, Config{})
	caller := newTestCaller()

	t.Run("valid hand module", func(t *testing.T) {
		module := openGuestModule(t, runtime, resultModule(`"ok"`), DefaultLimits())
		result, err := module.Invoke(context.Background(), abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: []byte(`{}`)}, caller)
		if err != nil || string(result) != `"ok"` {
			t.Fatalf("result = %s, err = %v", result, err)
		}
	})

	cases := []struct {
		name   string
		source func() []byte
		kind   Kind
		text   string
	}{
		{
			name:   "garbage",
			source: func() []byte { return []byte("not a wasm module") },
			kind:   KindInvalidModule,
		},
		{
			name: "unknown import module",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				builder.importFunc("evil", "thing", nil, nil)

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "evil.thing",
		},
		{
			name: "wasi socket import",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				builder.importFunc("wasi_snapshot_preview1", "sock_accept", []byte{0x7f, 0x7f, 0x7f}, []byte{0x7f})

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "socket",
		},
		{
			name: "unknown wasi import",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				builder.importFunc("wasi_snapshot_preview1", "fd_nope", nil, nil)

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "fd_nope",
		},
		{
			name: "wrong wasi signature",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				builder.importFunc("wasi_snapshot_preview1", "fd_write", nil, nil)

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "fd_write",
		},
		{
			name: "unknown host module function",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				builder.importFunc("vontask_v0alpha1", "other", nil, nil)

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "other",
		},
		{
			name: "host call wrong signature",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				builder.importFunc("vontask_v0alpha1", "call", []byte{0x7f}, []byte{0x7e})

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "signature",
		},
		{
			name: "memory import",
			source: func() []byte {
				builder := &wasmBuilder{}
				builder.importMemory("env", "memory")

				return addStandardExports(builder).build()
			},
			kind: KindImport,
			text: "env.memory",
		},
		{
			name: "missing initialize",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
				handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(int64(packU32(2048, 2))), []byte{0x0b}))
				builder.exportFunc("vontask_alloc", allocFn)
				builder.exportFunc("vontask_handle", handleFn)
				builder.exportMemory("memory")
				builder.addData(2048, []byte(`{}`))

				return builder.build()
			},
			kind: KindExport,
			text: "_initialize",
		},
		{
			name: "missing handle",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				initFn := builder.addFunc(nil, nil, []byte{0x0b})
				allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
				builder.exportFunc("_initialize", initFn)
				builder.exportFunc("vontask_alloc", allocFn)
				builder.exportMemory("memory")

				return builder.build()
			},
			kind: KindExport,
			text: "vontask_handle",
		},
		{
			name: "wrong alloc signature",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				initFn := builder.addFunc(nil, nil, []byte{0x0b})
				allocFn := builder.addFunc([]byte{0x7e}, []byte{0x7e}, appendOps(opI64Const(16), []byte{0x0b}))
				handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(0), []byte{0x0b}))
				builder.exportFunc("_initialize", initFn)
				builder.exportFunc("vontask_alloc", allocFn)
				builder.exportFunc("vontask_handle", handleFn)
				builder.exportMemory("memory")

				return builder.build()
			},
			kind: KindExport,
			text: "vontask_alloc",
		},
		{
			name: "wrong handle signature",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				initFn := builder.addFunc(nil, nil, []byte{0x0b})
				allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
				handleFn := builder.addFunc([]byte{0x7f}, []byte{0x7e}, appendOps(opI64Const(0), []byte{0x0b}))
				builder.exportFunc("_initialize", initFn)
				builder.exportFunc("vontask_alloc", allocFn)
				builder.exportFunc("vontask_handle", handleFn)
				builder.exportMemory("memory")

				return builder.build()
			},
			kind: KindExport,
			text: "vontask_handle",
		},
		{
			name: "unexpected export",
			source: func() []byte {
				builder := addStandardExports(&wasmBuilder{memoryPages: 1})
				extra := builder.addFunc(nil, nil, []byte{0x0b})
				builder.exportFunc("extra", extra)

				return builder.build()
			},
			kind: KindExport,
			text: "extra",
		},
		{
			name: "missing memory export",
			source: func() []byte {
				builder := &wasmBuilder{memoryPages: 1}
				initFn := builder.addFunc(nil, nil, []byte{0x0b})
				allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
				handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(0), []byte{0x0b}))
				builder.exportFunc("_initialize", initFn)
				builder.exportFunc("vontask_alloc", allocFn)
				builder.exportFunc("vontask_handle", handleFn)

				return builder.build()
			},
			kind: KindExport,
			text: "memory",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := runtime.Open(context.Background(), testCase.source(), DefaultLimits())
			if KindOf(err) != testCase.kind {
				t.Fatalf("kind = %v, want %v, err = %v", KindOf(err), testCase.kind, err)
			}

			if testCase.text != "" && !strings.Contains(err.Error(), testCase.text) {
				t.Fatalf("error %q should mention %q", err, testCase.text)
			}
		})
	}

	if _, err := runtime.Open(context.Background(), nil, DefaultLimits()); KindOf(err) != KindInvalidModule {
		t.Fatalf("empty module kind = %v, err = %v", KindOf(err), err)
	}
}

func TestMalformedResponsesAndHostCalls(t *testing.T) {
	runtime := newTestRuntime(t, Config{})
	caller := newTestCaller()

	invokeHand := func(t *testing.T, source []byte, limits Limits) (any, error) {
		t.Helper()

		module := openGuestModule(t, runtime, source, limits)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		return module.Invoke(ctx, abi.Request{Type: abi.TypeHTTP, Context: testContext(), Payload: []byte(`{}`)}, caller)
	}

	t.Run("response cases", func(t *testing.T) {
		cases := []struct {
			name     string
			response string
			kind     Kind
			code     string
		}{
			{name: "invalid json", response: `not json`, kind: KindMalformed},
			{name: "both result and error", response: `{"result":null,"error":{"code":"x","message":"y"}}`, kind: KindMalformed},
			{name: "neither result nor error", response: `{}`, kind: KindMalformed},
			{name: "empty error code", response: `{"error":{"code":"","message":"x"}}`, kind: KindMalformed},
			{name: "guest error", response: `{"error":{"code":"permission_denied","message":"no"}}`, kind: KindGuest, code: "permission_denied"},
		}

		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				_, err := invokeHand(t, handModule([]byte(testCase.response)), DefaultLimits())
				if KindOf(err) != testCase.kind {
					t.Fatalf("kind = %v, want %v, err = %v", KindOf(err), testCase.kind, err)
				}

				if testCase.code != "" {
					var typed *Error
					if !errors.As(err, &typed) || typed.Code != testCase.code {
						t.Fatalf("error code = %+v, want %q", typed, testCase.code)
					}
				}
			})
		}
	})

	t.Run("response bounds", func(t *testing.T) {
		outOfBounds := handleOnlyModule([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(int64(packU32(65535, 10))), []byte{0x0b}))
		_, err := invokeHand(t, outOfBounds.build(), DefaultLimits())
		if KindOf(err) != KindMalformed || !strings.Contains(err.Error(), "out-of-bounds") {
			t.Fatalf("out-of-bounds kind = %v, err = %v", KindOf(err), err)
		}

		empty := handleOnlyModule([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(0), []byte{0x0b}))
		_, err = invokeHand(t, empty.build(), DefaultLimits())
		if KindOf(err) != KindMalformed || !strings.Contains(err.Error(), "empty response") {
			t.Fatalf("empty response kind = %v, err = %v", KindOf(err), err)
		}

		largeResponse := []byte(`{"result":"` + strings.Repeat("z", 100) + `"}`)
		limits := DefaultLimits()
		limits.ResponseBytes = 32
		_, err = invokeHand(t, handModule(largeResponse), limits)
		if KindOf(err) != KindLimit || !strings.Contains(err.Error(), "response size") {
			t.Fatalf("response limit kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("alloc failures", func(t *testing.T) {
		outOfBounds := func() []byte {
			builder := &wasmBuilder{memoryPages: 1}
			initFn := builder.addFunc(nil, nil, []byte{0x0b})
			allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(-256), []byte{0x0b}))
			handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(int64(packU32(2048, 14))), []byte{0x0b}))
			builder.exportFunc("_initialize", initFn)
			builder.exportFunc("vontask_alloc", allocFn)
			builder.exportFunc("vontask_handle", handleFn)
			builder.exportMemory("memory")
			builder.addData(2048, []byte(`{"result":null}`))

			return builder.build()
		}()

		_, err := invokeHand(t, outOfBounds, DefaultLimits())
		if KindOf(err) != KindMalformed || !strings.Contains(err.Error(), "out-of-bounds") {
			t.Fatalf("alloc out-of-bounds kind = %v, err = %v", KindOf(err), err)
		}

		allocTrap := func() []byte {
			builder := &wasmBuilder{memoryPages: 1}
			initFn := builder.addFunc(nil, nil, []byte{0x0b})
			allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, []byte{0x00, 0x0b})
			handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI64Const(0), []byte{0x0b}))
			builder.exportFunc("_initialize", initFn)
			builder.exportFunc("vontask_alloc", allocFn)
			builder.exportFunc("vontask_handle", handleFn)
			builder.exportMemory("memory")

			return builder.build()
		}()

		_, err = invokeHand(t, allocTrap, DefaultLimits())
		if KindOf(err) != KindTrap {
			t.Fatalf("alloc trap kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("traps and exits", func(t *testing.T) {
		trap := handleOnlyModule([]byte{0x7f, 0x7f}, []byte{0x7e}, []byte{0x00, 0x0b})
		_, err := invokeHand(t, trap.build(), DefaultLimits())
		if KindOf(err) != KindTrap || !strings.Contains(err.Error(), "unreachable") {
			t.Fatalf("trap kind = %v, err = %v", KindOf(err), err)
		}

		exit := func() []byte {
			builder := &wasmBuilder{memoryPages: 1}
			procExit := builder.importFunc("wasi_snapshot_preview1", "proc_exit", []byte{0x7f}, nil)
			initFn := builder.addFunc(nil, nil, []byte{0x0b})
			allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
			handleBody := appendOps(opI32Const(3), opCall(procExit), []byte{0x00, 0x0b})
			handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, handleBody)
			builder.exportFunc("_initialize", initFn)
			builder.exportFunc("vontask_alloc", allocFn)
			builder.exportFunc("vontask_handle", handleFn)
			builder.exportMemory("memory")

			return builder.build()
		}()

		_, err = invokeHand(t, exit, DefaultLimits())
		if KindOf(err) != KindExit || !strings.Contains(err.Error(), "code 3") {
			t.Fatalf("exit kind = %v, err = %v", KindOf(err), err)
		}

		recursion := func() []byte {
			builder := &wasmBuilder{memoryPages: 1}
			initFn := builder.addFunc(nil, nil, []byte{0x0b})
			allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(16), []byte{0x0b}))
			self := builder.funcImports + len(builder.funcs)
			handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(opI32Const(0), opI32Const(0), opCall(self), []byte{0x0b}))
			builder.exportFunc("_initialize", initFn)
			builder.exportFunc("vontask_alloc", allocFn)
			builder.exportFunc("vontask_handle", handleFn)
			builder.exportMemory("memory")

			return builder.build()
		}()

		_, err = invokeHand(t, recursion, DefaultLimits())
		if KindOf(err) != KindTrap || !strings.Contains(err.Error(), "stack") {
			t.Fatalf("recursion kind = %v, err = %v", KindOf(err), err)
		}
	})

	t.Run("endless loop deadline", func(t *testing.T) {
		builder := handleOnlyModule([]byte{0x7f, 0x7f}, []byte{0x7e}, appendOps(
			[]byte{0x03, 0x40, 0x0c, 0x00, 0x0b},
			opI64Const(0),
			[]byte{0x0b},
		))
		limits := DefaultLimits()
		limits.CallDeadline = 150 * time.Millisecond
		start := time.Now()
		_, err := invokeHand(t, builder.build(), limits)

		if KindOf(err) != KindDeadline {
			t.Fatalf("endless loop kind = %v, err = %v", KindOf(err), err)
		}

		if time.Since(start) > 5*time.Second {
			t.Fatalf("deadline took %s", time.Since(start))
		}
	})

	t.Run("host calls", func(t *testing.T) {
		invalidPointer := func() []byte {
			builder := &wasmBuilder{memoryPages: 1}
			callIndex := builder.importFunc("vontask_v0alpha1", "call", []byte{0x7f, 0x7f}, []byte{0x7e})
			initFn := builder.addFunc(nil, nil, []byte{0x0b})
			allocFn := builder.addFunc([]byte{0x7f}, []byte{0x7f}, appendOps(opI32Const(4096), []byte{0x0b}))
			handleBody := appendOps(opI32Const(65535), opI32Const(200), opCall(callIndex), []byte{0x0b})
			handleFn := builder.addFunc([]byte{0x7f, 0x7f}, []byte{0x7e}, handleBody)
			builder.exportFunc("_initialize", initFn)
			builder.exportFunc("vontask_alloc", allocFn)
			builder.exportFunc("vontask_handle", handleFn)
			builder.exportMemory("memory")

			return builder.build()
		}()

		_, err := invokeHand(t, invalidPointer, DefaultLimits())
		if KindOf(err) != KindMalformed || !strings.Contains(err.Error(), "host call range") {
			t.Fatalf("invalid host call pointer kind = %v, err = %v", KindOf(err), err)
		}

		cases := []struct {
			name    string
			request string
			code    string
		}{
			{name: "malformed JSON", request: `not-json`, code: abi.CodeInvalidRequest},
			{name: "unknown method", request: `{"method":"evil.call","params":null}`, code: abi.CodeInvalidRequest},
			{name: "invalid params", request: `{"method":"storage.get","params":"oops"}`, code: abi.CodeInvalidRequest},
			{name: "invalid log level", request: `{"method":"log.write","params":{"level":"fatal","message":"x"}}`, code: abi.CodeInvalidRequest},
		}

		for _, testCase := range cases {
			t.Run(testCase.name, func(t *testing.T) {
				_, err := invokeHand(t, hostCallModule([]byte(testCase.request)).build(), DefaultLimits())
				if KindOf(err) != KindGuest {
					t.Fatalf("kind = %v, err = %v", KindOf(err), err)
				}

				var typed *Error
				if !errors.As(err, &typed) || typed.Code != testCase.code {
					t.Fatalf("code = %+v, want %q", typed, testCase.code)
				}
			})
		}

		limits := DefaultLimits()
		limits.LineBytes = 8
		_, err = invokeHand(t, hostCallModule([]byte(`{"method":"log.write","params":{"level":"info","message":"too long message"}}`)).build(), limits)
		if KindOf(err) != KindLimit {
			t.Fatalf("host log line kind = %v, err = %v", KindOf(err), err)
		}
	})
}
