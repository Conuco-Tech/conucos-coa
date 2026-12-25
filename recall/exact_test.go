package recall

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

// A question that is only an id names its item: first, above every
// searched item, and neither the floor nor the weak mark acts on it.
func TestExactID(t *testing.T) {
	near := []float32{0.8, 0.6, 0} // closest to "a", then "b"
	far := []float32{0.3, 0.1, float32(math.Sqrt(1 - 0.09 - 0.01))}
	off, on := floorEngine(t, 0), floorEngine(t, 0)
	on.SetExactID(true)
	for _, in := range []router.Intent{router.Fact, router.MultiHop} {
		// "b" is one letter, so keyword search finds nothing for it and
		// meaning search puts closer items first.
		if r := askV(t, off, gate.Public, in, " B ", near, false); r.Items[0].ID == "b" {
			t.Fatalf("%s off: %v", in, ids(r))
		}
		r := askV(t, on, gate.Public, in, " B ", near, true)
		if r.Items[0].ID != "b" || r.Items[0].Why.Relevance != 2 || r.Items[1].Why.Relevance > 1 {
			t.Fatalf("%s on: %v %+v", in, ids(r), r.Items[0].Why)
		}
		n := 0
		for _, o := range r.Items {
			if o.ID == "b" {
				n++
			}
		}
		if n != 1 {
			t.Fatalf("%s: the named item is returned %d times", in, n)
		}
	}
	// Any other question is answered byte for byte as without the rule.
	for _, q := range []string{"quokka", "b quokka", "no-such-id"} {
		x, _ := json.Marshal(askV(t, off, gate.Public, router.Fact, q, near, true))
		y, _ := json.Marshal(askV(t, on, gate.Public, router.Fact, q, near, true))
		if string(x) != string(y) {
			t.Fatalf("%q changed\n%s\n%s", q, x, y)
		}
	}
	// An item the audience may not see is not named for it; the internal
	// audience gets it.
	x, _ := json.Marshal(askV(t, off, gate.Public, router.Fact, "hid", near, true))
	y, _ := json.Marshal(askV(t, on, gate.Public, router.Fact, "hid", near, true))
	if string(x) != string(y) || strings.Contains(string(y), `"hid"`) {
		t.Fatalf("hidden item leaked or changed the public answer\n%s\n%s", x, y)
	}
	if r := askV(t, on, gate.Internal, router.Fact, "hid", near, false); r.Items[0].ID != "hid" {
		t.Fatalf("internal: %v", ids(r))
	}
	// Rules and history requests are untouched.
	for _, in := range []router.Intent{router.Rules, router.History} {
		x, _ := json.Marshal(askV(t, off, gate.Public, in, "b", near, true))
		y, _ := json.Marshal(askV(t, on, gate.Public, in, "b", near, true))
		if string(x) != string(y) {
			t.Fatalf("%s changed\n%s\n%s", in, x, y)
		}
	}
	// Keyword search alone: nothing matches the one-letter id, the rule
	// still returns the item.
	if r := askV(t, off, gate.Public, router.Fact, "b", nil, false); !r.NotFound {
		t.Fatalf("keyword off: %v", ids(r))
	}
	if r := askV(t, on, gate.Public, router.Fact, "b", nil, false); order(r) != "b" {
		t.Fatalf("keyword on: %v", ids(r))
	}
	// Under the floor and the weak mark: a far question that names an id
	// is answered and not marked.
	fl := floorEngine(t, 0.5)
	if err := fl.SetWeakBelow(0.9); err != nil {
		t.Fatal(err)
	}
	if r := askV(t, fl, gate.Public, router.Fact, "b", far, false); !r.BelowFloor {
		t.Fatalf("floor without the rule: %+v", r)
	}
	fl.SetExactID(true)
	if r := askV(t, fl, gate.Public, router.Fact, "b", far, false); r.NotFound || r.BelowFloor || r.WeakMatch || r.Items[0].ID != "b" {
		t.Fatalf("floor with the rule: %+v", r)
	}
	// A far question that names no id is still emptied.
	if r := askV(t, fl, gate.Public, router.Fact, "quokka", far, false); !r.BelowFloor {
		t.Fatalf("floor lost: %+v", r)
	}
	// An item that is not active is not named.
	old := note("gone", "numbat")
	old.Status = "superseded"
	e := walkEngine(t, []record.Item{note("a", "quokka"), old}, Walk{})
	e.SetExactID(true)
	if r := ask(t, e, gate.Public, router.Fact, "gone", 500); !r.NotFound {
		t.Fatalf("superseded item named: %v", ids(r))
	}
	// The id of a note that was split names its first piece.
	p1, p2 := note("n#1", "wombat one"), note("n#2", "wombat two")
	p1.Parent, p2.Parent = "n", "n"
	e = walkEngine(t, []record.Item{note("a", "quokka"), p1, p2}, Walk{})
	e.SetExactID(true)
	if r := ask(t, e, gate.Public, router.Fact, "N", 500); order(r) != "n#1" {
		t.Fatalf("split note: %v", ids(r))
	}
	// Two ids that differ only in letter case, the first one hidden from
	// the public: the public gets the one it may see, and learns nothing
	// of the other.
	h := note("Twin", "numbat")
	h.Class = record.Internal
	e = walkEngine(t, []record.Item{h, note("twin", "wombat"), note("a", "quokka")}, Walk{})
	e.SetExactID(true)
	if r := ask(t, e, gate.Public, router.Fact, "TWIN", 500); order(r) != "twin" {
		t.Fatalf("twin, public: %v", ids(r))
	}
	if r := ask(t, e, gate.Internal, router.Fact, "TWIN", 500); r.Items[0].ID != "Twin" {
		t.Fatalf("twin, internal: %v", ids(r))
	}
	// Keyword search alone with strong keyword scores: the named item
	// still ranks above every searched one.
	e = walkEngine(t, []record.Item{note("k1", "quokka quokka quokka"), note("k2", "quokka"), note("quokka", "wombat")}, Walk{})
	e.SetExactID(true)
	kr, err := e.Recall(Request{Audience: gate.Public, Intent: router.Fact, Text: "quokka", BudgetTokens: 500, Explain: true}, today)
	if err != nil || kr.Items[0].ID != "quokka" {
		t.Fatalf("keyword scores: %v %v", ids(kr), err)
	}
	for _, o := range kr.Items[1:] {
		if o.Why.Relevance >= kr.Items[0].Why.Relevance {
			t.Fatalf("searched item %s at %v, named item at %v", o.ID, o.Why.Relevance, kr.Items[0].Why.Relevance)
		}
	}
	// With age ranking: an old item asked for by its id still stands
	// above a fresh item that search scores best, on both routes.
	aged := note("old", "wombat")
	aged.CreatedDay = today - 2000
	ae, err := New("g", []record.Item{note("fresh", "old old old", record.Link{Rel: "related", To: "old"}), aged}, true, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	ae.SetExactID(true)
	for _, in := range []router.Intent{router.Fact, router.MultiHop} {
		ar, err := ae.Recall(Request{Audience: gate.Public, Intent: in, Text: "old", BudgetTokens: 500, Explain: true}, today)
		if err != nil || len(ar.Items) != 2 || ar.Items[0].ID != "old" || ar.Items[0].Rank != 2 || ar.Items[1].Rank >= 2 {
			t.Fatalf("%s aged: %v %+v %v", in, ids(ar), ar.Items, err)
		}
	}
	// Turning it off again restores the plain engine.
	on.SetExactID(false)
	if r := askV(t, on, gate.Public, router.Fact, "b", near, false); r.Items[0].ID == "b" {
		t.Fatalf("off again: %v", ids(r))
	}
}

// Fill passes over a piece that does not fit; a later, smaller piece of
// the same note may then stand for the note.
func TestWalkFillLaterPiece(t *testing.T) {
	pad := func(s string, n int) string { return s + strings.Repeat(" filler", n) }
	big, small := note("n#1", pad("named first", 2000)), note("n#2", pad("named second", 80))
	big.Parent, small.Parent = "n", "n"
	items := []record.Item{
		note("best", pad("quokka quokka quokka", 80), record.Link{Rel: "links_to", To: "n#1"}, record.Link{Rel: "links_to", To: "n#2"}),
		big, small,
	}
	on := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Fill: true}), gate.Public, router.MultiHop, "quokka", 600)
	if order(on) != "best n#2" || on.TokensOut > 600 {
		t.Fatalf("on %v, %d tokens", ids(on), on.TokensOut)
	}
	// Both pieces fit: still one piece per note, the first.
	roomy := ask(t, walkEngine(t, items, Walk{LinkedFirst: true, Fill: true}), gate.Public, router.MultiHop, "quokka", 9000)
	if order(roomy) != "best n#1" {
		t.Fatalf("roomy %v", ids(roomy))
	}
}
