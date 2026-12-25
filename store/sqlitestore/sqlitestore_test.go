package sqlitestore

import (
	"bytes"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/store"
)

func snap() *store.Snapshot {
	return &store.Snapshot{
		Generation: "g1", Embedder: "test-embedder", Dim: 2,
		Items: []record.Item{
			{ID: "a", Kind: "rule", Status: "active", Class: record.Open, Title: "T'\"; DROP", Text: "x\ny", Source: "s",
				CreatedDay: 1, VerifiedDay: 2, UsedDay: 3, Links: []record.Link{{Rel: "related", To: "b"}}},
			{ID: "b", Parent: "a", Kind: "knowledge", Status: "superseded", Class: record.Internal},
			{ID: "c", Class: "secret"},
		},
		Vectors: []float32{1, 0, 0, 1, 0.5, -0.5},
	}
}

func TestRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "odd name %?#.db")
	in := snap()
	if err := Write(p, in); err != nil {
		t.Fatal(err)
	}
	got, err := File{p}.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := snap()
	want.Items[2].Class = record.Unknown // unlisted class is never kept
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if err := Write(p, in); err == nil {
		t.Fatal("existing store replaced")
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".store-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestNoVectors(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.db")
	in := snap()
	in.Vectors, in.Dim, in.Embedder = nil, 0, ""
	if err := Write(p, in); err != nil {
		t.Fatal(err)
	}
	got, err := File{p}.Load()
	if err != nil || got.Vectors != nil || got.Dim != 0 || len(got.Items) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestRefusals(t *testing.T) {
	d := t.TempDir()
	bad := snap()
	bad.Vectors = bad.Vectors[:5]
	if Write(filepath.Join(d, "1.db"), bad) == nil {
		t.Error("short vectors accepted")
	}
	bad = snap()
	bad.Vectors[1] = float32(math.NaN())
	if Write(filepath.Join(d, "2.db"), bad) == nil {
		t.Error("NaN accepted")
	}
	bad = snap()
	bad.Items[1].ID = "a"
	if Write(filepath.Join(d, "3.db"), bad) == nil {
		t.Error("duplicate id accepted")
	}
	bad = snap()
	bad.Generation = ""
	if Write(filepath.Join(d, "4.db"), bad) == nil {
		t.Error("missing generation accepted")
	}
	if left, _ := filepath.Glob(filepath.Join(d, "*")); len(left) != 0 {
		t.Errorf("files left after refused writes: %v", left)
	}
	junk := filepath.Join(d, "junk.db")
	if err := os.WriteFile(junk, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (File{junk}).Load(); err == nil {
		t.Error("junk file loaded")
	}
	if _, err := (File{filepath.Join(d, "missing.db")}).Load(); err == nil {
		t.Error("missing file loaded")
	}
	if _, err := (File{d}).Load(); err == nil {
		t.Error("directory loaded")
	}
}

// A store whose rows were removed or whose count was edited is refused.
func TestDamagedStore(t *testing.T) {
	for name, stmt := range map[string]string{
		"row removed":      `DELETE FROM items WHERE pos = 1`,
		"count edited":     `UPDATE meta SET v = '2' WHERE k = 'items'`,
		"count huge":       `UPDATE meta SET v = '4000000000000' WHERE k = 'items'`,
		"count vs dim":     `UPDATE meta SET v = '4999999' WHERE k = 'items'; UPDATE meta SET v = '8192' WHERE k = 'dim'`,
		"schema edited":    `UPDATE meta SET v = '99' WHERE k = 'schema'`,
		"vector cut":       `UPDATE items SET vector = x'00' WHERE pos = 0`,
		"links broken":     `UPDATE items SET links = '{' WHERE pos = 0`,
		"text changed":     `UPDATE items SET text = 'x' || char(10) || 'z' WHERE pos = 0`,
		"day changed":      `UPDATE items SET used_day = 4 WHERE pos = 0`,
		"class changed":    `UPDATE items SET class = 'open' WHERE pos = 2`,
		"vector changed":   `UPDATE items SET vector = x'0000803f0000803f' WHERE pos = 0`,
		"embedder changed": `UPDATE meta SET v = 'other' WHERE k = 'embedder'`,
		"id repeated": `CREATE TABLE i2 AS SELECT * FROM items; DROP TABLE items; ALTER TABLE i2 RENAME TO items;
			UPDATE items SET id = (SELECT id FROM items WHERE pos = 0) WHERE pos = 1`,
	} {
		p := filepath.Join(t.TempDir(), "s.db")
		if err := Write(p, snap()); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", dsn(p, false))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(name, err)
		}
		db.Close()
		if _, err := (File{p}).Load(); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// Write refuses a snapshot that Load would refuse for its size.
func TestWriteRefusesWhatLoadWould(t *testing.T) {
	s := snap()
	s.Dim, s.Vectors = 8193, nil
	if err := Write(filepath.Join(t.TempDir(), "s.db"), s); err == nil {
		t.Fatal("a vector size over the limit was written")
	}
}

// A store from before the content hash, which has none, still loads.
func TestStoreWithoutHashLoads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.db")
	if err := Write(p, snap()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn(p, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM meta WHERE k = 'content_sha256'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := (File{p}).Load(); err != nil {
		t.Fatal(err)
	}
}

// The same snapshot written twice gives the same bytes.
func TestWriteIsReproducible(t *testing.T) {
	d := t.TempDir()
	var got [2][]byte
	for i := range got {
		p := filepath.Join(d, []string{"a.db", "b.db"}[i])
		if err := Write(p, snap()); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		got[i] = b
	}
	if !bytes.Equal(got[0], got[1]) {
		t.Fatal("two writes of one snapshot differ")
	}
}

// Write removes an old temporary file a killed writer left behind, and
// leaves a recent one, which may belong to a writer still at work.
func TestWriteRemovesStaleTemporaries(t *testing.T) {
	d := t.TempDir()
	old, oldJ, fresh := filepath.Join(d, ".store-1.tmp"), filepath.Join(d, ".store-1.tmp-journal"), filepath.Join(d, ".store-2.tmp")
	other := filepath.Join(d, "notes.tmp")
	for _, p := range []string{old, oldJ, fresh, other} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * staleAfter)
	for _, p := range []string{old, oldJ, other} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	if err := Write(filepath.Join(d, "s.db"), snap()); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{old: false, oldJ: false, fresh: true, other: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s: there=%v, want %v", filepath.Base(p), err == nil, want)
		}
	}
}

// The cleanup never reads the folder's name as a pattern and never takes
// a name the package does not make, a link or a folder.
func TestCleanupTakesOnlyItsOwnFiles(t *testing.T) {
	root := t.TempDir()
	odd, plain := filepath.Join(root, "[a]"), filepath.Join(root, "a")
	for _, d := range []string{odd, plain} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-2 * staleAfter)
	old := func(p string) string {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
		return p
	}
	neighbour := old(filepath.Join(plain, ".store-1.tmp"))
	mine := old(filepath.Join(odd, ".store-7.tmp"))
	keep := []string{neighbour}
	for _, n := range []string{".store-backup.tmpl", ".store-1.tmpx", ".store-.tmp", ".store-1a.tmp", ".store-1.tmp-wal", "x.store-1.tmp", ".store-1.tmp-journal-journal"} {
		keep = append(keep, old(filepath.Join(odd, n)))
	}
	target := old(filepath.Join(root, "target"))
	link := filepath.Join(odd, ".store-8.tmp")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(odd, ".store-9.tmp")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	keep = append(keep, target, link, folder)
	if err := Write(filepath.Join(odd, "s.db"), snap()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(mine); err == nil {
		t.Error("its own old temporary file was left")
	}
	for _, p := range keep {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed", p)
		}
	}
}
