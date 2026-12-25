package vector

import (
	"math/rand"
	"testing"
)

func benchSet(n, dim int) (*Set, []float32) {
	rng := rand.New(rand.NewSource(1))
	data := make([]float32, n*dim)
	for i := range data {
		data[i] = rng.Float32()*2 - 1
	}
	q := make([]float32, dim)
	for i := range q {
		q[i] = rng.Float32()*2 - 1
	}
	return &Set{Dim: dim, data: data}, q
}

func BenchmarkSearch6k(b *testing.B) {
	s, q := benchSet(5743, 768)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Search(q, 200)
	}
}

func BenchmarkSearch335k(b *testing.B) {
	s, q := benchSet(335575, 768)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Search(q, 200)
	}
}
