package database

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// verified is the comment of a copy that was compared with its original. Nothing returns to any other copy.
	verified = "Verified copy for an update of Vontask Runtime"

	// departure is how long the connections of a server that has just stopped may take to disappear.
	departure = 30 * time.Second

	// nameLimit is the longest name that PostgreSQL stores completely.
	nameLimit = 63
)

// ErrSchemaNewer means that a later version of Runtime has changed the database. This one would damage its data.
var ErrSchemaNewer = errors.New("schema_newer: a newer version of Runtime has changed this database, so this version " +
	"does not start. Start the newer version, or restore the database from before the update")

var copyPattern = regexp.MustCompile(`^update_[0-9]{14}$`)

// Numbers returns every migration that this build contains, in order.
func Numbers() ([]int64, error) {
	entries, err := migrations.ReadDir("migrations")

	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}

	numbers := make([]int64, 0, len(entries))

	for _, entry := range entries {
		text, _, _ := strings.Cut(entry.Name(), "_")
		number, err := strconv.ParseInt(text, 10, 64)

		if err != nil {
			return nil, fmt.Errorf("the migration %s has no number: %w", entry.Name(), err)
		}

		numbers = append(numbers, number)
	}

	slices.Sort(numbers)

	return numbers, nil
}

// Applied returns the migrations that the database records. A new database has none.
func Applied(ctx context.Context, source Source) ([]int64, error) {
	var present bool

	if err := source.QueryRow(ctx, "SELECT to_regclass('goose_db_version') IS NOT NULL").Scan(&present); err != nil {
		return nil, fmt.Errorf("find the record of migrations: %w", err)
	}

	if !present {
		return nil, nil
	}

	rows, err := source.Query(
		ctx, "SELECT DISTINCT version_id FROM goose_db_version WHERE is_applied AND version_id > 0 ORDER BY version_id",
	)

	if err != nil {
		return nil, fmt.Errorf("read the record of migrations: %w", err)
	}

	applied, err := pgx.CollectRows(rows, pgx.RowTo[int64])

	if err != nil {
		return nil, fmt.Errorf("read the record of migrations: %w", err)
	}

	return applied, nil
}

// CheckSchema returns ErrSchemaNewer when the database has a migration that this build does not know.
func CheckSchema(ctx context.Context, source Source) error {
	known, err := Numbers()

	if err != nil {
		return err
	}

	applied, err := Applied(ctx, source)

	if err != nil {
		return err
	}

	for _, number := range applied {
		if _, found := slices.BinarySearch(known, number); !found {
			return fmt.Errorf("%w (unknown migration %d)", ErrSchemaNewer, number)
		}
	}

	return nil
}

// Inspection is what an update has to know about the database.
type Inspection struct {
	Pending int `json:"pending"`

	// Bytes is the space that a copy needs.
	Bytes int64 `json:"bytes"`

	// Copyable says whether the role may create a database and owns this one, as a copy and a restoration need.
	Copyable bool `json:"copyable"`
}

// Inspect changes nothing and can run while a server uses the database.
func Inspect(ctx context.Context, source Source) (Inspection, error) {
	if err := CheckSchema(ctx, source); err != nil {
		return Inspection{}, err
	}

	known, err := Numbers()

	if err != nil {
		return Inspection{}, err
	}

	applied, err := Applied(ctx, source)

	if err != nil {
		return Inspection{}, err
	}

	inspection := Inspection{Pending: len(known) - len(applied)}

	inspection.Bytes, inspection.Copyable, err = Measure(ctx, source)

	return inspection, err
}

// Measure returns the space that a copy needs and whether the role may create one. PostgreSQL does not tell a client
// how much space its machine has left.
func Measure(ctx context.Context, source Source) (int64, bool, error) {
	const statement = `
		SELECT pg_database_size(d.oid), r.rolsuper OR (r.rolcreatedb AND pg_has_role(r.oid, d.datdba, 'USAGE'))
		FROM pg_roles r, pg_database d WHERE r.rolname = current_user AND d.datname = current_database()`

	var size int64
	var copyable bool

	if err := source.QueryRow(ctx, statement).Scan(&size, &copyable); err != nil {
		return 0, false, fmt.Errorf("measure the database: %w", err)
	}

	return size, copyable, nil
}

