package server

import (
	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/backups"
	"github.com/vontask/runtime/internal/control/branding"
	"github.com/vontask/runtime/internal/control/bulk"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/datastores"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/discovery"
	"github.com/vontask/runtime/internal/control/events"
	"github.com/vontask/runtime/internal/control/extensions"
	"github.com/vontask/runtime/internal/control/extensions/dispatch"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/groups"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/control/identity"
	"github.com/vontask/runtime/internal/control/imports"
	"github.com/vontask/runtime/internal/control/loop"
	"github.com/vontask/runtime/internal/control/membership"
	"github.com/vontask/runtime/internal/control/mirrors"
	"github.com/vontask/runtime/internal/control/panelimports"
	"github.com/vontask/runtime/internal/control/protections"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/recoveries"
	"github.com/vontask/runtime/internal/control/registries"
	"github.com/vontask/runtime/internal/control/releases"
	"github.com/vontask/runtime/internal/control/secrets"
	"github.com/vontask/runtime/internal/control/sessions"
	"github.com/vontask/runtime/internal/control/storage"
	"github.com/vontask/runtime/internal/control/templates"
	"github.com/vontask/runtime/internal/control/transfers"
	"github.com/vontask/runtime/internal/control/updates"
	"github.com/vontask/runtime/internal/control/webhooks"
	"github.com/vontask/runtime/internal/control/workflows"
	"github.com/vontask/runtime/internal/control/workspace"
)

// Aliases give the embedded handlers distinct field names.
type (
	identityHandler     = identity.Handler
	membershipHandler   = membership.Handler
	workspaceHandler    = workspace.Handler
	auditHandler        = audit.Handler
	eventsHandler       = events.Handler
	extensionsHandler   = extensions.Handler
	dispatchHandler     = dispatch.Service
	configHandler       = configuration.Handler
	secretsHandler      = secrets.Handler
	datastoresHandler   = datastores.Handler
	releasesHandler     = releases.Handler
	fleetHandler        = fleet.Handler
	governanceHandler   = governance.Handler
	deliveryHandler     = delivery.Handler
	assetsHandler       = assets.Handler
	backupsHandler      = backups.Handler
	webhooksHandler     = webhooks.Handler
	registriesHandler   = registries.Handler
	templatesHandler    = templates.Handler
	storageHandler      = storage.Handler
	catalogueHandler    = storage.Catalogue
	sessionsHandler     = sessions.Handler
	transfersHandler    = transfers.Handler
	importsHandler      = imports.Handler
	groupsHandler       = groups.Handler
	bulkHandler         = bulk.Handler
	workflowsHandler    = workflows.Handler
	panelImportsHandler = panelimports.Handler
	mirrorsHandler      = mirrors.Handler
	quotasHandler       = quotas.Handler
	discoveryHandler    = discovery.Handler
	loopHandler         = loop.Handler
	protectionsHandler  = protections.Handler
	updatesHandler      = updates.Handler
	recoveriesHandler   = recoveries.Handler
	brandingHandler     = branding.Handler
)

// handlers serves the whole contract. Each domain promotes its own endpoints.
type handlers struct {
	*identityHandler
	*membershipHandler
	*workspaceHandler
	*auditHandler
	*eventsHandler
	*extensionsHandler
	*dispatchHandler
	*configHandler
	*secretsHandler
	*datastoresHandler
	*releasesHandler
	releaseDeployments
	*fleetHandler
	*governanceHandler
	*deliveryHandler
	*assetsHandler
	*backupsHandler
	*webhooksHandler
	*registriesHandler
	*templatesHandler
	*storageHandler
	*catalogueHandler
	*sessionsHandler
	*transfersHandler
	*importsHandler
	*groupsHandler
	*bulkHandler
	*discoveryHandler
	*loopHandler
	*workflowsHandler
	*panelImportsHandler
	*mirrorsHandler
	*quotasHandler
	*protectionsHandler
	*updatesHandler
	*recoveriesHandler
	*brandingHandler
}

var _ generated.ServerInterface = handlers{}
