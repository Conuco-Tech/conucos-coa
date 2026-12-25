package recall

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

// A cut only ever shortens the answer: what is returned is the front of
// the answer without a cut, it ends at the first item ranked below the
// share, the first item always stays, and the items left out are counted.
func TestCutShortensASearchAnswer(t *testing.T) {
	var items []record.Item
	for i := range 12 {
		// More mentions of the word in a text of fixed length rank higher.
		text := ""
		for j := range 12 {
			if j <= i {
				text += "quokka "
			} else {
				text += "filler "
			}
		}
		items = append(items, record.Item{ID: fmt.Sprintf("n-%02d", i), Kind: "knowledge", Status: "active", Class: record.Open, Title: "t", Text: text, CreatedDay: today})
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "quokka", BudgetTokens: MaxBudget, Explain: true}
	full, err := e.Recall(q, today)
	if err != nil || len(full.Items) != 12 || full.Explain.BelowCut != 0 {
		t.Fatalf("no cut: %d items, %v", len(full.Items), err)
	}
	prev := len(full.Items)
	for _, cut := range []float64{0.3, 0.6, 0.9, 1} {
		q.Cut = cut
		r, err := e.Recall(q, today)
		if err != nil {
			t.Fatal(err)
		}
		n := len(r.Items)
		if n < 1 || n > prev {
			t.Fatalf("cut %v: %d items after %d", cut, n, prev)
		}
		prev = n
		for i, o := range r.Items {
			if o.ID != full.Items[i].ID {
				t.Fatalf("cut %v: item %d is %s, want %s", cut, i, o.ID, full.Items[i].ID)
			}
			if i > 0 && o.Rank < cut*r.Items[0].Rank {
				t.Fatalf("cut %v: item %d ranked %v stayed under first %v", cut, i, o.Rank, r.Items[0].Rank)
			}
		}
		if n < len(full.Items) && full.Items[n].Rank >= cut*full.Items[0].Rank {
			t.Fatalf("cut %v: stopped at an item that is not below the share", cut)
		}
		if r.Explain.BelowCut != len(full.Items)-n || r.Explain.OverBudget != 0 {
			t.Fatalf("cut %v: below_cut %d over_budget %d, %d of %d returned", cut, r.Explain.BelowCut, r.Explain.OverBudget, n, len(full.Items))
		}
	}
	if prev == len(full.Items) {
		t.Fatal("no cut shortened the answer; the test would prove nothing")
	}
	for _, bad := range []float64{-0.1, 1.1, math.NaN(), math.Inf(1)} {
		q.Cut = bad
		if _, err := e.Recall(q, today); !errors.Is(err, ErrCut) {
			t.Fatalf("cut %v: %v", bad, err)
		}
	}
}

// The cut is for facts only: rules, history and walk requests come back
// the same with it, also when the search route is what answers them (a
// rules request with no rules pack falls back to search).
func TestCutLeavesOtherIntentsAlone(t *testing.T) {
	for _, links := range []bool{true, false} {
		cutLeavesOtherIntentsAlone(t, engine(t, links))
	}
}

func cutLeavesOtherIntentsAlone(t *testing.T, e *Engine) {
	compared, bySearch := 0, 0
	for _, in := range []router.Intent{router.MultiHop, router.Rules, router.History} {
		for _, text := range []string{"quokka", "rule", "socket", "keyword"} {
			a := Request{Caller: "t", Audience: gate.Internal, Intent: in, Text: text, BudgetTokens: MaxBudget}
			b := a
			b.Cut = 1
			ra, err := e.Recall(a, today)
			if err != nil {
				t.Fatal(err)
			}
			rb, err := e.Recall(b, today)
			if err != nil {
				t.Fatal(err)
			}
			if len(ra.Items) > 1 {
				compared++
				if ra.Route == router.SEARCH {
					bySearch++
				}
			}
			if fmt.Sprint(ids(ra)) != fmt.Sprint(ids(rb)) {
				t.Fatalf("%s %q on %s: a cut changed the answer", in, text, ra.Route)
			}
		}
	}
	if compared == 0 || bySearch == 0 {
		t.Fatalf("%d answers of more than one item compared, %d of them by search; the test would prove nothing", compared, bySearch)
	}
}

// A rules question that search answers returns every rule with the cut
// on, where the same store cuts a fact question down to one item.
func TestCutNeverDropsRules(t *testing.T) {
	var items []record.Item
	for i := range 12 {
		text := ""
		for j := range 12 {
			if j <= i {
				text += "quokka "
			} else {
				text += "filler "
			}
		}
		items = append(items, record.Item{ID: fmt.Sprintf("r-%02d", i), Kind: "rule", Status: "active", Class: record.Open, Title: "t", Text: text, CreatedDay: today})
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	ask := func(in router.Intent, cut float64) Response {
		r, err := e.Recall(Request{Caller: "t", Audience: gate.Public, Intent: in, Text: "quokka", BudgetTokens: MaxBudget, Cut: cut, Explain: true}, today)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if fact := ask(router.Fact, 1); len(fact.Items) >= 12 {
		t.Fatalf("control: a fact question kept %d of 12 items at cut 1; the test would prove nothing", len(fact.Items))
	}
	full := ask(router.Rules, 0)
	if full.Route != router.SEARCH || len(full.Items) != 12 {
		t.Fatalf("no cut: %d rules by %s, want 12 by SEARCH", len(full.Items), full.Route)
	}
	for _, cut := range []float64{0.3, 0.6, 0.9, 1} {
		r := ask(router.Rules, cut)
		if fmt.Sprint(ids(r)) != fmt.Sprint(ids(full)) || r.Explain.BelowCut != 0 {
			t.Fatalf("cut %v: %d of 12 rules returned, below_cut %d", cut, len(r.Items), r.Explain.BelowCut)
		}
	}
}
