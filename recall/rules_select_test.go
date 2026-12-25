package recall

import (
	"errors"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

func selectItems() []record.Item {
	return []record.Item{
		{ID: "g-1", Kind: "guardrail", Status: "active", Class: record.Open, Title: "Never", Text: "Never share a password.", Source: "card:1", CreatedDay: 1},
		{ID: "r-deploy", Kind: "rule", Status: "active", Class: record.Open, Title: "Deploy", Text: "Deploy only after the review passes.", Source: "card:2", CreatedDay: 1},
		{ID: "r-email", Kind: "rule", Status: "active", Class: record.Open, Title: "Email", Text: "An email is drafted and never sent without approval.", Source: "card:3", CreatedDay: 1},
		{ID: "r-hard", Kind: "rule", Status: "active", Class: record.Open, Title: "Sanitize", Text: "Sanitize before anything leaves.", Source: "card:4", CreatedDay: 1},
		{ID: "r-int", Kind: "rule", Status: "active", Class: record.Internal, Title: "Inside", Text: "Deploy notes stay inside.", Source: "card:5", CreatedDay: 1},
		{ID: "r-old", Kind: "rule", Status: "superseded", Class: record.Open, Title: "Old", Text: "Deploy on Fridays.", Source: "card:6", CreatedDay: 1},
		{ID: "k-1", Kind: "knowledge", Status: "active", Class: record.Open, Title: "Deploy guide", Text: "How to deploy and review.", CreatedDay: today},
	}
}

// A selected pack holds the guardrails, the named rules and the rules the
// task matches; every block is the bytes it has in the whole pack.
func TestRulesSelect(t *testing.T) {
	e := rulesEngine(t, selectItems())
	whole, err := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m"})
	if err != nil || whole.Selection != nil {
		t.Fatalf("whole pack: %v %+v", err, whole)
	}
	p, err := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "deploy the service after review", Always: []string{"r-hard", "r-old", "r-int", "nope", "nope"}})
	if err != nil {
		t.Fatal(err)
	}
	want := "### guardrail: Never [g-1]\nNever share a password.\nSource: card:1\n\n" +
		"### rule: Deploy [r-deploy]\nDeploy only after the review passes.\nSource: card:2\n\n" +
		"### rule: Sanitize [r-hard]\nSanitize before anything leaves.\nSource: card:4\n\n"
	if p.Text != want || p.Items != 3 || p.TokensOut != EstTokens(want) || p.PackID == whole.PackID {
		t.Fatalf("selected pack wrong:\n%q\n%+v", p.Text, p)
	}
	s := p.Selection
	// A superseded rule, a rule the audience may not see and an unknown id
	// are all reported the same way, once each.
	if s == nil || s.AlwaysItems != 2 || strings.Join(s.AlwaysMissing, ",") != "r-old,r-int,nope" || strings.Join(s.LeftOut, ",") != "r-email" || s.Meaning {
		t.Fatalf("selection wrong: %+v", s)
	}
	// Every block of the selected pack is a part of the whole pack.
	for _, b := range strings.SplitAfter(p.Text, "\n\n") {
		if b != "" && !strings.Contains(whole.Text, b) {
			t.Fatalf("block not in the whole pack: %q", b)
		}
	}
	// Same request, same bytes.
	if p2, _ := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "other", Caller: "c", Task: "deploy the service after review", Always: []string{"r-hard"}}); p2.Text != p.Text || p2.PackID != p.PackID {
		t.Fatal("selected pack differs between calls")
	}
	// The inside audience sees its own rule ranked too, and knowledge is never in a pack.
	in, err := e.Rules(RulesRequest{Audience: gate.Internal, ModelBuild: "m", Task: "deploy"})
	if err != nil || !strings.Contains(in.Text, "[r-int]") || strings.Contains(in.Text, "k-1") || strings.Contains(in.Text, "r-old") {
		t.Fatalf("inside pack wrong: %v %q", err, in.Text)
	}
	// A task that matches nothing leaves only the always part.
	none, err := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "zebra"})
	if err != nil || none.Items != 1 || len(none.Selection.LeftOut) != 3 {
		t.Fatalf("no-match pack wrong: %v %+v", err, none)
	}
}

