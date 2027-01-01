package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	buildRoot   string
	buildMu     sync.Mutex
	builtGuests = map[string][]byte{}
	repoRoot    string
)

func TestMain(m *testing.M) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "cannot locate test source")
		os.Exit(1)
	}

	repoRoot = filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))

	dir, err := os.MkdirTemp("", "vontask-host-guests-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	buildRoot = dir
	code := m.Run()

	for _, runtime := range []*Runtime{shared, breakerHost} {
		if runtime == nil {
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = runtime.Shutdown(ctx)
		cancel()
	}

	_ = os.RemoveAll(buildRoot)
	os.Exit(code)
}

func guestBytes(t testing.TB, name string) []byte {
	t.Helper()

	buildMu.Lock()
	defer buildMu.Unlock()

	if data, ok := builtGuests[name]; ok {
		return data
	}

	sourceDir := filepath.Join(repoRoot, "internal", "extension", "host", "testdata", "guest", name)
	moduleDir, err := os.MkdirTemp(buildRoot, name+"-")
	if err != nil {
		t.Fatalf("create guest module directory: %v", err)
	}

	goMod := fmt.Sprintf("module guest\n\ngo 1.27.3\n\nrequire github.com/vontask/runtime v0.0.0\n\nreplace github.com/vontask/runtime => %q\n", filepath.ToSlash(repoRoot))
	if err := os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write guest go.mod: %v", err)
	}

	entries, err := os.ReadDir(sourceDir)
	if err != nil {
		t.Fatalf("read guest source: %v", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}

		content, err := os.ReadFile(filepath.Join(sourceDir, entry.Name()))
		if err != nil {
			t.Fatalf("read guest source file: %v", err)
		}

		if err := os.WriteFile(filepath.Join(moduleDir, entry.Name()), content, 0o600); err != nil {
			t.Fatalf("write guest source file: %v", err)
		}
	}

	output := filepath.Join(moduleDir, "guest.wasm")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	command := exec.CommandContext(ctx, "go", "build", "-buildmode=c-shared", "-o", output, ".")
	command.Dir = moduleDir
	command.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")

	combined, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("build guest %s: %v\n%s", name, err, combined)
	}

	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read built guest: %v", err)
	}

	builtGuests[name] = data

	return data
}
