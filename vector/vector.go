// Package vector is an exact (brute force) nearest-neighbour search over
// L2-normalised float32 vectors. It is the reference the faster index
// process must match. The scan takes a quick first look at every row and
// then scores the rows that could be in the answer the reference way, so
// its rows and scores are those of the plain scan, bit for bit.
package vector

import (
	"container/heap"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"sync"
)

// MaxDim bounds the vector size accepted; MaxBytes bounds a whole set
// (1 GiB, about 350,000 vectors of 768). Larger stores belong in the index
// process, not in this exact scan.
const (
	MaxDim   = 8192
	MaxBytes = 1 << 30
)

// Set is an immutable set of n vectors of one dimension, stored flat.
type Set struct {
	Dim  int
	data []float32

	normOnce sync.Once
	norms    []float64 // length of each row, for the quick look's error bound
}

// ErrShape means the input is not a whole number of vectors, or holds a
// value that is not finite.
var ErrShape = errors.New("vector data has the wrong shape or a non-finite value")

// Load reads little-endian float32 rows of the given dimension and checks
// that the count is exactly want.
func Load(r io.Reader, dim, want int) (*Set, error) {
	if dim < 1 || dim > MaxDim || want < 0 || int64(want) > MaxBytes/4/int64(dim) {
		return nil, ErrShape
	}
	size := int64(dim) * int64(want) * 4 // at most MaxBytes, so it fits an int everywhere
	b, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) != size {
		return nil, fmt.Errorf("%w: got %d bytes, want %d", ErrShape, len(b), size)
	}
	s := &Set{Dim: dim, data: make([]float32, dim*want)}
	for i := range s.data {
		v := math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return nil, ErrShape
		}
		s.data[i] = v
	}
	return s, nil
}

// FromSlice wraps n*dim values already in memory (for example from a
// store). The values must be finite.
func FromSlice(data []float32, dim int) (*Set, error) {
	if dim < 1 || dim > MaxDim || len(data)%dim != 0 || int64(len(data))*4 > MaxBytes {
		return nil, ErrShape
	}
	for _, v := range data {
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return nil, ErrShape
		}
	}
	return &Set{Dim: dim, data: data}, nil
}

// Values returns the flat values, for writing to a store. Do not change them.
func (s *Set) Values() []float32 {
	if s == nil {
		return nil
	}
	return s.data
}

// Len is the number of vectors.
func (s *Set) Len() int {
	if s == nil || s.Dim == 0 {
		return 0
	}
	return len(s.data) / s.Dim
}

// Hit is one result: the row and its dot product with the query.
type Hit struct {
	Doc   int
	Score float64
}

type minHeap []Hit

func (h minHeap) Len() int { return len(h) }
func (h minHeap) Less(i, j int) bool {
	if h[i].Score != h[j].Score {
		return h[i].Score < h[j].Score
	}
	return h[i].Doc > h[j].Doc
}
func (h minHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)   { *h = append(*h, x.(Hit)) }
func (h *minHeap) Pop() any     { o := *h; x := o[len(o)-1]; *h = o[:len(o)-1]; return x }

// dot is the reference score: a float64 sum in index order. Products of
// finite float32 values cannot overflow there, so it is always finite.
func (s *Set) dot(q []float32, d int) float64 {
	row := s.data[d*s.Dim : (d+1)*s.Dim]
	var dot float64
	for i, v := range q {
		dot += float64(v) * float64(row[i])
	}
	return dot
}

// Confirms reports whether hits, as returned by another index over the same
// vectors, name rows of this set with exactly this set's scores for q. It
// costs len(hits) dot products. It does not show that no better row was
// left out; it does show the other index holds these vectors and scores
// them the same way.
func (s *Set) Confirms(q []float32, hits []Hit) bool {
	if len(q) != s.Dim {
		return false
	}
	for _, h := range hits {
		if h.Doc < 0 || h.Doc >= s.Len() || h.Score != s.dot(q, h.Doc) {
			return false
		}
	}
	return true
}

// Search returns the k rows with the largest dot product, best first; ties
// break on the lower row. A query of the wrong size or with a non-finite
// value returns nothing.
func (s *Set) Search(q []float32, k int) []Hit { return s.search(q, k, nil) }

// SearchRows is Search over the given rows only, which must be in range
// and in ascending order. The scores are the same as Search gives for
// those rows; no other row is read.
func (s *Set) SearchRows(q []float32, k int, rows []int) []Hit {
	if len(rows) == 0 {
		return nil
	}
	return s.search(q, k, rows)
}

// quick is the dot product in float32, summed in eight strands instead of
// one float64 sum. It is a first look only: about as many times faster as
// there are strands, and off from dot by rounding alone, which slack bounds.
func quick(q, row []float32) float32 {
	var a0, a1, a2, a3, a4, a5, a6, a7 float32
	row = row[:len(q)]
	i := 0
	for ; i+8 <= len(q); i += 8 {
		x, y := q[i:i+8:i+8], row[i:i+8:i+8]
		a0 += x[0] * y[0]
		a1 += x[1] * y[1]
		a2 += x[2] * y[2]
		a3 += x[3] * y[3]
		a4 += x[4] * y[4]
		a5 += x[5] * y[5]
		a6 += x[6] * y[6]
		a7 += x[7] * y[7]
	}
	for ; i < len(q); i++ {
		a0 += q[i] * row[i]
	}
	return ((a0 + a1) + (a2 + a3)) + ((a4 + a5) + (a6 + a7))
}

