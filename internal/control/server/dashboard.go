package server

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/httpapi"
)

// contentPolicy lacks the origins that a page may connect to, which depend on the installation.
const contentPolicy = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; " +
	"font-src 'self' data:; worker-src 'self' blob:; object-src 'none'; base-uri 'none'; " +
	"frame-ancestors 'none'; frame-src 'self'; form-action 'self'; connect-src 'self'"

// dashboard serves built files and answers any other path with index.html so client-side routes can be reloaded. Its
// pages may also connect to the given origins.
func dashboard(directory string, origins []string) (http.Handler, error) {
	root, err := os.OpenRoot(directory)

	if err != nil {
		return nil, err
	}

	files := root.FS()
	policy := strings.Join(append([]string{contentPolicy}, origins...), " ")

	if _, err := fs.Stat(files, "index.html"); err != nil {
		return nil, errors.Join(err, root.Close())
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			missing(w, r)

			return
		}

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		information, err := fs.Stat(files, name)
		header := w.Header()

		if err != nil || information.IsDir() {
			// A missing asset must fail instead of returning HTML with a success status.
			if strings.HasPrefix(name, "assets/") {
				missing(w, r)

				return
			}

			name = "index.html"
		}

		if strings.HasPrefix(name, "assets/") {
			header.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			header.Set("Cache-Control", "no-cache")
		}

		header.Set("Content-Security-Policy", policy)

		http.ServeFileFS(w, r, files, name)
	}), nil
}

func missing(w http.ResponseWriter, r *http.Request) {
	httpapi.Fail(w, r, fault.New(http.StatusNotFound, "not_found", "This address does not exist."))
}
