import Router.Model
/-
Proofs for the router and audience gate (core Lean, no Mathlib, no `sorry`).
Numbers refer to the properties in CONTRACT-0.1.md.
-/
namespace Router

/-! ## Property 1: total and deterministic

`firstRoute` and `run` are total functions, so every input has exactly one
answer by construction. Stated as: equal inputs give equal outputs, and the
table rows are what the contract lists. -/

theorem first_route_table :
    (∀ l, firstRoute .rules l = .rules) ∧
    (∀ l, firstRoute .fact l = .search) ∧
    firstRoute .multiHop true = .walk ∧
    firstRoute .multiHop false = .search ∧
    (∀ l, firstRoute .history l = .search) := by
  refine ⟨?_, ?_, rfl, rfl, ?_⟩ <;> intro l <;> cases l <;> rfl

theorem fallback_table :
    (∀ l, fallback .rules l = some .search) ∧
    (∀ l, fallback .fact l = none) ∧
    fallback .multiHop true = some .search ∧
    fallback .multiHop false = none ∧
    (∀ l, fallback .history l = none) := by
  refine ⟨?_, ?_, rfl, rfl, ?_⟩ <;> intro l <;> cases l <;> rfl

/-! ## Property 2: every fallback chain ends at SEARCH or "not found" in at most one step -/

/-- A fallback, when there is one, is always SEARCH. -/
theorem fallback_is_search (i : Intent) (l : Bool) (r : Route) (h : fallback i l = some r) :
    r = .search := by
  cases i <;> cases l <;> simp [fallback] at h <;> exact h.symm

/-- The route used is the first route or SEARCH: at most one step, never a second fallback. -/
theorem at_most_one_step (i : Intent) (l f1 f2 : Bool) :
    (run i l f1 f2).routeUsed = firstRoute i l ∨ (run i l f1 f2).routeUsed = .search := by
  cases i <;> cases l <;> cases f1 <;> cases f2 <;> simp [run, firstRoute, fallback]

/-- "Not found" is only ever reported from SEARCH: the chain always ends there. -/
theorem not_found_ends_at_search (i : Intent) (l f1 f2 : Bool)
    (h : (run i l f1 f2).found = false) : (run i l f1 f2).routeUsed = .search := by
  cases i <;> cases l <;> cases f1 <;> cases f2 <;> simp_all [run, firstRoute, fallback]

/-- If either the first route or its fallback finds something, the call finds something. -/
theorem found_when_first_finds (i : Intent) (l f2 : Bool) : (run i l true f2).found = true := by
  simp [run]

/-! ## Property 3: WALK is never chosen when links are not ready -/

theorem no_walk_without_links (i : Intent) (f1 f2 : Bool) :
    (run i false f1 f2).routeUsed ≠ .walk := by
  cases i <;> cases f1 <;> cases f2 <;> simp [run, firstRoute, fallback]

theorem first_route_no_walk_without_links (i : Intent) : firstRoute i false ≠ .walk := by
  cases i <;> simp [firstRoute]

/-- WALK is only ever used for a multi-hop question. -/
theorem walk_only_for_multi_hop (i : Intent) (l f1 f2 : Bool)
    (h : (run i l f1 f2).routeUsed = .walk) : i = .multiHop ∧ l = true := by
  cases i <;> cases l <;> cases f1 <;> cases f2 <;> simp_all [run, firstRoute, fallback]

/-! ## Property 5: fell_back -/

/-- The definition, as the contract words it. -/
theorem fell_back_def (i : Intent) (l f1 f2 : Bool) :
    (run i l f1 f2).fellBack = true ↔ (run i l f1 f2).routeUsed ≠ firstRoute i true := by
  cases i <;> cases l <;> cases f1 <;> cases f2 <;> simp [run, firstRoute, fallback, fellBackOf]

/-- Table row: multi-hop with links ready, walk found nothing: SEARCH with fell_back. -/
theorem multi_hop_walk_miss (f2 : Bool) :
    run .multiHop true false f2 = { routeUsed := .search, found := f2, fellBack := true } := by
  cases f2 <;> rfl

