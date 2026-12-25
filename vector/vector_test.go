package vector

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand"
	"sort"
	"testing"
)

func enc(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return b
}

func TestLoadShape(t *testing.T) {
	good := enc([]float32{1, 0, 0, 1})
	if s, err := Load(bytes.NewReader(good), 2, 2); err != nil || s.Len() != 2 {
		t.Fatal(err)
	}
	for _, c := range []struct {
		b         []byte
		dim, want int
	}{{good, 2, 3}, {good, 2, 1}, {good[:7], 2, 2}, {good, 0, 2}, {enc([]float32{float32(math.NaN()), 0}), 2, 1}, {enc([]float32{float32(math.Inf(1)), 0}), 2, 1}} {
		if _, err := Load(bytes.NewReader(c.b), c.dim, c.want); err == nil {
			t.Errorf("bad input accepted: dim %d want %d len %d", c.dim, c.want, len(c.b))
		}
	}
}

// Search must equal a full sort for random data, for every k.
func TestSearchMatchesFullSort(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	const n, dim = 500, 16
	raw := make([]float32, n*dim)
	for i := range raw {
		raw[i] = float32(rng.Intn(5) - 2) // small integers force ties
	}
	s, err := Load(bytes.NewReader(enc(raw)), dim, n)
	if err != nil {
		t.Fatal(err)
	}
	for trial := 0; trial < 200; trial++ {
		q := make([]float32, dim)
		for i := range q {
			q[i] = float32(rng.Intn(5) - 2)
		}
		all := make([]Hit, n)
		for d := 0; d < n; d++ {
			var dot float32
			for i := range q {
				dot += q[i] * raw[d*dim+i]
			}
			all[d] = Hit{d, float64(dot)}
		}
		sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
		k := 1 + rng.Intn(n+10)
		got := s.Search(q, k)
		if want := min(k, n); len(got) != want {
			t.Fatalf("k %d: got %d", k, len(got))
		}
		for i := range got {
			if got[i] != all[i] {
				t.Fatalf("trial %d k %d pos %d: got %+v want %+v", trial, k, i, got[i], all[i])
			}
		}
	}
	if s.Search(make([]float32, dim-1), 5) != nil || s.Search(make([]float32, dim), 0) != nil {
		t.Fatal("bad query accepted")
	}
	bad := make([]float32, dim)
	bad[3] = float32(math.NaN())
	if s.Search(bad, 5) != nil {
		t.Fatal("NaN query accepted")
	}
	var none *Set
	if none.Len() != 0 || none.Search(bad, 1) != nil {
		t.Fatal("nil set misbehaves")
	}
}

// Huge finite values must not turn a score into Inf or NaN.
func TestSearchHugeValues(t *testing.T) {
	big := float32(math.MaxFloat32)
	s, err := Load(bytes.NewReader(enc([]float32{big, big, -big, big, 1, 1})), 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Search([]float32{big, big}, 3)
	if len(got) != 3 || got[0].Doc != 0 || got[1].Doc != 2 || got[2].Doc != 1 {
		t.Fatalf("order wrong: %+v", got)
	}
	for _, h := range got {
		if math.IsNaN(h.Score) || math.IsInf(h.Score, 0) {
			t.Fatalf("score not finite: %+v", h)
		}
	}
	if _, err := Load(bytes.NewReader(nil), MaxDim, MaxBytes/4/MaxDim+1); err == nil {
		t.Fatal("oversized set accepted")
	}
}

func TestFromSlice(t *testing.T) {
	s, err := FromSlice([]float32{1, 0, 0, 1}, 2)
	if err != nil || s.Len() != 2 || len(s.Values()) != 4 {
		t.Fatal(err)
	}
	if h := s.Search([]float32{0, 1}, 1); len(h) != 1 || h[0].Doc != 1 {
		t.Fatalf("%+v", h)
	}
	for _, c := range []struct {
		d   []float32
		dim int
	}{{[]float32{1, 2, 3}, 2}, {[]float32{1}, 0}, {[]float32{float32(math.NaN())}, 1}} {
		if _, err := FromSlice(c.d, c.dim); err == nil {
			t.Errorf("bad slice accepted: %v dim %d", c.d, c.dim)
		}
	}
}

// SearchRows gives the scores Search gives, for the listed rows only.
func TestSearchRows(t *testing.T) {
	raw := []float32{1, 0, 0, 1, 0.5, 0.5, -1, 0, 0.9, 0.1}
	s, err := FromSlice(raw, 2)
	if err != nil {
		t.Fatal(err)
	}
	q := []float32{1, 0}
	all := s.Search(q, 10)
	rows := []int{1, 2, 4}
	got := s.SearchRows(q, 10, rows)
	var want []Hit
	for _, h := range all {
		if h.Doc == 1 || h.Doc == 2 || h.Doc == 4 {
			want = append(want, h)
		}
	}
	if len(got) != 3 || len(want) != 3 {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if top := s.SearchRows(q, 1, rows); len(top) != 1 || top[0].Doc != 4 {
		t.Fatalf("top 1: %v", top)
	}
	if s.SearchRows(q, 5, nil) != nil || s.SearchRows(q, 5, []int{}) != nil {
		t.Fatal("no rows must return nothing")
	}
	if s.SearchRows(q, 5, []int{0, 9}) != nil || s.SearchRows(q, 5, []int{-1}) != nil {
		t.Fatal("a row out of range must return nothing")
	}
}
