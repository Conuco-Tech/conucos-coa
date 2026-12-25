package recall

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

const today = 20600

func engine(t *testing.T, links bool) *Engine {
	t.Helper()
	f, err := os.Open("../testdata/sample.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	items, err := record.Load(f)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New("gen-test", items, links, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func ids(r Response) []string {
	var out []string
	for _, o := range r.Items {
		out = append(out, o.ID)
	}
	return out
}

func has(r Response, id string) bool {
	for _, o := range r.Items {
		if o.ID == id {
			return true
		}
	}
	return false
}

func ask(t *testing.T, e *Engine, a gate.Audience, i router.Intent, text string, budget int) Response {
	t.Helper()
	r, err := e.Recall(Request{Caller: "test", Audience: a, Intent: i, Text: text, BudgetTokens: budget}, today)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAudienceGate(t *testing.T) {
	e := engine(t, true)
	for _, i := range []router.Intent{router.Fact, router.MultiHop, router.History, router.Rules} {
		pub := ask(t, e, gate.Public, i, "keyword ranking BM25 tuning card", 5000)
		par := ask(t, e, gate.Partner, i, "keyword ranking BM25 tuning card", 5000)
		in := ask(t, e, gate.Internal, i, "keyword ranking BM25 tuning card", 5000)
		if has(pub, "K-3") || has(pub, "K-5") || has(par, "K-5") {
			t.Fatalf("%s: gated item leaked: public %v partner %v", i, ids(pub), ids(par))
		}
		if i == router.MultiHop {
			// A walk keeps only its three best visible start items, so a wider
			// audience can start elsewhere. The no-leak check above still holds.
			continue
		}
		for _, o := range pub.Items {
			if !has(par, o.ID) {
				t.Fatalf("%s: partner lost %s that public sees", i, o.ID)
			}
		}
		for _, o := range par.Items {
			if !has(in, o.ID) {
				t.Fatalf("%s: internal lost %s that partner sees", i, o.ID)
			}
		}
	}
	in := ask(t, e, gate.Internal, router.Fact, "keyword ranking tuning card", 5000)
	if !has(in, "K-3") || !has(in, "K-5") {
		t.Fatalf("internal should see internal and unknown items: %v", ids(in))
	}
}

func TestMaskedOnlyInHistory(t *testing.T) {
	e := engine(t, true)
	q := "small code changes pushed without review"
	if r := ask(t, e, gate.Internal, router.Fact, q, 5000); has(r, "SR-2") {
		t.Fatalf("superseded rule returned for fact: %v", ids(r))
	}
	if r := ask(t, e, gate.Internal, router.Rules, q, 5000); has(r, "SR-2") || !has(r, "SR-1") {
		t.Fatalf("rules route wrong: %v", ids(r))
	}
	h := ask(t, e, gate.Internal, router.History, q, 5000)
	if !has(h, "SR-2") {
		t.Fatalf("history should include the superseded rule: %v", ids(h))
	}
	for _, o := range h.Items {
		if o.ID == "SR-2" && (o.Tier != "masked" || o.Status != "superseded") {
			t.Fatalf("superseded rule not marked: tier %q status %q", o.Tier, o.Status)
		}
		if o.ID != "SR-2" && o.Status != "" {
			t.Fatalf("active item %s carries status %q", o.ID, o.Status)
		}
	}
}

func TestRulesRoute(t *testing.T) {
	e := engine(t, true)
	r := ask(t, e, gate.Public, router.Rules, "what does SR-1 say", 5000)
	if r.Route != router.RULES || r.FellBack || len(r.Items) != 1 || r.Items[0].ID != "SR-1" {
		t.Fatalf("exact rule id should use RULES: %+v", r)
	}
	r = ask(t, e, gate.Public, router.Rules, "review before push", 5000)
	if r.Route != router.SEARCH || !r.FellBack || !has(r, "SR-1") || has(r, "L-1") {
		t.Fatalf("rules fallback should search rules only: %s %v", r.Route, ids(r))
	}
}

func TestWalk(t *testing.T) {
	e := engine(t, true)
	r := ask(t, e, gate.Public, router.MultiHop, "BM25 keyword ranking", 5000)
	if r.Route != router.WALK || r.FellBack || !has(r, "K-2") || has(r, "K-3") {
		t.Fatalf("public walk wrong: %s %v", r.Route, ids(r))
	}
	hops := 0
	for _, o := range r.Items {
		if len(o.Path) == 0 || o.Path[0] == "" {
			t.Fatalf("walk item %s has no path", o.ID)
		}
		if len(o.Path) > 1 {
			hops++
		}
	}
	if hops == 0 || !has(r, "K-1") {
		t.Fatalf("walk should return the start item and at least one linked item: %v", ids(r))
	}
	in := ask(t, e, gate.Internal, router.MultiHop, "BM25 keyword ranking", 5000)
	if !has(in, "K-3") || !has(in, "K-2") {
		t.Fatalf("internal walk should hold K-2 and K-3: %v", ids(in))
	}
	no := ask(t, e, gate.Public, router.MultiHop, "small reviewed core", 5000)
	if no.Route != router.SEARCH || !no.FellBack || !has(no, "L-1") {
		t.Fatalf("walk with no links should fall back to search: %s %v", no.Route, ids(no))
	}
	off := ask(t, engine(t, false), gate.Public, router.MultiHop, "BM25 keyword ranking", 5000)
	if off.Route != router.SEARCH || !off.FellBack {
		t.Fatalf("links not ready must never walk: %s", off.Route)
	}
}

func TestDecayAndBudget(t *testing.T) {
	e := engine(t, true)
	r := ask(t, e, gate.Public, router.Fact, "BM25 keyword ranking documents", 5000)
	if len(r.Items) < 2 || r.Items[0].ID != "K-1" {
		t.Fatalf("fresh matching card should lead: %v", ids(r))
	}
	for _, o := range r.Items {
		if o.ID == "K-4" && o.Tier != "cold" {
			t.Fatalf("15-year-old card should be cold, got %s", o.Tier)
		}
	}
	sum := 0
	for i, o := range r.Items {
		sum += o.Tokens
		if i > 0 && r.Items[i-1].Rank < o.Rank {
			t.Fatal("items not in rank order")
		}
	}
	if sum != r.TokensOut {
		t.Fatal("tokens_out does not add up")
	}
	small := ask(t, e, gate.Public, router.Fact, "BM25 keyword ranking documents", r.Items[0].Tokens)
	if len(small.Items) != 1 || small.TokensOut > r.Items[0].Tokens {
		t.Fatalf("budget not respected: %v %d", ids(small), small.TokensOut)
	}
	none := ask(t, e, gate.Public, router.Fact, "zebra xylophone", 5000)
	if !none.NotFound || len(none.Items) != 0 {
		t.Fatal("no match should be not_found")
	}
}

func TestBadRequests(t *testing.T) {
	e := engine(t, true)
	bad := []Request{
		{Audience: "everyone", Intent: router.Fact, Text: "x y", BudgetTokens: 10},
		{Audience: gate.Public, Intent: "guess", Text: "x y", BudgetTokens: 10},
		{Audience: gate.Public, Intent: router.Fact, Text: "  ", BudgetTokens: 10},
		{Audience: gate.Public, Intent: router.Fact, Text: "x y", BudgetTokens: 0},
	}
	for _, b := range bad {
		if r, err := e.Recall(b, today); err == nil || len(r.Items) != 0 {
			t.Fatalf("bad request accepted: %+v", b)
		}
	}
	if _, err := New("g", nil, true, decay.Policy{}); err == nil {
		t.Fatal("invalid policy accepted")
	}
}

// With vectors, an item that shares no word with the question is still
// found by meaning, and the audience gate still applies to it.
func TestHybrid(t *testing.T) {
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25", CreatedDay: today},
		{ID: "B", Kind: "knowledge", Status: "active", Class: record.Open, Title: "unrelated words", Text: "zebra", CreatedDay: today},
		{ID: "C", Kind: "knowledge", Status: "active", Class: record.Internal, Title: "private", Text: "secret", CreatedDay: today},
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	raw := []float32{1, 0, 0, 0, 1, 0, 0, 0.9, 0.1}
	b := make([]byte, len(raw)*4)
	for i, x := range raw {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	vs, err := vector.Load(bytes.NewReader(b), 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "keyword", BudgetTokens: 1000, Vector: []float32{0, 1, 0}}
	r, err := e.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if !has(r, "A") || !has(r, "B") || has(r, "C") {
		t.Fatalf("public hybrid wrong: %v", ids(r))
	}
	q.Audience = gate.Internal
	if r, _ = e.Recall(q, today); !has(r, "C") {
		t.Fatalf("internal hybrid wrong: %v", ids(r))
	}
	q.Vector = []float32{1, 0}
	if _, err := e.Recall(q, today); err != ErrVector {
		t.Fatalf("wrong-size vector: %v", err)
	}
	q.Vector = nil
	if r, _ = e.Recall(q, today); has(r, "B") {
		t.Fatalf("keyword-only call returned a meaning hit: %v", ids(r))
	}
	short, _ := vector.Load(bytes.NewReader(b[:24]), 3, 2)
	if e.SetVectors(short) != ErrVectors {
		t.Fatal("short vector set accepted")
	}
}

// Chunks of one note give one result (the best chunk), named by its parent.
func TestOnePiecePerNote(t *testing.T) {
	items := []record.Item{
		{ID: "N", Kind: "knowledge", Status: "active", Class: record.Open, Title: "long note", Text: "alpha", CreatedDay: today},
		{ID: "N#2", Parent: "N", Kind: "knowledge", Status: "active", Class: record.Open, Title: "long note", Text: "alpha alpha beta", CreatedDay: today},
		{ID: "M", Kind: "knowledge", Status: "active", Class: record.Open, Title: "other", Text: "alpha gamma", CreatedDay: today},
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	r := ask(t, e, gate.Public, router.Fact, "alpha beta", 1000)
	if len(r.Items) != 2 || r.Items[0].ID != "N#2" || r.Items[0].Parent != "N" || r.Items[1].ID != "M" {
		t.Fatalf("got %+v", r.Items)
	}
}

type fakeNearest struct {
	vs    *vector.Set
	mode  string
	calls int
}

func (f *fakeNearest) Search(q []float32, k int) ([]vector.Hit, error) {
	f.calls++
	hits := f.vs.Search(q, k)
	switch f.mode {
	case "down":
		return nil, errors.New("index process is down")
	case "wrong score":
		hits[0].Score += 1e-9
	case "short":
		hits = hits[:1]
	case "empty":
		hits = nil
	case "wrong row":
		hits[0].Doc = 99
	}
	return hits, nil
}

// An outside index is used when its answer is confirmed; a failing one, or
// one whose rows or scores this engine's vectors do not reproduce, changes
// nothing in the result and is counted.
func TestNearestFallback(t *testing.T) {
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25", CreatedDay: today},
		{ID: "B", Kind: "knowledge", Status: "active", Class: record.Open, Title: "unrelated words", Text: "zebra", CreatedDay: today},
		{ID: "C", Kind: "knowledge", Status: "active", Class: record.Open, Title: "third", Text: "other", CreatedDay: today},
	}
	raw := []float32{1, 0, 0, 0, 1, 0, 0, 0.9, 0.1}
	b := make([]byte, len(raw)*4)
	for i, x := range raw {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "keyword", BudgetTokens: 1000, Vector: []float32{0, 1, 0}}
	var want string
	for i, mode := range []string{"none", "ok", "down", "wrong score", "wrong row", "short", "empty"} {
		e, err := New("g", items, false, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		vs, err := vector.Load(bytes.NewReader(b), 3, 3)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetVectors(vs); err != nil {
			t.Fatal(err)
		}
		f := &fakeNearest{vs: vs, mode: mode}
		if mode != "none" {
			e.SetNearest(f)
		}
		r, err := e.Recall(q, today)
		if err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprint(ids(r))
		if i == 0 {
			want = got
		}
		wantErrs := int64(0)
		if i >= 2 {
			wantErrs = 1
		}
		if got != want || e.NearestErrors() != wantErrs || (mode != "none" && f.calls != 1) {
			t.Fatalf("%s: got %s want %s, errors %d, calls %d", mode, got, want, e.NearestErrors(), f.calls)
		}
	}
}

// The keyword share moves the fused score between the two lists, and a list
// with no weight adds no candidates.
func TestKeywordShare(t *testing.T) {
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25", CreatedDay: today},
		{ID: "B", Kind: "knowledge", Status: "active", Class: record.Open, Title: "unrelated words", Text: "zebra", CreatedDay: today},
		{ID: "C", Kind: "knowledge", Status: "active", Class: record.Open, Title: "third", Text: "other", CreatedDay: today},
	}
	raw := []float32{1, 0, 0, 0, 1, 0, 0, 0.9, 0.1}
	b := make([]byte, len(raw)*4)
	for i, x := range raw {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "keyword", BudgetTokens: 1000, Vector: []float32{0, 1, 0}}
	for _, c := range []struct {
		share float64
		set   bool
		want  string
	}{
		{0, false, "[B C A]"}, // default 0.3: B 0.7, C 0.7*0.9/1, A 0.3
		{0.3, true, "[B C A]"},
		{0, true, "[B C]"},
		{1, true, "[A]"},
		{0.8, true, "[A B C]"},
	} {
		e, err := New("g", items, false, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		vs, err := vector.Load(bytes.NewReader(b), 3, 3)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetVectors(vs); err != nil {
			t.Fatal(err)
		}
		f := &fakeNearest{vs: vs, mode: "ok"}
		e.SetNearest(f)
		if c.set {
			if err := e.SetKeywordShare(c.share); err != nil {
				t.Fatal(err)
			}
		}
		r, err := e.Recall(q, today)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(ids(r)); got != c.want {
			t.Errorf("share %v set %v: got %s want %s", c.share, c.set, got, c.want)
		}
		if wantCalls := 1; c.set && c.share == 1 {
			if f.calls != 0 {
				t.Errorf("share 1 asked the vector index %d times", f.calls)
			}
		} else if f.calls != wantCalls {
			t.Errorf("share %v: vector calls %d", c.share, f.calls)
		}
	}
	e, _ := New("g", items, false, decay.Default())
	for _, bad := range []float64{-0.1, 1.1, math.NaN(), math.Inf(1)} {
		if err := e.SetKeywordShare(bad); !errors.Is(err, ErrShare) {
			t.Errorf("share %v: %v", bad, err)
		}
	}
}

// Explain adds reasons and counts and changes nothing else; its counts
// say nothing about items the audience may not see.
func TestExplain(t *testing.T) {
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25", CreatedDay: today},
		{ID: "B", Kind: "knowledge", Status: "active", Class: record.Open, Title: "unrelated words", Text: "zebra", CreatedDay: today},
		{ID: "C", Kind: "knowledge", Status: "active", Class: record.Open, Title: "third", Text: "other", CreatedDay: today},
		{ID: "S", Kind: "knowledge", Status: "active", Class: record.Internal, Title: "keyword secret", Text: "keyword keyword", CreatedDay: today},
		{ID: "A#2", Parent: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "keyword again", CreatedDay: today},
	}
	raw := []float32{1, 0, 0, 0, 1, 0, 0, 0.9, 0.1, 0, 1, 0, 0, 0, 1}
	b := make([]byte, len(raw)*4)
	for i, x := range raw {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	vs, err := vector.Load(bytes.NewReader(b), 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "keyword", BudgetTokens: 1000, Vector: []float32{0, 1, 0}}
	plain, err := e.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Explain != nil || plain.Items[0].Why != nil {
		t.Fatal("explain data without being asked")
	}
	q.Explain = true
	ex, err := e.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ids(ex)) != fmt.Sprint(ids(plain)) || ex.TokensOut != plain.TokensOut {
		t.Fatalf("explain changed the answer: %v vs %v", ids(ex), ids(plain))
	}
	for i, o := range ex.Items {
		w := o.Why
		if w == nil || math.Abs(w.Keyword+w.Meaning-w.Relevance) > 1e-12 || w.Relevance <= 0 || w.Freshness <= 0 || o.Rank != plain.Items[i].Rank {
			t.Fatalf("item %s: %+v", o.ID, w)
		}
	}
	// Visible matches: A, A#2 (one note), B, C. S is internal and must not
	// be counted for a public caller.
	x := ex.Explain
	if x == nil || x.Candidates != 4 || x.SameNote != 1 || x.OverBudget != 0 || x.Masked != 0 || x.KeywordShare != DefaultKeywordShare || x.Stemmed || x.BudgetTokens != 1000 {
		t.Fatalf("explain block: %+v", x)
	}
	q.Audience = gate.Internal
	in, err := e.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if in.Explain.Candidates != 5 {
		t.Fatalf("internal caller: %+v", in.Explain)
	}
	// A budget that fits one item: the others are counted as over budget.
	q.Audience, q.BudgetTokens = gate.Public, plain.Items[0].Tokens
	small, err := e.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(small.Items) != 1 || small.Explain.OverBudget+small.Explain.SameNote != 3 || small.Explain.OverBudget != 2 {
		t.Fatalf("small budget: %d items, %+v", len(small.Items), small.Explain)
	}
	// Keyword only: the share reported is 1.
	q.Vector, q.BudgetTokens = nil, 1000
	ko, err := e.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if ko.Explain.KeywordShare != 1 || ko.Items[0].Why.Meaning != 0 {
		t.Fatalf("keyword only: %+v %+v", ko.Explain, ko.Items[0].Why)
	}
}

// A hidden item that matches better than every visible one does not lower
// the scores a lower audience sees: the best visible item of each list
// still carries that list's full weight.
func TestHiddenBestKeepsFullWeight(t *testing.T) {
	pub := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25 and more words here", CreatedDay: today},
		{ID: "B", Kind: "knowledge", Status: "active", Class: record.Open, Title: "unrelated words", Text: "zebra", CreatedDay: today},
	}
	secret := record.Item{ID: "S", Kind: "knowledge", Status: "active", Class: record.Internal, Title: "keyword keyword", Text: "keyword", CreatedDay: today}
	build := func(items []record.Item, raw []float32) *Engine {
		b := make([]byte, len(raw)*4)
		for i, x := range raw {
			binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
		}
		e, err := New("g", items, false, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		vs, err := vector.Load(bytes.NewReader(b), 3, len(items))
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetVectors(vs); err != nil {
			t.Fatal(err)
		}
		return e
	}
	// S is the nearest vector and the best keyword match.
	with := build(append(append([]record.Item{}, pub...), secret), []float32{0.5, 0.5, 0, 0.2, 0.9, 0, 0, 1, 0})
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "keyword", BudgetTokens: 1000, Vector: []float32{0, 1, 0}, Explain: true}
	got, err := with.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	// The vector list's best visible score carries the full vector weight
	// and the keyword list's best visible score the full keyword weight.
	if fmt.Sprint(ids(got)) != "[B A]" {
		t.Fatalf("got %v", ids(got))
	}
	var a, b *Why
	for i := range got.Items {
		if got.Items[i].ID == "A" {
			a = got.Items[i].Why
		} else {
			b = got.Items[i].Why
		}
	}
	if a.Keyword != DefaultKeywordShare || b.Meaning != 1-DefaultKeywordShare || got.Explain.Candidates != 2 {
		t.Fatalf("A %+v B %+v explain %+v", a, b, got.Explain)
	}
	q.Audience = gate.Internal
	in, err := with.Recall(q, today)
	if err != nil {
		t.Fatal(err)
	}
	if ids(in)[0] != "S" {
		t.Fatalf("internal caller: %v", ids(in))
	}
}

// One item with more links than the walk limit must not take the walk
// past the limit.
func TestWalkLimitHoldsInsideOneItem(t *testing.T) {
	n := maxWalkItems * 4
	items := []record.Item{{ID: "hub", Kind: "knowledge", Status: "active", Class: record.Open, Title: "hub", Text: "quokka", CreatedDay: today}}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("leaf-%03d", i)
		items[0].Links = append(items[0].Links, record.Link{Rel: "related", To: id})
		items = append(items, record.Item{ID: id, Kind: "knowledge", Status: "active", Class: record.Open, Title: id, Text: "other words", CreatedDay: today})
	}
	e, err := New("g", items, true, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	got := e.walk(Request{Audience: gate.Public, Intent: router.MultiHop, Text: "quokka", BudgetTokens: 100000}, &trace{})
	if len(got) != 1+maxWalkItems {
		t.Fatalf("walk returned %d candidates, want the start and %d reached", len(got), maxWalkItems)
	}
}

// "meaning" in the answer says whether meaning search took part, not
// only whether vectors were there.
func TestMeaningIsReportedOnlyWhenItTookPart(t *testing.T) {
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25", CreatedDay: today},
		{ID: "R-1", Kind: "standing-rule", Status: "active", Class: record.Open, Title: "a rule", Text: "keyword rule", CreatedDay: today},
	}
	raw := []float32{1, 0, 0, 1}
	b := make([]byte, len(raw)*4)
	for i, x := range raw {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	vs, err := vector.Load(bytes.NewReader(b), 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "keyword", BudgetTokens: 1000, Vector: []float32{1, 0}}
	if r, err := e.Recall(q, today); err != nil || !r.Meaning {
		t.Fatalf("fused search not reported as meaning search: %v %+v", err, r)
	}
	if err := e.SetKeywordShare(1); err != nil {
		t.Fatal(err)
	}
	if r, err := e.Recall(q, today); err != nil || r.Meaning {
		t.Fatalf("keyword share 1 reported as meaning search: %v", err)
	}
	if err := e.SetKeywordShare(0.3); err != nil {
		t.Fatal(err)
	}
	q.Vector = nil
	if r, err := e.Recall(q, today); err != nil || r.Meaning {
		t.Fatalf("a call with no vector reported as meaning search: %v", err)
	}
}

// Retired and superseded items are never returned outside history, so they
// must not take the places in the nearest-vector list either: here 250 of
// them sit closer to the question than the one active item.
func TestRetiredItemsDoNotCrowdOutMeaningSearch(t *testing.T) {
	const old = 250
	var items []record.Item
	var raw []float32
	for i := range old {
		st := "retired"
		if i%2 == 0 {
			st = "superseded"
		}
		items = append(items, record.Item{ID: fmt.Sprintf("old-%d", i), Kind: "knowledge", Status: st, Class: record.Open, Title: "past", Text: "gone", CreatedDay: today})
		raw = append(raw, 1, 0)
	}
	items = append(items, record.Item{ID: "live", Kind: "knowledge", Status: "active", Class: record.Open, Title: "present", Text: "here", CreatedDay: today})
	raw = append(raw, 0.9, 0.1)
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	vs, err := vector.FromSlice(raw, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	req := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "zzz", BudgetTokens: 5000, Vector: []float32{1, 0}}
	r, err := e.Recall(req, today)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(r); len(got) != 1 || got[0] != "live" {
		t.Fatalf("the active item was crowded out: %v", got)
	}
	req.Intent = router.History
	h, err := e.Recall(req, today)
	if err != nil {
		t.Fatal(err)
	}
	if !has(h, "old-0") {
		t.Fatalf("history lost the old items: %v", ids(h))
	}
}

// An answer holds at most MaxItems items, however small they are.
func TestAnswerItemLimit(t *testing.T) {
	var items []record.Item
	for i := range MaxItems + 50 {
		items = append(items, record.Item{ID: fmt.Sprintf("n-%04d", i), Kind: "knowledge", Status: "active", Class: record.Open, Title: "tiny", Text: "pebble", CreatedDay: today})
	}
	e, err := New("g", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Recall(Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "pebble", BudgetTokens: MaxBudget, Explain: true}, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != MaxItems {
		t.Fatalf("%d items, want %d", len(r.Items), MaxItems)
	}
	if r.Explain == nil || r.Explain.OverBudget != 50 {
		t.Fatalf("the items left out were not counted: %+v", r.Explain)
	}
}

// With a few retired items in the store, meaning search still goes through
// the outside index (asked for more rows, the retired ones dropped). With
// more than one in wideShare retired the wider call no longer pays, so the
// scan here answers and the index is not asked. Either way the answer is
// the one the in-process scan gives.
func TestRetiredItemsKeepTheOutsideIndex(t *testing.T) {
	for _, c := range []struct{ every, calls int }{{10, 1}, {wideShare, 1}, {wideShare - 1, 0}, {3, 0}} {
		retiredAndTheIndex(t, c.every, c.calls)
	}
}

func retiredAndTheIndex(t *testing.T, every, calls int) {
	const n = 600
	var items []record.Item
	var raw []float32
	x := uint32(7)
	next := func() float32 {
		x = x*1664525 + 1013904223
		return float32(x>>8)/float32(1<<24) - 0.5
	}
	for i := range n {
		st := "active"
		if i%every == 0 {
			st = "retired"
		}
		items = append(items, record.Item{ID: fmt.Sprintf("i-%03d", i), Kind: "knowledge", Status: st, Class: record.Open, Title: "t", Text: "body", CreatedDay: today})
		raw = append(raw, next(), next(), next(), next())
	}
	q := Request{Caller: "t", Audience: gate.Public, Intent: router.Fact, Text: "zzz", BudgetTokens: MaxBudget, Vector: []float32{0.3, -0.2, 0.9, 0.1}}
	var want string
	for _, mode := range []string{"none", "ok", "down"} {
		e, err := New("g", items, false, decay.Default())
		if err != nil {
			t.Fatal(err)
		}
		vs, err := vector.FromSlice(raw, 4)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetVectors(vs); err != nil {
			t.Fatal(err)
		}
		f := &fakeNearest{vs: vs, mode: mode}
		if mode != "none" {
			e.SetNearest(f)
		}
		r, err := e.Recall(q, today)
		if err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprint(ids(r))
		if mode == "none" {
			want = got
			if len(r.Items) == 0 {
				t.Fatal("the scan found nothing; the test would prove nothing")
			}
			for _, o := range r.Items {
				if o.Tier == "masked" {
					t.Fatalf("a retired item was returned: %s", o.ID)
				}
			}
			continue
		}
		if got != want {
			t.Fatalf("every %d, %s: the answer differs from the in-process scan", every, mode)
		}
		if f.calls != calls {
			t.Fatalf("every %d, %s: the outside index was asked %d times, want %d", every, mode, f.calls, calls)
		}
	}
}
