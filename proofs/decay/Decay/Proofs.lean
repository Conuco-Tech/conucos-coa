import Decay.Model
/-
Proofs about the decay model (core Lean, no Mathlib, no `sorry`).
Each theorem names the rule from decay.go it covers.
-/
namespace Decay

/-! ## Age -/

/-- Age is always in `[0, maxDay]`. -/
theorem age_bounds (it : Item) (today : Int) :
    0 ≤ age it today ∧ age it today ≤ maxDay := by
  unfold age best imax cand maxDay
  repeat' split
  all_goals omega

/-- A date after today is ignored: it gives the same age as "never" (0). -/
theorem future_verified_ignored (it : Item) (today d : Int) (h : today < d) :
    age { it with verified := d } today = age { it with verified := 0 } today := by
  unfold age best imax cand maxDay
  simp only
  repeat' split
  all_goals omega

theorem future_used_ignored (it : Item) (today d : Int) (h : today < d) :
    age { it with used := d } today = age { it with used := 0 } today := by
  unfold age best imax cand maxDay
  simp only
  repeat' split
  all_goals omega

/-- Verifying never makes an item older, whatever date is written. -/
theorem verify_never_ages (it : Item) (today d : Int) :
    age { it with verified := d } today ≤ age { it with verified := 0 } today := by
  unfold age best imax cand maxDay
  simp only
  repeat' split
  all_goals omega

/-- Using an item in a kept answer never makes it older. -/
theorem use_never_ages (it : Item) (today d : Int) :
    age { it with used := d } today ≤ age { it with used := 0 } today := by
  unfold age best imax cand maxDay
  simp only
  repeat' split
  all_goals omega

set_option maxHeartbeats 2000000 in
/-- A later verification date (not in the future) never makes an item older. -/
theorem later_verify_never_ages (it : Item) (today d : Int) (h : it.verified ≤ d) (hd : d ≤ today) :
    age { it with verified := d } today ≤ age it today := by
  unfold age best imax cand maxDay
  simp only
  repeat' split
  all_goals omega

/-- With today in range, verifying today gives age 0. -/
theorem verified_today_is_fresh (it : Item) (today : Int) (h1 : 1 ≤ today) (h2 : today ≤ maxDay) :
    age { it with verified := today } today = 0 := by
  unfold age best imax cand
  unfold maxDay at *
  simp only
  repeat' split
  all_goals omega

/-- An item with no usable date is as old as it gets. -/
theorem no_date_is_oldest (it : Item) (today : Int)
    (hc : it.created < 1 ∨ today < it.created)
    (hv : it.verified < 1 ∨ today < it.verified)
    (hu : it.used < 1 ∨ today < it.used) :
    age it today = maxDay := by
  unfold age best imax cand maxDay
  repeat' split
  all_goals omega

/-! ## Tiers -/

/-- Superseded and retired items are always masked. -/
theorem not_active_masked (kp : KindPolicy) (it : Item) (today : Int)
    (h : it.status ≠ .active) : tier kp it today = .masked := by
  unfold tier; simp [h]

/-- Only non-active items are masked. -/
theorem masked_iff (kp : KindPolicy) (it : Item) (today : Int) :
    tier kp it today = .masked ↔ it.status ≠ .active := by
  unfold tier tierOfAge
  repeat' split
  all_goals simp_all

/-- Pinned kinds never decay: an active pinned item is Hot on every day. -/
theorem pinned_always_hot (kp : KindPolicy) (it : Item) (today : Int)
    (ha : it.status = .active) (hp : kp.pinned = true) : tier kp it today = .hot := by
  unfold tier; simp [ha, hp]

/-- A pinned item is never queued for re-check. -/
theorem pinned_never_due (kp : KindPolicy) (it : Item) (today : Int)
    (hp : kp.pinned = true) : dueForRecheck kp it today = false := by
  unfold dueForRecheck tier
  repeat' split
  all_goals simp_all

/-- Tiers only get worse with age. -/
theorem tier_monotone_in_age (kp : KindPolicy) (a b : Int) (hab : a ≤ b) : (tierOfAge kp a).rank ≤ (tierOfAge kp b).rank := by
  unfold tierOfAge
  repeat' split
  all_goals simp [Tier.rank]
  all_goals omega

/-- Verifying never moves an item to a worse tier. -/
theorem verify_never_worse_tier (kp : KindPolicy) (it : Item) (today d : Int) :
    (tier kp { it with verified := d } today).rank ≤
      (tier kp { it with verified := 0 } today).rank := by
  have h := verify_never_ages it today d
  have m := tier_monotone_in_age kp _ _ h
  unfold tier
  simp only
  repeat' split
  all_goals first | exact Nat.le_refl _ | exact m | simp_all

