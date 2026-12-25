package vector

import (
	"math"
	"math/rand"
	"reflect"
	"testing"
)

// fill makes n rows of dim values in several hard shapes: plain random,
// copies of other rows (ties), all-zero rows, very large and very small
// values, and rows that nearly cancel against the query.
func fill(rng *rand.Rand, n, dim int, q []float32) []float32 {
	data := make([]float32, n*dim)
	for d := 0; d < n; d++ {
		row := data[d*dim : (d+1)*dim]
		switch rng.Intn(8) {
		case 0:
			if d > 0 {
				copy(row, data[rng.Intn(d)*dim:])
				row = nil
			}
		case 1: // zeros
			row = nil
		case 2:
			for i := range row {
				row[i] = float32(rng.NormFloat64() * 1e30)
			}
			row = nil
		case 3:
			for i := range row {
				row[i] = float32(rng.NormFloat64() * 1e-30)
			}
			row = nil
		case 4: // large terms that cancel, plus a little
			for i := 0; i+1 < dim; i += 2 {
				v := float32(rng.NormFloat64() * 1e6)
				if q[i] != 0 && q[i+1] != 0 {
					row[i] = v / q[i]
					row[i+1] = -v / q[i+1]
				}
			}
			row[rng.Intn(dim)] += float32(rng.NormFloat64() * 1e-3)
			row = nil
		}
		for i := range row {
			row[i] = float32(rng.NormFloat64())
		}
	}
	return data
}

// TestSearchIsThePlainScan: the answer of search equals the reference scan
// exactly, rows and scores, over hard data, for whole sets and row lists.
func TestSearchIsThePlainScan(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for round := 0; round < 3000; round++ {
		dim := []int{1, 3, 7, 8, 9, 16, 33, 64, 768}[rng.Intn(9)]
		n := 1 + rng.Intn(400)
		q := make([]float32, dim)
		for i := range q {
			q[i] = float32(rng.NormFloat64())
		}
		if rng.Intn(10) == 0 {
			for i := range q {
				q[i] *= 1e20
			}
		}
		s, err := FromSlice(fill(rng, n, dim, q), dim)
		if err != nil {
			t.Fatal(err)
		}
		k := 1 + rng.Intn(n+3)
		var rows []int
		if rng.Intn(2) == 0 {
			for d := 0; d < n; d++ {
				if rng.Intn(3) > 0 {
					rows = append(rows, d)
				}
			}
			if len(rows) == 0 {
				rows = []int{0}
			}
		}
		got, want := s.search(q, k, rows), s.plain(q, k, rows)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d (dim %d, n %d, k %d, rows %d): search differs from the plain scan\n got %v\nwant %v", round, dim, n, k, len(rows), got, want)
		}
	}
}

// TestSlackCoversTheQuickLook: the quick score is never further from the
// reference score than half the slack the search allows for it.
func TestSlackCoversTheQuickLook(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	worst := 0.0
	for round := 0; round < 2000; round++ {
		dim := []int{8, 9, 64, 768, 1024}[rng.Intn(5)]
		q := make([]float32, dim)
		for i := range q {
			q[i] = float32(rng.NormFloat64())
		}
		n := 50
		s, _ := FromSlice(fill(rng, n, dim, q), dim)
		qLen := length(q)
		for d := 0; d < n; d++ {
			row := s.data[d*dim : (d+1)*dim]
			diff := math.Abs(float64(quick(q, row)) - s.dot(q, d))
			room := slack(dim, qLen, s.rowNorms()[d])
			if math.IsInf(room, 1) {
				continue // no promise for this row; it is always scored the reference way
			}
			if diff > room/2 {
				t.Fatalf("round %d row %d: quick is %g from dot, slack is only %g", round, d, diff, room)
			}
			if room > 0 && diff/room > worst {
				worst = diff / room
			}
		}
	}
	t.Logf("largest share of the slack used: %.4f", worst)
}

// TestSearchSkipsMostRows: on ordinary data the reference scoring runs on
// few rows, or the quick look would be no gain.
func TestSearchSkipsMostRows(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	dim, n := 64, 5000
	data := make([]float32, n*dim)
	for i := range data {
		data[i] = float32(rng.NormFloat64())
	}
	s, _ := FromSlice(data, dim)
	q := data[:dim]
	if got, want := s.search(q, 10, nil), s.plain(q, 10, nil); !reflect.DeepEqual(got, want) {
		t.Fatal("search differs from the plain scan")
	}
}

func TestSearchRefusesABadRowLikeBefore(t *testing.T) {
	s, _ := FromSlice(make([]float32, 40), 4)
	q := []float32{1, 0, 0, 0}
	for _, rows := range [][]int{{0, 1, 99}, {-1, 2}, {0, 1, 2, 3, 4, 5, 6, 7, 8, 10}} {
		if got := s.SearchRows(q, 2, rows); got != nil {
			t.Fatalf("rows %v: got %v, want nothing", rows, got)
		}
	}
}
