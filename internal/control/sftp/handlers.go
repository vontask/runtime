package sftp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	pkgsftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/release"
)

var errNoSuchFile = described(pkgsftp.ErrSSHFxNoSuchFile, "file_not_found")

func described(base error, code string) error {
	return fmt.Errorf("%s: %w", code, base)
}

func refusal(_ int, code string, message string) error {
	base := errorBase(code)

	if code == "not_found" || code == "volume_missing" {
		base = pkgsftp.ErrSSHFxNoSuchFile
	}

	if message == "" {
		message = code
	}

	return fmt.Errorf("%s: %w", message, base)
}

func errorBase(code string) error {
	switch code {
	case "file_not_found", "not_found", "volume_missing":
		return pkgsftp.ErrSSHFxNoSuchFile
	case "forbidden", "path_managed", "path_protected", "secret_protected", "approval_required", "unauthenticated",
		"fresh_sign_in_required", "credentials_rejected", "second_factor_required":
		return pkgsftp.ErrSSHFxPermissionDenied
	case "unsupported":
		return pkgsftp.ErrSSHFxOpUnsupported
	default:
		return pkgsftp.ErrSSHFxFailure
	}
}

func mapFailure(_ int, code string) error {
	switch code {
	case "file_not_found", "not_found", "volume_missing", "path_invalid":
		return described(errorBase(code), code)
	case "forbidden", "path_managed", "path_protected", "secret_protected", "approval_required", "unauthenticated",
		"fresh_sign_in_required", "credentials_rejected", "second_factor_required", "path_linked",
		"path_special", "not_deployed", "instance_busy", "file_changed", "file_exists", "instance_stopped",
		"file_too_large", "archive_invalid", "unsupported":
		return described(errorBase(code), code)
	default:
		return described(errorBase(code), code)
	}
}

// captureWriter records the JSON response of a Runtime handler for the SFTP gateway.
type captureWriter struct {
	header http.Header

	status int

	body bytes.Buffer
}

func newCapture() *captureWriter {
	return &captureWriter{header: http.Header{}}
}

func (writer *captureWriter) Header() http.Header {
	return writer.header
}

func (writer *captureWriter) WriteHeader(status int) {
	if writer.status == 0 {
		writer.status = status
	}
}

func (writer *captureWriter) Write(content []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}

	return writer.body.Write(content)
}

func (writer *captureWriter) result() error {
	status := writer.status
	if status == 0 {
		status = http.StatusOK
	}

	if status < http.StatusBadRequest {
		return nil
	}

	var body generated.ErrorBody

	if err := json.Unmarshal(writer.body.Bytes(), &body); err == nil && body.Error.Code != "" {
		return mapFailure(status, body.Error.Code)
	}

	return mapFailure(status, "request_failed")
}

type sftpHandlers struct {
	conn *connection
}

func newRequestServer(channel ssh.Channel, handlers *sftpHandlers) *pkgsftp.RequestServer {
	return pkgsftp.NewRequestServer(channel, pkgsftp.Handlers{
		FileGet: handlers, FilePut: handlers, FileList: handlers, FileCmd: handlers,
	})
}

func (handler *sftpHandlers) server() *Server {
	return handler.conn.server
}

func (handler *sftpHandlers) invoke(
	ctx context.Context,
	method string,
	content []byte,
	call func(*http.Request, http.ResponseWriter),
) ([]byte, error) {
	var reader io.Reader

	if content != nil {
		reader = bytes.NewReader(content)
	}

	request, err := http.NewRequestWithContext(ctx, method, "http://sftp.internal/", reader)

	if err != nil {
		return nil, refusal(0, "request_failed", "")
	}

	if content != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	capture := newCapture()
	aborted := false

	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				if !isAbort(recovered) {
					panic(recovered)
				}

				aborted = true
			}
		}()

		call(request, capture)
	}()

	if aborted {
		return nil, refusal(0, "request_aborted", "")
	}

	if err := capture.result(); err != nil {
		return nil, err
	}

	return capture.body.Bytes(), nil
}

