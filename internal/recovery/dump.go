package recovery

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	magic = "vontask-runtime-database-1\n"

	// chunkSize is how much of a table travels in one piece.
	chunkSize = 256 << 10

	// pieceLimit refuses lengths that only a damaged copy can contain.
	pieceLimit = 64 << 20

	// regardless makes the text form of values independent of the settings of either server.
	regardless = `SET LOCAL datestyle = 'ISO'; SET LOCAL intervalstyle = 'postgres'; SET LOCAL extra_float_digits = 1;
		SET LOCAL statement_timeout = 0; SET LOCAL lock_timeout = 0; SET LOCAL idle_in_transaction_session_timeout = 0`

	// bookkeeping excludes the tables that describe a database instead of belonging to its content.
	bookkeeping = `n.nspname = current_schema() AND c.relname NOT LIKE 'goose\_db\_version%'
		AND c.relname <> 'recovery_restoration'`
)

// table is the head of each section of a copy. The last section has no name and holds the sequences.
type table struct {
	Name string `json:"name,omitempty"`

	Columns []string `json:"columns,omitempty"`

	// Tables counts the sections before the last one.
	Tables int `json:"tables,omitempty"`

	Sequences []sequence `json:"sequences,omitempty"`
}

type sequence struct {
	Name string `json:"name"`

	Value int64 `json:"value"`

	// Called says whether the value has been used.
	Called bool `json:"called"`
}

// Dump writes the content of every table as the transaction sees it. The transaction has to be repeatable read, so that
// the tables agree with each other. The schema is not included, because the migrations create it.
func Dump(ctx context.Context, tx pgx.Tx, target io.Writer) error {
	if _, err := tx.Exec(ctx, regardless); err != nil {
		return fmt.Errorf("prepare the copy of the database: %w", err)
	}

	tables, err := listTables(ctx, tx)

	if err != nil {
		return err
	}

	writer := &framer{target: bufio.NewWriterSize(target, chunkSize)}

	if _, err := writer.target.WriteString(magic); err != nil {
		return err
	}

	for _, item := range tables {
		if err := writer.head(item); err != nil {
			return err
		}

		copied, err := tx.Conn().PgConn().CopyTo(ctx, writer, "COPY "+item.target()+" TO STDOUT")

		if err != nil {
			return fmt.Errorf("copy table %s: %w", item.Name, err)
		}

		if err := writer.tail(copied.RowsAffected()); err != nil {
			return err
		}
	}

	sequences, err := listSequences(ctx, tx)

	if err != nil {
		return err
	}

	if err := writer.head(table{Tables: len(tables), Sequences: sequences}); err != nil {
		return err
	}

	return writer.target.Flush()
}

func (item table) path() string {
	return pgx.Identifier{item.Name}.Sanitize()
}

func (item table) target() string {
	columns := make([]string, len(item.Columns))

	for index, column := range item.Columns {
		columns[index] = pgx.Identifier{column}.Sanitize()
	}

	return item.path() + " (" + strings.Join(columns, ", ") + ")"
}

// listTables leaves out generated columns, which PostgreSQL calculates again.
func listTables(ctx context.Context, tx pgx.Tx) ([]table, error) {
	const statement = `
		SELECT c.relname, array_agg(a.attname::text ORDER BY a.attnum)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_attribute a ON a.attrelid = c.oid
		WHERE c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = '' AND ` + bookkeeping + `
		GROUP BY c.relname ORDER BY c.relname`

	rows, err := tx.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	tables, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (table, error) {
		var item table

		err := row.Scan(&item.Name, &item.Columns)

		return item, err
	})

	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	return tables, nil
}