/-- Using an item never moves it to a worse tier. -/
theorem use_never_worse_tier (kp : KindPolicy) (it : Item) (today d : Int) :
    (tier kp { it with used := d } today).rank ≤
      (tier kp { it with used := 0 } today).rank := by
  have h := use_never_ages it today d
  have m := tier_monotone_in_age kp _ _ h
  unfold tier
  simp only
  repeat' split
  all_goals first | exact Nat.le_refl _ | exact m | simp_all

/-- Decay makes work, it never deletes: due for re-check exactly when Cold. -/
theorem due_iff_cold (kp : KindPolicy) (it : Item) (today : Int) :
    dueForRecheck kp it today = true ↔ tier kp it today = .cold := by
  unfold dueForRecheck; simp

/-- A fresh active item (age 0) of a valid non-pinned kind is Hot. -/
theorem fresh_is_hot (kp : KindPolicy) (h0 : 0 ≤ kp.hot) : tierOfAge kp 0 = .hot := by
  unfold tierOfAge; simp [h0]

/-! ## Unknown kinds get the strictest policy -/

theorem imin_le_left (a b : Int) : imin a b ≤ a := by unfold imin; split <;> omega
theorem imin_le_right (a b : Int) : imin a b ≤ b := by unfold imin; split <;> omega

/-- Folding `strictStep` only lowers each number. -/
theorem fold_le_init (rest : List KindPolicy) (s : KindPolicy) :
    (rest.foldl strictStep s).halfLife ≤ s.halfLife ∧
    (rest.foldl strictStep s).hot ≤ s.hot ∧
    (rest.foldl strictStep s).warm ≤ s.warm := by
  induction rest generalizing s with
  | nil => simp
  | cons k t ih =>
    have h := ih (strictStep s k)
    have a := imin_le_left s.halfLife k.halfLife
    have b := imin_le_left s.hot k.hot
    have c := imin_le_left s.warm k.warm
    simp only [List.foldl_cons]
    have e1 : (strictStep s k).halfLife = imin s.halfLife k.halfLife := rfl
    have e2 : (strictStep s k).hot = imin s.hot k.hot := rfl
    have e3 : (strictStep s k).warm = imin s.warm k.warm := rfl
    refine ⟨?_, ?_, ?_⟩ <;> omega

/-- The fold is at or below every member of the list. -/
theorem fold_le_mem (rest : List KindPolicy) (s kp : KindPolicy) (hm : kp ∈ rest) :
    (rest.foldl strictStep s).halfLife ≤ kp.halfLife ∧
    (rest.foldl strictStep s).hot ≤ kp.hot ∧
    (rest.foldl strictStep s).warm ≤ kp.warm := by
  induction rest generalizing s with
  | nil => simp at hm
  | cons k t ih =>
    simp only [List.foldl_cons]
    rcases List.mem_cons.mp hm with rfl | ht
    · have h := fold_le_init t (strictStep s kp)
      have a := imin_le_right s.halfLife kp.halfLife
      have b := imin_le_right s.hot kp.hot
      have c := imin_le_right s.warm kp.warm
      have e1 : (strictStep s kp).halfLife = imin s.halfLife kp.halfLife := rfl
      have e2 : (strictStep s kp).hot = imin s.hot kp.hot := rfl
      have e3 : (strictStep s kp).warm = imin s.warm kp.warm := rfl
      refine ⟨?_, ?_, ?_⟩ <;> omega
    · exact ih (strictStep s k) ht

/-- An unknown kind can never look fresher than a known non-pinned kind:
its half-life, Hot days and Warm days are at or below each of theirs. -/
theorem strict_is_strictest (ks : List KindPolicy) (kp : KindPolicy)
    (hm : kp ∈ ks) (hp : kp.pinned = false) :
    (strictOf ks).halfLife ≤ kp.halfLife ∧
    (strictOf ks).hot ≤ kp.hot ∧
    (strictOf ks).warm ≤ kp.warm := by
  have hf : kp ∈ ks.filter (fun k => !k.pinned) := by
    simp [List.mem_filter, hm, hp]
  unfold strictOf
  split
  · rename_i heq; rw [heq] at hf; simp at hf
  · rename_i k rest heq
    rw [heq] at hf
    rcases List.mem_cons.mp hf with rfl | ht
    · exact fold_le_init rest kp
    · exact fold_le_mem rest k kp ht

/-- The strictest policy is never pinned, so unknown kinds always decay. -/
theorem fold_not_pinned (rest : List KindPolicy) (s : KindPolicy) (hs : s.pinned = false) :
    (rest.foldl strictStep s).pinned = false := by
  induction rest generalizing s with
  | nil => simpa using hs
  | cons k t ih => simp only [List.foldl_cons]; exact ih _ rfl

