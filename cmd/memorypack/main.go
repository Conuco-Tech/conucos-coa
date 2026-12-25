// Command memorypack writes one generation of the record (a JSON Lines
// export and, optionally, its vectors) into a single store file that
// memoryd can serve with -store.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"time"

	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/store"
	"github.com/Conuco-Tech/conucos-coa/store/pgstore"
	"github.com/Conuco-Tech/conucos-coa/store/sqlitestore"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

func main() {
	items := flag.String("items", "", "JSON Lines export of the record")
	vpath := flag.String("vectors", "", "little-endian float32 vectors, one row per item in export order (optional)")
	dim := flag.Int("dim", 768, "vector size")
	embedder := flag.String("embedder", "", "name of the model that made the vectors (required with -vectors)")
	gen := flag.String("generation", "", "record generation id")
	out := flag.String("out", "", "store file to create; an existing file is never replaced")
	pgschema := flag.String("pg-schema", "", "publish into this PostgreSQL schema instead of a file, replacing the stored generation in one transaction; connection settings come from the PG* environment variables and ~/.pgpass")
	flag.Parse()
	if *items == "" || *gen == "" || (*out == "") == (*pgschema == "") || (*vpath != "" && *embedder == "") {
		log.Fatal("usage: memorypack -items items.jsonl -generation ID (-out store.db | -pg-schema NAME) [-vectors v.f32 -dim N -embedder NAME]")
	}
	f, err := os.Open(*items)
	if err != nil {
		log.Fatal(err)
	}
	its, err := record.Load(f)
	f.Close()
	if err != nil {
		log.Fatal(err)
	}
	snap := &store.Snapshot{Generation: *gen, Items: its}
	if *vpath != "" {
		vf, err := os.Open(*vpath)
		if err != nil {
			log.Fatal(err)
		}
		vs, err := vector.Load(vf, *dim, len(its))
		vf.Close()
		if err != nil {
			log.Fatal(err)
		}
		snap.Vectors, snap.Dim, snap.Embedder = vs.Values(), *dim, *embedder
	}
	if *pgschema != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := (pgstore.DB{Schema: *pgschema}).Publish(ctx, snap); err != nil {
			log.Fatal(err)
		}
		log.Printf("memorypack: %d items, vectors %v, generation %s, published to schema %s", len(its), snap.Vectors != nil, *gen, *pgschema)
		return
	}
	if err := sqlitestore.Write(*out, snap); err != nil {
		log.Fatal(err)
	}
	log.Printf("memorypack: %d items, vectors %v, generation %s, wrote %s", len(its), snap.Vectors != nil, *gen, *out)
}