func listSequences(ctx context.Context, tx pgx.Tx) ([]sequence, error) {
	const statement = `
		SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind = 'S' AND ` + bookkeeping + ` ORDER BY c.relname`

	rows, err := tx.Query(ctx, statement)

	if err != nil {
		return nil, fmt.Errorf("list sequences: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])

	if err != nil {
		return nil, fmt.Errorf("list sequences: %w", err)
	}

	sequences := make([]sequence, len(names))

	for index, name := range names {
		found := sequence{Name: name}
		path := pgx.Identifier{name}.Sanitize()

		if err := tx.QueryRow(ctx, "SELECT last_value, is_called FROM "+path).Scan(&found.Value, &found.Called); err != nil {
			return nil, fmt.Errorf("read sequence %s: %w", name, err)
		}

		sequences[index] = found
	}

	return sequences, nil
}

// framer divides the content of tables into pieces with a length, so that their ends are certain.
type framer struct {
	target *bufio.Writer
}

func (framer *framer) Write(content []byte) (int, error) {
	for piece := range slices.Chunk(content, chunkSize) {
		if err := framer.piece(piece); err != nil {
			return 0, err
		}
	}

	return len(content), nil
}

func (framer *framer) piece(content []byte) error {
	var length [4]byte

	binary.BigEndian.PutUint32(length[:], uint32(len(content)))

	if _, err := framer.target.Write(length[:]); err != nil {
		return err
	}

	_, err := framer.target.Write(content)

	return err
}

func (framer *framer) head(item table) error {
	encoded, err := json.Marshal(item)

	if err != nil {
		return fmt.Errorf("encode the head of a table: %w", err)
	}

	return framer.piece(encoded)
}

// tail ends a table with an empty piece and the number of its rows.
func (framer *framer) tail(rows int64) error {
	if err := framer.piece(nil); err != nil {
		return err
	}

	var count [8]byte

	binary.BigEndian.PutUint64(count[:], uint64(rows))

	_, err := framer.target.Write(count[:])

	return err
}

// pieces reads what a framer wrote for one table.
type pieces struct {
	source io.Reader

	left uint32

	done bool
}

func (pieces *pieces) Read(buffer []byte) (int, error) {
	if pieces.done {
		return 0, io.EOF
	}

	if pieces.left == 0 {
		length, err := readLength(pieces.source)

		if err != nil {
			return 0, err
		}

		if length == 0 {
			pieces.done = true

			return 0, io.EOF
		}

		pieces.left = length
	}

	count, err := pieces.source.Read(buffer[:min(len(buffer), int(pieces.left))])
	pieces.left -= uint32(count)

	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}

	return count, err
}

func readLength(source io.Reader) (uint32, error) {
	var length [4]byte

	if _, err := io.ReadFull(source, length[:]); err != nil {
		return 0, fmt.Errorf("the copy of the database is incomplete: %w", io.ErrUnexpectedEOF)
	}

	size := binary.BigEndian.Uint32(length[:])

	if size > pieceLimit {
		return 0, errors.New("the copy of the database is damaged")
	}

	return size, nil
}

func readHead(source io.Reader) (table, error) {
	size, err := readLength(source)

	if err != nil {
		return table{}, err
	}

	var item table

	content := make([]byte, size)

	if _, err := io.ReadFull(source, content); err != nil {
		return table{}, fmt.Errorf("the copy of the database is incomplete: %w", err)
	}

	if err := json.Unmarshal(content, &item); err != nil {
		return table{}, fmt.Errorf("the copy of the database is damaged: %w", err)
	}

	return item, nil
}

// Inspect reads a copy to its end and proves that it is complete. It needs no database.
func Inspect(source io.Reader) error {
	reader := bufio.NewReaderSize(source, chunkSize)

	if err := readMagic(reader); err != nil {
		return err
	}

	for index := 0; ; index++ {
		item, err := readHead(reader)

		if err != nil {
			return err
		}

		if item.Name == "" {
			if item.Tables != index {
				return errors.New("the copy of the database lacks a table")
			}

			return nil
		}

		if _, err := io.Copy(io.Discard, &pieces{source: reader}); err != nil {
			return err
		}

		if _, err := readCount(reader); err != nil {
			return err
		}
	}
}

func readMagic(source io.Reader) error {
	prefix := make([]byte, len(magic))

	if _, err := io.ReadFull(source, prefix); err != nil || string(prefix) != magic {
		return errors.New("the copy of the database has an unknown format")
	}

	return nil
}

func readCount(source io.Reader) (int64, error) {
	var count [8]byte

	if _, err := io.ReadFull(source, count[:]); err != nil {
		return 0, fmt.Errorf("the copy of the database is incomplete: %w", err)
	}

	return int64(binary.BigEndian.Uint64(count[:])), nil
}

// Load replaces the content of every table with that of a copy. The schema must be the one that the copy came from. The
// transaction decides whether any of it happens. Foreign keys are checked again at the end, and triggers do not run for
// the copied rows, because their results are part of the copy.
func Load(ctx context.Context, tx pgx.Tx, source io.Reader) error {
	if _, err := tx.Exec(ctx, regardless); err != nil {
		return fmt.Errorf("prepare the database: %w", err)
	}

	tables, err := listTables(ctx, tx)

	if err != nil {
		return err
	}

	restore, err := release(ctx, tx, tables)

	if err != nil {
		return err
	}

	if err := fill(ctx, tx, tables, bufio.NewReaderSize(source, chunkSize)); err != nil {
		return err
	}

	for _, statement := range restore {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("check the restored database: %w", err)
		}
	}

	return nil
}