/-- Table row: multi-hop without links: SEARCH with fell_back, found or not. -/
theorem multi_hop_no_links (f1 f2 : Bool) :
    (run .multiHop false f1 f2).routeUsed = .search ∧ (run .multiHop false f1 f2).fellBack = true := by
  cases f1 <;> cases f2 <;> simp [run, firstRoute, fallback, fellBackOf]

/-- Fact and history calls never fall back. -/
theorem fact_history_never_fall_back (i : Intent) (l f1 f2 : Bool)
    (h : i = .fact ∨ i = .history) : (run i l f1 f2).fellBack = false := by
  rcases h with rfl | rfl <;> cases l <;> cases f1 <;> cases f2 <;>
    simp [run, firstRoute, fallback, fellBackOf]

/-- Table wording note: by property 5, a rules call that misses on RULES and goes to SEARCH
has fell_back = true. The contract table says so only for multi-hop. The Go code agrees with
property 5 (recall.go sets fell on every fallback). -/
theorem rules_fallback_sets_fell_back (l f2 : Bool) :
    (run .rules l false f2).routeUsed = .search ∧ (run .rules l false f2).fellBack = true := by
  cases l <;> cases f2 <;> simp [run, firstRoute, fallback, fellBackOf]

/-- All the ways a call can fall back: multi-hop that did not walk, or a rules miss. -/
theorem fell_back_cases (i : Intent) (l f1 f2 : Bool) :
    (run i l f1 f2).fellBack = true ↔
      (i = .multiHop ∧ (l = false ∨ f1 = false)) ∨ (i = .rules ∧ f1 = false) := by
  cases i <;> cases l <;> cases f1 <;> cases f2 <;> simp [run, firstRoute, fallback, fellBackOf]

/-! ## Property 4: masked items only for history -/

theorem masked_only_for_history (i : Intent) (a : Audience) (cands : List Item)
    (x : Item) (hx : x ∈ gated i a cands) (hm : x.masked = true) : i = .history := by
  have hv := (List.mem_filter.mp hx).2
  simp [visible, maskOk, hm] at hv
  exact hv.1.1

/-- A rules call returns only rules and guardrails, on RULES and on its SEARCH fallback. -/
theorem rules_call_kinds (a : Audience) (cands : List Item) (x : Item)
    (hx : x ∈ gated .rules a cands) : x.kind = .rule ∨ x.kind = .guardrail := by
  have hv := (List.mem_filter.mp hx).2
  simp [visible, kindOk] at hv
  exact hv.1.2

/-! ## Budget rule -/

/-- The budget keeps a prefix: rank order is kept and nothing is skipped. -/
theorem takeBudget_prefix (xs : List Item) (b : Nat) : takeBudget xs b <+: xs := by
  induction xs generalizing b with
  | nil => simp [takeBudget]
  | cons x t ih =>
    unfold takeBudget
    split
    · exact List.cons_prefix_cons.mpr ⟨rfl, ih _⟩
    · exact List.nil_prefix

/-- The budget is never exceeded. -/
theorem takeBudget_within (xs : List Item) (b : Nat) : totalCost (takeBudget xs b) ≤ b := by
  induction xs generalizing b with
  | nil => simp [takeBudget, totalCost]
  | cons x t ih =>
    unfold takeBudget
    split
    · rename_i h
      have := ih (b - x.cost)
      simp only [totalCost]; omega
    · simp [totalCost]

/-- Everything the budget keeps came from the list it was given. -/
theorem takeBudget_subset (xs : List Item) (b : Nat) (x : Item) (h : x ∈ takeBudget xs b) :
    x ∈ xs :=
  (takeBudget_prefix xs b).subset h

/-- A bigger budget never returns fewer items. -/
theorem takeBudget_mono (xs : List Item) (b c : Nat) (h : b ≤ c) :
    takeBudget xs b <+: takeBudget xs c := by
  induction xs generalizing b c with
  | nil => simp [takeBudget]
  | cons x t ih =>
    unfold takeBudget
    by_cases hb : x.cost ≤ b
    · have hc : x.cost ≤ c := by omega
      simp only [hb, hc, ite_true]
      exact List.cons_prefix_cons.mpr ⟨rfl, ih _ _ (by omega)⟩
    · simp only [hb, ite_false]; exact List.nil_prefix

