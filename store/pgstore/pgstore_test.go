package pgstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/store"
)

// The database tests need a throwaway PostgreSQL and two roles:
//
//	MEMORY_PG_TEST_OWNER  connection string of a role that owns schema memory_test
//	MEMORY_PG_TEST_READER connection string of a role with USAGE on the schema
//	                      and SELECT on its tables, nothing else
//
// Without both they are skipped; the tests that need no database always run.
func dbs(t *testing.T) (owner, reader DB) {
	t.Helper()
	o, r := os.Getenv("MEMORY_PG_TEST_OWNER"), os.Getenv("MEMORY_PG_TEST_READER")
	if o == "" || r == "" {
		t.Skip("MEMORY_PG_TEST_OWNER and MEMORY_PG_TEST_READER are not set")
	}
	return DB{ConnString: o, Schema: "memory_test"}, DB{ConnString: r, Schema: "memory_test"}
}

func sample(gen string, n, dim int) *store.Snapshot {
	s := &store.Snapshot{Generation: gen, Dim: dim}
	if dim > 0 {
		s.Embedder = "test-embedder"
	}
	for i := 0; i < n; i++ {
		it := record.Item{ID: fmt.Sprintf("%s-item-%d", gen, i), Kind: "knowledge", Status: "active", Class: record.Open,
			Title: "Title 'quoted' \u00e9 " + gen, Text: "Body\nline two; DROP TABLE x; --", Source: "card:1",
			CreatedDay: 20000 + int64(i), VerifiedDay: 20001, UsedDay: 20002}
		switch i % 3 {
		case 1:
			it.Class, it.Kind = record.Internal, "rule"
			it.Links = []record.Link{{To: gen + "-item-0", Rel: "related"}}
		case 2:
			it.Class, it.Parent = record.Unknown, gen+"-item-0"
		}
		s.Items = append(s.Items, it)
		for j := 0; j < dim; j++ {
			s.Vectors = append(s.Vectors, float32(i)+float32(j)/8)
		}
	}
	return s
}

func TestRoundTripAndReplace(t *testing.T) {
	owner, reader := dbs(t)
	ctx := context.Background()
	for _, want := range []*store.Snapshot{sample("g1", 7, 4), sample("g2", 3, 0), sample("g3", 0, 0)} {
		if err := owner.Publish(ctx, want); err != nil {
			t.Fatal(err)
		}
		got, err := reader.Load()
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Items) == 0 {
			got.Items = nil
		}
		for i := range got.Items { // "no links" comes back as an empty list
			if len(got.Items[i].Links) == 0 {
				got.Items[i].Links = nil
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round trip of %s differs:\n got %+v\nwant %+v", want.Generation, got, want)
		}
	}
}

func TestReaderCannotWrite(t *testing.T) {
	owner, reader := dbs(t)
	ctx := context.Background()
	if err := owner.Publish(ctx, sample("keep", 2, 2)); err != nil {
		t.Fatal(err)
	}
	if err := reader.Publish(ctx, sample("intruder", 1, 2)); err == nil {
		t.Fatal("the read role published a generation")
	}
	// Even the owner's credentials cannot write on the connection Load uses.
	conn, err := owner.connect(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `DELETE FROM memory_test.items`); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("write on the load connection: %v", err)
	}
	got, err := reader.Load()
	if err != nil || got.Generation != "keep" || len(got.Items) != 2 {
		t.Fatalf("store changed: %+v %v", got, err)
	}
}

