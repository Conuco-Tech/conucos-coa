// Package pgstore keeps one generation of the record in PostgreSQL. Only
// this package imports the driver. The service side uses Load, on a
// connection that cannot write; Publish is for the tool that replaces the
// stored generation and needs a role that owns the tables.
//
// Tables live in a schema of the operator's choosing (default "memory"):
// meta(k, v) and items(pos, id, parent, kind, status, class, title, text,
// source, created_day, verified_day, used_day, links, vector). Vectors are
// little-endian float32 bytes, so no extension is needed. The format is the
// same as the single-file store.
//
// Connection settings come from a connection string or the standard PG*
// environment variables and ~/.pgpass. This package never logs or returns
// the connection string.
package pgstore

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/store"
)

// SchemaVersion is written to and required in the meta table.
const SchemaVersion = "1"

// Limits on a store this version reads, the same as the single-file store.
const (
	MaxItems       = 5_000_000
	MaxVectorBytes = 1 << 30
	MaxDim         = 8192
)

// ErrFormat means the schema does not hold a memory store of a known
// version, or what it holds is inconsistent.
var ErrFormat = errors.New("not a memory store of a known schema, or the stored data is inconsistent")

// ErrSchemaName means the schema name is not a plain lower-case identifier.
var ErrSchemaName = errors.New("schema name must match [a-z_][a-z0-9_]{0,62}")

var schemaName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// DB names a store: where to connect and which schema holds it.
type DB struct {
	// ConnString is a PostgreSQL URL or keyword string. Empty means the
	// PG* environment variables and ~/.pgpass decide everything.
	ConnString string
	// Schema holds the two tables. Empty means "memory".
	Schema string
}

func (d DB) schema() (string, error) {
	s := d.Schema
	if s == "" {
		s = "memory"
	}
	if !schemaName.MatchString(s) {
		return "", ErrSchemaName
	}
	// The name is validated above and quoted here; it never comes from a
	// request.
	return pgx.Identifier{s}.Sanitize(), nil
}

// connect opens one connection. A connection error is returned without the
// driver's text, which can repeat parts of the connection string.
func (d DB) connect(ctx context.Context, readOnly bool) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(d.ConnString)
	if err != nil {
		return nil, errors.New("pgstore: connection settings could not be parsed")
	}
	if readOnly {
		// Belt and braces with a SELECT-only role: the session itself
		// refuses writes.
		cfg.RuntimeParams["default_transaction_read_only"] = "on"
	}
	cfg.RuntimeParams["application_name"] = "memory-store"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("pgstore: could not connect to the database")
	}
	return conn, nil
}

// Load reads the stored generation in one read-only snapshot transaction,
// so a Publish running at the same time is seen either whole or not at all.
// DB implements store.Reader through Load.
func (d DB) Load() (*store.Snapshot, error) { return d.LoadContext(context.Background()) }

// LoadContext is Load with a context for cancellation and deadlines.
func (d DB) LoadContext(ctx context.Context) (snap *store.Snapshot, err error) {
	sch, err := d.schema()
	if err != nil {
		return nil, err
	}
	conn, err := d.connect(ctx, true)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	meta := map[string]string{}
	rows, err := tx.Query(ctx, `SELECT k, v FROM `+sch+`.meta`)
	if err != nil {
		return nil, fmt.Errorf("%w: meta table", ErrFormat)
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return nil, err
		}
		meta[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: meta table", ErrFormat)
	}
	dim, derr := strconv.Atoi(meta["dim"])
	want, werr := strconv.Atoi(meta["items"])
	if meta["schema"] != SchemaVersion || meta["generation"] == "" || derr != nil || werr != nil ||
		dim < 0 || dim > MaxDim || want < 0 || want > MaxItems {
		return nil, ErrFormat
	}
	if dim > 0 && int64(want) > MaxVectorBytes/4/int64(dim) {
		return nil, ErrFormat // the count in meta is not trusted to size an allocation
	}
	snap = &store.Snapshot{Generation: meta["generation"], Embedder: meta["embedder"], Dim: dim}
	if dim > 0 {
		snap.Vectors = make([]float32, 0, dim*want)
	}
	// LIMIT want+1: a table larger than meta says is refused without
	// reading it all.
	rows, err = tx.Query(ctx, `SELECT pos, id, parent, kind, status, class, title, text, source,
		created_day, verified_day, used_day, links, vector FROM `+sch+`.items ORDER BY pos LIMIT $1`, want+1)
	if err != nil {
		return nil, fmt.Errorf("%w: items table", ErrFormat)
	}
	defer rows.Close()
	seen := make(map[string]bool, want)
	for rows.Next() {
		var it record.Item
		var pos int64
		var class, links string
		var vec []byte
		if err := rows.Scan(&pos, &it.ID, &it.Parent, &it.Kind, &it.Status, &class, &it.Title, &it.Text, &it.Source,
			&it.CreatedDay, &it.VerifiedDay, &it.UsedDay, &links, &vec); err != nil {
			return nil, fmt.Errorf("%w: item row", ErrFormat)
		}
		if pos != int64(len(snap.Items)) || len(snap.Items) >= want || it.ID == "" || seen[it.ID] {
			return nil, ErrFormat
		}
		seen[it.ID] = true
		// Same strict rule as the other loaders: only listed classes open an item.
		switch record.SourceClass(class) {
		case record.Open, record.Internal:
			it.Class = record.SourceClass(class)
		default:
			it.Class = record.Unknown
		}
		if err := json.Unmarshal([]byte(links), &it.Links); err != nil {
			return nil, fmt.Errorf("%w: links of item %d", ErrFormat, pos)
		}
		if len(vec) != dim*4 {
			return nil, fmt.Errorf("%w: vector of item %d", ErrFormat, pos)
		}
		for j := 0; j < dim; j++ {
			v := math.Float32frombits(binary.LittleEndian.Uint32(vec[j*4:]))
			if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
				return nil, fmt.Errorf("%w: vector of item %d", ErrFormat, pos)
			}
			snap.Vectors = append(snap.Vectors, v)
		}
		snap.Items = append(snap.Items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: items table", ErrFormat)
	}
	if len(snap.Items) != want {
		return nil, ErrFormat
	}
	return snap, nil
}

