/-
Router and audience-gate model 0.1.0 (2026-12-22): a core-Lean model (no
Mathlib) of CONTRACT.md in Coa.

The Go router is not written yet, so this model is the reference. `Main.lean`
prints the full tables as TSV for the Go tests to compare against.
-/
namespace Router

inductive Audience where
  | staff | partner | pub
  deriving DecidableEq, Repr

inductive Intent where
  | rules | fact | multiHop | history
  deriving DecidableEq, Repr

inductive Route where
  | rules | search | walk
  deriving DecidableEq, Repr

inductive Kind where
  | rule | guardrail | lesson | knowledge | session | chunk
  deriving DecidableEq, Repr

inductive SourceClass where
  | openLic | internalOwn | unknown
  deriving DecidableEq, Repr

/-- First route for an intent. `linksReady`: the link sidecar is current enough to walk. -/
def firstRoute : Intent → Bool → Route
  | .rules, _ => .rules
  | .fact, _ => .search
  | .multiHop, true => .walk
  | .multiHop, false => .search
  | .history, _ => .search

/-- Route to try when the first route returns nothing; `none` means answer "not found". -/
def fallback : Intent → Bool → Option Route
  | .rules, _ => some .search
  | .multiHop, true => some .search
  | _, _ => none

/-- Result of routing one call. -/
structure Outcome where
  routeUsed : Route
  found : Bool
  fellBack : Bool
  deriving DecidableEq, Repr

/-- Contract property 5, used as the definition: fell back exactly when the route
used differs from the first choice for that intent with links ready. -/
def fellBackOf (i : Intent) (used : Route) : Bool :=
  used != firstRoute i true

/-- Run the table. `found1`: the first route returned something. `found2`: the
fallback route returned something (only looked at when there is a fallback). -/
def run (i : Intent) (linksReady found1 found2 : Bool) : Outcome :=
  let r1 := firstRoute i linksReady
  if found1 then { routeUsed := r1, found := true, fellBack := fellBackOf i r1 }
  else
    match fallback i linksReady with
    | some r2 => { routeUsed := r2, found := found2, fellBack := fellBackOf i r2 }
    | none => { routeUsed := r1, found := false, fellBack := fellBackOf i r1 }

/-- An item as the router sees it. `masked`: superseded or retired (decay tier Masked). -/
structure Item where
  id : Nat
  kind : Kind
  masked : Bool
  source : SourceClass
  cost : Nat
  deriving DecidableEq, Repr

/-- Masked items are shown only for history. -/
def maskOk (i : Intent) (x : Item) : Bool :=
  !x.masked || i == .history

/-- A rules call returns only standing rules and guardrails, on RULES and on its SEARCH fallback. -/
def kindOk (i : Intent) (x : Item) : Bool :=
  i != .rules || x.kind == .rule || x.kind == .guardrail

/-- The audience gate table. -/
def allowed : SourceClass → Audience → Bool
  | .openLic, _ => true
  | .internalOwn, .staff => true
  | .internalOwn, .partner => true
  | .internalOwn, .pub => false
  | .unknown, .staff => true
  | .unknown, _ => false

/-- Audiences from narrowest to widest. -/
def Audience.level : Audience → Nat
  | .pub => 0
  | .partner => 1
  | .staff => 2

/-- `gate.Within`: audience `a` sees no more than `ceiling`. -/
def within (a ceiling : Audience) : Bool :=
  a.level ≤ ceiling.level

/-- Everything applied to candidates before anything is returned. -/
def visible (i : Intent) (a : Audience) (x : Item) : Bool :=
  maskOk i x && kindOk i x && allowed x.source a

/-- Budget rule: keep items in the given (rank) order and stop at the first one that does not fit. -/
def takeBudget : List Item → Nat → List Item
  | [], _ => []
  | x :: xs, b => if x.cost ≤ b then x :: takeBudget xs (b - x.cost) else []

def totalCost : List Item → Nat
  | [] => 0
  | x :: xs => x.cost + totalCost xs

/-- Items returned by recall: gate first, then the budget. `cands` is in rank order. -/
def returned (i : Intent) (a : Audience) (cands : List Item) (budget : Nat) : List Item :=
  takeBudget (cands.filter (visible i a)) budget

/-- Items that pass the gate, before the budget. -/
def gated (i : Intent) (a : Audience) (cands : List Item) : List Item :=
  cands.filter (visible i a)

/-- Rules packs are never cut: the whole pack or an error carrying its size. -/
def loadRules (packSize budget : Nat) : Except Nat Nat :=
  if packSize ≤ budget then .ok packSize else .error packSize

end Router
