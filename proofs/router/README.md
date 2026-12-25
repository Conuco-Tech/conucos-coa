# Lean model of the router and audience gate (router-lean 0.1.1, 2026-12-22)

Models CONTRACT-0.1.md (as corrected 2026-12-22) and checks `router/router.go` (sha256 71db2573...) and
`gate/gate.go` (sha256 a0b2adbc..., with Within).
Core Lean 4.35.0, no Mathlib, no `sorry`. Axioms used: propext, Quot.sound only.

Lean names: audience `staff` = internal, `pub` = public; source class `openLic` = open
(`open`, `public` and `internal` are reserved or risky words in Lean).

## Contract properties and their theorems (Router/Proofs.lean)

| # | Property | Theorems |
|---|---|---|
| 1 | Total and deterministic | `firstRoute` and `run` are total functions; rows fixed by `first_route_table`, `fallback_table` |
| 2 | Fallback ends at SEARCH or "not found" in one step | `fallback_is_search`, `at_most_one_step`, `not_found_ends_at_search` |
| 3 | No WALK without ready links | `no_walk_without_links`, `first_route_no_walk_without_links`, `walk_only_for_multi_hop` |
| 4 | Masked items only for history | `masked_only_for_history` |
| 5 | fell_back definition | `fell_back_def`, `fell_back_cases`, `multi_hop_walk_miss`, `multi_hop_no_links`, `fact_history_never_fall_back` |
| 6 | Nothing non-open to public, any route, any budget | `public_only_open`, `public_returned_only_open` |
| 7 | Gate is monotone (gate only) | `allowed_mono`, `widen_keeps_items` |
| - | `gate.Within(a, c)` implies everything allowed for a is allowed for c; Within is a total order | `within_allowed`, `within_refl`, `within_trans`, `within_total`, `within_staff`, `within_pub` |
| - | Budget: rank order kept, never exceeded, bigger budget never returns less | `takeBudget_prefix`, `takeBudget_within`, `takeBudget_mono` |
| - | Rules packs never cut | `rules_pack_never_cut`, `rules_pack_error_iff` |
| - | Rules calls return only rules and guardrails | `rules_call_kinds` |
| - | Unknown sources go to internal only | `unknown_only_internal` |

## Findings

1. Property 7 for final results is false, proved by counter-example (`widening_can_drop_under_budget`:
   budget 1, an unknown-source item ranked above an open one). This matches the contract correction.
2. Table wording: by property 5 a rules call that misses on RULES and goes to SEARCH has fell_back = true
   (`rules_fallback_sets_fell_back`). The Go code does this. The contract table says "with fell_back = true"
   only on the multi-hop rows; add it to the rules row.
3. Not modelled: the walk's cap of three start items, token estimates, and rank order itself
   (the model takes candidates already in rank order). `router.Decide` treats an unknown intent as
   Fact; the model has no unknown intent because `recall.Recall` rejects it first.

## Diff test (exhaustive, the tables are finite)

`routertable` (Lean) and `gen/main.go` (Go) print the same 58-row table: all 32 router cases
(intent x links_ready x first route found x fallback found), the 9 gate cells, the 8 mask cells and the 9 Within pairs.
Result 2026-12-22: identical. The Lean output is saved as `router-table.golden.tsv`.

```
cd proofs/router && lake build && ./.lake/build/bin/routertable > /tmp/lean.tsv
# from the root folder (the one holding go.mod):
go run ./proofs/router/gen > /tmp/go.tsv && diff /tmp/go.tsv /tmp/lean.tsv
```

Since 0.1.1 `recall/golden_test.go` drives `Recall` itself through the 32 router rows. The Go tool here still applies the plan with the same three lines `recall.Recall` uses, not by calling
`Recall` itself. A Go test that drives `Recall` against `router-table.golden.tsv` would close that.
