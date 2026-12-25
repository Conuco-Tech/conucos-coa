import Decay.Model
/-
Diff test: reads the cases written by the Go generator (cmd/gen) and checks
every Go answer against the Lean model.

Exact checks (integers): Age, TierOf, DueForRecheck.
Float checks (tolerance 1e-12 relative): Strength and Rank, recomputed here
with Lean `Float`, plus two links to the proved discrete model:
  * strength lies between 1/2^(n+1) and 1/2^n for n = whole half-lives passed;
  * the rank factor lies in [floor, 1].
-/
open Decay

def close (x y : Float) : Bool :=
  if x.toBits == y.toBits then true
  else if x.isNaN || y.isNaN then false
  else
    let d := (x - y).abs
    let m := if x.abs < y.abs then y.abs else x.abs
    -- relative 1e-12, or both below 1e-300 (Go's Exp2 and the C library round
    -- differently at the very bottom of the float range, near 2^-1074)
    d ≤ 1e-12 * m || m < 1e-300

def statusOf (n : Int) : Status :=
  if n == 0 then .active else if n == 1 then .superseded else .retired

def tierCode : Tier → Int
  | .hot => 0 | .warm => 1 | .cold => 2 | .masked => 3

def keepFirst (o : Option String) (l : String) : Option String :=
  match o with
  | some x => some x
  | none => some l

structure Tally where
  n : Nat := 0
  bad : Nat := 0
  ageBad : Nat := 0
  tierBad : Nat := 0
  dueBad : Nat := 0
  strBad : Nat := 0
  rankBad : Nat := 0
  sandwichBad : Nat := 0
  boundBad : Nat := 0
  parseBad : Nat := 0
  firstBad : Option String := none

def checkLine (line : String) (t : Tally) : Tally := Id.run do
  let fs := (line.trimAscii.toString.splitOn "\t").toArray
  if fs.size != 37 then
    let fb := keepFirst t.firstBad line
    return { t with n := t.n + 1, bad := t.bad + 1, parseBad := t.parseBad + 1, firstBad := fb }
  let int (i : Nat) : Int := (fs[i]!).toInt!
  let bits (i : Nat) : Float := Float.ofBits (fs[i]!).toNat!.toUInt64
  let ks : List KindPolicy := (List.range 6).map fun k =>
    { pinned := int (4*k) == 1, halfLife := int (4*k+1), hot := int (4*k+2), warm := int (4*k+3) }
  let floor := bits 24
  let kind := int 25
  let it : Item := { status := statusOf (int 26), created := int 27, verified := int 28, used := int 29 }
  let today := int 30
  let rel := bits 31
  let goAge := int 32
  let goTier := int 33
  let goStr := bits 34
  let goRank := bits 35
  let goDue := int 36 == 1
  let kp := kindPolicy ks kind
  let a := age it today
  let ti := tier kp it today
  let due := dueForRecheck kp it today
  let active := it.status == .active
  -- strength, as in the Go code
  let str : Float :=
    if !active then 0
    else if kp.pinned then 1
    else
      let s := Float.exp2 (-(Float.ofInt a) / Float.ofInt kp.halfLife)
      if !(s ≥ 0) then 0 else if s > 1 then 1 else s
  let fac : Float :=
    let f := floor + (1 - floor) * str
    let f := if f < floor then floor else f
    if f > 1 then 1 else f
  let rank : Float :=
    if !active || !(rel > 0) || rel.isInf then 0 else rel * fac
  let ageOk := a == goAge
  let tierOk := tierCode ti == goTier
  let dueOk := due == goDue
  let strOk := close str goStr
  let rankOk := close rank goRank
  -- link to the discrete model
  let sandwichOk :=
    if active && !kp.pinned then
      let n := halvings kp a
      let hi := Float.exp2 (-(Float.ofNat n))
      let lo := Float.exp2 (-(Float.ofNat (n + 1)))
      goStr ≤ hi * (1 + 1e-12) && goStr ≥ lo * (1 - 1e-12)
    else true
  let boundOk :=
    if active && rel > 0 && !rel.isInf then
      goRank ≤ rel && goRank ≥ rel * floor * (1 - 1e-12)
    else goRank == 0
  let ok := ageOk && tierOk && dueOk && strOk && rankOk && sandwichOk && boundOk
  let b (x : Bool) : Nat := if x then 0 else 1
  let fb2 := if ok then t.firstBad else keepFirst t.firstBad line
  return { t with
    n := t.n + 1
    bad := t.bad + b ok
    ageBad := t.ageBad + b ageOk
    tierBad := t.tierBad + b tierOk
    dueBad := t.dueBad + b dueOk
    strBad := t.strBad + b strOk
    rankBad := t.rankBad + b rankOk
    sandwichBad := t.sandwichBad + b sandwichOk
    boundBad := t.boundBad + b boundOk
    firstBad := fb2 }

partial def loop (h : IO.FS.Handle) (t : Tally) : IO Tally := do
  let line ← h.getLine
  if line.isEmpty then return t
  loop h (checkLine line t)

def main (args : List String) : IO UInt32 := do
  let path := args.headD "cases.tsv"
  let h ← IO.FS.Handle.mk path .read
  let t ← loop h {}
  IO.println s!"cases {t.n}  mismatches {t.bad}"
  IO.println s!"  age {t.ageBad}  tier {t.tierBad}  due {t.dueBad}  strength {t.strBad}  rank {t.rankBad}"
  IO.println s!"  strength-vs-halvings {t.sandwichBad}  rank-bounds {t.boundBad}  parse {t.parseBad}"
  match t.firstBad with
  | some l => IO.println s!"first bad line: {l}"
  | none => pure ()
  return if t.bad == 0 && t.n > 0 then 0 else 1