theorem strict_not_pinned (ks : List KindPolicy) : (strictOf ks).pinned = false := by
  unfold strictOf
  split
  · rfl
  · rename_i k rest heq
    have hk : k ∈ ks.filter (fun k => !k.pinned) := by rw [heq]; simp
    have : k.pinned = false := by
      have := (List.mem_filter.mp hk).2; simpa using this
    exact fold_not_pinned rest k this

/-- Invariant kept by the fold: the bounds a valid non-pinned kind needs. -/
def Bounds (k : KindPolicy) : Prop :=
  1 ≤ k.halfLife ∧ k.halfLife ≤ maxDay ∧ 0 ≤ k.hot ∧ k.hot ≤ k.warm ∧ k.warm ≤ maxDay

theorem strictStep_bounds (s k : KindPolicy) (hs : Bounds s) (hk : Bounds k) :
    Bounds (strictStep s k) := by
  unfold Bounds strictStep imin at *
  simp only
  repeat' split
  all_goals omega

theorem fold_bounds (rest : List KindPolicy) (s : KindPolicy) (hs : Bounds s)
    (hr : ∀ k ∈ rest, Bounds k) : Bounds (rest.foldl strictStep s) := by
  induction rest generalizing s with
  | nil => simpa using hs
  | cons k t ih =>
    simp only [List.foldl_cons]
    exact ih _ (strictStep_bounds s k hs (hr k (by simp))) (fun x hx => hr x (by simp [hx]))

/-- If every kind in the policy is valid, the policy used for unknown kinds is valid too. -/
theorem strict_valid (ks : List KindPolicy) (hv : ∀ k ∈ ks, k.Valid) : (strictOf ks).Valid := by
  have hb : ∀ k ∈ ks.filter (fun k => !k.pinned), Bounds k := by
    intro k hk
    have hk' := List.mem_filter.mp hk
    have hp : k.pinned = false := by simpa using hk'.2
    rcases hv k hk'.1 with h | h
    · rw [hp] at h; cases h
    · exact h
  unfold strictOf
  split
  · right; unfold maxDay; simp
  · rename_i k rest heq
    rw [heq] at hb
    right
    exact fold_bounds rest k (hb k (by simp)) (fun x hx => hb x (by simp [hx]))

/-! ## Strength and rank: whole half-lives -/

/-- More age never means fewer halvings (strength never grows with age). -/
theorem halvings_monotone (kp : KindPolicy) (a b : Int) (hab : a ≤ b) (hh : 1 ≤ kp.halfLife) :
    halvings kp a ≤ halvings kp b := by
  unfold halvings
  have h : a / kp.halfLife ≤ b / kp.halfLife := Int.ediv_le_ediv (by omega) hab
  omega

/-- A fresh item has full strength (no halvings). -/
theorem halvings_zero (kp : KindPolicy) : halvings kp 0 = 0 := by
  unfold halvings; simp

theorem two_pow_pos (n : Nat) : 1 ≤ 2 ^ n := Nat.one_le_two_pow

theorem two_pow_mono {n m : Nat} (h : n ≤ m) : 2 ^ n ≤ 2 ^ m :=
  Nat.pow_le_pow_right (by decide) h

/-- Strength is bounded: the factor is at most 1 (`num ≤ den`). -/
theorem factor_le_one (fn fd n : Nat) (hf : fn ≤ fd) :
    factorNum fn fd n ≤ factorDen fd n := by
  unfold factorNum factorDen
  have hp := two_pow_pos n
  have h1 : fd - fn ≤ (fd - fn) * 2 ^ n := Nat.le_mul_of_pos_right _ hp
  have h2 : fd * 2 ^ n = fn * 2 ^ n + (fd - fn) * 2 ^ n := by
    rw [← Nat.add_mul]; congr 1; omega
  omega

/-- Decay can never take rank below the floor: `fn/fd ≤ num/den`, cross-multiplied. -/
theorem factor_ge_floor (fn fd n : Nat) :
    fn * factorDen fd n ≤ factorNum fn fd n * fd := by
  unfold factorNum factorDen
  rw [Nat.add_mul]
  have h : fn * (fd * 2 ^ n) = fn * 2 ^ n * fd := by
    rw [Nat.mul_comm fd, Nat.mul_assoc]
  omega

