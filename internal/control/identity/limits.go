package identity

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/credential"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

const (
	attemptWindow = 15 * time.Minute

	// guessLimit is for one source that keeps trying one account.
	guessLimit = 10

	// crowdLimit is for one address trying many accounts, and for many addresses trying one.
	crowdLimit = 100

	// codeWindow and codeLimit bound guesses at six digits from browsers that never signed in to the account.
	codeWindow = time.Hour

	codeLimit = 20

	addressBits = 64
)

// Budget allows some uses of one thing in a period that starts with the first use. Every server shares it.
type Budget struct {
	Key string

	Uses int

	Span time.Duration
}

// Spend counts one use and fails when the budget is used up. Count before the work, or parallel requests exceed it.
func Spend(ctx context.Context, source database.Source, budget Budget) error {
	const statement = `
		INSERT INTO usage_windows AS w (key, uses, ends_at) VALUES ($1, 1, now() + $2 * interval '1 second')
		ON CONFLICT (key) DO UPDATE SET
			uses = CASE WHEN w.ends_at <= now() THEN 1 ELSE w.uses + 1 END,
			ends_at = CASE WHEN w.ends_at <= now() THEN excluded.ends_at ELSE w.ends_at END
		RETURNING uses, ceil(extract(epoch FROM ends_at - now()))::int`

	var uses, remaining int

	row := source.QueryRow(ctx, statement, credential.Digest(budget.Key), budget.Span.Seconds())

	if err := row.Scan(&uses, &remaining); err != nil {
		return fmt.Errorf("count uses: %w", err)
	}

	if uses <= budget.Uses {
		return nil
	}

	refused := fault.New(http.StatusTooManyRequests, "rate_limited", "Too many attempts. Wait before you try again.")
	refused.Wait = time.Duration(max(remaining, 1)) * time.Second

	return refused
}

// refund starts the budget afresh.
func refund(ctx context.Context, source database.Source, key string) error {
	if _, err := source.Exec(ctx, "DELETE FROM usage_windows WHERE key = $1", credential.Digest(key)); err != nil {
		return fmt.Errorf("clear uses: %w", err)
	}

	return nil
}

// address returns the caller's address. The server has already replaced that of a trusted proxy.
func address(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)

	if err != nil {
		host = r.RemoteAddr
	}

	parsed, err := netip.ParseAddr(host)

	if err != nil {
		return netip.Addr{}
	}

	return parsed.Unmap().WithZone("")
}

// origin returns what counts as one source. A subscriber usually holds a whole IPv6 /64.
func origin(r *http.Request) string {
	address := address(r)

	if !address.Is6() {
		return address.String()
	}

	network, err := address.Prefix(addressBits)

	if err != nil {
		return address.String()
	}

	return network.String()
}

// meter chooses the budgets of an attempt on an account. A browser that has signed in to the account before has its
// own, so nobody can use up its attempts from elsewhere. It returns the key to refund after a success.
func (handler *Handler) meter(r *http.Request, account string, user uuid.UUID) (string, []Budget, error) {
	const statement = "SELECT EXISTS (SELECT 1 FROM known_browsers WHERE digest = $1 AND user_id = $2)"

	if cookie, err := r.Cookie(browserCookie); err == nil && user != uuid.Nil {
		var known bool

		digest := credential.Digest(cookie.Value)

		if err := handler.pool.QueryRow(r.Context(), statement, digest, user).Scan(&known); err != nil {
			return "", nil, fmt.Errorf("read known browser: %w", err)
		}

		if known {
			key := "browser\n" + account + "\n" + cookie.Value

			return key, []Budget{{Key: key, Uses: guessLimit, Span: attemptWindow}}, nil
		}
	}

	source := origin(r)
	key := "pair\n" + account + "\n" + source

	return key, []Budget{
		{Key: "address\n" + source, Uses: crowdLimit, Span: attemptWindow},
		{Key: key, Uses: guessLimit, Span: attemptWindow},
	}, nil
}

func (handler *Handler) charge(ctx context.Context, budgets ...Budget) error {
	for _, budget := range budgets {
		if err := Spend(ctx, handler.pool, budget); err != nil {
			return err
		}
	}

	return nil
}
