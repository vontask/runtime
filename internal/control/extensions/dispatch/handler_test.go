package dispatch

import (
	"encoding/json"
	"testing"
)

func TestBackendRequestPassesParamsWhole(t *testing.T) {
	params := json.RawMessage(`{"body":"the note text","method":"manual","query":"keep=this"}`)

	request, err := backendRequest("POST /notes", params)
	if err != nil {
		t.Fatal(err)
	}

	if request.Method != "POST" || request.Path != "/notes" || request.Query != "" || len(request.Headers) != 0 {
		t.Fatalf("backend request = %+v", request)
	}

	if string(request.Body) != string(params) {
		t.Fatalf("body = %s, want %s", request.Body, params)
	}

	list, err := backendRequest("GET /notes?scopeKind=instance", json.RawMessage(`{"severity":"warn","limit":5}`))
	if err != nil {
		t.Fatal(err)
	}

	if list.Method != "GET" || list.Path != "/notes" || list.Query != "scopeKind=instance&limit=5&severity=warn" ||
		len(list.Body) != 0 {
		t.Fatalf("GET backend request = %+v", list)
	}

	remove, err := backendRequest("DELETE /notes/abc", json.RawMessage(`{"reason":"done"}`))
	if err != nil {
		t.Fatal(err)
	}

	if remove.Method != "DELETE" || remove.Path != "/notes/abc" || remove.Query != "reason=done" ||
		len(remove.Body) != 0 {
		t.Fatalf("DELETE backend request = %+v", remove)
	}

	patch, err := backendRequest("PATCH /notes/abc", json.RawMessage(`{"body":"changed"}`))
	if err != nil {
		t.Fatal(err)
	}

	if patch.Method != "PATCH" || patch.Path != "/notes/abc" || string(patch.Body) != `{"body":"changed"}` {
		t.Fatalf("PATCH backend request = %+v", patch)
	}
}