/-- Rules packs are never cut: the answer is the whole pack or an error with its size. -/
theorem rules_pack_never_cut (size budget : Nat) :
    loadRules size budget = .ok size ∨ loadRules size budget = .error size := by
  unfold loadRules; split <;> simp

theorem rules_pack_error_iff (size budget : Nat) :
    loadRules size budget = .error size ↔ budget < size := by
  unfold loadRules; split <;> simp <;> omega

/-! ## Property 6: nothing non-open reaches the public -/

theorem public_only_open (c : SourceClass) (h : allowed c .pub = true) : c = .openLic := by
  cases c <;> simp [allowed] at h <;> rfl

theorem public_returned_only_open (i : Intent) (cands : List Item) (b : Nat) (x : Item)
    (hx : x ∈ returned i .pub cands b) : x.source = .openLic := by
  have hg : x ∈ cands.filter (visible i .pub) := takeBudget_subset _ _ _ hx
  have hv := (List.mem_filter.mp hg).2
  simp [visible] at hv
  exact public_only_open _ hv.2

/-- Unknown sources go to internal only. -/
theorem unknown_only_internal (a : Audience) (h : allowed .unknown a = true) : a = .staff := by
  cases a <;> simp [allowed] at h <;> rfl

/-! ## Property 7: widening the audience never removes an item -/

theorem allowed_mono (c : SourceClass) (a a' : Audience) (h : a.level ≤ a'.level)
    (ha : allowed c a = true) : allowed c a' = true := by
  cases c <;> cases a <;> cases a' <;> simp_all [allowed, Audience.level]

/-- `gate.Within(a, c)` implies every class allowed for `a` is allowed for `c`. -/
theorem within_allowed (c : SourceClass) (a ceiling : Audience)
    (h : within a ceiling = true) (ha : allowed c a = true) : allowed c ceiling = true :=
  allowed_mono c a ceiling (by simpa [within] using h) ha

/-- Within is a total order on audiences: reflexive, transitive, and any two compare. -/
theorem within_refl (a : Audience) : within a a = true := by simp [within]

theorem within_trans (a b c : Audience) (h1 : within a b = true) (h2 : within b c = true) :
    within a c = true := by
  simp [within] at *; omega

theorem within_total (a b : Audience) : within a b = true ∨ within b a = true := by
  simp [within]; omega

/-- Everything is within internal, and only public is within public. -/
theorem within_staff (a : Audience) : within a .staff = true := by cases a <;> decide

theorem within_pub (a : Audience) (h : within a .pub = true) : a = .pub := by
  cases a <;> simp [within, Audience.level] at h <;> rfl

/-- Before the budget: every item a narrower audience may see, a wider one may see. -/
theorem widen_keeps_items (i : Intent) (a a' : Audience) (cands : List Item) (x : Item)
    (h : a.level ≤ a'.level) (hx : x ∈ gated i a cands) : x ∈ gated i a' cands := by
  have hm := List.mem_filter.mp hx
  have hv := hm.2
  simp only [visible, Bool.and_eq_true] at hv
  refine List.mem_filter.mpr ⟨hm.1, ?_⟩
  simp only [visible, Bool.and_eq_true]
  exact ⟨hv.1, allowed_mono _ _ _ h hv.2⟩

/-- Every item returned was a candidate that passed the gate: nothing is made up. -/
theorem returned_subset_gated (i : Intent) (a : Audience) (cands : List Item) (b : Nat) (x : Item)
    (hx : x ∈ returned i a cands b) : x ∈ gated i a cands :=
  takeBudget_subset _ _ _ hx

/-- Why property 7 is stated for the gate only (contract corrected 2026-12-22): with a token
budget, a wider audience can see an extra high-rank item that uses up the budget, so a
lower-rank item the narrower audience got is cut. Example: budget 1, an unknown-source item
ranked above an open one. Public gets the open item; internal gets only the unknown one. -/
theorem widening_can_drop_under_budget :
    ∃ (cands : List Item) (b : Nat) (x : Item),
      x ∈ returned .fact .pub cands b ∧ x ∉ returned .fact .staff cands b := by
  refine ⟨[⟨1, .knowledge, false, .unknown, 1⟩, ⟨2, .knowledge, false, .openLic, 1⟩], 1,
    ⟨2, .knowledge, false, .openLic, 1⟩, ?_, ?_⟩ <;> decide

end Router