const ddl = `
CREATE TABLE IF NOT EXISTS %[1]s.meta (k text PRIMARY KEY, v text NOT NULL);
CREATE TABLE IF NOT EXISTS %[1]s.items (
	pos bigint PRIMARY KEY,
	id text NOT NULL UNIQUE,
	parent text NOT NULL,
	kind text NOT NULL,
	status text NOT NULL,
	class text NOT NULL,
	title text NOT NULL,
	text text NOT NULL,
	source text NOT NULL,
	created_day bigint NOT NULL,
	verified_day bigint NOT NULL,
	used_day bigint NOT NULL,
	links text NOT NULL,
	vector bytea NOT NULL
);`

// Publish replaces the stored generation with snap in one transaction:
// readers see the old generation or the new one, never a mix. The schema
// must already exist; the two tables are created when missing. It needs a
// role that may create tables in the schema and write to them, which is not
// the role the service loads with.
func (d DB) Publish(ctx context.Context, snap *store.Snapshot) (err error) {
	sch, err := d.schema()
	if err != nil {
		return err
	}
	if snap == nil || snap.Generation == "" || snap.Dim < 0 || snap.Dim > MaxDim || len(snap.Items) > MaxItems ||
		len(snap.Vectors) != len(snap.Items)*snap.Dim {
		return errors.New("pgstore: snapshot is incomplete or its vectors do not match its items")
	}
	seen := make(map[string]bool, len(snap.Items))
	for _, it := range snap.Items {
		if it.ID == "" || seen[it.ID] {
			return errors.New("pgstore: snapshot has an empty or repeated item id")
		}
		seen[it.ID] = true
	}
	for _, v := range snap.Vectors {
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return errors.New("pgstore: snapshot has a vector value that is not finite")
		}
	}
	conn, err := d.connect(ctx, false)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = tx.Exec(ctx, fmt.Sprintf(ddl, sch)); err != nil {
		return fmt.Errorf("pgstore: create tables: %w", err)
	}
	// One publisher at a time; readers are not blocked by this lock mode
	// and keep the snapshot they started with.
	if _, err = tx.Exec(ctx, `LOCK TABLE `+sch+`.meta, `+sch+`.items IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return fmt.Errorf("pgstore: lock: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM `+sch+`.items`); err != nil {
		return fmt.Errorf("pgstore: clear items: %w", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM `+sch+`.meta`); err != nil {
		return fmt.Errorf("pgstore: clear meta: %w", err)
	}
	i := 0
	var rowErr error
	src := pgx.CopyFromFunc(func() ([]any, error) {
		if i >= len(snap.Items) {
			return nil, nil
		}
		it := snap.Items[i]
		links, err := json.Marshal(it.Links)
		if err != nil {
			rowErr = err
			return nil, err
		}
		if it.Links == nil {
			links = []byte("[]")
		}
		vec := make([]byte, snap.Dim*4)
		for j := 0; j < snap.Dim; j++ {
			binary.LittleEndian.PutUint32(vec[j*4:], math.Float32bits(snap.Vectors[i*snap.Dim+j]))
		}
		row := []any{int64(i), it.ID, it.Parent, it.Kind, it.Status, string(it.Class), it.Title, it.Text, it.Source,
			it.CreatedDay, it.VerifiedDay, it.UsedDay, string(links), vec}
		i++
		return row, nil
	})
	schemaPlain := d.Schema
	if schemaPlain == "" {
		schemaPlain = "memory"
	}
	if _, err = tx.CopyFrom(ctx, pgx.Identifier{schemaPlain, "items"},
		[]string{"pos", "id", "parent", "kind", "status", "class", "title", "text", "source",
			"created_day", "verified_day", "used_day", "links", "vector"}, src); err != nil || rowErr != nil {
		return fmt.Errorf("pgstore: write items: %w", errors.Join(err, rowErr))
	}
	for k, v := range map[string]string{
		"schema": SchemaVersion, "generation": snap.Generation, "embedder": snap.Embedder,
		"dim": strconv.Itoa(snap.Dim), "items": strconv.Itoa(len(snap.Items)),
	} {
		if _, err = tx.Exec(ctx, `INSERT INTO `+sch+`.meta (k, v) VALUES ($1, $2)`, k, v); err != nil {
			return fmt.Errorf("pgstore: write meta: %w", err)
		}
	}
	return tx.Commit(ctx)
}
