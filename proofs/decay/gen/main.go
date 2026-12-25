// gen writes random decay cases with the Go answers, one TSV line each, for
// the Lean diff test. Test tool only; it is not part of the memory module.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"

	"github.com/Conuco-Tech/conucos-coa/decay"
)

func day(r *rand.Rand, today int64) int64 {
	switch r.IntN(12) {
	case 0:
		return 0
	case 1:
		return -r.Int64N(1000) - 1
	case 2:
		return decay.MaxDay + r.Int64N(1000)
	case 3:
		return today + r.Int64N(5) // today or just after
	case 4:
		return r.Int64N(decay.MaxDay + 1)
	case 5:
		return math.MinInt64 + r.Int64N(3)
	case 6:
		return math.MaxInt64 - r.Int64N(3)
	default:
		d := today - r.Int64N(4000)
		return d
	}
}

func kp(r *rand.Rand) decay.KindPolicy {
	if r.IntN(4) == 0 {
		return decay.KindPolicy{Pinned: true, HalfLifeDays: r.Int64N(50) - 10, HotDays: r.Int64N(50) - 10, WarmDays: r.Int64N(50) - 10}
	}
	var h, hot, warm int64
	switch r.IntN(4) {
	case 0:
		h, hot = 1+r.Int64N(5), r.Int64N(5)
		warm = hot + r.Int64N(5)
	case 1:
		h = 1 + r.Int64N(decay.MaxDay)
		hot = r.Int64N(decay.MaxDay + 1)
		warm = hot + r.Int64N(decay.MaxDay-hot+1)
	default:
		h, hot = 1+r.Int64N(800), r.Int64N(800)
		warm = hot + r.Int64N(2500)
	}
	return decay.KindPolicy{HalfLifeDays: h, HotDays: hot, WarmDays: warm}
}

func rel(r *rand.Rand) float64 {
	switch r.IntN(14) {
	case 0:
		return 0
	case 1:
		return -r.Float64()
	case 2:
		return math.NaN()
	case 3:
		return math.Inf(1)
	case 4:
		return math.Inf(-1)
	case 5:
		return math.SmallestNonzeroFloat64
	case 6:
		return math.MaxFloat64
	case 7:
		return r.Float64() * 1e6
	default:
		return r.Float64()
	}
}

func main() {
	n := flag.Int("n", 1000000, "cases")
	seed := flag.Uint64("seed", 20261222, "seed")
	out := flag.String("o", "cases.tsv", "output file")
	flag.Parse()
	r := rand.New(rand.NewPCG(*seed, 0x636f6e75636f))
	f, err := os.Create(*out)
	if err != nil {
		panic(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	for i := 0; i < *n; i++ {
		var p decay.Policy
		for k := range p.Kinds {
			p.Kinds[k] = kp(r)
		}
		switch r.IntN(6) {
		case 0:
			p.Floor = 0
		case 1:
			p.Floor = 1
		case 2:
			p.Floor = 0.5
		default:
			p.Floor = r.Float64()
		}
		if !p.Valid() {
			panic("generator made an invalid policy")
		}
		var today int64
		switch r.IntN(10) {
		case 0:
			today = -r.Int64N(10)
		case 1:
			today = decay.MaxDay + r.Int64N(3)
		case 2:
			today = r.Int64N(5)
		default:
			today = 1 + r.Int64N(40000)
		}
		it := decay.Item{
			Kind:        decay.Kind(r.IntN(11) - 2),  // -2..8: known and unknown kinds
			Status:      decay.Status(r.IntN(5)) % 4, // 0..3: includes an unknown status
			CreatedDay:  day(r, today),
			VerifiedDay: day(r, today),
			UsedDay:     day(r, today),
		}
		if r.IntN(3) > 0 {
			it.Status = decay.Active
		}
		rv := rel(r)
		for _, k := range p.Kinds {
			b := 0
			if k.Pinned {
				b = 1
			}
			fmt.Fprintf(w, "%d\t%d\t%d\t%d\t", b, k.HalfLifeDays, k.HotDays, k.WarmDays)
		}
		due := 0
		if decay.DueForRecheck(p, it, today) {
			due = 1
		}
		fmt.Fprintf(w, "%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n",
			math.Float64bits(p.Floor), int(it.Kind), int(it.Status),
			it.CreatedDay, it.VerifiedDay, it.UsedDay, today, math.Float64bits(rv),
			decay.Age(it, today), int(decay.TierOf(p, it, today)),
			math.Float64bits(decay.Strength(p, it, today)),
			math.Float64bits(decay.Rank(p, rv, it, today)), due)
	}
	if err := w.Flush(); err != nil {
		panic(err)
	}
	f.Close()
}
