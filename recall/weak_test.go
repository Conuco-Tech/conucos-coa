package recall

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/router"
)

func TestWeakMatch(t *testing.T) {
	near := []float32{0.8, 0.6, 0}
	far := []float32{0.3, 0.1, float32(math.Sqrt(1 - 0.09 - 0.01))}
	plain := floorEngine(t, 0)
	e := floorEngine(t, 0)
	if err := e.SetWeakBelow(0.5); err != nil {
		t.Fatal(err)
	}
	for _, in := range []router.Intent{router.Fact, router.MultiHop} {
		if r := askV(t, e, gate.Public, in, "quokka", near, false); r.WeakMatch || r.NotFound {
			t.Fatalf("%s near: %+v", in, r)
		}
		// Far: the answer is the same as without the mark, item for item,
		// and only the mark is added.
		r, p := askV(t, e, gate.Public, in, "quokka", far, false), askV(t, plain, gate.Public, in, "quokka", far, false)
		if !r.WeakMatch || r.NotFound || p.WeakMatch {
			t.Fatalf("%s far: %+v", in, r)
		}
		r.WeakMatch = false
		a, _ := json.Marshal(r)
		b, _ := json.Marshal(p)
		if string(a) != string(b) {
			t.Fatalf("%s: the mark changed the answer\n%s\n%s", in, a, b)
		}
	}
	// Never on rules or history, never without meaning search, never on an empty answer.
	if r := askV(t, e, gate.Public, router.Rules, "quokka rule", far, false); r.WeakMatch {
		t.Fatalf("rules: %+v", r)
	}
	if r := askV(t, e, gate.Public, router.History, "quokka", far, false); r.WeakMatch {
		t.Fatalf("history: %+v", r)
	}
	if r := askV(t, e, gate.Public, router.Fact, "quokka", nil, false); r.WeakMatch || r.Meaning {
		t.Fatalf("keyword only: %+v", r)
	}
	both := floorEngine(t, 0.5)
	if err := both.SetWeakBelow(0.9); err != nil {
		t.Fatal(err)
	}
	if r := askV(t, both, gate.Public, router.Fact, "quokka", far, false); !r.NotFound || !r.BelowFloor || r.WeakMatch {
		t.Fatalf("floored: %+v", r)
	}
	for _, f := range []float64{-0.1, 1.1, math.NaN()} {
		if e.SetWeakBelow(f) != ErrWeak {
			t.Fatalf("%v accepted", f)
		}
	}
	// Off by default: the field is absent from the bytes.
	b, _ := json.Marshal(askV(t, plain, gate.Public, router.Fact, "quokka", far, false))
	if strings.Contains(string(b), "weak_match") {
		t.Fatalf("field present by default: %s", b)
	}
}