func (handler *sftpHandlers) resolveWorkspace(ctx context.Context, slug string) (uuid.UUID, error) {
	var workspace uuid.UUID

	err := handler.server().pool.QueryRow(
		ctx, "SELECT id FROM workspaces WHERE slug = $1", slug,
	).Scan(&workspace)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, errNoSuchFile
		}

		return uuid.Nil, refusal(0, "failed", "")
	}

	return workspace, nil
}

func optional(value string) *string {
	if value == "" {
		return nil
	}

	return &value
}

func (handler *sftpHandlers) listFiles(
	ctx context.Context,
	workspace uuid.UUID,
	instance uuid.UUID,
	volume string,
	rel string,
) (generated.FileListing, error) {
	params := generated.ListFilesParams{Path: optional(rel), Volume: optional(volume)}

	content, err := handler.invoke(ctx, http.MethodGet, nil, func(request *http.Request, w http.ResponseWriter) {
		handler.server().sessions.ListFiles(w, request, workspace, instance, params)
	})

	if err != nil {
		return generated.FileListing{}, err
	}

	var listing generated.FileListing

	if err := json.Unmarshal(content, &listing); err != nil {
		return generated.FileListing{}, refusal(0, "failed", "")
	}

	return listing, nil
}

func (handler *sftpHandlers) realLocation(ctx context.Context, loc location) (uuid.UUID, error) {
	if !loc.real() {
		return uuid.Nil, refuseVirtualWrite()
	}

	if loc.rel != "" {
		if err := validRelative(loc.rel); err != nil {
			return uuid.Nil, err
		}
	}

	if loc.volume != "" && !release.ValidVolume(loc.volume) {
		return uuid.Nil, errNoSuchFile
	}

	return handler.resolveWorkspace(ctx, loc.workspaceSlug)
}

func validRelative(name string) error {
	if name == "" {
		return nil
	}

	if strings.HasPrefix(name, "/") || strings.ContainsRune(name, '\x00') {
		return refusal(0, "path_invalid", "The path is not relative to the instance.")
	}

	for _, component := range strings.Split(name, "/") {
		if component == "" || component == "." || component == ".." {
			return refusal(0, "path_traversal", "Paths may not contain empty, . or .. components.")
		}
	}

	return nil
}

func refuseVirtualWrite() error {
	return described(pkgsftp.ErrSSHFxPermissionDenied, "virtual_path_read_only")
}

func (handler *sftpHandlers) authorize(
	ctx context.Context,
	loc location,
	permission access.Permission,
) (uuid.UUID, error) {
	workspace, err := handler.realLocation(ctx, loc)

	if err != nil {
		return uuid.Nil, err
	}

	if err := handler.server().sessions.CheckAccess(
		ctx, workspace, loc.instance, loc.volume, permission,
	); err != nil {
		return uuid.Nil, translateFault(err)
	}

	return workspace, nil
}

func (handler *sftpHandlers) checkVirtual(ctx context.Context, loc location) (uuid.UUID, error) {
	switch loc.kind {
	case locRoot, locWorkspaces:
		return uuid.Nil, nil
	case locWorkspace:
		workspace, err := handler.resolveWorkspace(ctx, loc.workspaceSlug)

		if err != nil {
			return uuid.Nil, err
		}

		if err := access.Reachable(ctx, handler.server().pool, workspace, access.FileRead); err != nil {
			return uuid.Nil, translateFault(err)
		}

		return workspace, nil
	case locInstances:
		return handler.resolveWorkspace(ctx, loc.workspaceSlug)
	case locInstance:
		workspace, err := handler.resolveWorkspace(ctx, loc.workspaceSlug)

		if err != nil {
			return uuid.Nil, err
		}

		if err := handler.server().sessions.CheckAccess(
			ctx, workspace, loc.instance, "", access.FileRead,
		); err != nil {
			return uuid.Nil, translateFault(err)
		}

		return workspace, nil
	case locVolumes:
		workspace, err := handler.resolveWorkspace(ctx, loc.workspaceSlug)

		if err != nil {
			return uuid.Nil, err
		}

		if err := handler.server().sessions.CheckAccess(
			ctx, workspace, loc.instance, "", access.FileRead,
		); err != nil {
			return uuid.Nil, translateFault(err)
		}

		return workspace, nil
	default:
		return uuid.Nil, errNoSuchFile
	}
}

