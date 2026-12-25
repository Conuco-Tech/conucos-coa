package router

import "testing"

func TestTable(t *testing.T) {
	for _, i := range []Intent{Rules, Fact, MultiHop, History, "junk", ""} {
		for _, ready := range []bool{false, true} {
			p := Decide(i, ready)
			if p != Decide(i, ready) {
				t.Fatal("not deterministic")
			}
			if p.First != RULES && p.First != SEARCH && p.First != WALK {
				t.Fatalf("%q: no first route", i)
			}
			if p.Fallback != "" && p.Fallback != SEARCH {
				t.Fatalf("%q: fallback must be SEARCH or none", i)
			}
			if p.First == SEARCH && p.Fallback != "" {
				t.Fatalf("%q: SEARCH must not fall back again", i)
			}
			if p.First == WALK && !ready {
				t.Fatal("WALK chosen without ready links")
			}
			if p.IncludeMasked != (i == History) {
				t.Fatalf("%q: masked items only for history", i)
			}
			if p.FellBack != (p.First != Decide(i, true).First) {
				t.Fatalf("%q: fell_back wrong", i)
			}
			if p.RulesOnly != (i == Rules) {
				t.Fatalf("%q: rules-only wrong", i)
			}
		}
	}
}
