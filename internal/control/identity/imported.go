package identity

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/vontask/runtime/internal/control/access"
	"github.com/vontask/runtime/internal/control/audit"
	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/fault"
)

const (
	importedPrefix = "$2"

	// passwordLimit is the number of bytes that bcrypt reads. It ignores whatever follows them.
	passwordLimit = 72

	digestLength = 53
)

// importedFormat accepts a cost of 10 to 12. A lower one is too weak, and every step above doubles the time that an
// attempt to sign in takes. The last characters of the salt and the digest carry fewer bits than the others, so only
// some letters are possible there.
var importedFormat = regexp.MustCompile(
	`^\$2[aby]\$1[0-2]\$[./A-Za-z0-9]{21}[.Oeu][./A-Za-z0-9]{30}[.CGKOSWaeimquy26]$`,
)

// check reports whether the password is the account's, and returns the hash that is stored afterwards. The right
// password replaces an imported hash with one of Runtime's own.
//
// As long as any account has an imported hash, every refusal costs the same work of each kind. The time it takes would
// otherwise tell those accounts from the others.
func (handler *Handler) check(
	ctx context.Context,
	user uuid.UUID,
	name string,
	password string,
	hash string,
) (bool, string, error) {
	if !strings.HasPrefix(hash, importedPrefix) {
		matches, err := verify(ctx, password, hash)

		if err != nil {
			return false, hash, err
		}

		return matches, hash, handler.balance(ctx, password, 0)
	}

	matches, err := compare(ctx, password, hash)

	if err != nil {
		return false, hash, err
	}

	if !matches {
		if _, err := verify(ctx, password, decoy); err != nil {
			return false, hash, err
		}

		cost, err := bcrypt.Cost([]byte(hash))

		if err != nil {
			return false, hash, fmt.Errorf("read the cost of an imported password: %w", err)
		}

		return false, hash, handler.balance(ctx, password, cost)
	}

	return handler.convert(ctx, user, name, password, hash)
}

// compare checks a password against an imported hash.
func compare(ctx context.Context, password string, hash string) (bool, error) {
	release, err := reserve(ctx)

	if err != nil {
		return false, err
	}

	defer release()

	err = bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))

	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("check imported password: %w", err)
	}

	// Bcrypt ignores what follows the limit and repeats a shorter password after a zero byte, so it also accepts
	// passwords other than the original. Converting one of those would store a password that nobody chose.
	return len(password) <= passwordLimit && !strings.Contains(password, "\x00"), nil
}

// balance brings the bcrypt work of an attempt up to that of the highest imported cost. Spent is the cost of the hash
// that was computed already, or zero for none. Every step of the cost doubles the work, so one more hash of each cost
// from the spent one up to the highest makes up the difference exactly.
func (handler *Handler) balance(ctx context.Context, password string, spent int) error {
	const read = `
		SELECT coalesce(max(substr(password_hash, 5, 2)::int), 0) FROM users WHERE password_hash LIKE '$2_$%'`

	var highest int

	if err := handler.pool.QueryRow(ctx, read).Scan(&highest); err != nil {
		return fmt.Errorf("read imported passwords: %w", err)
	}

	if highest == 0 {
		return nil
	}

	if spent == 0 {
		return imitate(ctx, password, highest)
	}

	for cost := spent; cost < highest; cost++ {
		if err := imitate(ctx, password, cost); err != nil {
			return err
		}
	}

	return nil
}

// imitate computes a hash of the given cost and discards it.
func imitate(ctx context.Context, password string, cost int) error {
	_, err := compare(ctx, password, fmt.Sprintf("$2y$%02d$%s", cost, strings.Repeat(".", digestLength)))

	return err
}

