package recall

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

// Ten notes hold the word 10, 9, .. 1 times, so n-00 is first.
func linkedItems() []record.Item {
	var items []record.Item
	for i := range 10 {
		text := ""
		for j := range 10 {
			if j < 10-i {
				text += "quokka "
			} else {
				text += "filler "
			}
		}
		items = append(items, record.Item{ID: fmt.Sprintf("n-%02d", i), Kind: "knowledge", Status: "active", Class: record.Open, Title: "t", Text: text, CreatedDay: today})
	}
	return items
}

func TestLinkedCutAddsOnlyLinkedItems(t *testing.T) {
	items := linkedItems()
	items[0].Links = []record.Link{{To: "n-05", Rel: "supports"}, {To: "n-09", Rel: "supports"}, {To: "gone", Rel: "supports"}}
	items[4].Links = []record.Link{{To: "n-00", Rel: "explains"}}
	items[7].Links = []record.Link{{To: "n-06", Rel: "supports"}} // no kept item is in this link
	items[3].Links = []record.Link{{To: "n-00", Rel: "explains"}}
	items[3].Class = record.Internal
	build := func(ready, inbound bool) *Engine {
		e, err := New("g", items, ready, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		e.SetWalk(Walk{Inbound: inbound})
		return e
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "quokka", BudgetTokens: MaxBudget, Cut: 1, Explain: true}
	ask := func(e *Engine, q Request) Response {
		t.Helper()
		r, err := e.Recall(q, today)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	want := func(name string, r Response, w ...string) {
		t.Helper()
		if !slices.Equal(ids(r), w) {
			t.Fatalf("%s: %v, want %v", name, ids(r), w)
		}
	}
	e := build(true, true)
	want("off", ask(e, q), "n-00")
	q.LinkedCut = 0.01
	r := ask(e, q)
	want("two, best first", r, "n-00", "n-04", "n-05") // n-03 is internal, n-09 would be the third
	if !slices.Equal(r.Items[1].Path, []string{"n-00", "explains<n-04"}) || !slices.Equal(r.Items[2].Path, []string{"n-00", "supports>n-05"}) || r.Items[0].Path != nil {
		t.Fatalf("paths: %v %v %v", r.Items[0].Path, r.Items[1].Path, r.Items[2].Path)
	}
	if r.Explain.BelowCut != r.Explain.Candidates-3 {
		t.Fatalf("counts: %+v", r.Explain)
	}
	in := q
	in.Audience = gate.Internal
	want("the audience decides", ask(e, in), "n-00", "n-03", "n-04")
	want("outward links only", ask(build(true, false), q), "n-00", "n-05", "n-09")
	want("links not ready", ask(build(false, true), q), "n-00")
	small := q
	small.BudgetTokens = r.Items[0].Tokens + r.Items[1].Tokens
	want("the budget holds", ask(e, small), "n-00", "n-04")
	high := q
	high.LinkedCut = 0.99
	want("too weak", ask(e, high), "n-00")
	uncut := q
	uncut.Cut = 0
	if n := len(ask(e, uncut).Items); n != 9 {
		t.Fatalf("without a cut there is nothing to add: %d", n)
	}
	for _, bad := range []float64{-0.1, 1.1, math.NaN()} {
		b := q
		b.LinkedCut = bad
		if _, err := e.Recall(b, today); !errors.Is(err, ErrCut) {
			t.Fatalf("%v accepted: %v", bad, err)
		}
	}
}

// Search by meaning spreads the ranks differently, so a linked cut acts
// there only when the engine is told so.
func TestLinkedCutByMeaningIsAskedFor(t *testing.T) {
	items := linkedItems()
	items[0].Links = []record.Link{{To: "n-05", Rel: "r"}}
	e, err := New("g", items, true, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	var data []float32
	for i := range items {
		data = append(data, 1, float32(i)/10)
	}
	vs, err := vector.FromSlice(data, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		share float64
		vec   []float32
		on    bool
		want  []string
	}{
		{"meaning, off", 0.3, []float32{1, 0}, false, []string{"n-00"}},
		{"meaning, on", 0.3, []float32{1, 0}, true, []string{"n-00", "n-05"}},
		{"no vector in the question", 0.3, nil, false, []string{"n-00", "n-05"}},
		{"the vectors have no weight", 1, []float32{1, 0}, false, []string{"n-00", "n-05"}},
	} {
		if err := e.SetKeywordShare(c.share); err != nil {
			t.Fatal(err)
		}
		e.LinkedByMeaning = c.on
		r, err := e.Recall(Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "quokka", Vector: c.vec, BudgetTokens: MaxBudget, Cut: 1, LinkedCut: 0.01}, today)
		if err != nil || !slices.Equal(ids(r), c.want) || r.Meaning != (c.name[:7] == "meaning") {
			t.Fatalf("%s: %v %v %v", c.name, ids(r), r.Meaning, err)
		}
	}
}

// One note never answers twice: a piece of a note already in the answer is
// not added over a link.
func TestLinkedCutKeepsOnePiecePerNote(t *testing.T) {
	items := linkedItems()
	items[0].Parent, items[1].Parent = "a", "a"
	items[2].Parent, items[5].Parent = "b", "b"
	items[0].Links = []record.Link{{To: "n-01", Rel: "r"}, {To: "n-02", Rel: "r"}, {To: "n-05", Rel: "r"}}
	e, err := New("g", items, true, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Recall(Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "quokka", BudgetTokens: MaxBudget, Cut: 1, LinkedCut: 0.01}, today)
	if err != nil || !slices.Equal(ids(r), []string{"n-00", "n-02"}) {
		t.Fatalf("%v %v", ids(r), err)
	}
}

// A link counts only from an item that is in the answer, not from a piece
// that a better piece of its note stands for; and a note whose first piece
// the cut left out may still come in by another piece that is linked.
func TestLinkedCutStartsFromReturnedItems(t *testing.T) {
	items := linkedItems()
	items[1].Text = items[0].Text // equal rank, so the cut keeps both and the second is a further piece
	items[0].Parent, items[1].Parent = "a", "a"
	items[1].Links = []record.Link{{To: "n-04", Rel: "r"}}
	items[2].Parent, items[6].Parent = "b", "b"
	items[0].Links = []record.Link{{To: "n-06", Rel: "r"}}
	e, err := New("g", items, true, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Recall(Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "quokka", BudgetTokens: MaxBudget, Cut: 1, LinkedCut: 0.01, Explain: true}, today)
	if err != nil || !slices.Equal(ids(r), []string{"n-00", "n-06"}) || !slices.Equal(r.Items[1].Path, []string{"n-00", "r>n-06"}) {
		t.Fatalf("%v %v", ids(r), err)
	}
	if x := r.Explain; x.SameNote != 2 || x.BelowCut != 6 || x.OverBudget != 0 {
		t.Fatalf("counts: %+v", x)
	}
}

// On made-up records the answer with a linked cut starts with the answer
// without one; what is added is at most two items, ranked, linked to an
// item of that answer, above the share and within the budget. No other
// intent changes.
func TestLinkedCutOnlyAdds(t *testing.T) {
	r := rand.New(rand.NewSource(44))
	added := 0
	for range 60 {
		n := 5 + r.Intn(60)
		var items []record.Item
		for i := range n {
			text := ""
			for range 3 + r.Intn(20) {
				text += fmt.Sprintf("w%d ", r.Intn(12))
			}
			it := record.Item{ID: fmt.Sprintf("n-%d", i), Kind: "knowledge", Status: "active", Class: record.Open, Title: "t", Text: text, CreatedDay: today}
			if r.Intn(3) == 0 {
				it.Parent = fmt.Sprintf("p-%d", r.Intn(8))
			}
			for range r.Intn(4) {
				it.Links = append(it.Links, record.Link{To: fmt.Sprintf("n-%d", r.Intn(n)), Rel: "r"})
			}
			items = append(items, it)
		}
		e, err := New("g", items, true, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		e.SetWalk(Walk{Inbound: true})
		for range 30 {
			q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: fmt.Sprintf("w%d w%d", r.Intn(12), r.Intn(12)), BudgetTokens: 1 + r.Intn(300), Cut: r.Float64()}
			if r.Intn(4) == 0 {
				q.Intent = []router.Intent{router.MultiHop, router.Rules, router.History}[r.Intn(3)]
			}
			base, err := e.Recall(q, today)
			if err != nil {
				t.Fatal(err)
			}
			q.LinkedCut = r.Float64()
			got, err := e.Recall(q, today)
			if err != nil {
				t.Fatal(err)
			}
			k := len(base.Items)
			if len(got.Items) < k || (k > 0 && !reflect.DeepEqual(got.Items[:k], base.Items)) {
				t.Fatalf("the front changed: %v, was %v", ids(got), ids(base))
			}
			more := got.Items[k:]
			if len(more) == 0 {
				continue
			}
			added += len(more)
			paths := map[string]bool{}
			for _, o := range base.Items {
				paths[o.ID] = true
			}
			for i, o := range more {
				if len(o.Path) != 2 || !paths[o.Path[0]] || o.Rank < q.LinkedCut*got.Items[0].Rank || (i > 0 && o.Rank > more[i-1].Rank) {
					t.Fatalf("%v added wrongly: %+v", o.ID, o)
				}
			}
			if q.Intent != router.Fact || len(more) > maxLinked || got.TokensOut > q.BudgetTokens {
				t.Fatalf("%s: %d added, %d tokens of %d", q.Intent, len(more), got.TokensOut, q.BudgetTokens)
			}
		}
	}
	if added < 50 {
		t.Fatalf("only %d items were added: the test proves little", added)
	}
}