// length is the Euclidean length, rounded up a little so it never falls
// short of the true value.
func length(v []float32) float64 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	return math.Sqrt(sum) * (1 + 1e-9)
}

func (s *Set) rowNorms() []float64 {
	s.normOnce.Do(func() {
		n := make([]float64, s.Len())
		for d := range n {
			n[d] = length(s.data[d*s.Dim : (d+1)*s.Dim])
		}
		s.norms = n
	})
	return s.norms
}

// quickLimit: while the two lengths multiply to less than this, no partial
// sum in quick can leave the float32 range, because every partial sum is
// at most the sum of the sizes of the products, which is at most the
// product of the lengths.
const quickLimit = 1e30

// slack bounds how far quick can be from dot for one row. A float32 dot
// product of dim terms, in any order and with or without fused
// multiply-add, is within dim*u/(1-dim*u) times the sum of the sizes of the
// products of the true value, u = 2^-24, plus dim tiny steps where a
// product is too small for float32; the sum of sizes is at most the
// product of the lengths. dot itself is closer to the true value by many
// orders. The factor 2 doubles the bound for safety. Beyond quickLimit
// nothing is promised and the row is always scored the reference way.
func slack(dim int, qLen, rowLen float64) float64 {
	if !(qLen*rowLen < quickLimit) {
		return math.Inf(1)
	}
	return 2*float64(dim)*0x1p-24*qLen*rowLen + float64(dim)*0x1p-148
}

// search scans every row when rows is nil, else only rows. It gives the
// answer of plain: the quick look only decides which rows plain scores.
func (s *Set) search(q []float32, k int, rows []int) []Hit {
	if s.Len() == 0 || len(q) != s.Dim || k < 1 {
		return nil
	}
	for _, v := range q {
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return nil
		}
	}
	n := s.Len()
	if rows != nil {
		n = len(rows)
		for _, d := range rows {
			if d < 0 || d >= s.Len() {
				return nil
			}
		}
	}
	if n <= k {
		return s.plain(q, k, rows) // every row is in the answer anyway
	}
	norms := s.rowNorms()
	qLen := length(q)
	// The quick score of every row, and the k-th best of the lowest values
	// the true scores can have. A row whose highest possible true score is
	// under that mark cannot be among the best k.
	approx := make([]float64, n)
	low := make(floats, 0, k)
	for i := 0; i < n; i++ {
		d := i
		if rows != nil {
			d = rows[i]
		}
		a := float64(quick(q, s.data[d*s.Dim:(d+1)*s.Dim]))
		approx[i] = a
		l := math.Inf(-1) // a row with no promise can only be kept, never set the mark
		if room := slack(s.Dim, qLen, norms[d]); !math.IsInf(room, 1) {
			l = a - room
		}
		if len(low) < k {
			heap.Push(&low, l)
		} else if l > low[0] {
			low[0] = l
			heap.Fix(&low, 0)
		}
	}
	mark := low[0]
	keep := make([]int, 0, 2*k)
	for i := 0; i < n; i++ {
		d := i
		if rows != nil {
			d = rows[i]
		}
		// Kept unless surely under the mark: a row with no promise, or with
		// a quick score that is not a number, is kept.
		if room := slack(s.Dim, qLen, norms[d]); math.IsInf(room, 1) || !(approx[i]+room < mark) {
			keep = append(keep, d)
		}
	}
	return s.plain(q, k, keep)
}

type floats []float64

func (h floats) Len() int           { return len(h) }
func (h floats) Less(i, j int) bool { return h[i] < h[j] }
func (h floats) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *floats) Push(x any)        { *h = append(*h, x.(float64)) }
func (h *floats) Pop() any          { o := *h; x := o[len(o)-1]; *h = o[:len(o)-1]; return x }

// plain is the reference scan: every row when rows is nil, else only rows
// (ascending), each scored by dot.
func (s *Set) plain(q []float32, k int, rows []int) []Hit {
	if s.Len() == 0 || len(q) != s.Dim || k < 1 {
		return nil
	}
	for _, v := range q {
		if v != v || v > math.MaxFloat32 || v < -math.MaxFloat32 {
			return nil
		}
	}
	n := s.Len()
	if rows != nil {
		n = len(rows)
	}
	h := make(minHeap, 0, min(k, n))
	for i := 0; i < n; i++ {
		d := i
		if rows != nil {
			d = rows[i]
			if d < 0 || d >= s.Len() {
				return nil
			}
		}
		hit := Hit{d, s.dot(q, d)}
		if len(h) < k {
			heap.Push(&h, hit)
		} else if hit.Score > h[0].Score {
			h[0] = hit
			heap.Fix(&h, 0)
		}
	}
	out := []Hit(h)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Doc < out[j].Doc
	})
	return out
}
