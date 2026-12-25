package recall

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

// floorEngine holds three notes with vectors along the axes of a
// three-dimensional space; "hid" is internal.
func floorEngine(t *testing.T, floor float64) *Engine {
	t.Helper()
	hid := note("hid", "numbat burrow")
	hid.Class = record.Internal
	rule := record.Item{ID: "R-1", Kind: "rule", Status: "active", Class: record.Open, Title: "a rule", Text: "quokka rule", CreatedDay: today}
	e := walkEngine(t, []record.Item{note("a", "quokka habitat", record.Link{Rel: "related", To: "b"}), note("b", "wombat burrow"), hid, rule}, Walk{})
	vs, err := vector.FromSlice([]float32{1, 0, 0, 0, 1, 0, 0, 0, 1, 1, 0, 0}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	if err := e.SetMeaningFloor(floor); err != nil {
		t.Fatal(err)
	}
	return e
}

func askV(t *testing.T, e *Engine, a gate.Audience, in router.Intent, q string, v []float32, explain bool) Response {
	t.Helper()
	r, err := e.Recall(Request{Audience: a, Intent: in, Text: q, BudgetTokens: 5000, Vector: v, Explain: explain}, today)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMeaningFloor(t *testing.T) {
	near := []float32{0.8, 0.6, 0} // cosine 0.8 to "a"
	far := []float32{0.3, 0.1, float32(math.Sqrt(1 - 0.09 - 0.01))}
	e := floorEngine(t, 0.5)
	for _, in := range []router.Intent{router.Fact, router.MultiHop} {
		r := askV(t, e, gate.Public, in, "quokka", near, true)
		if r.NotFound || r.BelowFloor || r.Items[0].ID != "a" || math.Abs(r.Explain.BestMeaning-0.8) > 1e-6 {
			t.Fatalf("%s near: %+v %+v", in, r, r.Explain)
		}
		// The keyword still matches "a", but nothing the public may see is
		// close: best cosine 0.3. The answer is empty and says why.
		r = askV(t, e, gate.Public, in, "quokka", far, true)
		if !r.NotFound || !r.BelowFloor || len(r.Items) != 0 || math.Abs(r.Explain.BestMeaning-0.3) > 1e-6 {
			t.Fatalf("%s far: %+v %+v", in, r, r.Explain)
		}
	}
	// The same far question is close to the internal note, which the
	// internal audience may see: answered there, and the public answer
	// above showed no trace of it (best 0.3, not 0.95).
	if r := askV(t, e, gate.Internal, router.Fact, "numbat", far, true); r.NotFound || r.Items[0].ID != "hid" || r.Explain.BestMeaning < 0.9 {
		t.Fatalf("internal far: %+v", r)
	}
	// Rules and history are never emptied by the floor.
	if r := askV(t, e, gate.Public, router.Rules, "quokka rule", far, false); r.NotFound || r.BelowFloor {
		t.Fatalf("rules: %+v", r)
	}
	if r := askV(t, e, gate.Public, router.History, "quokka", far, false); r.NotFound || r.BelowFloor {
		t.Fatalf("history: %+v", r)
	}
	// Without a question vector the search is by keyword and the floor
	// does not act.
	if r := askV(t, e, gate.Public, router.Fact, "quokka", nil, true); r.NotFound || r.BelowFloor || r.Explain.BestMeaning != 0 {
		t.Fatalf("keyword only: %+v %+v", r, r.Explain)
	}
	// Floor off: the far question is answered as before, and the answer
	// carries neither new field.
	off := askV(t, floorEngine(t, 0), gate.Public, router.Fact, "quokka", far, false)
	b, _ := json.Marshal(off)
	if off.NotFound || strings.Contains(string(b), "below_floor") || strings.Contains(string(b), "best_meaning") {
		t.Fatalf("floor off: %s", b)
	}
	for _, bad := range []float64{-0.1, 1.1, math.NaN()} {
		if err := e.SetMeaningFloor(bad); err != ErrFloor {
			t.Fatalf("floor %v accepted", bad)
		}
	}
}
