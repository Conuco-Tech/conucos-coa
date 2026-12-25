package decay

import (
	"math"
	"math/rand"
	"testing"
)

func randDay(r *rand.Rand, base int64) int64 {
	switch r.Intn(12) {
	case 0:
		return 0
	case 1:
		return -int64(r.Intn(1000)) - 1
	case 2:
		return math.MaxInt64 - int64(r.Intn(5))
	case 3:
		return math.MinInt64 + int64(r.Intn(5))
	case 4:
		return MaxDay + int64(r.Intn(10))
	}
	return base + int64(r.Intn(3000))
}

func randItem(r *rand.Rand) Item {
	c := int64(1 + r.Intn(40000))
	return Item{
		Kind:        Kind(r.Intn(int(kindCount)+3) - 1),
		Status:      Status(r.Intn(3)),
		CreatedDay:  randDay(r, c),
		VerifiedDay: randDay(r, c),
		UsedDay:     randDay(r, c),
	}
}

func randPolicy(r *rand.Rand) Policy {
	p := Default()
	for k := Lesson; k < kindCount; k++ {
		h := int64(1 + r.Intn(2000))
		hot := int64(r.Intn(3000))
		p.Kinds[k] = KindPolicy{HalfLifeDays: h, HotDays: hot, WarmDays: hot + int64(r.Intn(3000))}
	}
	p.Floor = r.Float64()
	if r.Intn(20) == 0 {
		p.Floor = float64(r.Intn(2))
	}
	return p
}

const rounds = 300000

func TestProperties(t *testing.T) {
	r := rand.New(rand.NewSource(20261222))
	for i := 0; i < rounds; i++ {
		p := randPolicy(r)
		if !p.Valid() {
			t.Fatalf("generated invalid policy %+v", p)
		}
		it := randItem(r)
		today := randDay(r, 1+int64(r.Intn(45000)))
		age := Age(it, today)
		s := Strength(p, it, today)
		tr := TierOf(p, it, today)

		// 1. Age and strength are bounded.
		if age < 0 || age > MaxDay {
			t.Fatalf("age out of range: %d %+v today %d", age, it, today)
		}
		if !(s >= 0 && s <= 1) {
			t.Fatalf("strength out of range: %v %+v", s, it)
		}
		// 2. A later day never makes an item fresher (while the day is valid).
		if today >= 0 && today < MaxDay-600 {
			later := today + int64(1+r.Intn(500))
			if Strength(p, it, later) > s || TierOf(p, it, later) < tr {
				// A date that was in the future can become usable later;
				// that is the only allowed way to get fresher.
				if Age(it, later) >= age {
					t.Fatalf("fresher with age alone: %+v today %d later %d", it, today, later)
				}
			}
		}
		// 3. Verifying or using an item today never makes it staler.
		if today >= 1 && today <= MaxDay {
			v := it
			v.VerifiedDay = today
			u := it
			u.UsedDay = today
			for _, x := range [2]Item{v, u} {
				if Strength(p, x, today) < s || TierOf(p, x, today) > tr {
					t.Fatalf("confirm made item staler: %+v", it)
				}
			}
		}
		// 4. A date in the future never helps.
		f := it
		f.VerifiedDay = today + int64(1+r.Intn(1000))
		if today < MaxDay-2000 && today >= 0 {
			base := it
			base.VerifiedDay = 0
			if Age(f, today) != Age(base, today) {
				t.Fatalf("future date changed age: %+v today %d", it, today)
			}
		}
		rel := r.Float64() * 10
		rk := Rank(p, rel, it, today)
		if it.Status != Active {
			// 5. Superseded and retired items are masked and rank 0.
			if s != 0 || tr != Masked || rk != 0 || Rank(p, math.MaxFloat64, it, today) != 0 {
				t.Fatalf("inactive item leaked: %+v", it)
			}
		} else {
			// 6. Pinned kinds never decay.
			if (it.Kind == Rule || it.Kind == Guardrail) && (s != 1 || tr != Hot) {
				t.Fatalf("pinned kind decayed: %+v", it)
			}
			// 7. Rank stays between Floor*relevance and relevance, exactly.
			if rk > rel || rk < rel*p.Floor {
				t.Fatalf("rank outside band: rel %v rank %v floor %v", rel, rk, p.Floor)
			}
			// 8. Tier follows the integer cutoffs; Cold means re-check.
			if it.Kind >= Lesson && it.Kind < kindCount {
				kp := p.Kinds[it.Kind]
				want := Cold
				if age <= kp.HotDays {
					want = Hot
				} else if age <= kp.WarmDays {
					want = Warm
				}
				if tr != want {
					t.Fatalf("tier mismatch %v want %v", tr, want)
				}
			}
			if DueForRecheck(p, it, today) != (tr == Cold) {
				t.Fatalf("recheck flag wrong")
			}
			// 9. An unknown kind is never fresher than any known decaying kind.
			if it.Kind < 0 || it.Kind >= kindCount {
				for k := Lesson; k < kindCount; k++ {
					g := it
					g.Kind = k
					if TierOf(p, g, today) > tr || Strength(p, g, today) < s {
						t.Fatalf("unknown kind fresher than %v: %+v", k, it)
					}
				}
			}
		}
		// 10. Rank rises with relevance; bad relevance ranks 0.
		a, b := r.Float64(), r.Float64()
		if a > b {
			a, b = b, a
		}
		if Rank(p, a, it, today) > Rank(p, b, it, today) {
			t.Fatalf("rank not monotone in relevance")
		}
		for _, bad := range [4]float64{math.Inf(1), math.Inf(-1), math.NaN(), -1} {
			if Rank(p, bad, it, today) != 0 {
				t.Fatalf("bad relevance %v ranked", bad)
			}
		}
	}
}