// convert replaces the imported hash that the password has just matched. If the stored hash is no longer that one, the
// password is checked against the new one instead, so a change made meanwhile is never undone.
func (handler *Handler) convert(
	ctx context.Context,
	user uuid.UUID,
	name string,
	password string,
	former string,
) (bool, string, error) {
	const update = "UPDATE users SET password_hash = $2 WHERE id = $1 AND password_hash = $3"

	const read = "SELECT coalesce(password_hash, '') FROM users WHERE id = $1"

	replacement, err := Hash(ctx, password)

	if err != nil {
		return false, former, err
	}

	var converted bool

	person := access.Attach(ctx, access.Principal{Kind: access.KindUser, ID: user, Name: name})

	err = database.Transact(person, handler.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(person, update, user, replacement, former)

		if err != nil {
			return fmt.Errorf("convert password: %w", err)
		}

		converted = tag.RowsAffected() == 1

		if !converted {
			return nil
		}

		return audit.Write(person, tx, audit.Record{Action: "password.converted", Kind: "user", Resource: user})
	})

	if err != nil {
		return false, former, err
	}

	if converted {
		return true, replacement, nil
	}

	var current string

	err = handler.pool.QueryRow(ctx, read, user).Scan(&current)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, former, fmt.Errorf("read password: %w", err)
	}

	if current == "" {
		return false, former, nil
	}

	if strings.HasPrefix(current, importedPrefix) {
		return false, former, fault.Conflict("conflict", "The password was changed by another request.")
	}

	matches, err := verify(ctx, password, current)

	return matches, current, err
}

// ImportPassword gives an account the bcrypt hash of a password that the person already uses elsewhere, for somebody
// with access to the server itself. Unless replace is set, it refuses an account whose password the person has set here
// or has already signed in with after an earlier import.
func ImportPassword(ctx context.Context, pool *pgxpool.Pool, address string, hash string, replace bool) error {
	const find = "SELECT id, coalesce(password_hash, '') FROM users WHERE email = $1 FOR UPDATE"

	// Nothing on an account says who chose its password, but the audit log does. If records from the time since the
	// account was created have been pruned, one of them may have been a change.
	const decide = `
		SELECT EXISTS (
			SELECT 1 FROM audits WHERE workspace_id IS NULL AND resource_id = u.id AND outcome = 'succeeded'
				AND action IN ('password.changed', 'password.converted', 'account.recovered')
		) OR NOT EXISTS (SELECT 1 FROM audits WHERE workspace_id IS NULL AND at <= u.created_at)
		FROM users u WHERE id = $1`

	const update = "UPDATE users SET password_hash = $2 WHERE id = $1"

	if !importedFormat.MatchString(hash) {
		return fault.Invalid("Standard input must hold one bcrypt hash with a cost from 10 to 12, and nothing else.")
	}

	email, err := Email(address)

	if err != nil {
		return err
	}

	return database.Transact(ctx, pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		var current string

		err := tx.QueryRow(ctx, find, email).Scan(&id, &current)

		if errors.Is(err, pgx.ErrNoRows) {
			return fault.Missing("account")
		}

		if err != nil {
			return fmt.Errorf("read user: %w", err)
		}

		// An imported hash that is still stored has never been used here.
		if !replace && current != "" && !strings.HasPrefix(current, importedPrefix) {
			var chosen bool

			if err := tx.QueryRow(ctx, decide, id).Scan(&chosen); err != nil {
				return fmt.Errorf("read password changes: %w", err)
			}

			if chosen {
				return fault.Conflict(
					"password_set",
					"The person may already have set or used their own password here. Pass --replace-password to replace it.",
				)
			}
		}

		if _, err := tx.Exec(ctx, update, id, hash); err != nil {
			return fmt.Errorf("import password: %w", err)
		}

		if err := revoke(ctx, tx, id, uuid.Nil); err != nil {
			return err
		}

		return proclaim(ctx, tx, audit.Record{
			Action:   "password.imported",
			Kind:     "user",
			Resource: id,
			Details:  map[string]any{"replacesPassword": replace},
		})
	})
}