// Whole rules only: a rule that does not fit is passed over, a smaller one
// may still be taken, and an always part over the budget is refused.
func TestRulesSelectBudget(t *testing.T) {
	items := []record.Item{
		{ID: "r-a", Kind: "rule", Status: "active", Class: record.Open, Title: "Deploy long", Text: "Deploy deploy deploy " + strings.Repeat("and wait for the long review. ", 20), Source: "s", CreatedDay: 1},
		{ID: "r-b", Kind: "rule", Status: "active", Class: record.Open, Title: "Deploy short", Text: "Deploy with care.", Source: "s", CreatedDay: 1},
		{ID: "r-h", Kind: "rule", Status: "active", Class: record.Open, Title: "Hard", Text: "Always.", Source: "s", CreatedDay: 1},
	}
	e := rulesEngine(t, items)
	p, err := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "deploy", Always: []string{"r-h"}, BudgetTokens: 40})
	if err != nil {
		t.Fatal(err)
	}
	if p.Items != 2 || !strings.Contains(p.Text, "[r-b]") || strings.Contains(p.Text, "[r-a]") || p.TokensOut > 40 || strings.Join(p.Selection.LeftOut, ",") != "r-a" {
		t.Fatalf("budget pack wrong: %+v", p)
	}
	var big PackTooLarge
	p, err = e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "deploy", Always: []string{"r-h"}, BudgetTokens: 3})
	if !errors.As(err, &big) || big.Budget != 3 || p.Selection == nil || p.Selection.LeftOut != nil || p.Text != "" {
		t.Fatalf("always part over the budget not refused: %v", err)
	}
	// AlwaysFits says the same before the pack is made, at every budget.
	for b := 0; b <= 60; b++ {
		req := RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "deploy", Always: []string{"r-h", "r-b"}, BudgetTokens: b}
		if _, err := e.Rules(req); e.AlwaysFits(req) != (err == nil) {
			t.Fatalf("budget %d: AlwaysFits %v, Rules %v", b, e.AlwaysFits(req), err)
		}
	}
	if e.AlwaysFits(RulesRequest{Audience: "nobody", ModelBuild: "m", Task: "deploy"}) {
		t.Fatal("AlwaysFits is true for an unknown audience")
	}
	for _, bad := range []RulesRequest{
		{Audience: gate.Public, ModelBuild: "m", Always: []string{"r-h"}},
		{Audience: gate.Public, ModelBuild: "m", Vector: []float32{1}},
		{Audience: gate.Public, ModelBuild: "m", Task: "x", Always: []string{""}},
		{Audience: gate.Public, ModelBuild: "m", Task: "x", Always: make([]string, MaxAlways+1)},
		{Audience: gate.Public, ModelBuild: "m", Task: strings.Repeat("x", MaxText+1)},
	} {
		if _, err := e.Rules(bad); !errors.Is(err, ErrTask) {
			t.Fatalf("bad request accepted: %+v: %v", bad, err)
		}
	}
}

// With vectors the rules are ranked by meaning among the rules only, so a
// note that is closer to the task than any rule changes nothing.
func TestRulesSelectMeaning(t *testing.T) {
	items := []record.Item{
		{ID: "k-1", Kind: "knowledge", Status: "active", Class: record.Open, Title: "Near", Text: "A note.", CreatedDay: today},
		{ID: "r-far", Kind: "rule", Status: "active", Class: record.Open, Title: "Far", Text: "One.", Source: "s", CreatedDay: 1},
		{ID: "r-near", Kind: "rule", Status: "active", Class: record.Open, Title: "Near", Text: "Two.", Source: "s", CreatedDay: 1},
	}
	e := rulesEngine(t, items)
	vs, err := vector.FromSlice([]float32{1, 0, 0, 0, 1, 0, 0.9, 0.1, 0}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	one := EstTokens("### rule: Near [r-near]\nTwo.\nSource: s\n\n")
	p, err := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "something else", Vector: []float32{1, 0, 0}, BudgetTokens: one})
	if err != nil || p.Items != 1 || !strings.Contains(p.Text, "[r-near]") || !p.Selection.Meaning {
		t.Fatalf("meaning pack wrong: %v %+v", err, p)
	}
	if _, err := e.Rules(RulesRequest{Audience: gate.Public, ModelBuild: "m", Task: "x", Vector: []float32{1, 0}}); !errors.Is(err, ErrVector) {
		t.Fatalf("wrong vector size accepted: %v", err)
	}
}

// CheckRules refuses exactly what Rules refuses before a pack is made.
func TestCheckRules(t *testing.T) {
	e := rulesEngine(t, selectItems())
	for _, req := range []RulesRequest{
		{Audience: gate.Public, ModelBuild: "m"},
		{Audience: gate.Public, ModelBuild: "m", Task: "deploy", Always: []string{"r-hard"}},
		{Audience: "nobody", ModelBuild: "m"},
		{Audience: gate.Public},
		{Audience: gate.Public, ModelBuild: "m", BudgetTokens: -1},
		{Audience: gate.Public, ModelBuild: "m", Caller: strings.Repeat("c", MaxCaller+1)},
		{Audience: gate.Public, ModelBuild: "m", Always: []string{"r-hard"}},
		{Audience: gate.Public, ModelBuild: "m", Task: "x", Always: []string{""}},
	} {
		_, want := e.Rules(req)
		if got := e.CheckRules(req); !errors.Is(got, want) || (got == nil) != (want == nil) {
			t.Fatalf("%+v: CheckRules %v, Rules %v", req, got, want)
		}
	}
}