// Scoring must stay safe on policies that were never checked with Valid.
func TestUncheckedPolicy(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	floors := []float64{math.NaN(), math.Inf(1), math.Inf(-1), -3, 7, 0, 1}
	for i := 0; i < 100000; i++ {
		var p Policy
		for k := range p.Kinds {
			p.Kinds[k] = KindPolicy{Pinned: r.Intn(3) == 0, HalfLifeDays: int64(r.Intn(5)) - 2, HotDays: int64(r.Intn(9)) - 4, WarmDays: int64(r.Intn(9)) - 4}
		}
		p.Floor = floors[r.Intn(len(floors))]
		it := randItem(r)
		today := randDay(r, 1+int64(r.Intn(45000)))
		rel := r.Float64() * 10
		s := Strength(p, it, today)
		rk := Rank(p, rel, it, today)
		if !(s >= 0 && s <= 1) || !(rk >= 0 && rk <= rel) {
			t.Fatalf("unsafe on unchecked policy: s %v rank %v rel %v floor %v", s, rk, rel, p.Floor)
		}
		if it.Status != Active && (rk != 0 || TierOf(p, it, today) != Masked) {
			t.Fatalf("inactive item leaked on unchecked policy")
		}
	}
	var allPinned Policy
	for k := range allPinned.Kinds {
		allPinned.Kinds[k].Pinned = true
	}
	unk := Item{Kind: Kind(42), CreatedDay: 10}
	if TierOf(allPinned, unk, 10) != Hot || TierOf(allPinned, unk, 11) != Cold {
		t.Fatal("unknown kind under an all-pinned policy should be strictest")
	}
}

func TestExamples(t *testing.T) {
	p := Default()
	if !p.Valid() {
		t.Fatal("default policy invalid")
	}
	k := Item{Kind: Knowledge, CreatedDay: 1000}
	if s := Strength(p, k, 1365); s != 0.5 {
		t.Fatalf("one half-life should be 0.5, got %v", s)
	}
	if TierOf(p, k, 1365) != Hot || TierOf(p, k, 1366) != Warm {
		t.Fatal("hot/warm edge wrong")
	}
	if TierOf(p, k, 2095) != Warm || !DueForRecheck(p, k, 2096) {
		t.Fatal("warm/cold edge wrong")
	}
	if Strength(p, Item{Kind: Rule, CreatedDay: 1}, MaxDay) != 1 {
		t.Fatal("rule decayed")
	}
	future := Item{Kind: Knowledge, CreatedDay: 1000, VerifiedDay: 9000}
	if Age(future, 3000) != 2000 || TierOf(p, future, 3000) != Cold {
		t.Fatal("future verify date should be ignored")
	}
	if Age(Item{Kind: Lesson}, 500) != MaxDay {
		t.Fatal("item with no usable date should be as old as it gets")
	}
	bad := Item{Kind: Kind(99), CreatedDay: 1000}
	if TierOf(p, bad, 1014) != Hot || TierOf(p, bad, 1015) != Warm || Strength(p, bad, 1014) != 0.5 {
		t.Fatal("unknown kind should use the strictest numbers")
	}
	var zero Policy
	if zero.Valid() {
		t.Fatal("zero policy must be invalid")
	}
	nan := Default()
	nan.Floor = math.NaN()
	if nan.Valid() {
		t.Fatal("NaN floor must be invalid")
	}
}

// Flat leaves age out: an active item ranks at its relevance whatever its
// kind and dates, and an item that is not active is still masked.
func TestFlat(t *testing.T) {
	p := Flat()
	if !p.Valid() {
		t.Fatal("Flat is not valid")
	}
	for k := Kind(-2); k <= kindCount+1; k++ {
		for _, day := range []int64{0, 1, 5, 20000, MaxDay, -3} {
			for _, today := range []int64{20000, 0, MaxDay + 5} {
				it := Item{Kind: k, Status: Active, CreatedDay: day}
				if r := Rank(p, 0.7, it, today); r != 0.7 {
					t.Fatalf("kind %d day %d today %d: rank %v", k, day, today, r)
				}
				if tr := TierOf(p, it, today); tr == Masked {
					t.Fatalf("active item masked")
				}
				for _, st := range []Status{Superseded, Retired} {
					it.Status = st
					if Rank(p, 0.7, it, today) != 0 || TierOf(p, it, today) != Masked {
						t.Fatalf("status %d not masked", st)
					}
				}
			}
		}
	}
}
