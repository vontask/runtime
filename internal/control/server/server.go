// Package server composes the control plane's domains into one HTTP server.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/membership"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/workspace"
	"github.com/vontask/runtime/internal/release"
)

const (
	shutdownTimeout = 20 * time.Second

	pruneInterval = time.Hour

	readyTimeout = 2 * time.Second
)

// Server owns its background loops. The caller owns the pool and closes it after Run returns.
type Server struct {
	handler http.Handler

	logger *slog.Logger

	loops []func(context.Context)

	closing chan struct{}

	once sync.Once
}

// New wires every domain. It starts nothing.
func New(
	ctx context.Context,
	pool *pgxpool.Pool,
	settings settings.Settings,
	logger *slog.Logger,
) (*Server, error) {
	closing := make(chan struct{})
	hub := events.NewHub(pool)
	journal := audit.NewJournal(pool, logger)
	identities := identity.NewHandler(pool, settings.Origin, settings.Setup)

	verify := func(r *http.Request) error {
		_, err := identities.Authenticate(r)

		return err
	}

	master, err := secrets.NewLocal(settings.Master)

	if err != nil {
		return nil, err
	}

	vault := secrets.NewVault(master)

	sealer, err := audit.NewSealer(pool, settings.Master, logger)

	if err != nil {
		return nil, err
	}

	gate := governance.Gate{}
	records := audit.NewHandler(pool, sealer, journal, gate)

	agents := fleet.NewHandler(pool, fleet.Options{
		Loader: func(
			ctx context.Context,
			source database.Source,
			workspace uuid.UUID,
			id uuid.UUID,
		) (release.Manifest, string, error) {
			stored, err := releases.LoadManifest(ctx, source, workspace, id)

			return stored.Manifest, stored.Digest, err
		},
		Reader:  configuration.ReadBlob,
		Vault:   vault,
		Refuse:  journal.Refuse,
		Closing: closing,
		Gate:    gate,
	})

	members := membership.NewHandler(pool, gate)
	scopes := workspace.NewHandler(pool, gate)
	drafts := configuration.NewHandler(pool, gate)

	domains := handlers{
		identityHandler:   identities,
		membershipHandler: members,
		workspaceHandler:  scopes,
		auditHandler:      records,
		eventsHandler:     events.NewHandler(pool, hub, closing, verify),
		configHandler:     drafts,
		secretsHandler:    secrets.NewHandler(pool, vault),
		releasesHandler:   releases.NewHandler(pool),
		fleetHandler:      agents,
		governanceHandler: governance.NewHandler(pool, governance.Options{
			Drafts: drafts, Rollouts: agents, Members: members, Scopes: scopes, Records: records,
		}),
	}

	rules, err := newContract(ctx, identities, journal)

	if err != nil {
		return nil, err
	}

	router := http.NewServeMux()

	generated.HandlerWithOptions(domains, generated.StdHTTPServerOptions{
		BaseURL:          basePath,
		BaseRouter:       router,
		Middlewares:      []generated.MiddlewareFunc{rules.wrap},
		ErrorHandlerFunc: reject,
	})

	router.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	router.HandleFunc("GET /readyz", ready(pool, closing))
	router.HandleFunc("GET /healthz/audit", records.Healthy)
	router.HandleFunc("/api/", missing)
	router.Handle("/agent/", agents.Gateway())

	if settings.Dashboard != "" {
		files, err := dashboard(settings.Dashboard)

		if err != nil {
			return nil, fmt.Errorf("open dashboard directory: %w", err)
		}

		router.Handle("/", files)
	} else {
		router.HandleFunc("/", missing)
	}

	prune := func(ctx context.Context) {
		repeat(ctx, pruneInterval, func() {
			if err := identity.Prune(ctx, pool); err != nil && ctx.Err() == nil {
				logger.WarnContext(ctx, "Expired sessions could not be pruned.", "error", err)
			}
		})
	}

	return &Server{
		handler: observe(logger, router),
		logger:  logger,
		loops:   []func(context.Context){hub.Run, journal.Run, sealer.Run, agents.RunLoops, prune},
		closing: closing,
	}, nil
}

// Handler returns the complete HTTP surface for tests that supply their own listener.
func (server *Server) Handler() http.Handler {
	return server.handler
}

// Start runs the background loops until the context ends and returns a function that waits for them.
func (server *Server) Start(ctx context.Context) func() {
	var loops sync.WaitGroup

	for _, loop := range server.loops {
		loops.Go(func() {
			loop(ctx)
		})
	}

	return loops.Wait
}

// Close ends open streams and makes the server report that it is not ready.
func (server *Server) Close() {
	server.once.Do(func() {
		close(server.closing)
	})
}

// Run serves the listener until the context ends, then drains requests and stops the background loops.
func (server *Server) Run(ctx context.Context, listener net.Listener) error {
	background, cancel := context.WithCancel(context.WithoutCancel(ctx))

	wait := server.Start(background)

	defer wait()

	defer cancel()

	defer server.Close()

	// WriteTimeout is absent because streams and long polls set their own deadlines.
	transport := &http.Server{
		Handler:           server.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(server.logger.Handler(), slog.LevelDebug),
	}

	served := make(chan error, 1)

	go func() {
		served <- transport.Serve(listener)
	}()

	select {
	case err := <-served:
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
	}

	server.logger.Info("Shutting down.")
	server.Close()

	limited, stop := context.WithTimeout(background, shutdownTimeout)

	defer stop()

	failure := transport.Shutdown(limited)

	if failure != nil {
		failure = errors.Join(fmt.Errorf("drain requests: %w", failure), transport.Close())
	}

	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		failure = errors.Join(failure, err)
	}

	return failure
}

func ready(pool *pgxpool.Pool, closing <-chan struct{}) http.HandlerFunc {
	unready := fault.New(http.StatusServiceUnavailable, "not_ready", "The server is not ready.")

	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-closing:
			httpapi.Fail(w, r, unready)

			return
		default:
		}

		limited, cancel := context.WithTimeout(r.Context(), readyTimeout)

		defer cancel()

		if pool.Ping(limited) != nil {
			httpapi.Fail(w, r, unready)

			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

// reject reports a path, query, or header value the generated router could not parse.
func reject(w http.ResponseWriter, r *http.Request, err error) {
	var format *generated.InvalidParamFormatError
	var required *generated.RequiredParamError

	failure := fault.Invalid("A request parameter is not valid.")

	if errors.As(err, &format) {
		failure = fault.Invalid("The value of " + format.ParamName + " is not valid.").
			Detailed(map[string]any{"field": format.ParamName})
	}

	if errors.As(err, &required) {
		failure = fault.Invalid("The " + required.ParamName + " parameter is required.").
			Detailed(map[string]any{"field": required.ParamName})
	}

	httpapi.Fail(w, r, failure)
}

func repeat(ctx context.Context, interval time.Duration, work func()) {
	ticker := time.NewTicker(interval)

	defer ticker.Stop()

	for {
		work()

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