func (handler *sftpHandlers) entries(ctx context.Context, loc location) ([]os.FileInfo, error) {
	switch loc.kind {
	case locRoot:
		return []os.FileInfo{directoryInfo("workspaces")}, nil
	case locWorkspaces:
		return handler.workspaces(ctx)
	case locWorkspace:
		if _, err := handler.checkVirtual(ctx, loc); err != nil {
			return nil, err
		}

		return []os.FileInfo{directoryInfo("instances")}, nil
	case locInstances:
		return handler.instances(ctx, loc.workspaceSlug)
	case locInstance:
		if _, err := handler.checkVirtual(ctx, loc); err != nil {
			return nil, err
		}

		return []os.FileInfo{directoryInfo("live"), directoryInfo("volumes")}, nil
	case locVolumes:
		return handler.volumes(ctx, loc)
	case locReal:
		_, err := handler.authorize(ctx, loc, access.FileRead)

		if err != nil {
			return nil, err
		}

		workspace, err := handler.resolveWorkspace(ctx, loc.workspaceSlug)

		if err != nil {
			return nil, err
		}

		listing, err := handler.listFiles(ctx, workspace, loc.instance, loc.volume, loc.rel)

		if err != nil {
			return nil, err
		}

		items := make([]os.FileInfo, 0, len(listing.Entries))

		for _, entry := range listing.Entries {
			items = append(items, entryInfo{
				name: entry.Name, size: entry.Size, mode: modeFor(entry), modTime: entry.ModifiedAt,
			})
		}

		return items, nil
	default:
		return nil, errNoSuchFile
	}
}

func modeFor(entry generated.FileEntry) os.FileMode {
	switch entry.Kind {
	case generated.EntryFolder:
		return os.ModeDir | 0o755
	case generated.EntryLink:
		return os.ModeSymlink | 0o777
	case generated.EntryOther:
		return os.ModeDevice | 0o600
	default:
		if entry.Executable {
			return 0o755
		}

		return 0o644
	}
}

func (handler *sftpHandlers) workspaces(ctx context.Context) ([]os.FileInfo, error) {
	rows, err := handler.server().pool.Query(ctx, "SELECT id, slug FROM workspaces ORDER BY slug")

	if err != nil {
		return nil, refusal(0, "failed", "")
	}

	defer rows.Close()

	var items []os.FileInfo

	for rows.Next() {
		var id uuid.UUID
		var slug string

		if err := rows.Scan(&id, &slug); err != nil {
			return nil, refusal(0, "failed", "")
		}

		if err := access.Reachable(ctx, handler.server().pool, id, access.FileRead); err == nil {
			items = append(items, directoryInfo(slug))
		}
	}

	return items, nil
}

func (handler *sftpHandlers) instances(ctx context.Context, slug string) ([]os.FileInfo, error) {
	workspace, err := handler.resolveWorkspace(ctx, slug)

	if err != nil {
		return nil, err
	}

	subject := access.Current(ctx).ID
	roles := access.Roles(access.FileRead)

	statement := `
		SELECT i.id FROM instances i
		WHERE i.workspace_id = $1 AND i.removed_at IS NULL AND ` +
		access.InstanceClause("i.id", "i.application_id", "i.environment_id", 2) + `
		ORDER BY i.id`

	rows, err := handler.server().pool.Query(ctx, statement, workspace, subject, roles)

	if err != nil {
		return nil, refusal(0, "failed", "")
	}

	defer rows.Close()

	var items []os.FileInfo

	for rows.Next() {
		var id uuid.UUID

		if err := rows.Scan(&id); err != nil {
			return nil, refusal(0, "failed", "")
		}

		items = append(items, directoryInfo(id.String()))
	}

	return items, nil
}

