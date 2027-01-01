package governance

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/assets"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/configuration"
	"github.com/vontask/runtime/internal/control/delivery"
	"github.com/vontask/runtime/internal/control/fleet"
	"github.com/vontask/runtime/internal/control/groups"
	"github.com/vontask/runtime/internal/control/membership"
	"github.com/vontask/runtime/internal/control/mirrors"
	"github.com/vontask/runtime/internal/control/quotas"
	"github.com/vontask/runtime/internal/control/webhooks"
	"github.com/vontask/runtime/internal/control/workspace"
)

// Handler serves policies, proposals, and approvals.
type Handler struct {
	pool *pgxpool.Pool

	gate Gate

	drafts *configuration.Handler

	rollouts *fleet.Handler

	members *membership.Handler

	scopes *workspace.Handler

	records *audit.Handler

	destinations *delivery.Handler

	webhooks *webhooks.Handler

	mirrors *mirrors.Handler

	content *assets.Handler

	groups *groups.Handler

	limits *quotas.Handler
}

// Options holds the domains whose changes a proposal can carry out. Each one must use a Gate itself.
type Options struct {
	Drafts *configuration.Handler

	Rollouts *fleet.Handler

	Members *membership.Handler

	Scopes *workspace.Handler

	Records *audit.Handler

	Destinations *delivery.Handler

	Webhooks *webhooks.Handler

	Mirrors *mirrors.Handler

	Content *assets.Handler

	Groups *groups.Handler

	Quotas *quotas.Handler
}

func NewHandler(pool *pgxpool.Pool, options Options) *Handler {
	return &Handler{
		pool:     pool,
		drafts:   options.Drafts,
		rollouts: options.Rollouts,
		members:  options.Members,
		scopes:   options.Scopes,
		records:  options.Records,
		webhooks: options.Webhooks,
		mirrors:  options.Mirrors,
		content:  options.Content,
		groups:   options.Groups,
		limits:   options.Quotas,

		destinations: options.Destinations,
	}
}
