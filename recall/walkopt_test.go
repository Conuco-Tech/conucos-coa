package recall

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

func note(id, text string, links ...record.Link) record.Item {
	return record.Item{ID: id, Kind: "knowledge", Status: "active", Class: record.Open, Title: id, Text: text, CreatedDay: today, Links: links}
}

func walkEngine(t *testing.T, items []record.Item, w Walk) *Engine {
	t.Helper()
	e, err := New("g", items, true, decay.Flat())
	if err != nil {
		t.Fatal(err)
	}
	e.SetWalk(w)
	return e
}

func order(r Response) string { return strings.Join(ids(r), " ") }

// The zero Walk is the walk as it was: the same bytes with and without
// the call, for a walk, a search and a walk that falls back.
func TestZeroWalkChangesNothing(t *testing.T) {
	a, b := engine(t, true), engine(t, true)
	b.SetWalk(Walk{})
	for _, q := range []string{"BM25 keyword ranking", "small reviewed core", "review before push"} {
		for _, in := range []router.Intent{router.MultiHop, router.Fact} {
			x, _ := json.Marshal(ask(t, a, gate.Internal, in, q, 5000))
			y, _ := json.Marshal(ask(t, b, gate.Internal, in, q, 5000))
			if string(x) != string(y) {
				t.Fatalf("%q %s differs:\n%s\n%s", q, in, x, y)
			}
		}
	}
}

// A link is stated on one of its two items. With Inbound the walk reads
// it from the other end too, and says so in the path.
func TestWalkInbound(t *testing.T) {
	items := []record.Item{
		note("hit", "quokka habitat"),
		note("names-it", "other words entirely", record.Link{Rel: "links_to", To: "hit"}),
		note("far", "more other words", record.Link{Rel: "related", To: "names-it"}),
		note("alone", "nothing to do with it"),
	}
	off := ask(t, walkEngine(t, items, Walk{}), gate.Public, router.MultiHop, "quokka", 5000)
	if off.Route != router.SEARCH || !off.FellBack || has(off, "names-it") {
		t.Fatalf("one-way walk should find no link and fall back: %s %v", off.Route, ids(off))
	}
	on := ask(t, walkEngine(t, items, Walk{Inbound: true}), gate.Public, router.MultiHop, "quokka", 5000)
	if on.Route != router.WALK || on.FellBack || order(on) != "hit names-it far" {
		t.Fatalf("inbound walk wrong: %s %v", on.Route, ids(on))
	}
	if p := strings.Join(on.Items[1].Path, " "); p != "hit links_to<names-it" {
		t.Fatalf("path of an inbound hop: %q", p)
	}
	if p := strings.Join(on.Items[2].Path, " "); p != "hit links_to<names-it related<far" {
		t.Fatalf("path of two inbound hops: %q", p)
	}
	if on.Items[1].Rank != on.Items[0].Rank/2 || on.Items[2].Rank != on.Items[0].Rank/4 {
		t.Fatalf("relevance must halve per hop: %v %v %v", on.Items[0].Rank, on.Items[1].Rank, on.Items[2].Rank)
	}
}

// Inbound never reaches an item the audience may not see, nor one that is
// no longer current, and never walks on through one.
func TestWalkInboundKeepsTheGate(t *testing.T) {
	hidden := note("hidden", "other words", record.Link{Rel: "links_to", To: "hit"})
	hidden.Class = record.Internal
	old := note("old", "other words", record.Link{Rel: "links_to", To: "hit"})
	old.Status = "superseded"
	items := []record.Item{
		note("hit", "quokka habitat"),
		hidden, old,
		note("behind", "other words", record.Link{Rel: "related", To: "hidden"}),
		note("ok", "other words", record.Link{Rel: "related", To: "hit"}),
	}
	e := walkEngine(t, items, Walk{Inbound: true})
	pub := ask(t, e, gate.Public, router.MultiHop, "quokka", 5000)
	if order(pub) != "hit ok" {
		t.Fatalf("public inbound walk: %v", ids(pub))
	}
	in := ask(t, e, gate.Internal, router.MultiHop, "quokka", 5000)
	if order(in) != "hit hidden ok behind" {
		t.Fatalf("internal inbound walk: %v", ids(in))
	}
}

// A link an item names to itself, or to an id the record does not hold,
// gives no inbound link, and an item reached both ways is returned once.
func TestWalkInboundOddLinks(t *testing.T) {
	items := []record.Item{
		note("hit", "quokka habitat", record.Link{Rel: "related", To: "hit"}, record.Link{Rel: "related", To: "gone"}, record.Link{Rel: "links_to", To: "pair"}),
		note("pair", "other words", record.Link{Rel: "links_to", To: "hit"}),
	}
	r := ask(t, walkEngine(t, items, Walk{Inbound: true}), gate.Public, router.MultiHop, "quokka", 5000)
	if order(r) != "hit pair" || strings.Join(r.Items[1].Path, " ") != "hit links_to>pair" {
		t.Fatalf("odd links: %v %v", ids(r), r.Items[1].Path)
	}
}

