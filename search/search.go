// Package search is a small BM25 keyword index over item titles and text.
// Standard library only. Meaning (vector) search joins later behind the
// same Hit type.
package search

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Hit is one search result: the position of the document and its score.
type Hit struct {
	Doc   int
	Score float64
}

// Index is an immutable BM25 index. Build it once per record generation.
type Index struct {
	terms  map[string]int // word to its number
	start  []int          // word number to its first posting; one longer than terms
	posts  []posting      // all postings, word by word, documents ascending
	docLen []float64
	avgLen float64
	stem   bool
}

// Options change how an index reads words. The zero value is the plain
// index: exact lower-case tokens.
type Options struct {
	// Stem reduces English words to their Porter stem, in documents and
	// in queries, so "routes" finds "routing".
	Stem bool
}

// posting is one word in one document. Eight bytes, because there is one
// for every different word of every document; a count is a small whole
// number, which float32 holds exactly.
type posting struct {
	doc int32
	tf  float32
}

const (
	k1          = 1.2
	b           = 0.75
	titleWeight = 2.0
)

// Tokens lower-cases s and splits it on anything that is not a letter or a
// digit. One-character tokens are dropped.
func Tokens(s string) []string {
	f := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := f[:0]
	for _, t := range f {
		if len(t) > 1 {
			out = append(out, t)
		}
	}
	return out
}

// words returns the index terms of s under the index's options.
func (ix *Index) words(s string) []string {
	out := Tokens(s)
	if ix.stem {
		for i, t := range out {
			out[i] = Stem(t)
		}
	}
	return out
}

// Stemmed reports whether the index reduces words to their stem.
func (ix *Index) Stemmed() bool { return ix != nil && ix.stem }

// Build indexes documents given as (title, text) pairs with plain tokens.
func Build(titles, texts []string) *Index { return BuildWith(titles, texts, Options{}) }

// BuildWith indexes documents given as (title, text) pairs.
func BuildWith(titles, texts []string, opt Options) *Index {
	ix := &Index{terms: map[string]int{}, docLen: make([]float64, len(texts)), stem: opt.Stem}
	var lists [][]posting // per word
	var count []float32   // per word, for the document at hand
	var used []int        // the words of the document at hand
	add := func(words []string, weight float32) {
		for _, t := range words {
			id, ok := ix.terms[t]
			if !ok {
				id = len(lists)
				// A word is a part of its whole text; a copy lets go of it.
				ix.terms[strings.Clone(t)] = id
				lists = append(lists, nil)
				count = append(count, 0)
			}
			if count[id] == 0 {
				used = append(used, id)
			}
			count[id] += weight
		}
	}
	var total float64
	postings := 0
	for d := range texts {
		used = used[:0]
		if d < len(titles) {
			add(ix.words(titles[d]), titleWeight)
		}
		add(ix.words(texts[d]), 1)
		var n float64
		for _, id := range used {
			lists[id] = append(lists[id], posting{int32(d), count[id]})
			n += float64(count[id])
			count[id] = 0
		}
		postings += len(used)
		ix.docLen[d] = n
		total += n
	}
	if len(texts) > 0 {
		ix.avgLen = total / float64(len(texts))
	}
	ix.start = make([]int, 1, len(lists)+1)
	ix.posts = make([]posting, 0, postings)
	for i, l := range lists {
		ix.posts = append(ix.posts, l...)
		ix.start = append(ix.start, len(ix.posts))
		lists[i] = nil
	}
	return ix
}

// of returns the postings of word t.
func (ix *Index) of(t string) []posting {
	id, ok := ix.terms[t]
	if !ok {
		return nil
	}
	return ix.posts[ix.start[id]:ix.start[id+1]]
}

// Search returns every document that shares a token with the query, best
// first. Ties break on document position so results are deterministic.
func (ix *Index) Search(query string) []Hit {
	if ix == nil || ix.avgLen == 0 {
		return nil
	}
	// The query's words that are in the index, each once, in query order.
	var lists [][]posting
	total := 0
	seen := map[string]bool{}
	for _, t := range ix.words(query) {
		if seen[t] {
			continue
		}
		seen[t] = true
		if ps := ix.of(t); len(ps) != 0 {
			lists = append(lists, ps)
			total += len(ps)
		}
	}
	var hits []Hit
	if total < len(ix.docLen)/sparseShare {
		hits = ix.sumSparse(lists, total)
	} else {
		hits = ix.sumDense(lists)
	}
	slices.SortFunc(hits, func(a, b Hit) int {
		if a.Score != b.Score {
			return cmp.Compare(b.Score, a.Score)
		}
		return a.Doc - b.Doc
	})
	return hits
}

// sparseShare says when a query's words are rare: when they are found
// fewer times than one for every sparseShare documents. It decides only
// which way the scores are summed, never what they are. At 32 the sort of
// sumSparse can cost more than the scan it saves, at 128 it did not.
const sparseShare = 128

// idf is the weight of a word found in df documents.
func (ix *Index) idf(df int) float64 {
	return math.Log(1 + (float64(len(ix.docLen))-float64(df)+0.5)/(float64(df)+0.5))
}

// part is what one posting adds to its document's score. It is above zero:
// a posting counts its word at least once, and idf is the logarithm of a
// number above one.
func (ix *Index) part(idf float64, p posting) float64 {
	tf := float64(p.tf)
	norm := tf + k1*(1-b+b*ix.docLen[p.doc]/ix.avgLen)
	return idf * tf * (k1 + 1) / norm
}

// sumDense keeps one place per document. A word found adds more than zero,
// so a zero means the document shares no word with the query.
func (ix *Index) sumDense(lists [][]posting) []Hit {
	scores := make([]float64, len(ix.docLen))
	found := 0
	for _, ps := range lists {
		idf := ix.idf(len(ps))
		for _, p := range ps {
			if scores[p.doc] == 0 {
				found++
			}
			scores[p.doc] += ix.part(idf, p)
		}
	}
	hits := make([]Hit, 0, found)
	for d, s := range scores {
		if s != 0 {
			hits = append(hits, Hit{d, s})
		}
	}
	return hits
}

// sumSparse touches only the documents found. The sort is stable, so each
// document's parts are added in the same order as in sumDense and the sum
// is the same to the last bit.
func (ix *Index) sumSparse(lists [][]posting, total int) []Hit {
	parts := make([]Hit, 0, total)
	for _, ps := range lists {
		idf := ix.idf(len(ps))
		for _, p := range ps {
			parts = append(parts, Hit{int(p.doc), ix.part(idf, p)})
		}
	}
	slices.SortStableFunc(parts, func(a, b Hit) int { return a.Doc - b.Doc })
	hits := parts[:0]
	for _, p := range parts {
		if len(hits) != 0 && hits[len(hits)-1].Doc == p.Doc {
			hits[len(hits)-1].Score += p.Score
		} else {
			hits = append(hits, p)
		}
	}
	return hits
}
