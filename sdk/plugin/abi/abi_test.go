package abi_test

import (
	"encoding/json"
	"testing"

	"github.com/vontask/runtime/sdk/plugin/abi"
)

func TestABIJSON(t *testing.T) {
	requestJSON := `{
		"type":"http",
		"context":{
			"pluginId":"acme/test",
			"pluginVersion":"1.2.0",
			"activationId":"act-1",
			"workspaceId":"ws-1",
			"invocationId":"inv-1",
			"settings":{"refreshSeconds":"30"},
			"principal":{"id":"person-1","name":"Avery"}
		},
		"payload":{"method":"GET","path":"/status/alpha","query":"a=1","headers":{"X-Test":["one"]},"body":"aGVsbG8="}
	}`

	var request abi.Request
	if err := json.Unmarshal([]byte(requestJSON), &request); err != nil {
		t.Fatalf("decode request: %v", err)
	}

	if request.Type != abi.TypeHTTP || request.Context.ActivationID != "act-1" ||
		request.Context.PluginID != "acme/test" || request.Context.Principal == nil ||
		request.Context.Principal.Name != "Avery" || request.Context.Settings["refreshSeconds"] != "30" {
		t.Fatalf("unexpected context: %+v", request.Context)
	}

	var payload abi.HTTPRequest
	if err := json.Unmarshal(request.Payload, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	if payload.Method != "GET" || payload.Path != "/status/alpha" || string(payload.Body) != "hello" {
		t.Fatalf("unexpected payload: %+v", payload)
	}

	encoded, err := json.Marshal(abi.Context{
		PluginID:      "acme/test",
		PluginVersion: "1.2.0",
		ActivationID:  "act-1",
		WorkspaceID:   "ws-1",
		InvocationID:  "inv-1",
		Settings:      map[string]string{"refreshSeconds": "30"},
		Principal:     &abi.Principal{ID: "person-1", Name: "Avery"},
	})
	if err != nil {
		t.Fatalf("encode context: %v", err)
	}

	var object map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("decode encoded context: %v", err)
	}

	for _, key := range []string{"pluginId", "pluginVersion", "activationId", "workspaceId", "invocationId", "settings", "principal"} {
		if _, ok := object[key]; !ok {
			t.Fatalf("encoded context %s is missing %q", encoded, key)
		}
	}

	callJSON := `{"method":"log.write","params":{"level":"info","message":"hello"}}`
	var call abi.HostCall
	if err := json.Unmarshal([]byte(callJSON), &call); err != nil {
		t.Fatalf("decode host call: %v", err)
	}

	if call.Method != abi.MethodLogWrite {
		t.Fatalf("unexpected host method %q", call.Method)
	}

	var logParams abi.LogParams
	if err := json.Unmarshal(call.Params, &logParams); err != nil {
		t.Fatalf("decode log params: %v", err)
	}

	if logParams.Level != "info" || logParams.Message != "hello" {
		t.Fatalf("unexpected log params: %+v", logParams)
	}

	responseJSON := `{"result":{"ok":true}}`
	var response abi.Response
	if err := json.Unmarshal([]byte(responseJSON), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if response.Error != nil || string(response.Result) != `{"ok":true}` {
		t.Fatalf("unexpected response: %+v", response)
	}

	errorResponse := abi.Response{Error: &abi.Error{Code: abi.CodePermissionDenied, Message: "no"}}
	encodedError, err := json.Marshal(errorResponse)
	if err != nil {
		t.Fatalf("encode error response: %v", err)
	}

	var errorObject map[string]json.RawMessage
	if err := json.Unmarshal(encodedError, &errorObject); err != nil {
		t.Fatalf("decode error response: %v", err)
	}

	if _, ok := errorObject["error"]; !ok || errorObject["result"] != nil {
		t.Fatalf("unexpected error response JSON %s", encodedError)
	}
}