/-- Rank never grows with age: more halvings give a factor that is no larger
(`num m / den m ≤ num n / den n` for `n ≤ m`, cross-multiplied). -/
theorem factor_antitone (fn fd n m : Nat) (hnm : n ≤ m) :
    factorNum fn fd m * factorDen fd n ≤ factorNum fn fd n * factorDen fd m := by
  unfold factorNum factorDen
  have hp := two_pow_mono hnm
  generalize 2 ^ n = p at *
  generalize 2 ^ m = q at *
  generalize fd - fn = c at *
  rw [Nat.add_mul, Nat.add_mul]
  have e : fn * q * (fd * p) = fn * p * (fd * q) := by
    simp only [Nat.mul_comm, Nat.mul_left_comm]
  have i : c * (fd * p) ≤ c * (fd * q) :=
    Nat.mul_le_mul_left c (Nat.mul_le_mul_left fd hp)
  omega

/-- With no halvings the factor is exactly 1: a fresh item keeps its full rank. -/
theorem factor_fresh (fn fd : Nat) (hf : fn ≤ fd) : factorNum fn fd 0 = factorDen fd 0 := by
  unfold factorNum factorDen; simp; omega

/-- Rank stays between floor × relevance and relevance, for any relevance `r ≥ 0`
(as `r * num / den`, cross-multiplied). -/
theorem rank_bounds (r fn fd n : Nat) (hf : fn ≤ fd) :
    r * fn * factorDen fd n ≤ r * factorNum fn fd n * fd ∧
    r * factorNum fn fd n ≤ r * factorDen fd n := by
  constructor
  · rw [Nat.mul_assoc, Nat.mul_assoc]
    exact Nat.mul_le_mul_left r (factor_ge_floor fn fd n)
  · exact Nat.mul_le_mul_left r (factor_le_one fn fd n hf)

/-- End to end: verifying an item never lowers its discrete rank factor. -/
theorem verify_never_lowers_rank (kp : KindPolicy) (it : Item) (today d : Int) (fn fd : Nat)
    (hh : 1 ≤ kp.halfLife) :
    factorNum fn fd (halvings kp (age { it with verified := 0 } today)) *
        factorDen fd (halvings kp (age { it with verified := d } today)) ≤
      factorNum fn fd (halvings kp (age { it with verified := d } today)) *
        factorDen fd (halvings kp (age { it with verified := 0 } today)) :=
  factor_antitone fn fd _ _ (halvings_monotone kp _ _ (verify_never_ages it today d) hh)

/-- End to end: using an item never lowers its discrete rank factor. -/
theorem use_never_lowers_rank (kp : KindPolicy) (it : Item) (today d : Int) (fn fd : Nat)
    (hh : 1 ≤ kp.halfLife) :
    factorNum fn fd (halvings kp (age { it with used := 0 } today)) *
        factorDen fd (halvings kp (age { it with used := d } today)) ≤
      factorNum fn fd (halvings kp (age { it with used := d } today)) *
        factorDen fd (halvings kp (age { it with used := 0 } today)) :=
  factor_antitone fn fd _ _ (halvings_monotone kp _ _ (use_never_ages it today d) hh)

/-! ## Strength and rank: any strength that never grows with age

`f a` is the strength at age `a` on a scale `0 .. S` (so `S` means 1.0), and the
floor is `F` on the same scale. The rank factor on the scale `S * S` is
`F * S + (S - F) * f a`. Nothing here depends on the half-life formula, so it
covers the floating point `Exp2` strength as long as that is non-increasing
and stays in `[0, 1]`, which the diff test checks on the Go code. -/

def absFactor (S F : Nat) (f : Nat → Nat) (a : Nat) : Nat := F * S + (S - F) * f a

theorem abs_factor_le_one (S F : Nat) (f : Nat → Nat) (a : Nat)
    (hF : F ≤ S) (hb : ∀ x, f x ≤ S) : absFactor S F f a ≤ S * S := by
  unfold absFactor
  have h1 : (S - F) * f a ≤ (S - F) * S := Nat.mul_le_mul_left _ (hb a)
  have h2 : S * S = F * S + (S - F) * S := by
    rw [← Nat.add_mul]; congr 1; omega
  omega

theorem abs_factor_ge_floor (S F : Nat) (f : Nat → Nat) (a : Nat) :
    F * S ≤ absFactor S F f a := by
  unfold absFactor; omega

theorem abs_factor_antitone (S F : Nat) (f : Nat → Nat) (a b : Nat) (hab : a ≤ b)
    (hf : ∀ x y, x ≤ y → f y ≤ f x) : absFactor S F f b ≤ absFactor S F f a := by
  unfold absFactor
  have := Nat.mul_le_mul_left (S - F) (hf a b hab)
  omega

theorem abs_factor_fresh (S F : Nat) (f : Nat → Nat) (hF : F ≤ S) (h0 : f 0 = S) :
    absFactor S F f 0 = S * S := by
  unfold absFactor
  rw [h0, ← Nat.add_mul]; congr 1; omega

end Decay
