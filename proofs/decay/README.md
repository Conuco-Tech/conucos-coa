# Lean model of the decay rules (decay-lean 0.1.0, 2026-12-22)

Checks `decay/decay.go` 0.2.1 (sha256 0f8bac01...7bb6).
Core Lean 4.35.0, no Mathlib, no `sorry`. Axioms used: propext, Classical.choice, Quot.sound (the standard three).

## What is proved (Decay/Proofs.lean)

| Rule in decay.go | Theorem |
|---|---|
| Age is in [0, MaxDay] | `age_bounds` |
| Dates after today are ignored | `future_verified_ignored`, `future_used_ignored` |
| Verify or use never makes an item older | `verify_never_ages`, `use_never_ages`, `later_verify_never_ages` |
| Verified today means age 0 | `verified_today_is_fresh` |
| No usable date means oldest | `no_date_is_oldest` |
| Superseded and retired are always masked, and only they are | `not_active_masked`, `masked_iff` |
| Pinned kinds never decay and are never queued | `pinned_always_hot`, `pinned_never_due` |
| Tiers only get worse with age | `tier_monotone_in_age` |
| Verify or use never moves an item to a worse tier | `verify_never_worse_tier`, `use_never_worse_tier` |
| Due for re-check exactly when Cold | `due_iff_cold` |
| Unknown kinds get numbers at or below every non-pinned kind | `strict_is_strictest` |
| Unknown kinds are never pinned, and their policy is valid when the policy is | `strict_not_pinned`, `strict_valid` |
| Strength never grows with age (whole half-lives) | `halvings_monotone`, `factor_antitone` |
| Strength bounded; rank between floor x relevance and relevance | `factor_le_one`, `factor_ge_floor`, `rank_bounds` |
| Verify or use never lowers rank | `verify_never_lowers_rank`, `use_never_lowers_rank` |
| Same bounds for any strength that never grows with age | `abs_factor_le_one`, `abs_factor_ge_floor`, `abs_factor_antitone`, `abs_factor_fresh` |

Note: `tier_monotone_in_age` does not need HotDays <= WarmDays. The Go `Valid` check still matters for `strict_valid`.

## What is tested, not proved (Main.lean)

Floating point is outside the proofs. The diff test recomputes every Go answer in Lean:
Age, TierOf and DueForRecheck exactly; Strength and Rank to 1e-12 relative. It also checks
that Go's strength lies between 1/2^(n+1) and 1/2^n for n whole half-lives (the link to the
proved discrete model) and that Go's rank lies in [floor x relevance, relevance].

Result 2026-12-22: 2 x 1,000,000 random cases (seeds 20261222 and 7), 0 mismatches.
Cases cover valid random policies, known and unknown kinds (-2..8), all statuses, dates that are
zero, negative, in the future, above MaxDay and at the int64 limits, and relevance that is
zero, negative, NaN, infinite, tiny and huge.
Planted bugs (4 of 4 caught): `<` for `<=` on HotDays; future dates accepted; strictest WarmDays
taken as the largest; rank factor scaled by 0.999.

One float finding, harmless: near 2^-1074 Go's `math.Exp2` and the C library round differently
(22 of 1,000,000 cases, values below 1e-300). The test allows it; rank is unaffected to 1e-12.

## Run it

```
# 1. cases with Go answers, from the root folder (the one holding go.mod)
go run ./proofs/decay/gen -n 1000000 -o /tmp/cases.tsv
# 2. proofs and diff test
cd proofs/decay && lake build && ./.lake/build/bin/difftest /tmp/cases.tsv
```
Exit code 0 means every case matched. Rerun both steps whenever decay.go changes; if a rule changes,
change `Decay/Model.lean` to match and the proofs will say what no longer holds.
