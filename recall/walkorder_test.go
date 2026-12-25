package recall

import (
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

// Lead keeps the best search results ahead of every linked item.
func TestWalkLead(t *testing.T) {
	pad := func(s string) string { return s + strings.Repeat(" filler", 80) } // about 140 tokens each
	items := []record.Item{
		note("best", pad("quokka quokka quokka habitat"), record.Link{Rel: "links_to", To: "linked"}),
		note("second", pad("quokka quokka habitat"), record.Link{Rel: "links_to", To: "linked-2"}),
		note("third", pad("quokka habitat")),
		note("linked", pad("named by the best hit"), record.Link{Rel: "related", To: "two-away"}),
		note("linked-2", pad("named by the second hit")),
		note("two-away", pad("named by the linked note")),
	}
	for lead, want := range map[int]string{
		0: "best linked second linked-2 third two-away",
		1: "best linked second linked-2 third two-away",
		2: "best second linked linked-2 third two-away",
		3: "best second third linked linked-2 two-away",
		9: "best second third linked linked-2 two-away",
	} {
		r := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Lead: lead}), gate.Public, router.MultiHop, "quokka", 100000)
		if r.Route != router.WALK || order(r) != want {
			t.Fatalf("lead %d: %s %v", lead, r.Route, ids(r))
		}
	}
	// With a budget for three: the two best results and the first linked item.
	r := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Lead: 2}), gate.Public, router.MultiHop, "quokka", 450)
	if order(r) != "best second linked" {
		t.Fatalf("lead 2, small budget: %v", ids(r))
	}
	// Without LinkedFirst the setting does nothing.
	a := ask(t, walkEngine(t, items, Walk{}), gate.Public, router.MultiHop, "quokka", 100000)
	b := ask(t, walkEngine(t, items, Walk{Lead: 2, ByQuestion: true, Fill: true}), gate.Public, router.MultiHop, "quokka", 100000)
	if order(a) != order(b) {
		t.Fatalf("settings acted without LinkedFirst: %v %v", ids(a), ids(b))
	}
}

// ByQuestion orders the items linked to one start item by their own
// search score; items the search did not score keep link order, after.
func TestWalkByQuestion(t *testing.T) {
	items := []record.Item{
		note("best", "quokka quokka quokka",
			record.Link{Rel: "links_to", To: "plain-1"}, record.Link{Rel: "links_to", To: "plain-2"}, record.Link{Rel: "links_to", To: "also"}),
		note("s2", "quokka quokka"),
		note("s3", "quokka quokka burrow"),
		note("plain-1", "nothing in common"),
		note("plain-2", "nothing shared either"),
		// A search result, but the weakest: not one of the three start items.
		note("also", "one quokka among very many other words that make this match much weaker than the three short notes above"),
	}
	off := ask(t, walkEngine(t, items, Walk{LinkedFirst: true}), gate.Public, router.MultiHop, "quokka", 100000)
	on := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, ByQuestion: true}), gate.Public, router.MultiHop, "quokka", 100000)
	if off.Route != router.WALK || order(off) != "best plain-1 plain-2 also s2 s3" {
		t.Fatalf("link order: %s %v", off.Route, ids(off))
	}
	if on.Route != router.WALK || order(on) != "best also plain-1 plain-2 s2 s3" {
		t.Fatalf("by question: %s %v", on.Route, ids(on))
	}
	// Ranks are reported unchanged.
	rank := map[string]float64{}
	for _, o := range off.Items {
		rank[o.ID] = o.Rank
	}
	for _, o := range on.Items {
		if rank[o.ID] != o.Rank {
			t.Fatalf("%s: rank changed", o.ID)
		}
	}
}

// Fill passes over an item that does not fit and takes later ones, once
// the first item is in; without it the answer ends there.
func TestWalkFill(t *testing.T) {
	pad := func(s string, n int) string { return s + strings.Repeat(" filler", n) }
	items := []record.Item{
		note("best", pad("quokka quokka quokka", 80), record.Link{Rel: "links_to", To: "huge"}, record.Link{Rel: "links_to", To: "small"}),
		note("huge", pad("named first", 2000)),
		note("small", pad("named second", 80)),
	}
	off := ask(t, walkEngine(t, items, Walk{LinkedFirst: true}), gate.Public, router.MultiHop, "quokka", 600)
	on := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Fill: true}), gate.Public, router.MultiHop, "quokka", 600)
	if order(off) != "best" || order(on) != "best small" {
		t.Fatalf("off %v on %v", ids(off), ids(on))
	}
	if on.TokensOut > 600 {
		t.Fatalf("over budget: %d", on.TokensOut)
	}
	// The first item is never passed over: a budget too small for it gives
	// the empty answer that names the budget needed, as without Fill.
	tiny := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Fill: true}), gate.Public, router.MultiHop, "quokka", 10)
	if len(tiny.Items) != 0 || tiny.NeedsBudget == 0 {
		t.Fatalf("tiny budget: %+v", tiny)
	}
	// A search answer is never filled past an item that does not fit.
	s1 := ask(t, walkEngine(t, items, Walk{}), gate.Public, router.Fact, "quokka named", 600)
	s2 := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Fill: true}), gate.Public, router.Fact, "quokka named", 600)
	if order(s1) != order(s2) {
		t.Fatalf("search changed: %v %v", ids(s1), ids(s2))
	}
}
