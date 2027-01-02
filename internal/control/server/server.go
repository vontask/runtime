// Package server composes the control plane's domains into one HTTP server.
package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/vontask/runtime/internal/asset"
	"github.com/vontask/runtime/internal/build"
	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/backups"
	"github.com/vontask/runtime/internal/control/branding"
	"github.com/vontask/runtime/internal/control/bulk"
	"github.com/vontask/runtime/internal/control/bundles"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/datastores"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/extensions"
	"github.com/vontask/runtime/internal/control/extensions/dispatch"
	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/groups"
	"github.com/vontask/runtime/internal/control/httpapi"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/imports"
	"github.com/vontask/runtime/internal/control/keyring"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/control/membership"
	"github.com/vontask/runtime/internal/control/metrics"
	"github.com/vontask/runtime/internal/control/mirrors"
	"github.com/vontask/runtime/internal/control/panelimports"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/recoveries"
	"github.com/vontask/runtime/internal/control/registries"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/control/settings"
	"github.com/vontask/runtime/internal/control/sftp"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/templates"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/control/updates"
	"github.com/vontask/runtime/internal/control/webhooks"
	"github.com/vontask/runtime/internal/control/workflows"
	"github.com/vontask/runtime/internal/control/workspace"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/recovery"
	"github.com/vontask/runtime/internal/release"
	"github.com/vontask/runtime/internal/telemetry"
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

	registry *prometheus.Registry

	exchange *sessions.Exchange

	sftp *sftp.Server

	// trial is used only by Run, and trying is true while an updater has not accepted this version.
	trial *trial

	trying atomic.Bool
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
	registry := telemetry.NewRegistry()

	ring, err := keyring.New(pool, settings.Masters, logger)

	if err != nil {
		return nil, err
	}

	vault := secrets.NewVault(ring)

	brands := branding.NewHandler(pool)

	displayName, err := branding.ApplicationName(ctx, pool)

	if err != nil {
		return nil, err
	}

	identities, err := identity.NewHandler(pool, identity.Options{
		Origin: settings.Origin, Setup: settings.Setup, Vault: vault, Roots: settings.Roots,
		Synchronise: membership.Synchronise, ApplicationName: branding.ApplicationName, DisplayName: displayName,
	})

	if err != nil {
		return nil, err
	}

	verify := func(r *http.Request) error {
		_, err := identities.Authenticate(r)

		return err
	}

	sealer := audit.NewSealer(pool, ring, logger)

	outward := delivery.Options{
		Networks: settings.Networks, Stream: settings.Stream, Roots: settings.Roots,
		PollInterval: settings.DeliveryPollInterval,
	}
	pump := delivery.NewPump(pool, vault, outward, logger)
	courier := webhooks.NewCourier(pool, vault, webhooks.Options{
		Networks: settings.Networks, Roots: settings.Roots, PollInterval: settings.WebhooksPollInterval,
	}, logger)

	ring.Adopt(
		secrets.RecordRetirement,
		vault.Holding(pool, secrets.Versions, logger),
		vault.Holding(pool, secrets.Stages, logger),
		vault.Holding(pool, delivery.Credentials, logger),
		vault.Holding(pool, webhooks.Secrets, logger),
		vault.Holding(pool, mirrors.Credentials, logger),
		vault.Holding(pool, registries.Passwords, logger),
		vault.Holding(pool, discovery.Contents, logger),
		vault.Holding(pool, identity.ClientSecrets, logger),
		vault.Holding(pool, identity.AuthenticatorKeys, logger),
		vault.Holding(pool, panelimports.CredentialShelf, logger),
		vault.Holding(pool, storage.ImportCredentials, logger),
		vault.Holding(pool, extensions.ActivationSettings, logger),
		vault.Holding(pool, recoveries.Signers, logger),
		sealer.Holding(),
	)
	sealer.Protect(delivery.Guard)

	gate := governance.Gate{}
	records := audit.NewHandler(pool, sealer, journal, gate)
	destinations := delivery.NewHandler(pool, vault, gate, settings.Networks)
	listeners := webhooks.NewHandler(pool, vault, gate, settings.Networks)

	depot, err := storage.New(pool, storage.Options{
		Assets: settings.Assets, Storage: settings.Storage, Origin: settings.Origin.String(),
		Holdings: map[asset.Purpose]storage.Holding{
			asset.PurposeAssets: assets.Holding, asset.PurposeBackups: backups.Holding,
		},
	}, logger)

	if err != nil {
		return nil, err
	}

	carrier := transfers.NewHandler(pool, transfers.Options{
		Limits: settings.Transfers, Gate: gate, Archives: settings.Archives,
		Address: settings.Replica, Masters: settings.Masters, Roots: settings.Roots, Closing: closing, Logger: logger,
	})

	// Each domain gets only the shelf of its own purpose.
	content := assets.NewHandler(
		pool, depot.Shelf(asset.PurposeAssets), settings.Assets.Limit, gate, carrier, governance.Intake{}, logger,
	)

	// Imports read what a workspace may use, which includes the profiles that it owns.
	catalogue := storage.NewCatalogue(pool, depot, storage.Tenancy{
		Vault: vault, Gate: gate, Networks: settings.Networks, Roots: settings.Roots,
	})

	intake := imports.NewHandler(pool, imports.Options{
		Shelf: catalogue, Assets: content, Transfers: carrier,
		Entries: settings.Archives.Entries, Logger: logger,
	})

	exchange := sessions.NewExchange(pool, settings.Replica, settings.Masters, settings.Roots, logger)

	shelves := registries.NewHandler(pool, vault)

	members := membership.NewHandler(pool, gate)

	// The fleet's gateway hands observations over, and Loop publishes through handlers that need the fleet.
	var live *loop.Handler
	var archives *backups.Handler

	mandates := bundles.NewHandler(pool, ring)

	mandates.Register(bundles.DecideUploads(content))

	content.Announce(mandates)

	drafts := configuration.NewHandler(pool, gate, vault, governance.Intake{})

	inventories := discovery.NewHandler(pool, discovery.Options{
		Vault: vault, Refresher: mandates, Uploads: content, Drafts: drafts, Logger: logger,
	})

	mandates.Register(inventories)

	software := updates.NewHandler(pool, updates.Options{
		Version: cmp.Or(settings.Updates.Version, build.Version()), Source: settings.Updates.Source,
		Verifier: settings.Updates.Verifier, Mailbox: settings.Mailbox, Discard: database.RecoveryFor(pool).Discard,
		Interval: settings.Updates.Interval, Logger: logger,
	})

	keeper := recoveries.NewHandler(pool, recoveries.Options{
		Creator: recoveries.Creator{
			Pool: pool, Vault: vault, Shelf: depot.Shelf(asset.PurposeAssets), Recipients: settings.Recovery.Recipients,
			Version: cmp.Or(settings.Updates.Version, build.Version()),
			Capture: func() (recovery.Contents, error) { return settings.Capture(os.Environ()) },
		},
		Settings: settings.Recovery, Interval: settings.RecoveriesPollInterval, Logger: logger,
	})

	reached := settings.Origin

	if settings.Agents != nil {
		reached = settings.Agents
	}

	agents := fleet.NewHandler(pool, fleet.Options{
		Address: reached.String(),
		Settle: func(ctx context.Context, tx pgx.Tx, workspace uuid.UUID) error {
			change := access.Change{Workspace: workspace, Action: "instance_access.approve"}

			return members.SettleJoined(ctx, tx, membership.Joining{Change: change})
		},
		Loader: func(
			ctx context.Context,
			source database.Source,
			workspace uuid.UUID,
			id uuid.UUID,
		) (release.Manifest, string, error) {
			stored, err := releases.LoadManifest(ctx, source, workspace, id)

			return stored.Manifest, stored.Digest, err
		},
		Reader:        configuration.ReadBlob,
		Assets:        content,
		Vault:         vault,
		Registries:    shelves,
		Refuse:        journal.Refuse,
		Closing:       closing,
		Gate:          gate,
		Subscriptions: governance.Subscriptions{},
		Sessions:      exchange,
		Transfers:     carrier,
		Policies:      mandates,
		Inventories:   inventories,
		Observations: func(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error {
			return live.ServeObservations(w, r, agent, workspace)
		},
		Deliveries: func(w http.ResponseWriter, r *http.Request, agent uuid.UUID, workspace uuid.UUID) error {
			return live.ServeSecrets(w, r, agent, workspace)
		},
		Updates:     software.ServeAgent,
		Obligations: governance.ResolveObligations,
		Settling:    settings.Settling,
		Permits: func(ctx context.Context, tx pgx.Tx, operation uuid.UUID) (protocol.Permit, error) {
			return archives.Permit(ctx, tx, operation)
		},
		Policy: gate,
		Verify: verify,
	})

	archives = backups.NewHandler(pool, backups.Options{
		Shelf: depot.Shelf(asset.PurposeBackups), Sources: catalogue,
		Transfers: carrier, Entries: settings.Archives.Entries, Bytes: settings.Archives.Bytes, Logger: logger,
		UndoWindow: settings.UndoWindow,
		QueueRestore: func(
			ctx context.Context, tx pgx.Tx, workspace, instance uuid.UUID, payload protocol.Restore, running bool,
		) (uuid.UUID, error) {
			return agents.QueueRestore(ctx, tx, workspace, instance, payload, running)
		},
		PollInterval: settings.BackupsPollInterval,
	})

	scopes := workspace.NewHandler(pool, gate, agents)
	collections := groups.NewHandler(pool, members)
	batches := bulk.NewHandler(pool, agents, logger)

	templateHandler := templates.NewHandler(pool, vault, governance.Intake{})
	copies := mirrors.NewHandler(pool, mirrors.Options{
		Vault: vault, Gate: gate, Policies: governance.Intake{}, Drafts: drafts, Scopes: scopes,
		Templates: templateHandler, Networks: settings.Networks, Roots: settings.Roots,
		PollInterval: settings.MirrorsPollInterval, Logger: logger,
	})

	limits := quotas.NewHandler(pool, gate)
	rulers := governance.NewHandler(pool, governance.Options{
		Drafts: drafts, Rollouts: agents, Members: members, Scopes: scopes, Records: records,
		Destinations: destinations, Webhooks: listeners, Content: content, Groups: collections, Quotas: limits,
		Mirrors: copies,
	})

	live = loop.NewHandler(pool, loop.Options{
		Drafts: drafts, Proposals: rulers, Bundles: mandates, Vault: vault, Uploads: content,
		Inventories: inventories, Resolver: governance.ResolveLoop, Logger: logger,
		PollInterval: settings.LoopPollInterval,
	})

	mandates.Register(live)

	content.Notify(live)

	inventories.Notify(live)

	sessionHandler := sessions.NewHandler(pool, exchange, sessions.Options{
		Gate: gate, Hub: hub, Verify: verify, Closing: closing, Logger: logger, Limit: settings.Transfers.Size,
		Archives: settings.Archives, Searches: settings.Searches,
	})
	workflowHandler := workflows.NewHandler(pool, workflows.Options{
		Actions: &workflowActions{fleet: agents, commands: sessionHandler, backups: archives, pool: pool},
		Logger:  logger,
	})

	drivers, err := datastoreDrivers(settings)

	if err != nil {
		return nil, err
	}

	panelImports := panelimports.NewHandler(pool, panelimports.Options{
		Vault: vault, Config: drafts, Templates: templateHandler, Scopes: scopes, Fleet: agents,
		Releases: releases.NewHandler(pool), Members: members, Gate: gate, Logger: logger,
		Networks: settings.Networks, Roots: settings.Roots,
	})

	extensionDispatch, err := dispatch.New(pool, dispatch.Options{
		Disabled: settings.ExtensionsDisabled, Logger: logger, Vault: vault, Registry: registry,
	})

	if err != nil {
		return nil, err
	}

	extensionHandler := extensions.NewHandler(pool, extensions.Options{
		Version: cmp.Or(settings.Updates.Version, build.Version()), Origin: settings.Origin.String(),
		Disabled: settings.ExtensionsDisabled, Gate: gate, Vault: vault, Lifecycle: extensionDispatch,
	})

	domains := handlers{
		identityHandler:   identities,
		membershipHandler: members,
		workspaceHandler:  scopes,
		auditHandler:      records,
		eventsHandler:     events.NewHandler(pool, hub, closing, verify),
		extensionsHandler: extensionHandler,
		dispatchHandler:   extensionDispatch,
		configHandler:     drafts,
		secretsHandler:    secrets.NewHandler(pool, vault, ring),
		datastoresHandler: datastores.NewHandler(pool, datastores.Options{
			Vault: vault, Gate: gate, Drivers: drivers,
		}),
		releasesHandler:     releases.NewHandler(pool),
		releaseDeployments:  releaseDeployments{fleet: agents},
		fleetHandler:        agents,
		governanceHandler:   rulers,
		deliveryHandler:     destinations,
		assetsHandler:       content,
		backupsHandler:      archives,
		webhooksHandler:     listeners,
		registriesHandler:   shelves,
		templatesHandler:    templateHandler,
		storageHandler:      storage.NewHandler(depot),
		updatesHandler:      software,
		recoveriesHandler:   keeper,
		catalogueHandler:    catalogue,
		sessionsHandler:     sessionHandler,
		transfersHandler:    carrier,
		importsHandler:      intake,
		groupsHandler:       collections,
		bulkHandler:         batches,
		discoveryHandler:    inventories,
		loopHandler:         live,
		workflowsHandler:    workflowHandler,
		panelImportsHandler: panelImports,
		mirrorsHandler:      copies,
		quotasHandler:       limits,
		protectionsHandler:  protections.NewHandler(pool),
		brandingHandler:     brands,
	}

	rules, err := newContract(ctx, pool, identities, journal)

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
	router.HandleFunc("GET /readyz", ready(pool, depot, closing))
	router.HandleFunc("GET /healthz/audit", records.Healthy)
	router.HandleFunc("/api/", missing)
	router.HandleFunc("GET /extensions/{digest}/{path...}", extensionHandler.ServePackageFile)
	router.HandleFunc("/extensions/", missing)
	router.HandleFunc("/extensions", missing)
	extensionDispatch.SetAPI(router)
	router.Handle("/agent/", agents.Gateway())
	router.HandleFunc("GET "+sessions.PathReplica, exchange.ServeReplica)
	router.HandleFunc("PUT "+transfers.PathReplica+"/{id}/parts/{offset}", carrier.ServeReplica)

	if settings.Dashboard != "" {
		files, err := dashboard(settings.Dashboard, depot.Origins())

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
				logger.WarnContext(ctx, "Expired sign-in records could not be pruned.", "error", err)
			}

			if err := agents.PruneUsage(ctx); err != nil && ctx.Err() == nil {
				logger.WarnContext(ctx, "Old usage measurements could not be pruned.", "error", err)
			}

			if err := agents.PruneMetrics(ctx); err != nil && ctx.Err() == nil {
				logger.WarnContext(ctx, "Old application metrics could not be pruned.", "error", err)
			}
		})
	}

	requests := metrics.NewRequests(registry)

	registry.MustRegister(metrics.NewInventory(pool, logger))

	loops := []func(context.Context){
		hub.Run, journal.Run, ring.Run, sealer.Run, pump.Run, courier.Run, agents.RunLoops, agents.RunLive, content.Run, prune,
		exchange.Run, sessionHandler.RunJobs, depot.Run, carrier.Run, intake.Run, batches.Run, workflowHandler.Run,
		archives.Run, panelImports.Run, copies.Run, live.Run, inventories.Run, software.Run, extensionDispatch.Run,
		keeper.Run,
	}

	var gateway *sftp.Server

	if settings.SFTP.Enabled() {
		gateway, err = sftp.NewServer(sftp.Options{
			Config: settings.SFTP, Pool: pool, Identity: identities, Sessions: sessionHandler,
			Limit: settings.Transfers.Size, Logger: logger,
		})

		if err != nil {
			return nil, fmt.Errorf("sftp: %w", err)
		}

		loops = append(loops, gateway.Run)
	}

	composed := &Server{
		logger:   logger,
		registry: registry,
		exchange: exchange,
		sftp:     gateway,
		loops:    loops,
		closing:  closing,
		trial:    newTrial(pool, depot, ring, settings.Mailbox),
	}

	composed.handler = locate(
		settings.Proxies, observe(logger, requests, heaviest(settings.Transfers), composed.guard(router)),
	)

	return composed, nil
}