func TestDamagedStoreRefused(t *testing.T) {
	owner, reader := dbs(t)
	ctx := context.Background()
	cases := map[string]string{
		"count low":      `UPDATE memory_test.meta SET v = '2' WHERE k = 'items'`,
		"count high":     `UPDATE memory_test.meta SET v = '9' WHERE k = 'items'`,
		"count huge":     `UPDATE memory_test.meta SET v = '4000000000000' WHERE k = 'items'`,
		"count vs dim":   `UPDATE memory_test.meta SET v = '4999999' WHERE k = 'items'; UPDATE memory_test.meta SET v = '8192' WHERE k = 'dim'`,
		"schema version": `UPDATE memory_test.meta SET v = '2' WHERE k = 'schema'`,
		"no generation":  `DELETE FROM memory_test.meta WHERE k = 'generation'`,
		"dim changed":    `UPDATE memory_test.meta SET v = '3' WHERE k = 'dim'`,
		"gap in order":   `UPDATE memory_test.items SET pos = 50 WHERE pos = 1`,
		"short vector":   `UPDATE memory_test.items SET vector = '\x00' WHERE pos = 0`,
		"NaN in vector":  `UPDATE memory_test.items SET vector = '\x0000c07f0000c07f' WHERE pos = 0`,
		"bad links":      `UPDATE memory_test.items SET links = '{' WHERE pos = 0`,
		"empty id":       `UPDATE memory_test.items SET id = '' WHERE pos = 0`,
	}
	for name, damage := range cases {
		if err := owner.Publish(ctx, sample("d", 3, 2)); err != nil {
			t.Fatal(err)
		}
		conn, err := owner.connect(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range strings.Split(damage, ";") {
			if _, err := conn.Exec(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		conn.Close(ctx)
		if got, err := reader.Load(); !errors.Is(err, ErrFormat) || got != nil {
			t.Errorf("%s: loaded %v, %v", name, got, err)
		}
	}
	// An unlisted class never opens an item.
	if err := owner.Publish(ctx, sample("d", 3, 2)); err != nil {
		t.Fatal(err)
	}
	conn, err := owner.connect(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `UPDATE memory_test.items SET class = 'public' WHERE pos = 0`); err != nil {
		t.Fatal(err)
	}
	if got, err := reader.Load(); err != nil || got.Items[0].Class != record.Unknown {
		t.Fatalf("unlisted class: %v %v", got, err)
	}
}

// Loads that race with publishes see one whole generation each time.
func TestLoadSeesWholeGenerations(t *testing.T) {
	owner, reader := dbs(t)
	ctx := context.Background()
	if err := owner.Publish(ctx, sample("a", 40, 3)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			gen, n := "a", 40
			if i%2 == 0 {
				gen, n = "b", 25
			}
			if err := owner.Publish(ctx, sample(gen, n, 3)); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for i := 0; i < 40; i++ {
		got, err := reader.Load()
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int{"a": 40, "b": 25}[got.Generation]
		if len(got.Items) != want || !strings.HasPrefix(got.Items[0].ID, got.Generation+"-") || !strings.HasPrefix(got.Items[want-1].ID, got.Generation+"-") {
			t.Fatalf("mixed generation: %s with %d items", got.Generation, len(got.Items))
		}
	}
	wg.Wait()
}

func TestNoDatabaseNeeded(t *testing.T) {
	for _, bad := range []string{"Memory", "a-b", "a.b", `a"; DROP SCHEMA x; --`, "1a", strings.Repeat("a", 64)} {
		if _, err := (DB{Schema: bad}).schema(); !errors.Is(err, ErrSchemaName) {
			t.Errorf("schema %q accepted", bad)
		}
		if _, err := (DB{Schema: bad}).Load(); !errors.Is(err, ErrSchemaName) {
			t.Errorf("Load with schema %q: %v", bad, err)
		}
	}
	if s, _ := (DB{}).schema(); s != `"memory"` {
		t.Fatalf("default schema %s", s)
	}
	// Connection errors never repeat the connection string.
	secret := "s3cr3t-value"
	for _, cs := range []string{
		"postgres://someone:" + secret + "@127.0.0.1:1/nodb?connect_timeout=1",
		"postgres://someone:" + secret + "@127.0.0.1:port/nodb",
	} {
		_, err := (DB{ConnString: cs}).Load()
		if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "someone") {
			t.Fatalf("connection error leaks or is missing: %v", err)
		}
	}
	ctx := context.Background()
	for name, snap := range map[string]*store.Snapshot{
		"nil":            nil,
		"no generation":  {Items: []record.Item{{ID: "a"}}},
		"vector count":   {Generation: "g", Dim: 2, Items: []record.Item{{ID: "a"}}, Vectors: []float32{1}},
		"repeated id":    {Generation: "g", Items: []record.Item{{ID: "a"}, {ID: "a"}}},
		"empty id":       {Generation: "g", Items: []record.Item{{}}},
		"dim over limit": {Generation: "g", Dim: MaxDim + 1},
	} {
		if err := (DB{ConnString: "postgres://x@127.0.0.1:1/x?connect_timeout=1"}).Publish(ctx, snap); err == nil || strings.Contains(err.Error(), "connect") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
