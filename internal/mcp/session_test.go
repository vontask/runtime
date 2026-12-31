package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/vontask/runtime/internal/client"
	"github.com/vontask/runtime/internal/mcp"
)

const (
	someSpace    = "11111111-1111-1111-1111-111111111111"
	someInstance = "22222222-2222-2222-2222-222222222222"
)

// ask calls one tool of a server whose API answers every request with the given document.
func ask(t *testing.T, name string, arguments object, answer func(*http.Request) any) (object, bool) {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_ = json.NewEncoder(writer).Encode(answer(request))
	}))

	defer server.Close()

	api, err := client.NewClient(server.URL)

	if err != nil {
		t.Fatal(err)
	}

	near, far := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(t.Context())

	defer cancel()

	if _, err := mcp.New(api, mcp.Options{Workspace: someSpace}).Connect(ctx, far, nil); err != nil {
		t.Fatal(err)
	}

	session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, near, nil)

	if err != nil {
		t.Fatal(err)
	}

	defer session.Close()

	result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: arguments})

	if err != nil {
		t.Fatal(err)
	}

	var content object

	if err := json.Unmarshal([]byte(result.Content[0].(*sdk.TextContent).Text), &content); err != nil {
		t.Fatal(err)
	}

	return content, result.IsError
}

func entry(rendered bool) object {
	return object{
		"name": "a.txt", "kind": "file", "size": 5, "modifiedAt": "2026-12-31T00:00:00Z", "managed": rendered,
		"rendered": rendered, "drifted": false, "executable": false,
	}
}

func TestRenderedFilesStayOutOfReach(t *testing.T) {
	arguments := object{"instance": someInstance, "path": "a.txt"}

	content, failed := ask(t, "read_file", arguments, func(*http.Request) any {
		return object{"path": "a.txt", "digest": strings.Repeat("0", 64), "entry": entry(true), "content": seeded}
	})

	if !failed || field(content, "error", "code") != "secret_protected" || strings.Contains(fmt.Sprint(content), seeded) {
		t.Fatalf("rendered file: %v", content)
	}

	arguments["offset"] = 4

	content, failed = ask(t, "read_file", arguments, func(*http.Request) any {
		return object{
			"path": "a.txt", "digest": strings.Repeat("0", 64), "entry": entry(false),
			"content": strings.Repeat("é", 40000),
		}
	})

	if failed || field(content, "record", "content") != strings.Repeat("é", 16384) || content["nextStep"] == nil {
		t.Fatalf("large file: failed=%v, %d bytes", failed, len(field(content, "record", "content")))
	}
}

func TestConsoleKeepsTheNewestLines(t *testing.T) {
	content, failed := ask(t, "read_console", object{"instance": someInstance, "limit": 5000},
		func(request *http.Request) any {
			if request.URL.Query().Get("limit") != "200" {
				t.Errorf("limit: %s", request.URL.RawQuery)
			}

			var lines []object

			for index := range 200 {
				lines = append(lines, object{"position": index, "text": strings.Repeat("x", 1024)})
			}

			return object{"lines": lines, "next": 200, "earlier": false, "lost": false}
		})

	record, _ := content["record"].(map[string]any)
	lines, _ := record["lines"].([]any)

	if failed || len(lines) != 32 || lines[31].(map[string]any)["position"] != float64(199) || record["earlier"] != true {
		t.Fatalf("console: failed=%v, %d lines", failed, len(lines))
	}
}

func TestLargeFoldersArePaged(t *testing.T) {
	content, failed := ask(t, "list_files", object{"instance": someInstance, "offset": 200},
		func(*http.Request) any {
			entries := make([]object, 450)

			for index := range entries {
				entries[index] = entry(false)
			}

			return object{"path": "", "entries": entries, "truncated": false}
		})

	record, _ := content["record"].(map[string]any)
	entries, _ := record["entries"].([]any)

	if failed || len(entries) != 200 || record["nextOffset"] != float64(400) {
		t.Fatalf("folder: failed=%v, %d entries", failed, len(entries))
	}
}