// Recovery copies a database on its own server and returns to the copy. No other program may use the database.
type Recovery struct {
	configuration *pgx.ConnConfig
}

// NewRecovery does not connect.
func NewRecovery(address string) (*Recovery, error) {
	// The server reads the same address, and PostgreSQL refuses options that are meant for its pool.
	configuration, err := pgxpool.ParseConfig(address)

	if err != nil {
		// The parse error can quote the address, which holds a password.
		return nil, errors.New("parse database URL: invalid address")
	}

	return &Recovery{configuration: configuration.ConnConfig}, nil
}

// RecoveryFor works on the database that a pool uses.
func RecoveryFor(pool *pgxpool.Pool) *Recovery {
	return &Recovery{configuration: pool.Config().ConnConfig}
}

func (recovery *Recovery) connect(ctx context.Context, name string) (*pgx.Conn, error) {
	configuration := recovery.configuration.Copy()
	configuration.Database = name

	connection, err := pgx.ConnectConfig(ctx, configuration)

	if err != nil {
		return nil, fmt.Errorf("reach database: %w", err)
	}

	return connection, nil
}

// administer runs work on the maintenance database, because no database can be renamed or copied from inside.
func (recovery *Recovery) administer(ctx context.Context, work func(*pgx.Conn) error) error {
	connection, err := recovery.connect(ctx, "postgres")

	if err != nil {
		connection, err = recovery.connect(ctx, "template1")
	}

	if err != nil {
		return err
	}

	defer connection.Close(context.WithoutCancel(ctx))

	return work(connection)
}

func (recovery *Recovery) derive(name string) (string, error) {
	if !copyPattern.MatchString(name) {
		return "", fmt.Errorf("%q is not the name of a copy", name)
	}

	target := recovery.configuration.Database + "_" + name

	// PostgreSQL would shorten the name, and then it could be that of another database.
	if len(target) > nameLimit {
		return "", errors.New("the name of the database is too long to add the time of a copy")
	}

	return target, nil
}

func quote(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

func exists(ctx context.Context, connection *pgx.Conn, name string) (bool, error) {
	var present bool

	err := connection.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)", name).Scan(&present)

	if err != nil {
		return false, fmt.Errorf("find database: %w", err)
	}

	return present, nil
}

