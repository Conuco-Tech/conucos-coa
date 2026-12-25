// Package decay scores how much a memory item should still count.
//
// Version 0.2.1 (2026-12-22). Pure functions, no I/O, no clock: the caller
// passes "today". The record (the Brain) is never changed by decay; decay
// only moves an item between search tiers and scales its rank.
//
// Rules of the model:
//   - An item's age is whole days since it was last confirmed. "Confirmed"
//     is the latest of created, verified by a reviewer, or used in an answer
//     that was kept. Dates in the future are ignored, so a bad date can never
//     make an item look fresh.
//   - Tiers are decided on whole days only (integer compare), so they are
//     exact and can be proved in Lean: Hot up to HotDays, Warm up to
//     WarmDays, Cold after that.
//   - Pinned kinds (standing rules, guardrails) never decay. They leave only
//     when something supersedes them.
//   - A superseded or retired item is Masked and ranks 0.
//   - Rank = relevance * factor, factor in [Floor, 1]. Strength halves every
//     HalfLifeDays. With Floor 0.5 age can cost an item at most half its
//     rank. Floating point is used for Rank only.
//
// 0.2.0 changes (review against the Lean model): integer tier cutoffs, future
// dates ignored, day values bounded, rank factor clamped, non-finite
// relevance rejected.
//
// 0.2.1 changes (outside review r1): scoring is safe on a policy that was
// never checked with Valid (Floor clamped to [0,1], half-life at least one
// day); day 0 means "never" for all three dates.
package decay

import "math"

// Kind is the type of memory item. The list is fixed on purpose.
type Kind int

const (
	Rule      Kind = iota // standing rule: pinned
	Guardrail             // guardrail: pinned
	Lesson                // lesson learned
	Knowledge             // verified knowledge card
	Session               // working memory of one member or session
	Chunk                 // raw source chunk
	kindCount
)

// Status of an item in the record.
type Status int

const (
	Active Status = iota
	Superseded
	Retired
)

// Tier is where an item is searched.
type Tier int

const (
	Hot    Tier = iota // preload and first-pass search
	Warm               // normal search
	Cold               // only on request; queued for re-check
	Masked             // superseded or retired: never returned by default
)

// MaxDay bounds every day value (about 27,000 years). A usable date is in
// [1, MaxDay]; 0 means "never" and anything else is treated as a bad value.
const MaxDay int64 = 10_000_000

// KindPolicy holds the numbers for one kind, all in whole days.
type KindPolicy struct {
	Pinned       bool  // never decays
	HalfLifeDays int64 // rank strength halves every this many days
	HotDays      int64 // age <= HotDays is Hot
	WarmDays     int64 // age <= WarmDays is Warm, older is Cold
}

// Policy holds the tunable numbers. The zero value is not valid; use Default.
type Policy struct {
	Kinds [kindCount]KindPolicy
	Floor float64 // share of rank that decay cannot remove, in [0,1]
}

// Default is the starting policy: Hot for one half-life, Warm for three.
// The numbers are first guesses to tune on the lookup log; the tests hold
// for any valid policy.
func Default() Policy {
	var p Policy
	p.Kinds[Rule] = KindPolicy{Pinned: true}
	p.Kinds[Guardrail] = KindPolicy{Pinned: true}
	p.Kinds[Lesson] = KindPolicy{HalfLifeDays: 180, HotDays: 180, WarmDays: 540}
	p.Kinds[Knowledge] = KindPolicy{HalfLifeDays: 365, HotDays: 365, WarmDays: 1095}
	p.Kinds[Session] = KindPolicy{HalfLifeDays: 14, HotDays: 14, WarmDays: 42}
	p.Kinds[Chunk] = KindPolicy{HalfLifeDays: 365, HotDays: 365, WarmDays: 1095}
	p.Floor = 0.5
	return p
}

// Flat is the policy that leaves age out: every kind is pinned and the
// floor is 1, so the rank of an active item is its relevance, whatever its
// dates and kind. Superseded and retired items stay masked. Use it when
// the record itself says what is current and the layer must add no
// judgement of its own.
func Flat() Policy {
	var p Policy
	for i := range p.Kinds {
		p.Kinds[i] = KindPolicy{Pinned: true}
	}
	p.Floor = 1
	return p
}