// release empties the tables and removes what would object to rows in any order. It returns the statements that bring
// that back. Everything works for the owner of the tables, who does not have to be a superuser.
func release(ctx context.Context, tx pgx.Tx, tables []table) ([]string, error) {
	const find = `
		SELECT c.relname, k.conname, pg_get_constraintdef(k.oid)
		FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE k.contype = 'f' AND ` + bookkeeping + ` ORDER BY c.relname, k.conname`

	rows, err := tx.Query(ctx, find)

	if err != nil {
		return nil, fmt.Errorf("list foreign keys: %w", err)
	}

	keys, err := pgx.CollectRows(rows, pgx.RowToStructByPos[struct{ Table, Name, Definition string }])

	if err != nil {
		return nil, fmt.Errorf("list foreign keys: %w", err)
	}

	var forward, back, paths []string

	for _, key := range keys {
		owner, name := pgx.Identifier{key.Table}.Sanitize(), pgx.Identifier{key.Name}.Sanitize()

		forward = append(forward, "ALTER TABLE "+owner+" DROP CONSTRAINT "+name)
		back = append(back, "ALTER TABLE "+owner+" ADD CONSTRAINT "+name+" "+key.Definition)
	}

	for _, item := range tables {
		paths = append(paths, item.path())
		forward = append(forward, "ALTER TABLE "+item.path()+" DISABLE TRIGGER USER")
		back = append(back, "ALTER TABLE "+item.path()+" ENABLE TRIGGER USER")
	}

	forward = append(forward, "TRUNCATE "+strings.Join(paths, ", "))

	for _, statement := range forward {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return nil, fmt.Errorf("prepare the database: %w", err)
		}
	}

	return back, nil
}

func fill(ctx context.Context, tx pgx.Tx, tables []table, source io.Reader) error {
	if err := readMagic(source); err != nil {
		return err
	}

	for index := 0; ; index++ {
		item, err := readHead(source)

		if err != nil {
			return err
		}

		if item.Name == "" {
			if index != len(tables) || item.Tables != len(tables) {
				return errors.New("the copy of the database does not hold the tables that its migrations create")
			}

			return advance(ctx, tx, item.Sequences)
		}

		if index >= len(tables) || item.Name != tables[index].Name || !slices.Equal(item.Columns, tables[index].Columns) {
			return fmt.Errorf("the table %s differs from the one that the migrations create", item.Name)
		}

		if err := fillTable(ctx, tx, item, source); err != nil {
			return err
		}
	}
}

func fillTable(ctx context.Context, tx pgx.Tx, item table, source io.Reader) error {
	content := &pieces{source: source}
	copied, err := tx.Conn().PgConn().CopyFrom(ctx, content, "COPY "+item.target()+" FROM STDIN")

	if err != nil {
		return fmt.Errorf("restore table %s: %w", item.Name, err)
	}

	if !content.done {
		return errors.New("the copy of the database is damaged")
	}

	expected, err := readCount(source)

	if err != nil {
		return err
	}

	if copied.RowsAffected() != expected {
		return fmt.Errorf("the table %s received %d rows, expected %d", item.Name, copied.RowsAffected(), expected)
	}

	return nil
}

func advance(ctx context.Context, tx pgx.Tx, sequences []sequence) error {
	for _, item := range sequences {
		path := pgx.Identifier{item.Name}.Sanitize()

		if _, err := tx.Exec(ctx, "SELECT setval($1::regclass, $2, $3)", path, item.Value, item.Called); err != nil {
			return fmt.Errorf("restore sequence %s: %w", item.Name, err)
		}
	}

	return nil
}