// alter repeats a statement while connections of a server that has stopped are still being closed.
func alter(ctx context.Context, connection *pgx.Conn, statement string) error {
	const used = "55006"

	for limit := time.Now().Add(departure); ; {
		_, err := connection.Exec(ctx, statement)

		var failure *pgconn.PgError

		if err == nil {
			return nil
		}

		if !errors.As(err, &failure) || failure.Code != used || time.Now().After(limit) {
			return fmt.Errorf("change database: %w", err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Copy makes a complete copy under a name and compares it with the original. It removes earlier copies, because only
// the newest one belongs to a state that somebody could want to return to.
func (recovery *Recovery) Copy(ctx context.Context, name string) error {
	target, err := recovery.derive(name)

	if err != nil {
		return err
	}

	return recovery.administer(ctx, func(connection *pgx.Conn) error {
		if err := recovery.clear(ctx, connection); err != nil {
			return err
		}

		original := recovery.configuration.Database
		statement := "CREATE DATABASE " + quote(target) + " TEMPLATE " + quote(original)

		if err := alter(ctx, connection, statement); err != nil {
			return err
		}

		if err := recovery.compare(ctx, original, target); err != nil {
			return errors.Join(err, alter(ctx, connection, "DROP DATABASE IF EXISTS "+quote(target)))
		}

		return alter(ctx, connection, "COMMENT ON DATABASE "+quote(target)+" IS '"+verified+"'")
	})
}

// clear removes every copy that an earlier update left.
func (recovery *Recovery) clear(ctx context.Context, connection *pgx.Conn) error {
	rows, err := connection.Query(ctx, "SELECT datname FROM pg_database WHERE datname ~ 'update_[0-9]{14}$'")

	if err != nil {
		return fmt.Errorf("list copies: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		return fmt.Errorf("list copies: %w", err)
	}

	for _, found := range names {
		target, err := recovery.derive(found[max(len(found)-len("update_00000000000000"), 0):])

		if err != nil || target != found {
			continue
		}

		if err := alter(ctx, connection, "DROP DATABASE IF EXISTS "+quote(found)); err != nil {
			return err
		}
	}

	return nil
}

// compare requires the same migrations and the same number of rows in every table.
func (recovery *Recovery) compare(ctx context.Context, original string, target string) error {
	first, err := recovery.survey(ctx, original)

	if err != nil {
		return err
	}

	second, err := recovery.survey(ctx, target)

	if err != nil {
		return err
	}

	if !maps.Equal(first, second) {
		return errors.New("the copy of the database differs from the original")
	}

	return nil
}

func (recovery *Recovery) survey(ctx context.Context, name string) (map[string]string, error) {
	const list = `
		SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'm') AND n.nspname NOT IN ('pg_catalog', 'information_schema')
			AND n.nspname NOT LIKE 'pg_toast%' AND c.relpersistence <> 't'`

	connection, err := recovery.connect(ctx, name)

	if err != nil {
		return nil, err
	}

	defer connection.Close(context.WithoutCancel(ctx))

	applied, err := Applied(ctx, connection)

	if err != nil {
		return nil, err
	}

	rows, err := connection.Query(ctx, list)

	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	tables, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Schema, Name string }])

	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	found := map[string]string{"migrations": fmt.Sprint(applied)}

	for _, table := range tables {
		path := pgx.Identifier{table.Schema, table.Name}.Sanitize()

		var count int64

		if err := connection.QueryRow(ctx, "SELECT count(*) FROM "+path).Scan(&count); err != nil {
			return nil, fmt.Errorf("count rows: %w", err)
		}

		found[path] = strconv.FormatInt(count, 10)
	}

	return found, nil
}

// Restore puts a verified copy in the place of the database. It can be repeated after an interruption at any point.
func (recovery *Recovery) Restore(ctx context.Context, name string) error {
	const describe = "SELECT coalesce(shobj_description(oid, 'pg_database'), '') FROM pg_database WHERE datname = $1"

	target, err := recovery.derive(name)

	if err != nil {
		return err
	}

	aside, err := recovery.derive("update_00000000000000")

	if err != nil {
		return err
	}

	original := recovery.configuration.Database

	return recovery.administer(ctx, func(connection *pgx.Conn) error {
		copied, err := exists(ctx, connection, target)

		if err != nil {
			return err
		}

		current, err := exists(ctx, connection, original)

		if err != nil {
			return err
		}

		if !copied && !current {
			return errors.New("neither the database nor its copy exists")
		}

		if copied {
			var comment string

			if err := connection.QueryRow(ctx, describe, target).Scan(&comment); err != nil {
				return fmt.Errorf("inspect the copy: %w", err)
			}

			if comment != verified {
				return errors.New("the copy of the database is incomplete")
			}

			if current {
				if err := alter(ctx, connection, "DROP DATABASE IF EXISTS "+quote(aside)); err != nil {
					return err
				}

				if err := alter(ctx, connection, "ALTER DATABASE "+quote(original)+" RENAME TO "+quote(aside)); err != nil {
					return err
				}
			}

			if err := alter(ctx, connection, "ALTER DATABASE "+quote(target)+" RENAME TO "+quote(original)); err != nil {
				return err
			}
		}

		if err := alter(ctx, connection, "COMMENT ON DATABASE "+quote(original)+" IS NULL"); err != nil {
			return err
		}

		return alter(ctx, connection, "DROP DATABASE IF EXISTS "+quote(aside))
	})
}

// Discard removes a copy.
func (recovery *Recovery) Discard(ctx context.Context, name string) error {
	target, err := recovery.derive(name)

	if err != nil {
		return err
	}

	return recovery.administer(ctx, func(connection *pgx.Conn) error {
		return alter(ctx, connection, "DROP DATABASE IF EXISTS "+quote(target))
	})
}
