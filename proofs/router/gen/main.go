// Command routertable prints the Go router and gate tables in the same TSV
// layout as the Lean model's `routertable`, so the two can be compared with diff.
// Test tool only. Copy to cmd/routertable/main.go to run it.
//
// The router lines use router.Decide plus the same three lines recall.Recall
// uses to apply a plan (first route, then the fallback when nothing fits).
package main

import (
	"fmt"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func main() {
	fmt.Println("# router: intent links_ready found_first found_fallback -> route_used found fell_back")
	for _, i := range []router.Intent{router.Rules, router.Fact, router.MultiHop, router.History} {
		for _, l := range []bool{true, false} {
			for _, f1 := range []bool{true, false} {
				for _, f2 := range []bool{true, false} {
					plan := router.Decide(i, l)
					route, fell, found := plan.First, plan.FellBack, f1
					if !f1 && plan.Fallback != "" {
						route, fell, found = plan.Fallback, true, f2
					}
					fmt.Printf("router\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", i, b01(l), b01(f1), b01(f2), route, b01(found), b01(fell))
				}
			}
		}
	}
	fmt.Println("# gate: source_class audience -> allowed")
	names := map[record.SourceClass]string{record.Open: "open", record.Internal: "internal_own", record.Unknown: "unknown"}
	for _, c := range []record.SourceClass{record.Open, record.Internal, record.Unknown} {
		for _, a := range []gate.Audience{gate.Internal, gate.Partner, gate.Public} {
			fmt.Printf("gate\t%s\t%s\t%s\n", names[c], a, b01(gate.Allowed(c, a)))
		}
	}
	fmt.Println("# mask: intent masked -> shown")
	for _, i := range []router.Intent{router.Rules, router.Fact, router.MultiHop, router.History} {
		for _, m := range []bool{true, false} {
			fmt.Printf("mask\t%s\t%s\t%s\n", i, b01(m), b01(!m || router.Decide(i, true).IncludeMasked))
		}
	}
	fmt.Println("# within: audience ceiling -> within")
	for _, a := range []gate.Audience{gate.Internal, gate.Partner, gate.Public} {
		for _, c := range []gate.Audience{gate.Internal, gate.Partner, gate.Public} {
			fmt.Printf("within\t%s\t%s\t%s\n", a, c, b01(gate.Within(a, c)))
		}
	}
}