func (handler *sftpHandlers) volumes(ctx context.Context, loc location) ([]os.FileInfo, error) {
	workspace, err := handler.checkVirtual(ctx, loc)

	if err != nil {
		return nil, err
	}

	var releaseID *uuid.UUID

	if err := handler.server().pool.QueryRow(ctx,
		"SELECT desired_release_id FROM instances WHERE workspace_id = $1 AND id = $2 AND removed_at IS NULL",
		workspace, loc.instance,
	).Scan(&releaseID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}

		return nil, refusal(0, "failed", "")
	}

	if releaseID == nil {
		return nil, nil
	}

	stored, err := releases.LoadManifest(ctx, handler.server().pool, workspace, *releaseID)

	if err != nil {
		// An instance without a readable release declares no volumes to list.
		return nil, nil //nolint:nilerr // the directory stays empty when there is no release to describe
	}

	items := make([]os.FileInfo, 0, len(stored.Manifest.Workload.Volumes))

	for _, volume := range stored.Manifest.Workload.Volumes {
		items = append(items, directoryInfo(volume.Name))
	}

	return items, nil
}

func (handler *sftpHandlers) statInfo(ctx context.Context, loc location) (os.FileInfo, error) {
	if !loc.real() {
		if _, err := handler.checkVirtual(ctx, loc); err != nil {
			return nil, err
		}

		name := "/"

		switch loc.kind {
		case locRoot:
			name = "/"
		case locWorkspaces:
			name = "workspaces"
		case locWorkspace:
			name = loc.workspaceSlug
		case locInstances:
			name = "instances"
		case locInstance:
			name = loc.instance.String()
		case locVolumes:
			name = "volumes"
		}

		return directoryInfo(name), nil
	}

	workspace, err := handler.authorize(ctx, loc, access.FileRead)

	if err != nil {
		return nil, err
	}

	if loc.rel == "" {
		if _, err := handler.listFiles(ctx, workspace, loc.instance, loc.volume, ""); err != nil {
			return nil, err
		}

		name := "live"
		if loc.volume != "" {
			name = loc.volume
		}

		return directoryInfo(name), nil
	}

	parent := path.Dir(loc.rel)
	if parent == "." {
		parent = ""
	}

	listing, err := handler.listFiles(ctx, workspace, loc.instance, loc.volume, parent)

	if err != nil {
		return nil, err
	}

	base := path.Base(loc.rel)

	for _, entry := range listing.Entries {
		if entry.Name == base {
			return entryInfo{
				name: entry.Name, size: entry.Size, mode: modeFor(entry), modTime: entry.ModifiedAt,
			}, nil
		}
	}

	return nil, errNoSuchFile
}

func (handler *sftpHandlers) Filelist(request *pkgsftp.Request) (pkgsftp.ListerAt, error) {
	ctx, cancel := handler.conn.operationContext(request.Context(), operationTimeout)
	defer cancel()

	if err := handler.conn.verify(ctx); err != nil {
		return nil, translateFault(err)
	}

	loc, err := parsePath(request.Filepath)

	if err != nil {
		return nil, err
	}

	switch request.Method {
	case "List":
		items, err := handler.entries(ctx, loc)

		if err != nil {
			return nil, err
		}

		release, ok := handler.conn.acquireHandle()
		if !ok {
			return nil, refusal(0, "too_many_open_files", "")
		}

		return &lister{entries: items, release: release}, nil
	case "Stat", "Lstat":
		info, err := handler.statInfo(ctx, loc)

		if err != nil {
			return nil, err
		}

		return &lister{entries: []os.FileInfo{info}}, nil
	default:
		return nil, described(pkgsftp.ErrSSHFxOpUnsupported, "unsupported")
	}
}

func (handler *sftpHandlers) RealPath(name string) (string, error) {
	if name == "" {
		return "/", nil
	}

	cleaned := path.Clean("/" + strings.TrimPrefix(name, "/"))

	if cleaned == "." || cleaned == "" {
		return "/", nil
	}

	return cleaned, nil
}

func (handler *sftpHandlers) Readlink(string) (string, error) {
	return "", described(pkgsftp.ErrSSHFxOpUnsupported, "links_are_not_supported")
}

// Lstat makes symbolic links in listings visible as links without following them.
func (handler *sftpHandlers) Lstat(request *pkgsftp.Request) (pkgsftp.ListerAt, error) {
	return handler.Filelist(request)
}

