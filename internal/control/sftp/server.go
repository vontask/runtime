package sftp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/ssh"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/sessions"
)

const (
	authTimeout = 10 * time.Second

	auditTimeout = 5 * time.Second

	// nameLimit is the longest email address, so a longer name was never an account's.
	nameLimit = 254

	// operationTimeout bounds a single metadata request. Streaming reads and changes use the session lifetimes.
	operationTimeout = 2 * time.Minute
)

// Options holds what the SFTP gateway borrows from the control plane.
type Options struct {
	Config Config

	Pool *pgxpool.Pool

	Identity *identity.Handler

	Sessions *sessions.Handler

	// Limit is the largest file that a write may bring. Zero means no limit.
	Limit int64

	Logger *slog.Logger
}

// Server serves SFTP on one listener. It is created only when SFTP is enabled.
type Server struct {
	config Config

	signer ssh.Signer

	pool *pgxpool.Pool

	identity *identity.Handler

	sessions *sessions.Handler

	limit int64

	logger *slog.Logger

	address atomic.Value

	mutex sync.Mutex

	connections int

	handshakes int

	users map[uuid.UUID]int

	open map[net.Conn]struct{}

	wait sync.WaitGroup
}

// NewServer validates the configuration and loads the host key. It binds nothing.
func NewServer(options Options) (*Server, error) {
	if options.Pool == nil || options.Identity == nil || options.Sessions == nil {
		return nil, errors.New("the SFTP gateway needs the pool, identity, and sessions handlers")
	}

	config := options.Config.defaults()

	if err := config.validate(); err != nil {
		return nil, err
	}

	if !config.Enabled() {
		return nil, errors.New("SFTP is not configured")
	}

	signer, err := LoadHostKey(config.HostKeyFile)

	if err != nil {
		return nil, err
	}

	logger := options.Logger

	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	return &Server{
		config: config, signer: signer, pool: options.Pool, identity: options.Identity,
		sessions: options.Sessions, limit: options.Limit, logger: logger,
		users: map[uuid.UUID]int{}, open: map[net.Conn]struct{}{},
	}, nil
}

// Address returns the listener's address once Run has bound it, or an empty string before that.
func (server *Server) Address() string {
	address, _ := server.address.Load().(string)

	return address
}

// Run listens and serves until the context ends. A failure to bind is logged and returned.
func (server *Server) Run(ctx context.Context) {
	listener, err := net.Listen("tcp", server.config.Listen)

	if err != nil {
		server.logger.ErrorContext(ctx, "The SFTP listener could not start.", "error", err)

		return
	}

	server.address.Store(listener.Addr().String())
	server.logger.InfoContext(ctx, "The SFTP listener started.", "address", listener.Addr().String())

	go func() {
		<-ctx.Done()

		_ = listener.Close()
		server.closeConnections()
	}()

	for {
		conn, err := listener.Accept()

		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}

			server.logger.WarnContext(ctx, "The SFTP listener could not accept a connection.", "error", err)

			continue
		}

		if !server.admitConnection(conn) {
			_ = conn.Close()

			continue
		}

		server.wait.Go(func() { server.serveConnection(ctx, conn) })
	}

	server.closeConnections()
	server.wait.Wait()
}

func (server *Server) admitConnection(conn net.Conn) bool {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	if server.connections >= server.config.MaxConnections {
		return false
	}

	server.connections++
	server.open[conn] = struct{}{}

	return true
}

func (server *Server) releaseConnection(conn net.Conn) {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	delete(server.open, conn)
	server.connections--
}

func (server *Server) closeConnections() {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	for conn := range server.open {
		_ = conn.Close()
	}
}

func (server *Server) beginHandshake() bool {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	if server.handshakes >= server.config.MaxHandshakes {
		return false
	}

	server.handshakes++

	return true
}

func (server *Server) endHandshake() {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	server.handshakes--
}

func (server *Server) enterUser(user uuid.UUID) bool {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	if server.users[user] >= server.config.MaxPerUser {
		return false
	}

	server.users[user]++

	return true
}

func (server *Server) leaveUser(user uuid.UUID) {
	server.mutex.Lock()

	defer server.mutex.Unlock()

	server.users[user]--

	if server.users[user] <= 0 {
		delete(server.users, user)
	}
}

// authInfo is what a successful SSH authentication proved.
type authInfo struct {
	user access.Principal

	kind string

	// marker is the password hash for password authentication.
	marker string

	// keyID is the personal key for public-key authentication.
	keyID uuid.UUID
}

func (info authInfo) verifier(identityHandler *identity.Handler) sessions.Verifier {
	return func(ctx context.Context) error {
		if info.kind == "key" {
			return identityHandler.VerifySftpSshKey(ctx, info.user.ID, info.keyID)
		}

		return identityHandler.VerifySftpPassword(ctx, info.user.ID, info.marker)
	}
}

