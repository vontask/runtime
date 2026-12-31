// Package sessions gives people the consoles and files of instances through the channels that agents keep open.
package sessions

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/protocol/channel"
)

const (
	// PathReplica is where one server accepts sessions from another.
	PathReplica = "/replica/v1/sessions"

	// agentLimit matches what an agent accepts.
	agentLimit = 64

	// storageLimit bounds the windows of all sessions of this server in bytes. It leaves room for 2,048 streams.
	storageLimit = 512 << 20

	refreshInterval = 5 * time.Second

	dialTimeout = 10 * time.Second

	storeTimeout = 5 * time.Second
)

// Exchange holds the channels of the agents that are connected to this server, and reaches the others through the
// servers that hold them.
type Exchange struct {
	pool *pgxpool.Pool

	address string

	masters func() ([][]byte, error)

	client *http.Client

	// budget bounds what sessions store on this server.
	budget *channel.Budget

	logger *slog.Logger

	mutex sync.Mutex

	lines map[uuid.UUID]*line

	// spent holds the signatures accepted recently, so that none works twice.
	spent map[string]time.Time

	// ended refuses new work, and working counts what is still to finish.
	ended bool

	working sync.WaitGroup
}

// line is one agent's channel.
type line struct {
	link *channel.Link

	connection uuid.UUID
}

// NewExchange takes the address at which other servers reach this one, or an empty string when there are none. Roots
// replaces the system's certificates when it is set.
func NewExchange(
	pool *pgxpool.Pool,
	address string,
	masters func() ([][]byte, error),
	roots *x509.CertPool,
	logger *slog.Logger,
) *Exchange {
	// Servers reach each other directly, so a proxy from the environment does not apply.
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}

	return &Exchange{
		pool: pool, address: address, masters: masters, client: &http.Client{Transport: transport}, logger: logger,
		budget: channel.NewBudget(storageLimit), lines: map[uuid.UUID]*line{}, spent: map[string]time.Time{},
	}
}

// Run keeps the record of this server's channels current until the context ends, and then closes them.
func (exchange *Exchange) Run(ctx context.Context) {
	ticker := time.NewTicker(refreshInterval)

	defer ticker.Stop()

	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-ticker.C:
			if err := exchange.refresh(ctx); err != nil && ctx.Err() == nil {
				exchange.logger.WarnContext(ctx, "Agents' session channels could not be confirmed.", "error", err)
			}
		}
	}

	exchange.Close()
	exchange.working.Wait()
}

// Close ends every channel and refuses new ones.
func (exchange *Exchange) Close() {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	exchange.ended = true

	for _, line := range exchange.lines {
		line.link.Close()
	}
}

// begin counts work that Run waits for. It returns false once the server is stopping.
func (exchange *Exchange) begin() bool {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	if exchange.ended {
		return false
	}

	exchange.working.Add(1)

	return true
}

// refresh confirms every channel, and closes those of agents that were revoked or that another server holds now.
func (exchange *Exchange) refresh(ctx context.Context) error {
	const statement = `
		UPDATE agent_channels c SET seen_at = now()
		FROM agents a, unnest($1::uuid[], $2::uuid[]) held (agent, connection)
		WHERE c.agent_id = held.agent AND c.connection_id = held.connection AND a.id = c.agent_id
			AND a.revoked_at IS NULL
		RETURNING c.connection_id`

	var agents, connections []uuid.UUID

	held := map[uuid.UUID]*line{}

	exchange.mutex.Lock()

	for agent, line := range exchange.lines {
		agents = append(agents, agent)
		connections = append(connections, line.connection)
		held[line.connection] = line
	}

	exchange.mutex.Unlock()

	if len(held) == 0 {
		return nil
	}

	limited, cancel := context.WithTimeout(ctx, storeTimeout)

	defer cancel()

	rows, err := exchange.pool.Query(limited, statement, agents, connections)

	if err != nil {
		return fmt.Errorf("confirm channels: %w", err)
	}

	confirmed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])

	if err != nil {
		return fmt.Errorf("confirm channels: %w", err)
	}

	for _, connection := range confirmed {
		delete(held, connection)
	}

	for _, line := range held {
		line.link.Close()
	}

	return nil
}

