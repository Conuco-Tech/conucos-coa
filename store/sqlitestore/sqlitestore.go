// Package sqlitestore keeps one generation of the record in a single
// SQLite file: items, links, vectors and a meta table. It uses the pure-Go
// driver modernc.org/sqlite (no cgo), the same driver and version as the
// Conductor. A file is written once, to a temporary name, and renamed into
// place; it is opened read-only afterwards.
package sqlitestore

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/store"
)

// content is the running hash of a store's rows, in row order, over the
// column values exactly as they are stored. Every value is written with
// its length in front, so two different rows never give the same bytes.
// Write records the result in meta under "content_sha256"; Load computes
// it again from what it reads and refuses the file when the two differ,
// which catches a changed byte that SQLite itself still accepts.
type content struct{ h hash.Hash }

func newContent(generation, embedder string, dim int) content {
	c := content{sha256.New()}
	c.str(generation)
	c.str(embedder)
	c.num(int64(dim))
	return c
}

func (c content) num(n int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	c.h.Write(b[:])
}

func (c content) bytes(b []byte) {
	c.num(int64(len(b)))
	c.h.Write(b)
}

func (c content) str(s string) { c.bytes([]byte(s)) }

func (c content) row(it *record.Item, class, links string, vec []byte) {
	for _, s := range []string{it.ID, it.Parent, it.Kind, it.Status, class, it.Title, it.Text, it.Source} {
		c.str(s)
	}
	c.num(int64(it.CreatedDay))
	c.num(int64(it.VerifiedDay))
	c.num(int64(it.UsedDay))
	c.str(links)
	c.bytes(vec)
}

func (c content) sum() string { return hex.EncodeToString(c.h.Sum(nil)) }

// staleAfter is the age past which a temporary file left beside a store
// by a writer that was killed is removed by the next Write.
const staleAfter = time.Hour

// removeStale deletes temporary files (and their journals) that an
// earlier Write left in dir and that have not changed for staleAfter.
// The folder is listed, never matched as a pattern, and a name is taken
// only if it is exactly one this package makes; links, folders and other
// kinds of file are left.
func removeStale(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !ownTemp(e.Name()) {
			continue
		}
		n := filepath.Join(dir, e.Name())
		if fi, err := os.Lstat(n); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) > staleAfter {
			os.Remove(n)
		}
	}
}

// ownTemp reports whether name is one Write gives its temporary file,
// ".store-<digits>.tmp" as os.CreateTemp makes it, or that file's
// journal, the same name with "-journal" behind it.
func ownTemp(name string) bool {
	name = strings.TrimSuffix(name, "-journal")
	d, ok := strings.CutPrefix(name, ".store-")
	if !ok {
		return false
	}
	d, ok = strings.CutSuffix(d, ".tmp")
	if !ok || d == "" {
		return false
	}
	for i := 0; i < len(d); i++ {
		if d[i] < '0' || d[i] > '9' {
			return false
		}
	}
	return true
}

// SchemaVersion is written to meta and checked on load.
const SchemaVersion = "1"

const schema = `
CREATE TABLE meta(k TEXT PRIMARY KEY, v TEXT NOT NULL) STRICT;
CREATE TABLE items(
  pos INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, parent TEXT NOT NULL,
  kind TEXT NOT NULL, status TEXT NOT NULL, class TEXT NOT NULL,
  title TEXT NOT NULL, text TEXT NOT NULL, source TEXT NOT NULL,
  created_day INTEGER NOT NULL, verified_day INTEGER NOT NULL, used_day INTEGER NOT NULL,
  links TEXT NOT NULL, vector BLOB) STRICT;
`

// Limits on a store this version reads: the item count, and the bytes of
// all vectors together (the same bound as the in-memory exact scan).
const (
	MaxItems       = 5_000_000
	MaxVectorBytes = 1 << 30
)

// ErrFormat means the file is not a store this version can read.
var ErrFormat = errors.New("not a memory store of a known schema, or the file is damaged")