// connection is one authenticated SSH connection and its open channel and file accounting.
type connection struct {
	server *Server

	info authInfo

	remote string

	mutex sync.Mutex

	channels int

	handles int

	handleLimit int
}

func (server *Server) serveConnection(ctx context.Context, conn net.Conn) {
	defer func() {
		_ = conn.Close()
		server.releaseConnection(conn)
	}()

	if !server.beginHandshake() {
		return
	}

	handshake := server.config.HandshakeTimeout
	_ = conn.SetDeadline(time.Now().Add(handshake))

	sshConn, channels, requests, err := ssh.NewServerConn(conn, server.sshConfig(ctx))

	server.endHandshake()

	if err != nil {
		return
	}

	_ = conn.SetDeadline(time.Time{})

	defer sshConn.Close()

	info, err := permissions(sshConn.Permissions)

	if err != nil {
		return
	}

	if !server.enterUser(info.user.ID) {
		return
	}

	defer server.leaveUser(info.user.ID)

	go ssh.DiscardRequests(requests)

	current := &connection{
		server: server, info: info, remote: conn.RemoteAddr().String(),
		handleLimit: server.config.MaxOpenFiles,
	}

	release := context.AfterFunc(ctx, func() { _ = sshConn.Close() })
	defer release()

	for incoming := range channels {
		if incoming.ChannelType() != "session" {
			_ = incoming.Reject(ssh.UnknownChannelType, "only session channels are accepted")

			continue
		}

		if !current.enterChannel() {
			_ = incoming.Reject(ssh.ResourceShortage, "too many channels on this connection")

			continue
		}

		server.wait.Go(func() { current.serveChannel(incoming) })
	}
}

func (current *connection) enterChannel() bool {
	current.mutex.Lock()

	defer current.mutex.Unlock()

	if current.channels >= current.server.config.MaxChannels {
		return false
	}

	current.channels++

	return true
}

func (current *connection) leaveChannel() {
	current.mutex.Lock()

	defer current.mutex.Unlock()

	current.channels--
}

func (current *connection) acquireHandle() (func(), bool) {
	current.mutex.Lock()

	defer current.mutex.Unlock()

	if current.handles >= current.handleLimit {
		return nil, false
	}

	current.handles++

	var once sync.Once

	return func() {
		once.Do(func() {
			current.mutex.Lock()

			defer current.mutex.Unlock()

			current.handles--
		})
	}, true
}

func (current *connection) serveChannel(incoming ssh.NewChannel) {
	defer current.leaveChannel()

	channel, requests, err := incoming.Accept()

	if err != nil {
		return
	}

	defer channel.Close()

	for request := range requests {
		if request.Type == "subsystem" {
			var payload struct{ Name string }

			if err := ssh.Unmarshal(request.Payload, &payload); err == nil && payload.Name == "sftp" {
				if err := request.Reply(true, nil); err != nil {
					return
				}

				go func() {
					for remaining := range requests {
						_ = remaining.Reply(false, nil)
					}
				}()

				handler := &sftpHandlers{conn: current}
				server := newRequestServer(channel, handler)

				_ = server.Serve()
				_ = server.Close()

				return
			}
		}

		_ = request.Reply(false, nil)
	}
}

func (server *Server) sshConfig(ctx context.Context) *ssh.ServerConfig {
	config := &ssh.ServerConfig{MaxAuthTries: 6}

	config.AddHostKey(server.signer)

	config.PasswordCallback = func(metadata ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		attempt, cancel := context.WithTimeout(ctx, authTimeout)
		defer cancel()

		principal, marker, err := server.identity.AuthenticateSftpPassword(
			attempt, metadata.RemoteAddr().String(), metadata.User(), string(password),
		)

		if err != nil {
			server.recordAuthFailure(ctx, "password", metadata, "", err)

			return nil, errors.New("authentication failed")
		}

		info := authInfo{user: principal, kind: "password", marker: marker}

		if err := server.recordAuthSuccess(ctx, info, metadata); err != nil {
			return nil, errors.New("authentication failed")
		}

		return info.permissions(), nil
	}

	config.PublicKeyCallback = func(metadata ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		attempt, cancel := context.WithTimeout(ctx, authTimeout)
		defer cancel()

		fingerprint := ssh.FingerprintSHA256(key)
		principal, keyID, err := server.identity.AuthenticateSftpSshKey(attempt, metadata.User(), fingerprint)

		if err != nil {
			server.recordAuthFailure(ctx, "publickey", metadata, fingerprint, err)

			return nil, errors.New("authentication failed")
		}

		info := authInfo{user: principal, kind: "key", keyID: keyID}

		return info.permissions(), nil
	}

	config.VerifiedPublicKeyCallback = func(
		metadata ssh.ConnMetadata,
		key ssh.PublicKey,
		permissions *ssh.Permissions,
		_ string,
	) (*ssh.Permissions, error) {
		info, err := parsePermissions(permissions)

		if err != nil {
			return nil, err
		}

		if err := server.recordAuthSuccess(ctx, info, metadata); err != nil {
			return nil, errors.New("authentication failed")
		}

		return permissions, nil
	}

	return config
}