func (handler *sftpHandlers) Filecmd(request *pkgsftp.Request) error {
	ctx, cancel := handler.conn.operationContext(request.Context(), operationTimeout)
	defer cancel()

	if err := handler.conn.verify(ctx); err != nil {
		return translateFault(err)
	}

	switch request.Method {
	case "Mkdir":
		loc, err := parsePath(request.Filepath)

		if err != nil {
			return err
		}

		if !loc.real() || loc.rel == "" {
			return refuseVirtualWrite()
		}

		workspace, err := handler.authorize(ctx, loc, access.FileWrite)

		if err != nil {
			return err
		}

		body, _ := json.Marshal(generated.FolderCreate{Path: loc.rel})
		params := generated.CreateFolderParams{Volume: optional(loc.volume)}

		_, err = handler.invoke(ctx, http.MethodPost, body, func(r *http.Request, w http.ResponseWriter) {
			handler.server().sessions.CreateFolder(w, r, workspace, loc.instance, params)
		})

		return err
	case "Remove", "Rmdir":
		loc, err := parsePath(request.Filepath)

		if err != nil {
			return err
		}

		if !loc.real() || loc.rel == "" {
			return refuseVirtualWrite()
		}

		info, err := handler.statInfo(ctx, loc)

		if err != nil {
			return err
		}

		if request.Method == "Remove" && info.IsDir() {
			return described(pkgsftp.ErrSSHFxFailure, "path_is_a_directory")
		}

		if request.Method == "Rmdir" && !info.IsDir() {
			return described(pkgsftp.ErrSSHFxFailure, "not_a_directory")
		}

		if request.Method == "Rmdir" && info.IsDir() {
			entries, err := handler.entries(ctx, loc)

			if err != nil {
				return err
			}

			if len(entries) > 0 {
				return described(pkgsftp.ErrSSHFxFailure, "directory_not_empty")
			}
		}

		workspace, err := handler.resolveWorkspace(ctx, loc.workspaceSlug)

		if err != nil {
			return err
		}

		body, _ := json.Marshal(generated.FileDelete{Paths: []string{loc.rel}})
		params := generated.DeleteFilesParams{Volume: optional(loc.volume)}

		_, err = handler.invoke(ctx, http.MethodPost, body, func(r *http.Request, w http.ResponseWriter) {
			handler.server().sessions.DeleteFiles(w, r, workspace, loc.instance, params)
		})

		return err
	case "Rename":
		return handler.rename(ctx, request, false)
	case "PosixRename":
		return handler.rename(ctx, request, true)
	case "Setstat", "Fsetstat", "Symlink", "Link", "StatVFS":
		return described(pkgsftp.ErrSSHFxOpUnsupported, "unsupported_operation")
	default:
		return described(pkgsftp.ErrSSHFxOpUnsupported, "unsupported_operation")
	}
}

func (handler *sftpHandlers) PosixRename(request *pkgsftp.Request) error {
	ctx, cancel := handler.conn.operationContext(request.Context(), operationTimeout)
	defer cancel()

	if err := handler.conn.verify(ctx); err != nil {
		return translateFault(err)
	}

	return handler.rename(ctx, request, true)
}

func (handler *sftpHandlers) rename(ctx context.Context, request *pkgsftp.Request, replace bool) error {
	source, err := parsePath(request.Filepath)

	if err != nil {
		return err
	}

	target, err := parsePath(request.Target)

	if err != nil {
		return err
	}

	if !source.real() || !target.real() || source.rel == "" || target.rel == "" {
		return refuseVirtualWrite()
	}

	if source.instance != target.instance || source.volume != target.volume ||
		source.workspaceSlug != target.workspaceSlug {
		return described(pkgsftp.ErrSSHFxOpUnsupported, "cross_instance_move_unsupported")
	}

	workspace, err := handler.authorize(ctx, source, access.FileWrite)

	if err != nil {
		return err
	}

	body, _ := json.Marshal(generated.FileMove{Path: source.rel, Target: target.rel, Replace: &replace})
	params := generated.MoveFileParams{Volume: optional(source.volume)}

	_, err = handler.invoke(ctx, http.MethodPost, body, func(r *http.Request, w http.ResponseWriter) {
		handler.server().sessions.MoveFile(w, r, workspace, source.instance, params)
	})

	return err
}

func (handler *sftpHandlers) StatVFS(*pkgsftp.Request) (*pkgsftp.StatVFS, error) {
	return nil, described(pkgsftp.ErrSSHFxOpUnsupported, "unsupported_operation")
}