// Write creates the store file at path from snap. It refuses to replace an
// existing file. Vectors are optional, but when present there must be
// exactly one finite row per item.
func Write(path string, snap *store.Snapshot) (err error) {
	if snap == nil || snap.Generation == "" {
		return errors.New("snapshot needs a generation")
	}
	if snap.Vectors != nil && (snap.Dim < 1 || len(snap.Vectors) != snap.Dim*len(snap.Items)) {
		return errors.New("vectors do not match items")
	}
	// Nothing is written that Load would refuse for its size.
	if len(snap.Items) > MaxItems || snap.Dim < 0 || snap.Dim > 8192 ||
		(snap.Vectors != nil && int64(len(snap.Items)) > MaxVectorBytes/4/int64(snap.Dim)) {
		return errors.New("snapshot is larger than a store may be")
	}
	for _, v := range snap.Vectors {
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return errors.New("vector holds a value that is not finite")
		}
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s exists; a store is written once", path)
	}
	dir := filepath.Dir(path)
	removeStale(dir)
	tf, err := os.CreateTemp(dir, ".store-*.tmp")
	if err != nil {
		return err
	}
	tmp := tf.Name()
	tf.Close()
	defer func() {
		if err != nil {
			os.Remove(tmp)
			os.Remove(tmp + "-journal")
		}
	}()
	db, err := sql.Open("sqlite", dsn(tmp, false))
	if err != nil {
		return err
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(schema); err != nil {
		return err
	}
	meta := map[string]string{
		"schema": SchemaVersion, "generation": snap.Generation, "embedder": snap.Embedder,
		"dim": strconv.Itoa(snap.Dim), "items": strconv.Itoa(len(snap.Items)),
	}
	if snap.Vectors == nil {
		meta["dim"], meta["embedder"] = "0", ""
	}
	sum := newContent(meta["generation"], meta["embedder"], snap.Dim*btoi(snap.Vectors != nil))
	ins, err := tx.Prepare(`INSERT INTO items VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer ins.Close()
	for i, it := range snap.Items {
		links, jerr := json.Marshal(it.Links)
		if jerr != nil {
			return jerr
		}
		var vec any
		var vb []byte
		if snap.Vectors != nil {
			vb = make([]byte, snap.Dim*4)
			for j, v := range snap.Vectors[i*snap.Dim : (i+1)*snap.Dim] {
				binary.LittleEndian.PutUint32(vb[j*4:], math.Float32bits(v))
			}
			vec = vb
		}
		sum.row(&snap.Items[i], string(it.Class), string(links), vb)
		if _, err = ins.Exec(i, it.ID, it.Parent, it.Kind, it.Status, string(it.Class), it.Title, it.Text, it.Source,
			it.CreatedDay, it.VerifiedDay, it.UsedDay, string(links), vec); err != nil {
			return fmt.Errorf("item %q: %w", it.ID, err)
		}
	}
	// Meta rows go in in sorted order, so the same snapshot gives the
	// same rows every time.
	meta["content_sha256"] = sum.sum()
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err = tx.Exec(`INSERT INTO meta(k, v) VALUES(?, ?)`, k, meta[k]); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	err = db.Close()
	db = nil
	if err != nil {
		return err
	}
	if err = syncFile(tmp); err != nil {
		return err
	}
	if err = os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	// Link, not rename: it fails if path appeared meanwhile, so nothing is replaced.
	if err = os.Link(tmp, path); err != nil {
		return err
	}
	os.Remove(tmp)
	return syncFile(dir)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func syncFile(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func dsn(path string, readOnly bool) string {
	u := url.URL{Scheme: "file", Opaque: url.PathEscape(path)}
	q := url.Values{}
	if readOnly {
		q.Set("mode", "ro") // not immutable=1: SQLite keeps its locking and hot-journal checks
	} else {
		q.Set("_pragma", "journal_mode(DELETE)")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// File reads a store file. It implements store.Reader.
type File struct{ Path string }

// Load reads the whole store. It checks the schema version, the item
// count, the order and uniqueness of positions, and every vector's size.
func (f File) Load() (*store.Snapshot, error) {
	if fi, err := os.Lstat(f.Path); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", f.Path)
	}
	db, err := sql.Open("sqlite", dsn(f.Path, true))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	meta := map[string]string{}
	rows, err := db.Query(`SELECT k, v FROM meta`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return nil, err
		}
		meta[k] = v
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	dim, derr := strconv.Atoi(meta["dim"])
	want, werr := strconv.Atoi(meta["items"])
	if meta["schema"] != SchemaVersion || meta["generation"] == "" || derr != nil || werr != nil || dim < 0 || dim > 8192 || want < 0 || want > MaxItems {
		return nil, ErrFormat
	}
	if dim > 0 && int64(want) > MaxVectorBytes/4/int64(dim) {
		return nil, ErrFormat // the count in meta is not trusted to size an allocation
	}
	snap := &store.Snapshot{Generation: meta["generation"], Embedder: meta["embedder"], Dim: dim}
	if dim > 0 {
		snap.Vectors = make([]float32, 0, dim*want)
	}
	rows, err = db.Query(`SELECT pos, id, parent, kind, status, class, title, text, source,
		created_day, verified_day, used_day, links, vector FROM items ORDER BY pos`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFormat, err)
	}
	defer rows.Close()
	// The file's own UNIQUE rule is not trusted: a file made by another
	// program may lack it.
	seen := make(map[string]struct{}, want)
	sum := newContent(snap.Generation, snap.Embedder, dim)
	for rows.Next() {
		var it record.Item
		var pos int
		var class, links string
		var vec []byte
		if err := rows.Scan(&pos, &it.ID, &it.Parent, &it.Kind, &it.Status, &class, &it.Title, &it.Text, &it.Source,
			&it.CreatedDay, &it.VerifiedDay, &it.UsedDay, &links, &vec); err != nil {
			return nil, err
		}
		if pos != len(snap.Items) || it.ID == "" || pos >= want {
			return nil, ErrFormat // also: more rows than the count the store declares
		}
		if _, dup := seen[it.ID]; dup {
			return nil, fmt.Errorf("%w: id %q is there twice", ErrFormat, it.ID)
		}
		seen[it.ID] = struct{}{}
		sum.row(&it, class, links, vec)
		// Same strict rule as the JSON Lines loader: only listed classes open an item.
		switch record.SourceClass(class) {
		case record.Open, record.Internal:
			it.Class = record.SourceClass(class)
		default:
			it.Class = record.Unknown
		}
		if err := json.Unmarshal([]byte(links), &it.Links); err != nil {
			return nil, fmt.Errorf("%w: links of %q", ErrFormat, it.ID)
		}
		if len(vec) != dim*4 {
			return nil, fmt.Errorf("%w: vector of %q", ErrFormat, it.ID)
		}
		for j := 0; j < dim; j++ {
			v := math.Float32frombits(binary.LittleEndian.Uint32(vec[j*4:]))
			if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
				return nil, fmt.Errorf("%w: vector of %q", ErrFormat, it.ID)
			}
			snap.Vectors = append(snap.Vectors, v)
		}
		snap.Items = append(snap.Items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(snap.Items) != want {
		return nil, ErrFormat
	}
	// A store written before the content hash existed has none and is
	// taken as it is; one that names a hash must match it.
	if rec, ok := meta["content_sha256"]; ok && rec != sum.sum() {
		return nil, fmt.Errorf("%w: content does not match its recorded hash", ErrFormat)
	}
	return snap, nil
}