// SFTPAddress returns the SFTP listener address while one is configured and bound, or an empty string.
func (server *Server) SFTPAddress() string {
	if server.sftp == nil {
		return ""
	}

	return server.sftp.Address()
}

// Handler returns the complete HTTP surface for tests that supply their own listener.
func (server *Server) Handler() http.Handler {
	return server.handler
}

// Metrics returns what the server counts, for a listener of its own.
func (server *Server) Metrics() prometheus.Gatherer {
	return server.registry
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
		server.exchange.Close()
	})
}

// Run serves the listener until the context ends, then drains requests and stops the background loops. During a trial it
// refuses requests and starts nothing else.
func (server *Server) Run(ctx context.Context, listener net.Listener) error {
	background, cancel := context.WithCancel(context.WithoutCancel(ctx))

	server.trying.Store(true)

	wait := func() {}

	defer func() { wait() }()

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

	if err := server.trial.hold(ctx); err != nil && ctx.Err() == nil {
		return errors.Join(err, transport.Close())
	}

	if ctx.Err() == nil {
		server.trying.Store(false)

		wait = server.Start(background)

		if err := server.trial.confirm(ctx); err != nil {
			server.logger.Warn("The updater could not be told that this version works.", "error", err)
		}
	}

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

func ready(pool *pgxpool.Pool, depot *storage.Depot, closing <-chan struct{}) http.HandlerFunc {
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

		// Another server would store files where this one does not look for them.
		if moved, err := depot.Moved(limited); err != nil || len(moved) > 0 {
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

// datastoreDrivers builds the optional registry of external HTTP datastore driver services.
func datastoreDrivers(configured settings.Settings) (*datastores.Drivers, error) {
	drivers := datastores.NewDrivers()

	for _, name := range slices.Sorted(maps.Keys(configured.Drivers)) {
		service := configured.Drivers[name]

		driver, err := datastores.NewHTTPDriver(datastores.HTTPOptions{
			Name: service.Name, Endpoint: service.Endpoint, Secret: service.Secret,
			Timeout: service.Timeout, Attempts: service.Attempts, AllowHTTP: service.AllowHTTP,
			Networks: service.Networks, Roots: configured.Roots,
		})

		if err != nil {
			return nil, fmt.Errorf("datastore driver %s: %w", name, err)
		}

		drivers.Register(driver)
	}

	return drivers, nil
}
