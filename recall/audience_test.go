package recall

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/search"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

const audDay = int64(20810)

// audItems is more than vectorTopK, so the meaning list is cut and hidden
// near items would crowd visible ones out if they took part.
const audItems = 2*vectorTopK + 120

func audEngine(t *testing.T, items []record.Item, vecs [][]float32, stem, outside bool) *Engine {
	t.Helper()
	b := make([]byte, 0, len(items)*3*4)
	for _, v := range vecs {
		for _, x := range v {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
		}
	}
	e, err := NewWith("g", items, true, decay.Default(), search.Options{Stem: stem})
	if err != nil {
		t.Fatal(err)
	}
	vs, err := vector.Load(bytes.NewReader(b), 3, len(items))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	if outside {
		e.SetNearest(&fakeNearest{vs: vs, mode: "ok"})
	}
	return e
}

// An audience's answer is, byte for byte, the answer of a store that never
// held the items that audience may not see. Hidden items therefore change
// no score, no order, no count and no explain field, whatever they say and
// however near they are to the question. The store holds more items than
// the meaning list is long, the engines run with and without an outside
// index, with explain on and off, and the rules pack is compared too.
func TestHiddenItemsLeaveNoTrace(t *testing.T) {
	words := strings.Fields("alpha beta gamma delta router routes routing backup backups night rule keyword zebra index token budget decay audience")
	classes := []record.SourceClass{record.Open, record.Internal, record.Unknown, record.Open, record.Internal}
	kinds := []string{"knowledge", "lesson", "rule", "guardrail"}
	rng := rand.New(rand.NewSource(7))
	text := func(n int) string {
		w := make([]string, n)
		for i := range w {
			w[i] = words[rng.Intn(len(words))]
		}
		return strings.Join(w, " ")
	}
	var items []record.Item
	var vecs [][]float32
	for i := 0; i < audItems; i++ {
		it := record.Item{ID: fmt.Sprintf("n-%03d", i), Kind: kinds[rng.Intn(len(kinds))], Status: "active",
			Class: classes[rng.Intn(len(classes))], Title: text(2), Text: text(3 + rng.Intn(12)), Source: "s",
			CreatedDay: audDay - int64(rng.Intn(500))}
		if i%9 == 4 && i > 0 {
			it.ID, it.Parent, it.Class = fmt.Sprintf("n-%03d#2", i-1), fmt.Sprintf("n-%03d", i-1), items[i-1].Class
		}
		for l := 0; l < rng.Intn(3); l++ {
			it.Links = append(it.Links, record.Link{Rel: "related", To: fmt.Sprintf("n-%03d", rng.Intn(audItems))})
		}
		items = append(items, it)
		vecs = append(vecs, []float32{rng.Float32()*2 - 1, rng.Float32()*2 - 1, rng.Float32()*2 - 1})
	}
	type q struct {
		intent router.Intent
		text   string
		vec    []float32
		budget int
	}
	var qs []q
	for i := 0; i < 60; i++ {
		x := q{intent: []router.Intent{router.Fact, router.Rules, router.MultiHop, router.History}[i%4], text: text(1 + rng.Intn(4)), budget: []int{12, 40, 400, 20000}[rng.Intn(4)]}
		if i%3 != 0 {
			x.vec = []float32{rng.Float32()*2 - 1, rng.Float32()*2 - 1, rng.Float32()*2 - 1}
		}
		if i%10 == 9 {
			x.text = items[rng.Intn(len(items))].ID + " " + x.text
		}
		qs = append(qs, x)
	}
	for _, mode := range []struct{ stem, outside bool }{{false, false}, {true, false}, {false, true}} {
		stem := mode.stem
		full := audEngine(t, items, vecs, stem, mode.outside)
		for _, a := range []gate.Audience{gate.Public, gate.Partner, gate.Internal} {
			var sub []record.Item
			var subv [][]float32
			for i, it := range items {
				if gate.Allowed(it.Class, a) {
					sub = append(sub, it)
					subv = append(subv, vecs[i])
				}
			}
			if a != gate.Internal && len(sub) == len(items) {
				t.Fatal("the test store hides nothing")
			}
			alone := audEngine(t, sub, subv, stem, mode.outside)
			for _, budget := range []int{0, 50, 100000} {
				rr := RulesRequest{Caller: "t", Audience: a, ModelBuild: "m1", BudgetTokens: budget}
				p1, e1 := full.Rules(rr)
				p2, e2 := alone.Rules(rr)
				j1, _ := json.Marshal(p1)
				j2, _ := json.Marshal(p2)
				if fmt.Sprint(e1) != fmt.Sprint(e2) || !bytes.Equal(j1, j2) {
					t.Fatalf("audience %s rules pack budget %d differs: %v / %v", a, budget, e1, e2)
				}
			}
			for _, share := range []float64{DefaultKeywordShare, 0, 1} {
				if err := full.SetKeywordShare(share); err != nil {
					t.Fatal(err)
				}
				if err := alone.SetKeywordShare(share); err != nil {
					t.Fatal(err)
				}
				nonEmpty := 0
				for i, x := range qs {
					req := Request{Caller: "t", Audience: a, Intent: x.intent, Text: x.text, BudgetTokens: x.budget, Vector: x.vec, Explain: i%2 == 0}
					r1, err1 := full.Recall(req, audDay)
					r2, err2 := alone.Recall(req, audDay)
					if (err1 == nil) != (err2 == nil) {
						t.Fatalf("%s q%d: errors differ: %v / %v", a, i, err1, err2)
					}
					j1, _ := json.Marshal(r1)
					j2, _ := json.Marshal(r2)
					if !bytes.Equal(j1, j2) {
						t.Fatalf("audience %s stem %v share %v q%d %+v:\n with hidden %s\n without     %s", a, stem, share, i, x, j1, j2)
					}
					if len(r1.Items) > 0 {
						nonEmpty++
					}
				}
				if nonEmpty < 20 {
					t.Fatalf("audience %s: only %d of %d questions returned items; the test is too weak", a, nonEmpty, len(qs))
				}
			}
		}
	}
}

// Audiences that see the same items share one keyword index.
func TestViewsShared(t *testing.T) {
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "a", Text: "alpha"},
		{ID: "B", Kind: "knowledge", Status: "active", Class: record.Internal, Title: "b", Text: "beta"},
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	if e.views[gate.Internal] != e.views[gate.Partner] || e.views[gate.Public] == e.views[gate.Partner] {
		t.Fatal("views not shared as expected")
	}
	if !e.views[gate.Internal].all || e.views[gate.Public].all || len(e.views[gate.Public].rows) != 1 {
		t.Fatalf("views: %+v %+v", e.views[gate.Internal], e.views[gate.Public])
	}
}
