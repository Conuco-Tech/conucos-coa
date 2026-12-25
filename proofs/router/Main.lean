import Router.Model
open Router

def b01 (b : Bool) : String := if b then "1" else "0"

def intentName : Intent → String
  | .rules => "rules" | .fact => "fact" | .multiHop => "multi_hop" | .history => "history"
def routeName : Route → String
  | .rules => "RULES" | .search => "SEARCH" | .walk => "WALK"
def audName : Audience → String
  | .staff => "internal" | .partner => "partner" | .pub => "public"
def srcName : SourceClass → String
  | .openLic => "open" | .internalOwn => "internal_own" | .unknown => "unknown"

/-- Prints the full router and gate tables as TSV: the golden file for the Go tests. -/
def main : IO Unit := do
  IO.println "# router: intent links_ready found_first found_fallback -> route_used found fell_back"
  for i in [Intent.rules, .fact, .multiHop, .history] do
    for l in [true, false] do
      for f1 in [true, false] do
        for f2 in [true, false] do
          let o := run i l f1 f2
          IO.println s!"router\t{intentName i}\t{b01 l}\t{b01 f1}\t{b01 f2}\t{routeName o.routeUsed}\t{b01 o.found}\t{b01 o.fellBack}"
  IO.println "# gate: source_class audience -> allowed"
  for c in [SourceClass.openLic, .internalOwn, .unknown] do
    for a in [Audience.staff, .partner, .pub] do
      IO.println s!"gate\t{srcName c}\t{audName a}\t{b01 (allowed c a)}"
  IO.println "# mask: intent masked -> shown"
  for i in [Intent.rules, .fact, .multiHop, .history] do
    for m in [true, false] do
      let x : Item := ⟨0, .knowledge, m, .openLic, 0⟩
      IO.println s!"mask\t{intentName i}\t{b01 m}\t{b01 (maskOk i x)}"
  IO.println "# within: audience ceiling -> within"
  for a in [Audience.staff, .partner, .pub] do
    for c in [Audience.staff, .partner, .pub] do
      IO.println s!"within\t{audName a}\t{audName c}\t{b01 (within a c)}"