func (info authInfo) permissions() *ssh.Permissions {
	extensions := map[string]string{
		"user": info.user.ID.String(),
		"name": info.user.Name,
		"kind": info.kind,
	}

	if info.marker != "" {
		extensions["marker"] = info.marker
	}

	if info.keyID != uuid.Nil {
		extensions["key"] = info.keyID.String()
	}

	return &ssh.Permissions{Extensions: extensions}
}

func permissions(perms *ssh.Permissions) (authInfo, error) {
	if perms == nil {
		return authInfo{}, errors.New("missing permissions")
	}

	return parsePermissions(perms)
}

func parsePermissions(perms *ssh.Permissions) (authInfo, error) {
	if perms == nil || perms.Extensions == nil {
		return authInfo{}, errors.New("missing permissions")
	}

	userID, err := uuid.Parse(perms.Extensions["user"])

	if err != nil || userID == uuid.Nil {
		return authInfo{}, errors.New("invalid user permission")
	}

	info := authInfo{
		user: access.Principal{
			Kind: access.KindUser, ID: userID, Name: perms.Extensions["name"],
		},
		kind: perms.Extensions["kind"],
	}

	switch info.kind {
	case "password":
		info.marker = perms.Extensions["marker"]

		if info.marker == "" {
			return authInfo{}, errors.New("missing password marker")
		}
	case "key":
		info.keyID, err = uuid.Parse(perms.Extensions["key"])

		if err != nil || info.keyID == uuid.Nil {
			return authInfo{}, errors.New("invalid key permission")
		}
	default:
		return authInfo{}, errors.New("unknown authentication kind")
	}

	return info, nil
}

func (server *Server) recordAuthSuccess(ctx context.Context, info authInfo, metadata ssh.ConnMetadata) error {
	details := map[string]any{"method": info.kind, "address": metadata.RemoteAddr().String()}

	if info.keyID != uuid.Nil {
		details["keyId"] = info.keyID
	}

	recorded := access.Attach(ctx, info.user)

	limited, cancel := context.WithTimeout(recorded, auditTimeout)
	defer cancel()

	if err := server.recordAuth(limited, audit.Record{
		Action: "sftp.authenticated", Kind: "user", Resource: info.user.ID, Details: details,
	}); err != nil {
		server.logger.ErrorContext(limited, "An SFTP sign-in could not be audited.", "error", err)

		return err
	}

	return nil
}

func (server *Server) recordAuthFailure(
	ctx context.Context,
	method string,
	metadata ssh.ConnMetadata,
	fingerprint string,
	err error,
) {
	name := metadata.User()

	if len(name) > nameLimit {
		name = strings.ToValidUTF8(name[:nameLimit], "")
	}

	details := map[string]any{"method": method, "email": name, "reason": "rejected"}

	if fingerprint != "" {
		details["fingerprint"] = fingerprint
	}

	var failure *fault.Error

	if errors.As(err, &failure) {
		details["reason"] = failure.Code
	}

	recorded := access.Attach(ctx, access.Principal{Kind: access.KindUnknown, Name: "Unknown"})

	limited, cancel := context.WithTimeout(recorded, auditTimeout)
	defer cancel()

	// Nobody has signed in yet, so a source that keeps failing must not fill the audit log.
	if server.identity.ChargeSftpFailure(limited, metadata.RemoteAddr().String()) != nil {
		return
	}

	if writeErr := server.recordAuth(limited, audit.Record{
		Action: "sftp.authentication_failed", Kind: "user", Outcome: audit.Denied, Code: details["reason"].(string),
		Details: details, Source: metadata.RemoteAddr().String(),
	}); writeErr != nil {
		server.logger.WarnContext(limited, "A failed SFTP sign-in could not be audited.", "error", writeErr)
	}
}

func (server *Server) recordAuth(ctx context.Context, record audit.Record) error {
	return database.Transact(ctx, server.pool, func(tx pgx.Tx) error {
		return audit.Write(ctx, tx, record)
	})
}

// operationContext attaches the authenticated principal and its repeated credential check to one SFTP request.
func (current *connection) operationContext(ctx context.Context, lifetime time.Duration) (context.Context, context.CancelFunc) {
	ctx = access.Attach(ctx, current.info.user)
	ctx = sessions.WithVerifier(ctx, current.info.verifier(current.server.identity))
	ctx = sessions.WithTransport(ctx, "sftp")

	return context.WithTimeout(ctx, lifetime)
}

func (current *connection) verify(ctx context.Context) error {
	return current.info.verifier(current.server.identity)(ctx)
}
