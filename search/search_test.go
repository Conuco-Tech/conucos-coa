package search

import (
	"math"
	"math/rand"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestTokens(t *testing.T) {
	got := Tokens("Go's BM25, v2: a É-b x")
	want := []string{"go", "bm25", "v2", "é"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}

func TestSearchOrderAndBounds(t *testing.T) {
	titles := []string{"decay tiers", "keyword ranking", "unrelated", "keyword"}
	texts := []string{"hot warm cold", "bm25 ranks by keyword keyword", "nothing here", "one keyword among many other plain words in a longer text"}
	ix := Build(titles, texts)
	hits := ix.Search("keyword ranking")
	if len(hits) != 2 || hits[0].Doc != 1 || hits[1].Doc != 3 {
		t.Fatalf("order wrong: %+v", hits)
	}
	for _, h := range hits {
		if !(h.Score > 0) || math.IsInf(h.Score, 0) || math.IsNaN(h.Score) {
			t.Fatalf("score not finite positive: %+v", h)
		}
	}
	if ix.Search("zzz") != nil && len(ix.Search("zzz")) != 0 {
		t.Fatal("unknown word matched")
	}
	if len(ix.Search("")) != 0 || len(ix.Search("a ! ?")) != 0 {
		t.Fatal("empty query matched")
	}
	// A repeated query word counts once.
	a, b := ix.Search("keyword"), ix.Search("keyword keyword keyword")
	if len(a) != len(b) || a[0] != b[0] {
		t.Fatal("repeated word changed the result")
	}
	var none *Index
	if none.Search("x") != nil || Build(nil, nil).Search("x") != nil {
		t.Fatal("empty index misbehaves")
	}
	// Deterministic: equal documents tie-break on position.
	same := Build([]string{"t", "t"}, []string{"alpha beta", "alpha beta"})
	if h := same.Search("alpha"); len(h) != 2 || h[0].Doc != 0 || h[0].Score != h[1].Score {
		t.Fatalf("tie-break wrong: %+v", h)
	}
}

// naive is BM25 written the plain way, with maps. Search must return the
// same documents, in the same order, with the same bits in every score.
func naive(titles, texts []string, query string, stem bool) []Hit {
	words := func(s string) []string {
		out := Tokens(s)
		for i := range out {
			if stem {
				out[i] = Stem(out[i])
			}
		}
		return out
	}
	tf := make([]map[string]float64, len(texts))
	df := map[string]float64{}
	length := make([]float64, len(texts))
	total := 0.0
	for d := range texts {
		tf[d] = map[string]float64{}
		for _, t := range words(titles[d]) {
			tf[d][t] += titleWeight
		}
		for _, t := range words(texts[d]) {
			tf[d][t]++
		}
		for t, c := range tf[d] {
			df[t]++
			length[d] += c
		}
		total += length[d]
	}
	avg, n := total/float64(len(texts)), float64(len(texts))
	score := map[int]float64{}
	seen := map[string]bool{}
	for _, t := range words(query) {
		if seen[t] || df[t] == 0 {
			continue
		}
		seen[t] = true
		idf := math.Log(1 + (n-df[t]+0.5)/(df[t]+0.5))
		for d := range texts {
			if c := tf[d][t]; c > 0 {
				norm := c + k1*(1-b+b*length[d]/avg)
				score[d] += idf * c * (k1 + 1) / norm
			}
		}
	}
	hits := []Hit{}
	for d, s := range score {
		hits = append(hits, Hit{d, s})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Doc < hits[j].Doc
	})
	return hits
}

func TestSearchEqualsThePlainWay(t *testing.T) {
	r := rand.New(rand.NewSource(42))
	z := rand.NewZipf(r, 1.2, 2, 400)
	text := func(n int) string {
		var s strings.Builder
		for range n {
			s.WriteString([]string{"Route", "routing", "routed", "É"}[r.Intn(4)])
			if r.Intn(3) > 0 {
				s.WriteString(strconv.FormatUint(z.Uint64(), 10))
			}
			s.WriteString([]string{" ", ", ", "-"}[r.Intn(3)])
		}
		return s.String()
	}
	found := 0
	for round := range 30 {
		n := 1 + r.Intn(200)
		titles, texts := make([]string, n), make([]string, n)
		for d := range texts {
			titles[d], texts[d] = text(r.Intn(4)), text(r.Intn(60))
			if d > 0 && r.Intn(6) == 0 { // equal documents make ties
				titles[d], texts[d] = titles[d-1], texts[d-1]
			}
		}
		stem := round%2 == 1
		ix := BuildWith(titles, texts, Options{Stem: stem})
		for range 40 {
			q := text(r.Intn(6))
			got, want := ix.Search(q), naive(titles, texts, q, stem)
			if len(got) != len(want) || (len(got) > 0 && !reflect.DeepEqual(got, want)) {
				t.Fatalf("round %d %q:\n%v\n%v", round, q, got, want)
			}
			found += len(got)
		}
	}
	if found == 0 {
		t.Fatal("the test found nothing to compare")
	}
}

// TestSparseEqualsDense holds the two ways of summing to the same hits, to
// the last bit, for words of every frequency, and every score above zero.
func TestSparseEqualsDense(t *testing.T) {
	r := rand.New(rand.NewSource(43))
	z := rand.NewZipf(r, 1.1, 2, 3000)
	texts := make([]string, 2000)
	for d := range texts {
		var s strings.Builder
		for range 1 + r.Intn(40) {
			s.WriteString("w" + strconv.FormatUint(z.Uint64(), 10) + " ")
		}
		texts[d] = s.String()
	}
	ix := Build(make([]string, len(texts)), texts)
	rare, common := 0, 0
	for range 400 {
		var lists [][]posting
		total := 0
		for range 1 + r.Intn(5) {
			if ps := ix.of("w" + strconv.Itoa(r.Intn(3000))); len(ps) != 0 {
				lists = append(lists, ps)
				total += len(ps)
			}
		}
		if total < len(texts)/sparseShare {
			rare++
		} else {
			common++
		}
		got, want := ix.sumSparse(lists, total), ix.sumDense(lists)
		same := func(a, b Hit) bool {
			return a.Doc == b.Doc && a.Score > 0 && math.Float64bits(a.Score) == math.Float64bits(b.Score)
		}
		if !slices.EqualFunc(got, want, same) {
			t.Fatalf("sparse and dense differ:\n%v\n%v", got, want)
		}
	}
	if rare == 0 || common == 0 {
		t.Fatalf("one kind was not tried: %d rare, %d common", rare, common)
	}
}