// Valid reports whether the policy numbers make sense.
func (p Policy) Valid() bool {
	if !(p.Floor >= 0 && p.Floor <= 1) {
		return false
	}
	for _, k := range p.Kinds {
		if k.Pinned {
			continue
		}
		if k.HalfLifeDays < 1 || k.HalfLifeDays > MaxDay ||
			k.HotDays < 0 || k.WarmDays < k.HotDays || k.WarmDays > MaxDay {
			return false
		}
	}
	return true
}

// Item is the part of a memory record that decay needs. Days are whole days
// on any shared calendar (for example days since 1970-01-01 UTC), starting
// at 1. A 0 in any date field means "never" or "unknown".
type Item struct {
	Kind        Kind
	Status      Status
	CreatedDay  int64
	VerifiedDay int64
	UsedDay     int64
}

// kindPolicy returns the policy for a kind. An unknown kind gets the
// strictest non-pinned numbers in the policy, so a bad record can never look
// fresher than a good one. If every kind is pinned there are no such
// numbers, and an unknown kind gets the strictest possible ones (one-day
// half-life, Cold after day 0).
func kindPolicy(p Policy, k Kind) KindPolicy {
	if k >= 0 && k < kindCount {
		return p.Kinds[k]
	}
	strict := KindPolicy{HalfLifeDays: 1}
	first := true
	for _, kp := range p.Kinds {
		if kp.Pinned {
			continue
		}
		if first {
			strict, first = kp, false
			continue
		}
		if kp.HalfLifeDays < strict.HalfLifeDays {
			strict.HalfLifeDays = kp.HalfLifeDays
		}
		if kp.HotDays < strict.HotDays {
			strict.HotDays = kp.HotDays
		}
		if kp.WarmDays < strict.WarmDays {
			strict.WarmDays = kp.WarmDays
		}
	}
	return strict
}

// Age returns whole days since the item was last confirmed, in [0, MaxDay].
// Dates after today or outside [1, MaxDay] are ignored. If no usable date is
// left, or today itself is out of range, the age is MaxDay (as old as it
// gets), so the item goes Cold and is queued for re-check.
func Age(it Item, today int64) int64 {
	if today < 0 || today > MaxDay {
		return MaxDay
	}
	best := int64(-1)
	for _, d := range [3]int64{it.CreatedDay, it.VerifiedDay, it.UsedDay} {
		if d >= 1 && d <= today && d > best {
			best = d
		}
	}
	if best < 0 {
		return MaxDay
	}
	return today - best
}

// TierOf places an item in a search tier using integer compares only.
func TierOf(p Policy, it Item, today int64) Tier {
	if it.Status != Active {
		return Masked
	}
	kp := kindPolicy(p, it.Kind)
	if kp.Pinned {
		return Hot
	}
	age := Age(it, today)
	switch {
	case age <= kp.HotDays:
		return Hot
	case age <= kp.WarmDays:
		return Warm
	default:
		return Cold
	}
}

// Strength returns a value in [0,1]: 1 when just confirmed, halving every
// half-life. Used for Rank only; tiers do not depend on it.
func Strength(p Policy, it Item, today int64) float64 {
	if it.Status != Active {
		return 0
	}
	kp := kindPolicy(p, it.Kind)
	if kp.Pinned {
		return 1
	}
	h := kp.HalfLifeDays
	if h < 1 {
		h = 1 // unchecked policy: decay as fast as allowed, never divide by zero
	}
	s := math.Exp2(-float64(Age(it, today)) / float64(h))
	if !(s >= 0) {
		return 0
	}
	if s > 1 {
		return 1
	}
	return s
}

// Rank scales a relevance score from search by strength. Masked items, and
// relevance that is not a finite positive number, rank 0. The result is
// always in [0, relevance], even for a policy that fails Valid.
func Rank(p Policy, relevance float64, it Item, today int64) float64 {
	if it.Status != Active || !(relevance > 0) || math.IsInf(relevance, 0) {
		return 0
	}
	floor := p.Floor
	if !(floor >= 0) {
		floor = 0 // NaN or negative in an unchecked policy
	}
	if floor > 1 {
		floor = 1
	}
	f := floor + (1-floor)*Strength(p, it, today)
	if f < floor {
		f = floor
	}
	if f > 1 {
		f = 1
	}
	return relevance * f
}

// DueForRecheck reports whether an active item has gone Cold and should be
// queued for a reviewer to verify again or retire. Decay makes work; it
// never deletes.
func DueForRecheck(p Policy, it Item, today int64) bool {
	return TierOf(p, it, today) == Cold
}
