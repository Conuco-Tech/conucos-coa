package recall

import (
	"bufio"
	"os"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

// TestGoldenRouterTable drives Recall itself through every router row of
// the table generated from the Lean model (lean/router), so the engine,
// not a copy of its plan lines, is what is compared.
func TestGoldenRouterTable(t *testing.T) {
	f, err := os.Open("../proofs/router/router-table.golden.tsv")
	if err != nil {
		t.Skip("golden table not present: ", err)
	}
	defer f.Close()
	items := []record.Item{
		{ID: "R-1", Kind: "rule", Status: "active", Class: record.Open, Title: "alpha rule", Text: "alpha", CreatedDay: today},
		{ID: "K-1", Kind: "knowledge", Status: "active", Class: record.Open, Title: "bravo", Text: "bravo", CreatedDay: today,
			Links: []record.Link{{Rel: "depends_on", To: "K-2"}}},
		{ID: "K-2", Kind: "knowledge", Status: "active", Class: record.Open, Title: "charlie", Text: "charlie", CreatedDay: today},
		{ID: "K-3", Kind: "knowledge", Status: "active", Class: record.Open, Title: "delta", Text: "delta", CreatedDay: today},
	}
	rows := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		c := strings.Fields(sc.Text())
		if len(c) != 8 || c[0] != "router" {
			continue
		}
		rows++
		intent, links, first, fallback := router.Intent(c[1]), c[2] == "1", c[3] == "1", c[4] == "1"
		e, err := New("gen-golden", items, links, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		// Pick a question that produces the row's found_first and
		// found_fallback. Where the first route finds something, or has no
		// fallback, found_fallback cannot change the outcome.
		text := "zzzz"
		switch {
		case intent == router.Rules && first:
			text = "R-1"
		case intent == router.Rules && fallback:
			text = "alpha"
		case intent == router.MultiHop && links && first:
			text = "bravo"
		case intent == router.MultiHop && links && fallback:
			text = "delta"
		case intent != router.Rules && !(intent == router.MultiHop && links) && first:
			text = "bravo"
		}
		r, err := e.Recall(Request{Caller: "golden", Audience: gate.Public, Intent: intent, Text: text, BudgetTokens: 1000}, today)
		if err != nil {
			t.Fatal(err)
		}
		bit := func(b bool) string {
			if b {
				return "1"
			}
			return "0"
		}
		got := []string{string(r.Route), bit(!r.NotFound), bit(r.FellBack)}
		if got[0] != c[5] || got[1] != c[6] || got[2] != c[7] {
			t.Errorf("row %v: got %v", c[1:], got)
		}
	}
	if rows != 32 {
		t.Fatalf("expected 32 router rows, saw %d", rows)
	}
}
