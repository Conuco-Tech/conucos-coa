/-
Decay model 0.1.0 (2026-12-22): a core-Lean model (no Mathlib) of
decay/decay.go 0.2.0 in Coa.

Whole days are `Int`, as in the Go code (int64, bounded by `maxDay`).
Everything in this file is executable and is what the diff test runs
against the Go code. Proofs are in `Decay/Proofs.lean`.
-/
namespace Decay

/-- Bound on every day value (Go: `MaxDay`). -/
def maxDay : Int := 10000000

inductive Status where
  | active | superseded | retired
  deriving DecidableEq, Repr

inductive Tier where
  | hot | warm | cold | masked
  deriving DecidableEq, Repr

/-- Order of tiers, best first. -/
def Tier.rank : Tier → Nat
  | .hot => 0
  | .warm => 1
  | .cold => 2
  | .masked => 3

/-- Numbers for one kind, all in whole days (Go: `KindPolicy`). -/
structure KindPolicy where
  pinned : Bool
  halfLife : Int
  hot : Int
  warm : Int
  deriving Repr, DecidableEq

/-- Go: the per-kind part of `Policy.Valid`. -/
def KindPolicy.Valid (k : KindPolicy) : Prop :=
  k.pinned = true ∨
    (1 ≤ k.halfLife ∧ k.halfLife ≤ maxDay ∧ 0 ≤ k.hot ∧ k.hot ≤ k.warm ∧ k.warm ≤ maxDay)

/-- The part of a memory record that decay needs (Go: `Item` without Kind). -/
structure Item where
  status : Status
  created : Int
  verified : Int
  used : Int
  deriving Repr

/-- A date counts only when it is in `[1, today]`; otherwise it is ignored (-1). -/
def cand (today d : Int) : Int :=
  if 1 ≤ d ∧ d ≤ today then d else -1

/-- The larger of two integers, written out so `omega` can see through it. -/
def imax (a b : Int) : Int := if a < b then b else a

/-- The smaller of two integers. -/
def imin (a b : Int) : Int := if b < a then b else a

/-- Latest usable confirmation day, or -1 when there is none. -/
def best (it : Item) (today : Int) : Int :=
  imax (imax (cand today it.created) (cand today it.verified)) (cand today it.used)

/-- Go: `Age`. Whole days since the item was last confirmed, in `[0, maxDay]`. -/
def age (it : Item) (today : Int) : Int :=
  if today < 0 ∨ maxDay < today then maxDay
  else if best it today < 0 then maxDay
  else today - best it today

/-- Tier of a non-pinned active item at a given age. -/
def tierOfAge (kp : KindPolicy) (a : Int) : Tier :=
  if a ≤ kp.hot then .hot else if a ≤ kp.warm then .warm else .cold

/-- Go: `TierOf`, given the kind's policy. -/
def tier (kp : KindPolicy) (it : Item) (today : Int) : Tier :=
  if it.status ≠ .active then .masked
  else if kp.pinned then .hot
  else tierOfAge kp (age it today)

/-- Go: `DueForRecheck`. -/
def dueForRecheck (kp : KindPolicy) (it : Item) (today : Int) : Bool :=
  tier kp it today == .cold

/-- One step of the Go loop that builds the strictest policy. -/
def strictStep (s kp : KindPolicy) : KindPolicy :=
  { pinned := false
    halfLife := imin s.halfLife kp.halfLife
    hot := imin s.hot kp.hot
    warm := imin s.warm kp.warm }

/-- Go: the unknown-kind branch of `kindPolicy`: the strictest numbers of the
non-pinned kinds, or half-life 1 with no Hot or Warm days when every kind is pinned. -/
def strictOf (ks : List KindPolicy) : KindPolicy :=
  match ks.filter (fun k => !k.pinned) with
  | [] => { pinned := false, halfLife := 1, hot := 0, warm := 0 }
  | k :: rest => rest.foldl strictStep k

/-- Go: `kindPolicy`. `kind` is the raw integer; the known kinds are `0 .. ks.length-1`. -/
def kindPolicy (ks : List KindPolicy) (kind : Int) : KindPolicy :=
  if 0 ≤ kind ∧ kind < ks.length then
    ks.getD kind.toNat (strictOf ks)
  else strictOf ks

/-- Whole half-lives that have passed: the discrete strength is `1 / 2^halvings`. -/
def halvings (kp : KindPolicy) (a : Int) : Nat :=
  (a / kp.halfLife).toNat

/-- Rank factor as a fraction `num / den` for floor `fn / fd` after `n` halvings:
`floor + (1 - floor) / 2^n`. -/
def factorNum (fn fd n : Nat) : Nat := fn * 2 ^ n + (fd - fn)
def factorDen (fd n : Nat) : Nat := fd * 2 ^ n

end Decay