// Hold serves the channel of an authenticated agent until it closes. A newer channel of the same agent replaces it.
func (exchange *Exchange) Hold(w http.ResponseWriter, r *http.Request, agent uuid.UUID) error {
	const insert = `
		INSERT INTO agent_channels (agent_id, connection_id, address) VALUES ($1, $2, $3)
		ON CONFLICT (agent_id) DO UPDATE SET connection_id = excluded.connection_id, address = excluded.address,
			connected_at = now(), seen_at = now()`

	const remove = "DELETE FROM agent_channels WHERE agent_id = $1 AND connection_id = $2"

	if !exchange.begin() {
		return stopping()
	}

	defer exchange.working.Done()

	socket, err := channel.Accept(w, r)

	if err != nil {
		exchange.logger.DebugContext(r.Context(), "A session channel was not opened.", "agent", agent, "error", err)

		return nil
	}

	line := &line{link: channel.New(socket, agentLimit, exchange.budget, nil), connection: uuid.New()}

	// The response has begun, so nothing after this can be reported to the agent. It connects again.
	if _, err := exchange.pool.Exec(r.Context(), insert, agent, line.connection, exchange.address); err != nil {
		_ = socket.CloseNow()

		exchange.logger.ErrorContext(r.Context(), "A session channel could not be recorded.", "agent", agent, "error", err)

		return nil
	}

	exchange.attach(agent, line)

	_ = line.link.Run(r.Context())

	exchange.detach(agent, line)

	limited, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), storeTimeout)

	defer cancel()

	if _, err := exchange.pool.Exec(limited, remove, agent, line.connection); err != nil {
		exchange.logger.WarnContext(limited, "A closed session channel is still recorded.", "agent", agent, "error", err)
	}

	return nil
}

func (exchange *Exchange) attach(agent uuid.UUID, line *line) {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	if former := exchange.lines[agent]; former != nil {
		former.link.Close()
	}

	exchange.lines[agent] = line

	if exchange.ended {
		line.link.Close()
	}
}

func (exchange *Exchange) detach(agent uuid.UUID, line *line) {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	if exchange.lines[agent] == line {
		delete(exchange.lines, agent)
	}
}

func (exchange *Exchange) lookup(agent uuid.UUID, connection uuid.UUID) *line {
	exchange.mutex.Lock()

	defer exchange.mutex.Unlock()

	if line := exchange.lines[agent]; line != nil && line.connection == connection {
		return line
	}

	return nil
}

// open starts a session with an agent, whichever server holds its channel. The stream ends with the context.
func (exchange *Exchange) open(
	ctx context.Context,
	agent uuid.UUID,
	session protocol.Session,
) (*channel.Stream, error) {
	const find = `
		SELECT connection_id, address FROM agent_channels
		WHERE agent_id = $1 AND seen_at > now() - interval '30 seconds'`

	var connection uuid.UUID
	var address string

	err := exchange.pool.QueryRow(ctx, find, agent).Scan(&connection, &address)

	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unreachable(nil)
	}

	if err != nil {
		return nil, fmt.Errorf("find session channel: %w", err)
	}

	if line := exchange.lookup(agent, connection); line != nil {
		return line.link.Open(ctx, session)
	}

	if address == "" {
		return nil, fault.New(
			http.StatusServiceUnavailable, "channel_elsewhere",
			"The agent is connected to another server, which has no address for this one. Set RUNTIME_REPLICA_URL there.",
		)
	}

	return exchange.forward(ctx, address, agent, connection, session)
}

func stopping() error {
	return fault.New(http.StatusServiceUnavailable, "server_stopping", "The server is stopping. Try again.")
}

func unreachable(cause error) error {
	return fault.Unavailable("agent_unreachable", "The instance's agent is not connected. Try again soon.", cause)
}
