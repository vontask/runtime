package assets_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vontask/runtime/internal/command"
	"github.com/vontask/runtime/internal/control/controltest"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/settings"
)

const (
	bodyCap = 100_000_000

	// silence is much shorter than any real proxy allows, so that a slow answer would show.
	silence = 20 * time.Second
)

// edge is a proxy that refuses large bodies and cuts silent requests, and can lose requests and answers.
type edge struct {
	forward *httputil.ReverseProxy

	mutex sync.Mutex

	// down loses every part after the first, and fail loses this many of them.
	down bool

	fail int

	// drop loses the answers to this many completions, after the server has given them.
	drop int

	refused, lost int
}

func (edge *edge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength > bodyCap {
		edge.mutex.Lock()
		edge.refused++
		edge.mutex.Unlock()

		page(w, http.StatusRequestEntityTooLarge)

		return
	}

	part := r.Method == http.MethodPut && r.URL.Query().Get("offset") != "" && r.URL.Query().Get("offset") != "0"
	completion := strings.HasSuffix(r.URL.Path, "/complete")

	edge.mutex.Lock()

	lose := part && (edge.down || edge.fail > 0)

	if part && edge.fail > 0 {
		edge.fail--
	}

	unheard := completion && edge.drop > 0

	if unheard {
		edge.drop--
	}

	if lose || unheard {
		edge.lost++
	}

	edge.mutex.Unlock()

	if lose {
		page(w, 524)

		return
	}

	ctx, cancel := context.WithCancel(r.Context())

	defer cancel()

	watch := time.AfterFunc(silence, cancel)

	defer watch.Stop()

	r = r.WithContext(ctx)
	r.Body = &heard{ReadCloser: r.Body, watch: watch}

	if unheard {
		edge.forward.ServeHTTP(httptest.NewRecorder(), r)
		page(w, 524)

		return
	}

	edge.forward.ServeHTTP(&spoken{ResponseWriter: w, watch: watch}, r)
}

func page(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<html><body>The proxy gave up.</body></html>")
}

type heard struct {
	io.ReadCloser

	watch *time.Timer
}

func (heard *heard) Read(content []byte) (int, error) {
	heard.watch.Reset(silence)

	return heard.ReadCloser.Read(content)
}

type spoken struct {
	http.ResponseWriter

	watch *time.Timer
}

func (spoken *spoken) Write(content []byte) (int, error) {
	spoken.watch.Reset(silence)

	return spoken.ResponseWriter.Write(content)
}

func TestTransfersSurviveAProxy(t *testing.T) {
	control := controltest.Start(t, func(configured *settings.Settings) {
		configured.Assets = settings.Assets{Directory: t.TempDir(), Limit: 1 << 30}
		configured.Transfers.Part, configured.Transfers.Request = 200<<20, bodyCap
	})
	f := (&fixture{control: control, root: control.Setup(t)}).tenant(t, "main")

	target, err := url.Parse(control.URL)
	check(t, err)

	proxied := &edge{forward: &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) { request.SetURL(target) },
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			page(w, 524)
		},
	}}
	server := httptest.NewServer(proxied)

	t.Cleanup(server.Close)

	token := controltest.Expect[generated.TokenCreated](t, f.root, 201, post, f.prefix+"/tokens", object{"name": "cli"})
	controltest.Expect[any](t, f.root, 201, post, f.prefix+"/grants",
		object{"subjectId": token.Token.ID, "subjectKind": "token", "role": "admin", "scopeId": f.base})

	folder := t.TempDir()
	content := generate(7, 120<<20)
	source := filepath.Join(folder, "world.zip")
	check(t, os.WriteFile(source, content, 0o600))

	run := func(arguments ...string) (int, string) {
		var output, errors bytes.Buffer

		environment := map[string]string{
			"RUNTIME_SERVER": server.URL, "RUNTIME_TOKEN": token.Value, "RUNTIME_WORKSPACE": f.workspace.ID.String(),
			"RUNTIME_CONFIG": filepath.Join(folder, "config.json"),
		}
		code := command.Run(t.Context(), arguments, command.Streams{
			Output: &output, Errors: &errors, Interval: time.Millisecond,
			Environment: func(name string) string { return environment[name] },
		})

		return code, errors.String()
	}

	upload := []string{"asset", "upload", source, "--scope", f.left.String()}

	// The second part never gets through, so the command gives up with the first one stored.
	proxied.down = true

	if code, errors := run(upload...); code == 0 {
		t.Fatalf("the upload passed a proxy that was down: %s", errors)
	}

	// The same command continues. One more gateway failure and a completion whose answer is lost change nothing.
	proxied.down, proxied.fail, proxied.drop = false, 1, 1

	code, errors := run(upload...)

	if code != 0 || !strings.Contains(errors, "Resuming upload") {
		t.Fatalf("code = %d: %s", code, errors)
	}

	if proxied.refused != 0 || proxied.drop != 0 {
		t.Fatalf("refused = %d, answers still to lose = %d", proxied.refused, proxied.drop)
	}

	copied := filepath.Join(folder, "copy.zip")

	if code, errors := run("asset", "download", "world.zip", "--scope", f.left.String(), "--file", copied); code != 0 {
		t.Fatalf("download code = %d: %s", code, errors)
	}

	received, err := os.ReadFile(copied)
	check(t, err)

	if !bytes.Equal(received, content) {
		t.Fatalf("downloaded %d bytes", len(received))
	}

	// A completion that the proxy cuts while the server works on it succeeds when repeated, and once.
	small := []byte("interrupted")
	begun := f.begin(t, f.root, f.left, "small.jar", small)

	if status, _, failure := f.write(t, f.root, begun.ID, 0, small); status != 200 {
		t.Fatalf("status = %d: %+v", status, failure)
	}

	complete := f.prefix + "/uploads/" + begun.ID.String() + "/complete"

	for _, patience := range []time.Duration{time.Millisecond, 5 * time.Millisecond, 20 * time.Millisecond} {
		ctx, cancel := context.WithTimeout(t.Context(), patience)
		request, err := http.NewRequestWithContext(ctx, post, server.URL+"/api/v1"+complete, nil)
		check(t, err)
		f.root.Authorise(request)
		request.Header.Set("Origin", control.URL)

		if response, err := http.DefaultClient.Do(request); err == nil {
			_ = response.Body.Close()
		}

		cancel()
	}

	// The server may still be working on a request that was cut, and says so until it has finished.
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		response := f.root.Send(t, post, complete, nil)

		if response.Status == http.StatusCreated {
			break
		}

		if response.Status != http.StatusConflict || time.Now().After(deadline) {
			t.Fatalf("status = %d: %s", response.Status, response.Body)
		}
	}

	first := f.complete(t, f.root, begun.ID)

	if again := f.complete(t, f.root, begun.ID); first.Version != 1 || again.Version != 1 || again.AssetID != first.AssetID {
		t.Fatalf("versions = %+v and %+v", first, again)
	}

	if published := f.audited(t, "asset.published"); published != 2 {
		t.Fatalf("published %d versions", published)
	}
}