func TestWalkInboundLimit(t *testing.T) {
	items := []record.Item{note("hub", "quokka")}
	for i := 0; i < maxWalkItems*4; i++ {
		items = append(items, note(fmt.Sprintf("leaf-%03d", i), "other words", record.Link{Rel: "related", To: "hub"}))
	}
	e := walkEngine(t, items, Walk{Inbound: true, LinkedFirst: true})
	if got := e.walk(Request{Audience: gate.Public, Intent: router.MultiHop, Text: "quokka", BudgetTokens: 100000}, &trace{}); len(got) != 1+maxWalkItems {
		t.Fatalf("walk returned %d candidates, want the start and %d reached", len(got), maxWalkItems)
	}
}

// Three whole notes found by search use up a small budget before the
// first linked note when the answer is in rank order. LinkedFirst puts the
// best hit's linked notes straight after it.
func TestWalkLinkedFirst(t *testing.T) {
	pad := func(s string) string { return s + strings.Repeat(" filler", 80) } // about 140 tokens each
	items := []record.Item{
		note("best", pad("quokka quokka quokka habitat"), record.Link{Rel: "links_to", To: "linked"}),
		note("second", pad("quokka quokka habitat"), record.Link{Rel: "links_to", To: "linked-2"}),
		note("third", pad("quokka habitat")),
		note("linked", pad("named by the best hit"), record.Link{Rel: "related", To: "two-away"}),
		note("linked-2", pad("named by the second hit")),
		note("two-away", pad("named by the linked note")),
	}
	q, budget := "quokka", 450
	off := ask(t, walkEngine(t, items, Walk{}), gate.Public, router.MultiHop, q, budget)
	if off.Route != router.WALK || order(off) != "best second third" {
		t.Fatalf("rank order should fill the budget with the three hits: %s %v", off.Route, ids(off))
	}
	on := ask(t, walkEngine(t, items, Walk{LinkedFirst: true}), gate.Public, router.MultiHop, q, budget)
	if on.Route != router.WALK || order(on) != "best linked second" {
		t.Fatalf("linked first with a small budget: %s %v", on.Route, ids(on))
	}
	all := ask(t, walkEngine(t, items, Walk{LinkedFirst: true}), gate.Public, router.MultiHop, q, 100000)
	if order(all) != "best linked second linked-2 third two-away" {
		t.Fatalf("linked first, whole answer: %v", ids(all))
	}
	// The same items either way when the budget holds them all, and the
	// same rank on each: only the order differs.
	full := ask(t, walkEngine(t, items, Walk{}), gate.Public, router.MultiHop, q, 100000)
	rank := map[string]float64{}
	for _, o := range full.Items {
		rank[o.ID] = o.Rank
	}
	if len(full.Items) != len(all.Items) {
		t.Fatalf("item counts differ: %v %v", ids(full), ids(all))
	}
	for _, o := range all.Items {
		if r, ok := rank[o.ID]; !ok || r != o.Rank {
			t.Fatalf("%s: rank %v, in rank order %v (present %v)", o.ID, o.Rank, r, ok)
		}
	}
	// A search is never reordered by the setting.
	a := ask(t, walkEngine(t, items, Walk{}), gate.Public, router.Fact, q, 100000)
	b := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Inbound: true}), gate.Public, router.Fact, q, 100000)
	if order(a) != order(b) {
		t.Fatalf("search order changed: %v %v", ids(a), ids(b))
	}
}

// An answer that is empty only because the best item is larger than the
// budget says how large that item is; an answer with items, and a
// question that matches nothing, do not.
func TestNeedsBudget(t *testing.T) {
	big := note("big", "quokka "+strings.Repeat("filler ", 400))
	e := walkEngine(t, []record.Item{big, note("small", "wombat")}, Walk{})
	want := EstTokens(big.Title) + EstTokens(big.Text) + EstTokens(big.Source)
	for _, in := range []router.Intent{router.Fact, router.MultiHop} {
		r := ask(t, e, gate.Public, in, "quokka", 100)
		if !r.NotFound || len(r.Items) != 0 || r.NeedsBudget != want {
			t.Fatalf("%s: not_found %v, items %d, needs %d, want %d", in, r.NotFound, len(r.Items), r.NeedsBudget, want)
		}
		if r = ask(t, e, gate.Public, in, "quokka", want); r.NotFound || r.NeedsBudget != 0 || len(r.Items) != 1 {
			t.Fatalf("%s: the stated budget must be enough: %+v", in, r)
		}
	}
	if r := ask(t, e, gate.Public, router.Fact, "zebra", 100); !r.NotFound || r.NeedsBudget != 0 {
		t.Fatalf("nothing matches: %+v", r)
	}
	b, _ := json.Marshal(ask(t, e, gate.Public, router.Fact, "wombat", 100))
	if strings.Contains(string(b), "needs_budget_tokens") {
		t.Fatalf("field must be absent on an answer with items: %s", b)
	}
	// The size of an item the audience may not see is never reported.
	hid := note("hid", "numbat "+strings.Repeat("filler ", 400))
	hid.Class = record.Internal
	e = walkEngine(t, []record.Item{hid, note("small", "wombat")}, Walk{})
	if r := ask(t, e, gate.Public, router.Fact, "numbat", 100); !r.NotFound || r.NeedsBudget != 0 {
		t.Fatalf("hidden item's size reported: %+v", r)
	}
}
