// Package store is the small interface between the memory layer and
// wherever a generation of the record is kept. The engine only ever reads
// a Snapshot; adapters (single file, Postgres) live in sub-packages so the
// core packages stay free of dependencies.
package store

import "github.com/Conuco-Tech/conucos-coa/record"

// Snapshot is one generation of the record, complete and consistent.
type Snapshot struct {
	Generation string
	Embedder   string        // model that made Vectors; "" when there are none
	Dim        int           // vector size; 0 when there are none
	Items      []record.Item // in stored order
	Vectors    []float32     // len(Items)*Dim values, row i belongs to Items[i]; nil when there are none
}

// Reader loads the snapshot a store holds.
type Reader interface {
	Load() (*Snapshot, error)
}
