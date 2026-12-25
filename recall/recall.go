// Package recall answers one request: route it, search or walk, apply the
// audience gate and decay rank, and return the best items that fit the
// caller's token budget.
package recall

import (
	"cmp"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/search"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

// Request is one recall call.
type Request struct {
	Caller       string        `json:"caller"`
	Audience     gate.Audience `json:"audience"`
	Intent       router.Intent `json:"intent"`
	Text         string        `json:"text"`
	BudgetTokens int           `json:"budget_tokens"`
	// Vector is the question's embedding from the same embedder as the
	// index. Optional: without it, or without an index, search is keyword
	// only.
	Vector []float32 `json:"vector,omitempty"`
	// Explain asks for the reasons behind the answer: a Why on every
	// item and an Explain block on the response. It never changes which
	// items are returned or their order.
	Explain bool `json:"explain,omitempty"`
	// Cut ends a search answer early when the first item is clearly ahead:
	// after the first item, an item whose rank is below Cut times the
	// first item's rank ends the answer, and so do all behind it. Between
	// 0 and 1; 0 (the default) turns it off. It only ever shortens the
	// answer the same request would get without it. It applies to the
	// fact intent only: a request for rules, for history or for a walk
	// over links is answered in full, also when search answers it.
	Cut float64 `json:"cut,omitempty"`
	// LinkedCut lets an answer that Cut ended take up to two more items:
	// items the record links to one the answer already holds, whose rank
	// is at least LinkedCut times the first item's rank. They come after
	// the others, best first, within the budget, each with the link that
	// brought it in its path. Between 0 and 1; 0 (the default) turns it
	// off. It acts only where Cut does and only when the links are ready;
	// in an answer that search by meaning took part in, only when the
	// engine's LinkedByMeaning is set.
	LinkedCut float64 `json:"linked_cut,omitempty"`
}

// Why says how one item earned its place.
type Why struct {
	// Keyword and Meaning are the two parts of the relevance, each already
	// weighted, so Keyword + Meaning = Relevance for a fused search. In a
	// keyword-only search Keyword is the raw BM25 score. Both are zero for
	// an item reached over a link or named by id.
	Keyword   float64 `json:"keyword"`
	Meaning   float64 `json:"meaning"`
	Relevance float64 `json:"relevance"`
	// Freshness is Rank divided by Relevance: what decay did to the item.
	Freshness float64 `json:"freshness"`
}

// Explain says how the whole answer was made. Every count is taken after
// the audience gate, so it tells a caller nothing about items that the
// audience may not see.
type Explain struct {
	KeywordShare float64 `json:"keyword_share"`
	Stemmed      bool    `json:"stemmed"`
	Candidates   int     `json:"candidates"`    // items the audience may see that matched
	Masked       int     `json:"masked"`        // of those, left out as expired
	SameNote     int     `json:"same_note"`     // of those, left out because a better piece of the same note was ahead
	OverBudget   int     `json:"over_budget"`   // of those, not returned because the budget, or the limit of MaxItems items, was used up
	BelowCut     int     `json:"below_cut"`     // of those, not returned because the request's cut ended the answer first
	BudgetTokens int     `json:"budget_tokens"` // the budget asked for
	// BestMeaning is the best meaning-search score of the question against
	// the items the audience may see, before any weighting: for vectors of
	// length one, the cosine. It is absent when meaning search took no part.
	BestMeaning float64 `json:"best_meaning,omitempty"`

	needs int // tokens of the first item, when it alone was larger than the budget
}

// Out is one returned item.
type Out struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Title  string   `json:"title"`
	Text   string   `json:"text"`
	Source string   `json:"source"`
	Tier   string   `json:"tier"`
	Rank   float64  `json:"rank"`
	Tokens int      `json:"tokens"`
	Path   []string `json:"path,omitempty"`   // for a walk: start id, then "rel>id" hops; for an item a linked cut added: the item it is linked to, then the link
	Parent string   `json:"parent,omitempty"` // the note, when the item is only a part of it (a piece, or a text cut at the size limit)
	// Status is "superseded" or "retired" on an item that is no longer
	// current; such an item is returned for the history intent only. It is
	// absent on an active item.
	Status string `json:"status,omitempty"`
	Why    *Why   `json:"why,omitempty"` // only when the request asked to explain
}

// Response is the answer to a recall call.
type Response struct {
	Route      router.Route `json:"route"`
	FellBack   bool         `json:"fell_back"`
	Items      []Out        `json:"items"`
	TokensOut  int          `json:"tokens_out"`
	Generation string       `json:"generation"`
	NotFound   bool         `json:"not_found"`
	// NeedsBudget is set when the answer is empty only because the best
	// item is larger than the budget: it is the size of that item in
	// tokens, so the caller can ask again with room for it. It is absent
	// when something was returned and when nothing matched.
	NeedsBudget int `json:"needs_budget_tokens,omitempty"`
	// BelowFloor is set when the answer is empty because the service runs
	// with a meaning floor and no item reached it: the record holds
	// nothing close enough to the question. It is absent otherwise.
	BelowFloor bool `json:"below_floor,omitempty"`
	// WeakMatch is set when items are returned but the best meaning-search
	// score of a fact or multi_hop request is below the service's weak-match
	// mark: the items are only the nearest in the record and may not answer
	// the question. Nothing is removed or changed; it is absent otherwise.
	WeakMatch bool `json:"weak_match,omitempty"`
	// UnverifiedWithheld is set when the service runs with a trust level:
	// the number of active items this audience may see by class that are
	// in no answer because the record does not mark them verified. It
	// says the answer was made from a part of the record. It is absent
	// when nothing is withheld.
	UnverifiedWithheld int      `json:"unverified_withheld,omitempty"`
	Meaning            bool     `json:"meaning"` // meaning search took part; false means keyword only
	Explain            *Explain `json:"explain,omitempty"`
}

// Engine holds one generation of the record, ready to answer.
type Engine struct {
	Generation string
	LinksReady bool
	// LinkedByMeaning lets Request.LinkedCut act on answers that search by
	// meaning took part in too. Such ranks are spread differently, so a
	// share that suits keyword search need not suit them. Set it before
	// the engine serves recalls.
	LinkedByMeaning bool
	Policy          decay.Policy

	items []record.Item
	byID  map[string]int
	views map[gate.Audience]*view
	stem  bool
	vecs  *vector.Set // nil until SetVectors: keyword search only
	fast  Nearest     // optional accelerator for vecs; see SetNearest

	trust    Trust                      // fixed when the engine is built
	withheld map[gate.Audience]Withheld // what trust keeps from each audience

	kwShare float64 // keyword share of the fused score when kwSet
	kwSet   bool

	walkOpt Walk
	floor   float64          // meaning floor; 0 is off
	weak    float64          // weak-match mark; 0 is off
	exact   map[string][]int // lower-case id or note id to its items in record order; nil is off
	back    [][]backLink     // per item, the links that point at it; built by SetWalk when Inbound is asked for

	fastErrs atomic.Int64
}

// view is what one audience can search: a keyword index built from the
// items that audience may see and from nothing else, and the rows of those
// items. Word statistics, and so every score, are those of a store that
// never held the other items. Audiences that see the same items share one
// view.
type view struct {
	index *search.Index
	rows  []int // item positions in this view, ascending
	all   bool  // the view holds every item of the engine
	// The rules pack of this view, built at the first call for it: the
	// pack depends only on the items the view may see.
	packOnce sync.Once
	pack     Pack
	// What a selected pack is chosen from, in pack order; built at the
	// first call that names a task.
	partsOnce sync.Once
	parts     []part
	// live is the rows whose item is active, ascending; nil when every
	// row is. Meaning search for anything but history takes its nearest
	// rows from these, so superseded and retired items, which are never
	// returned there, cannot fill the list and push active ones out.
	live []int
}

// Nearest finds the rows closest to a query vector. It must return what
// vector.Set.Search returns for the engine's own vectors.
type Nearest interface {
	Search(q []float32, k int) ([]vector.Hit, error)
}

// SetNearest lets an outside index (the separate index process) answer the
// vector part of a search. The engine keeps its own vectors: when the index
// returns an error, or scores that the engine's own vectors do not
// reproduce exactly, that request is answered by the in-process scan, so a
// missing, failing or out-of-date index costs speed and never a result. Call it after
// SetVectors and before serving.
func (e *Engine) SetNearest(n Nearest) { e.fast = n }

// SetKeywordShare sets the keyword share of the fused score, from 0
// (meaning only) to 1 (keywords only). Without a call the share is
// DefaultKeywordShare. Call it before serving.
func (e *Engine) SetKeywordShare(w float64) error {
	if !(w >= 0 && w <= 1) {
		return ErrShare
	}
	e.kwShare, e.kwSet = w, true
	return nil
}

func (e *Engine) keywordShare() float64 {
	if e.kwSet {
		return e.kwShare
	}
	return DefaultKeywordShare
}

// NearestErrors is the number of requests that fell back to the in-process
// scan because the outside index returned an error or unconfirmed scores.
func (e *Engine) NearestErrors() int64 { return e.fastErrs.Load() }

func (e *Engine) nearest(q []float32, k int) []vector.Hit {
	if e.fast != nil {
		// A full answer has min(k, rows) hits; a short one is not trusted.
		if hits, err := e.fast.Search(q, k); err == nil && len(hits) == min(k, e.vecs.Len()) && e.vecs.Confirms(q, hits) {
			return hits
		}
		e.fastErrs.Add(1)
	}
	return e.vecs.Search(q, k)
}

// maxWide is the most rows asked of the outside index in one call, and
// wideShare the largest part of a view (one in wideShare) that may be not
// active before the scan here is used instead: measured at 768 dimensions
// and 20,000 items, the wider index call stops paying off at about 15%.
const (
	maxWide   = 10000
	wideShare = 8
)

// nearestLive returns what SearchRows over the view's active rows returns.
// When the view holds every item and an outside index is set, it asks that
// index for the nearest rows of all items, as many more as there are rows
// that are not active, and drops those: the best vectorTopK active rows
// are always among them, in the same order. Otherwise it scans here.
func (e *Engine) nearestLive(q []float32, v *view) []vector.Hit {
	extra := len(v.rows) - len(v.live)
	wide := vectorTopK + extra
	if e.fast == nil || !v.all || wide > maxWide || extra > len(v.rows)/wideShare {
		return e.vecs.SearchRows(q, vectorTopK, v.live)
	}
	out := make([]vector.Hit, 0, vectorTopK)
	for _, h := range e.nearest(q, wide) {
		if e.items[h.Doc].Status == "active" {
			if out = append(out, h); len(out) == vectorTopK {
				break
			}
		}
	}
	return out
}

// SetVectors attaches one vector per item, in item order, for meaning
// search. Call it before serving; the engine is read-only afterwards.
func (e *Engine) SetVectors(v *vector.Set) error {
	if v.Len() != len(e.items) {
		return ErrVectors
	}
	e.vecs = v
	return nil
}

// HasVectors reports whether meaning search is on.
func (e *Engine) HasVectors() bool { return e.vecs != nil }

// VectorDim is the size of the stored vectors, or 0 when there are none.
func (e *Engine) VectorDim() int {
	if e.vecs == nil {
		return 0
	}
	return e.vecs.Dim
}

// Limits on a request.
const (
	MaxText   = 8000 // bytes of request text
	MaxCaller = 100  // bytes of a caller name; it goes into the meter
	MaxBudget = 200000
	// MaxItems is the most items in one answer, whatever the budget, so
	// a store of very small items cannot make an answer of thousands.
	MaxItems    = 200
	DefaultHops = 2
	walkStarts  = 3
	vectorTopK  = 200 // meaning-search candidates taken into the fusion
	// DefaultKeywordShare is the keyword share of the fused score. 0.2 to
	// 0.4 scored alike on the tuning set; 0.3 is the middle.
	DefaultKeywordShare = 0.3
	maxWalkItems        = 50
	maxLinked           = 2 // items a linked cut adds to one answer
)

var (
	ErrAudience = errors.New("unknown audience")
	ErrIntent   = errors.New("unknown intent")
	ErrText     = errors.New("text empty or too long")
	ErrCaller   = errors.New("caller name too long")
	ErrBudget   = errors.New("budget_tokens must be between 1 and 200000")
	ErrCut      = errors.New("cut and linked_cut must be between 0 and 1")
	ErrPolicy   = errors.New("invalid decay policy")
	ErrVectors  = errors.New("vector count does not match item count")
	ErrVector   = errors.New("vector has the wrong size for this index")
	ErrShare    = errors.New("keyword share must be between 0 and 1")
	ErrFloor    = errors.New("meaning floor must be between 0 and 1")
	ErrWeak     = errors.New("weak-match mark must be between 0 and 1")
)

// New builds an engine with the plain keyword index. The policy must be
// valid.
func New(generation string, items []record.Item, linksReady bool, p decay.Policy) (*Engine, error) {
	return NewWith(generation, items, linksReady, p, search.Options{})
}

// NewWith builds an engine whose keyword index uses the given options.
// The policy must be valid.
func NewWith(generation string, items []record.Item, linksReady bool, p decay.Policy, opt search.Options) (*Engine, error) {
	return NewTrusted(generation, items, linksReady, p, opt, TrustOff)
}

// Trust says which items the engine serves by whether the record marks
// them as verified. An item is verified when its verified day is set: the
// owner of the record, not this layer, decides that. The level is fixed
// when the engine is built and no request can widen it.
type Trust int

const (
	// TrustOff serves every item, verified or not. It is the default.
	TrustOff Trust = iota
	// TrustRules keeps an unverified rule or guardrail out of everything:
	// rules packs, search and walks. Other items are served as before.
	TrustRules
	// TrustAll serves verified items only.
	TrustAll
)

// ErrTrust is returned for a trust level that is not one of the three.
var ErrTrust = errors.New(`trust level must be "off", "rules" or "all"`)

// ParseTrust reads a trust level as the service flag writes it. The empty
// string is "off".
func ParseTrust(s string) (Trust, error) {
	switch s {
	case "", "off":
		return TrustOff, nil
	case "rules":
		return TrustRules, nil
	case "all":
		return TrustAll, nil
	}
	return TrustOff, ErrTrust
}

// trusted reports whether the engine's trust level lets the item be served.
func (e *Engine) trusted(it *record.Item) bool {
	switch e.trust {
	case TrustRules:
		return !it.IsRule() || it.VerifiedDay > 0
	case TrustAll:
		return it.VerifiedDay > 0
	}
	return true
}

// allowed reports whether the item may be returned to the audience: the
// class gate and the trust level both have to let it through.
func (e *Engine) allowed(it *record.Item, a gate.Audience) bool {
	return gate.Allowed(it.Class, a) && e.trusted(it)
}

// Withheld says what the trust level keeps from one audience: the active
// items that audience may see by class and that are not served because
// the record does not mark them verified. Rules lists the ids of the rules
// and guardrails among them, in pack order. Both are zero with TrustOff.
type Withheld struct {
	Items int
	Rules []string
}

// Withheld returns what the trust level keeps from the audience, as the
// caller's own copy. It is the zero value for an audience that is not one
// of the three.
func (e *Engine) Withheld(a gate.Audience) Withheld {
	h := e.withheld[a]
	return Withheld{Items: h.Items, Rules: slices.Clone(h.Rules)}
}

// NewTrusted is NewWith with a trust level. Items the level withholds are
// in no keyword index, so every score is that of a store that never held
// them, and they are in no answer, pack or walk.
func NewTrusted(generation string, items []record.Item, linksReady bool, p decay.Policy, opt search.Options, trust Trust) (*Engine, error) {
	if !p.Valid() {
		return nil, ErrPolicy
	}
	if trust != TrustOff && trust != TrustRules && trust != TrustAll {
		return nil, ErrTrust
	}
	e := &Engine{Generation: generation, LinksReady: linksReady, Policy: p, items: items, byID: map[string]int{}, trust: trust}
	e.withheld = map[gate.Audience]Withheld{}
	e.stem = opt.Stem
	for i, it := range items {
		e.byID[it.ID] = i
	}
	e.views = map[gate.Audience]*view{}
	var built []*view
	for _, a := range []gate.Audience{gate.Internal, gate.Partner, gate.Public} {
		var rows []int
		var held Withheld
		for i, it := range items {
			if e.allowed(&items[i], a) {
				rows = append(rows, i)
			} else if it.Status == "active" && gate.Allowed(it.Class, a) {
				held.Items++
			}
		}
		if held.Items > 0 {
			for _, d := range e.packCandidates(a, false) {
				held.Rules = append(held.Rules, items[d].ID)
			}
			e.withheld[a] = held
		}
		for _, v := range built {
			if slices.Equal(v.rows, rows) {
				e.views[a] = v
				break
			}
		}
		if e.views[a] != nil {
			continue
		}
		titles := make([]string, len(rows))
		texts := make([]string, len(rows))
		for j, i := range rows {
			titles[j] = items[i].ID + " " + items[i].Title
			texts[j] = items[i].Text
		}
		v := &view{index: search.BuildWith(titles, texts, opt), rows: rows, all: len(rows) == len(items)}
		v.live = []int{} // not nil: nil means every row is active
		for _, i := range rows {
			if items[i].Status == "active" {
				v.live = append(v.live, i)
			}
		}
		if len(v.live) == len(rows) {
			v.live = nil
		}
		built = append(built, v)
		e.views[a] = v
	}
	return e, nil
}

// Walk holds the settings of the walk over links. The zero value is the
// walk as first shipped: links are followed from the item that names them
// to the item they name, and the answer is ordered by rank.
type Walk struct {
	// Inbound also follows a link from the item it names back to the item
	// that names it. The record states a link once, on one of the two
	// items; with Inbound the walk reads that same stated link from either
	// end. No link is made up: an item is only ever reached over a link
	// that the record holds.
	Inbound bool
	// LinkedFirst orders a walk answer by closeness instead of by rank:
	// each start item is followed at once by the items one link away from
	// it, start items in search order, and items further away come last.
	// Without it a weaker start item ranks ahead of every linked item,
	// because relevance halves per link, and a small budget can be used up
	// before the first linked item. Ranks are reported unchanged.
	LinkedFirst bool
	// ByQuestion, with LinkedFirst, puts the items one link away from a
	// start item in the order of their own search score for the question,
	// best first; items the search did not score keep the order of the
	// links, after the scored ones. Without it they are in link order.
	ByQuestion bool
	// Lead, with LinkedFirst, is how many start items come before any
	// linked item; their linked items follow in the same order. 0 and 1
	// are the same: one. With 2, the two best search results are never
	// pushed out of a small budget by the first one's linked items.
	Lead int
	// Fill, with LinkedFirst, passes over an item that does not fit the
	// rest of the budget and goes on to later items, once the first item
	// is in. Without it the answer ends at the first item that does not
	// fit.
	Fill bool
}

// backLink is a link seen from the item it points at.
type backLink struct {
	from int // position of the item that names the link
	rel  string
}

// SetWalk sets how links are walked. Call it before the engine serves
// requests.
func (e *Engine) SetWalk(w Walk) {
	e.walkOpt = w
	e.back = nil
	if !w.Inbound {
		return
	}
	e.back = make([][]backLink, len(e.items))
	for i, it := range e.items {
		for _, l := range it.Links {
			if j, ok := e.byID[l.To]; ok && j != i {
				e.back[j] = append(e.back[j], backLink{from: i, rel: l.Rel})
			}
		}
	}
}

// SetMeaningFloor sets the meaning floor: a fact or multi_hop request
// whose best meaning-search score is below it gets an empty answer,
// whatever its keywords matched. 0, the default, turns it off. The floor
// acts only when meaning search takes part: a request answered by keyword
// search alone is never emptied by it. Rules and history requests are
// never emptied by it either.
func (e *Engine) SetMeaningFloor(f float64) error {
	if !(f >= 0 && f <= 1) { // also refuses NaN
		return ErrFloor
	}
	e.floor = f
	return nil
}

// SetWeakBelow sets the weak-match mark: a fact or multi_hop request whose
// best meaning-search score is below it is answered as always, and the
// answer carries weak_match. It removes nothing and changes no order. 0,
// the default, turns it off. Like the floor it acts only when meaning
// search takes part, and never on rules or history requests.
func (e *Engine) SetWeakBelow(f float64) error {
	if !(f >= 0 && f <= 1) { // also refuses NaN
		return ErrWeak
	}
	e.weak = f
	return nil
}

// SetExactID turns the exact-id rule on or off. With it, a fact or
// multi_hop question that is nothing but the id of an item (or of a note
// that was split into pieces), letter case aside, gets that item first
// with relevance 2, above every searched item, and neither the meaning
// floor nor the weak-match mark acts on the answer. The item must be
// active and open to the audience. Off by default. Call it before the
// engine serves requests.
func (e *Engine) SetExactID(on bool) {
	e.exact = nil
	if !on {
		return
	}
	e.exact = make(map[string][]int, len(e.items))
	for i, it := range e.items {
		for _, id := range []string{it.Note(), it.ID} {
			k := strings.ToLower(id)
			if l := e.exact[k]; k != "" && (len(l) == 0 || l[len(l)-1] != i) {
				e.exact[k] = append(l, i)
			}
		}
	}
}

// exactDoc returns the item the question names by id, or -1: the first
// item under that id, in record order, that the audience may see, so the
// first piece it may see stands for a split note.
func (e *Engine) exactDoc(req Request) int {
	if e.exact == nil || (req.Intent != router.Fact && req.Intent != router.MultiHop) {
		return -1
	}
	for _, d := range e.exact[strings.ToLower(strings.TrimSpace(req.Text))] {
		if e.visible(d, req.Audience) {
			return d
		}
	}
	return -1
}

// first puts item d at the head of cands with relevance 2, keeping what
// search found out about it.
func first(cands []cand, d int) []cand {
	out := make([]cand, 0, len(cands)+1)
	head := cand{doc: d, rel: 2, named: true}
	for _, c := range cands {
		if c.doc == d {
			head.kw, head.vec = c.kw, c.vec
			continue
		}
		out = append(out, c)
	}
	return append([]cand{head}, out...)
}

// trace carries what one search found out for the caller of run.
type trace struct {
	meaning bool    // meaning search took part
	best    float64 // its best score, before weighting
	floored bool    // the answer was emptied by the meaning floor
	weak    bool    // the best score is below the weak-match mark
}

// byMeaning reports whether a search for req uses the vectors: there are
// some on both sides and their list has a weight.
func (e *Engine) byMeaning(req Request) bool {
	return e.vecs != nil && len(req.Vector) != 0 && e.keywordShare() < 1
}

// linkedTo returns the items one link away from the given ones, each with
// the path to it: the given item's id, then the link. The first of the
// given items that reaches an item names the path. A link is followed as a
// walk follows it: from the item that names it and, with Walk.Inbound,
// back to that item too.
func (e *Engine) linkedTo(docs []int) map[int][]string {
	paths := map[int][]string{}
	reach := func(from, to int, step string) {
		if to != from && paths[to] == nil {
			paths[to] = []string{e.items[from].ID, step}
		}
	}
	for _, d := range docs {
		for _, l := range e.items[d].Links {
			if j, ok := e.byID[l.To]; ok {
				reach(d, j, l.Rel+">"+l.To)
			}
		}
		if e.back != nil {
			for _, b := range e.back[d] {
				reach(d, b.from, b.rel+"<"+e.items[b.from].ID)
			}
		}
	}
	return paths
}

// itemTokens is what an item costs in an answer.
func itemTokens(it *record.Item) int {
	return EstTokens(it.Title) + EstTokens(it.Text) + EstTokens(it.Source)
}

// EstTokens estimates tokens as bytes/4, rounded up. Bytes, not characters,
// so text outside ASCII is over-counted and a budget is never exceeded by
// it. It is the same rough measure for every route, which the meter needs.
func EstTokens(s string) int { return (len(s) + 3) / 4 }

var tierNames = [...]string{"hot", "warm", "cold", "masked"}

type cand struct {
	doc   int
	rel   float64
	path  []string
	kw    float64 // keyword part of rel, for Why
	vec   float64 // meaning part of rel, for Why
	root  int     // for a walk: which start item it was reached from
	hop   int     // for a walk: links away from that start item
	named bool    // the question is this item's id (SetExactID)
}

// cutFor is the request's cut for a fact answered by search, and 0 for
// everything else: rules, history and walks are never cut, whichever
// route ends up answering them.
func cutFor(route router.Route, req Request) float64 {
	if route == router.SEARCH && req.Intent == router.Fact {
		return req.Cut
	}
	return 0
}

// Recall answers one request for the given day.
func (e *Engine) Recall(req Request, today int64) (Response, error) {
	resp := Response{Generation: e.Generation, Items: []Out{}}
	if !gate.Valid(req.Audience) {
		return resp, ErrAudience
	}
	if !router.Valid(req.Intent) {
		return resp, ErrIntent
	}
	if strings.TrimSpace(req.Text) == "" || len(req.Text) > MaxText {
		return resp, ErrText
	}
	if len(req.Caller) > MaxCaller {
		return resp, ErrCaller
	}
	if req.BudgetTokens < 1 || req.BudgetTokens > MaxBudget {
		return resp, ErrBudget
	}
	if len(req.Vector) != 0 && e.vecs != nil && len(req.Vector) != e.vecs.Dim {
		return resp, ErrVector
	}
	if !(req.Cut >= 0 && req.Cut <= 1 && req.LinkedCut >= 0 && req.LinkedCut <= 1) { // also refuses NaN
		return resp, ErrCut
	}
	plan := router.Decide(req.Intent, e.LinksReady)
	route, fell := plan.First, plan.FellBack
	// A walk answer is kept in the walk's own order when LinkedFirst is set.
	var tr trace
	items, st := e.fit(e.run(route, plan, req, &tr), plan, req, today, cutFor(route, req), route == router.WALK && e.walkOpt.LinkedFirst)
	if len(items) == 0 && plan.Fallback != "" {
		route, fell = plan.Fallback, true
		tr = trace{}
		items, st = e.fit(e.run(route, plan, req, &tr), plan, req, today, cutFor(route, req), false)
	}
	// Meaning search took part only if the route that answered searched,
	// there were vectors on both sides, and the vector list had a weight.
	resp.Meaning = e.byMeaning(req) && route != router.RULES
	if req.Explain {
		st.KeywordShare, st.Stemmed, st.BudgetTokens = e.keywordShare(), e.stem, req.BudgetTokens
		if tr.meaning {
			st.BestMeaning = tr.best
		}
		if !resp.Meaning {
			st.KeywordShare = 1
		}
		resp.Explain = &st
	}
	resp.Route, resp.FellBack = route, fell
	resp.Items = items
	for _, o := range resp.Items {
		resp.TokensOut += o.Tokens
	}
	resp.UnverifiedWithheld = e.withheld[req.Audience].Items
	resp.NotFound = len(resp.Items) == 0
	if resp.NotFound {
		resp.NeedsBudget = st.needs
		resp.BelowFloor = tr.floored
	} else {
		resp.WeakMatch = tr.weak
	}
	return resp, nil
}

func (e *Engine) run(route router.Route, plan router.Plan, req Request, tr *trace) []cand {
	switch route {
	case router.RULES:
		// Exact rule ids named in the text.
		var out []cand
		for _, t := range strings.FieldsFunc(req.Text, func(r rune) bool { return r == ' ' || r == ',' || r == ';' || r == '\n' || r == '\t' }) {
			if i, ok := e.byID[t]; ok && e.items[i].IsRule() {
				out = append(out, cand{doc: i, rel: 1})
			}
		}
		return out
	case router.WALK:
		return e.walk(req, tr)
	}
	return e.hybrid(req, plan.IncludeMasked, tr)
}

// hybrid is the search every route shares. Keyword only, it returns BM25
// scores. With a question vector and an index it adds the two scores, each
// divided by the best score of its own list among the items the audience
// may see, so both run from 0 to 1:
// rel = share*bm25/bestBM25 + (1-share)*cos/bestCos, share = keywordShare().
// Only positive scores count, so rel is in (0, 1]. On the tuning set this
// beat reciprocal rank fusion, which throws the score gaps away.
//
// history says the caller may return superseded and retired items. When it
// may not, the vector list is taken from the active items only.
func (e *Engine) hybrid(req Request, history bool, tr *trace) []cand {
	v := e.views[req.Audience]
	if v == nil {
		return nil // Recall has already refused an unknown audience
	}
	// Positions in the view's index become item positions. The order of
	// hits is kept: rows ascend, so ties still break on the lower item.
	hits := v.index.Search(req.Text)
	for i := range hits {
		hits[i].Doc = v.rows[hits[i].Doc]
	}
	x := -1
	if !history {
		x = e.exactDoc(req)
	}
	if e.vecs == nil || len(req.Vector) == 0 {
		out := make([]cand, 0, len(hits))
		for _, h := range hits {
			out = append(out, cand{doc: h.Doc, rel: h.Score, kw: h.Score})
		}
		if x >= 0 {
			// Keyword scores have no upper bound, so the named item takes
			// a relevance above the best of them.
			out = first(out, x)
			for _, c := range out[1:] {
				if 2*c.rel > out[0].rel {
					out[0].rel = 2 * c.rel
				}
			}
		}
		return out
	}
	// A list whose weight is zero is left out, so every candidate keeps a
	// positive score.
	kw := e.keywordShare()
	// out holds the items with a score; at says where in it an item is,
	// plus one, so that zero means nowhere yet.
	out := make([]cand, 0, len(hits)+vectorTopK)
	at := make([]int32, len(e.items))
	place := func(d int) *cand {
		if at[d] == 0 {
			out = append(out, cand{doc: d})
			at[d] = int32(len(out))
		}
		return &out[at[d]-1]
	}
	// Both lists come from the audience's own view, so each is scaled by
	// its best score among the items this audience may see and no other
	// item takes part in any score.
	if kw > 0 {
		best := 0.0
		for _, h := range hits {
			if h.Score <= 0 {
				continue
			}
			if best == 0 {
				best = h.Score // hits are sorted best first
			}
			c := place(h.Doc)
			c.kw = kw * h.Score / best
			c.rel += c.kw
		}
	}
	if kw == 1 {
		// Keywords only: the vector list has no weight and is not asked for.
	} else {
		best := 0.0
		// A view of every item may use the outside index. Any other view
		// is scanned in process over its own rows only, so hidden items
		// can neither appear nor push visible ones out of the list.
		var vh []vector.Hit
		switch {
		case !history && v.live != nil:
			vh = e.nearestLive(req.Vector, v)
		case v.all:
			vh = e.nearest(req.Vector, vectorTopK)
		default:
			vh = e.vecs.SearchRows(req.Vector, vectorTopK, v.rows)
		}
		for _, h := range vh {
			if h.Score <= 0 {
				continue
			}
			if best == 0 {
				best = h.Score // nearest returns best first
			}
			place(h.Doc).rel += (1 - kw) * h.Score / best
		}
		tr.meaning, tr.best = true, best
		tr.weak = x < 0 && e.weak > 0 && best < e.weak && (req.Intent == router.Fact || req.Intent == router.MultiHop)
		// The floor: nothing the audience may see is close enough to the
		// question, so the answer is empty rather than the nearest of the
		// far items. It reads the audience's own list only.
		if x < 0 && e.floor > 0 && best < e.floor && (req.Intent == router.Fact || req.Intent == router.MultiHop) {
			tr.floored = true
			return nil
		}
	}
	for i := range out {
		out[i].vec = out[i].rel - out[i].kw
	}
	slices.SortFunc(out, func(a, b cand) int {
		if a.rel != b.rel {
			return cmp.Compare(b.rel, a.rel)
		}
		return a.doc - b.doc
	})
	if x >= 0 {
		out = first(out, x)
	}
	return out
}

// walk finds start items by search, then follows accepted links up to
// DefaultHops. It returns the start items and every item reached, each with
// the path that reached it (a start item's path is just its own id; a hop
// is "rel>id" over a link the item before names, and "rel<id" over a link
// that names the item before, which is followed only with Walk.Inbound).
// Relevance halves per hop from the start item's score. If no link leads
// anywhere it returns nothing, so the caller falls back to search.
//
// The order is start items, then reached items in the order reached. With
// Walk.LinkedFirst it is the first Walk.Lead start items, then for each
// start item in turn the items one link away from it (after the start
// item itself, if it was not among the first), then the items further
// away; fit keeps that order.
func (e *Engine) walk(req Request, tr *trace) []cand {
	hits := e.hybrid(req, false, tr)
	var out, starts []cand
	seen := map[int]bool{}
	type node struct {
		doc  int
		rel  float64
		path []string
		hop  int
		root int
	}
	var queue []node
	for _, h := range hits {
		if len(queue) == walkStarts {
			break
		}
		if !e.visible(h.doc, req.Audience) {
			continue // never start from, or walk through, an item the audience may not see
		}
		seen[h.doc] = true
		queue = append(queue, node{h.doc, h.rel, []string{e.items[h.doc].ID}, 0, len(starts)})
		starts = append(starts, cand{doc: h.doc, rel: h.rel, path: []string{e.items[h.doc].ID}, kw: h.kw, vec: h.vec, root: len(starts), named: h.named})
	}
	for len(queue) > 0 && len(out) < maxWalkItems {
		n := queue[0]
		queue = queue[1:]
		if n.hop == DefaultHops {
			continue
		}
		// reach takes one item over one link, unless the limit is met, the
		// item was reached before, or the audience may not see it.
		reach := func(j int, step string) {
			if len(out) == maxWalkItems || seen[j] || !e.visible(j, req.Audience) {
				return // the limit holds inside one item's links too
			}
			seen[j] = true
			p := append(append([]string{}, n.path...), step)
			nx := node{j, n.rel / 2, p, n.hop + 1, n.root}
			out = append(out, cand{doc: j, rel: nx.rel, path: p, root: nx.root, hop: nx.hop})
			queue = append(queue, nx)
		}
		for _, l := range e.items[n.doc].Links {
			if j, ok := e.byID[l.To]; ok {
				reach(j, l.Rel+">"+l.To)
			}
		}
		if e.back != nil {
			for _, b := range e.back[n.doc] {
				reach(b.from, b.rel+"<"+e.items[b.from].ID)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	if !e.walkOpt.LinkedFirst {
		return append(starts, out...)
	}
	var score map[int]float64
	if e.walkOpt.ByQuestion {
		score = make(map[int]float64, len(hits))
		for _, h := range hits {
			score[h.doc] = h.rel
		}
	}
	all := make([]cand, 0, len(starts)+len(out))
	lead := e.walkOpt.Lead
	if lead > len(starts) {
		lead = len(starts)
	}
	if lead > 1 {
		all = append(all, starts[:lead]...)
	}
	for r, s := range starts {
		if lead <= 1 || r >= lead {
			all = append(all, s)
		}
		var near []cand
		for _, c := range out {
			if c.root == r && c.hop == 1 {
				near = append(near, c)
			}
		}
		if score != nil {
			sort.SliceStable(near, func(i, j int) bool { return score[near[i].doc] > score[near[j].doc] })
		}
		all = append(all, near...)
	}
	for _, c := range out {
		if c.hop > 1 {
			all = append(all, c)
		}
	}
	return all
}

// visible reports whether an active item may be shown to the audience.
func (e *Engine) visible(doc int, a gate.Audience) bool {
	it := &e.items[doc]
	return it.Status == "active" && e.allowed(it, a)
}

// fit applies the gate, masking, decay rank and the token budget. It puts
// the candidates in rank order, unless keepOrder says they arrive in the
// order the answer is to have.
func (e *Engine) fit(cands []cand, plan router.Plan, req Request, today int64, cut float64, keepOrder bool) ([]Out, Explain) {
	var st Explain
	type ranked struct {
		c    cand
		rank float64
		tier decay.Tier
	}
	rs := make([]ranked, 0, len(cands))
	for _, c := range cands {
		it := &e.items[c.doc] // not a copy: this runs once per candidate
		if !e.allowed(it, req.Audience) {
			continue
		}
		if plan.RulesOnly && !it.IsRule() {
			continue
		}
		st.Candidates++
		d := it.Decay()
		tier := decay.TierOf(e.Policy, d, today)
		rank := decay.Rank(e.Policy, c.rel, d, today)
		if c.named && tier != decay.Masked {
			// Age does not lower an item asked for by its id: its rank
			// stays above every searched item, whose rank is at most its
			// relevance.
			rank = c.rel
		}
		if tier == decay.Masked {
			if !plan.IncludeMasked {
				st.Masked++
				continue
			}
			rank = c.rel * e.Policy.Floor / 2 // history: shown, but below every active item of equal relevance
		}
		rs = append(rs, ranked{c, rank, tier})
	}
	if !keepOrder {
		slices.SortStableFunc(rs, func(a, b ranked) int {
			if a.rank != b.rank {
				return cmp.Compare(b.rank, a.rank)
			}
			return strings.Compare(e.items[a.c.doc].ID, e.items[b.c.doc].ID)
		})
	}
	fill := keepOrder && e.walkOpt.Fill
	out := []Out{}
	var kept []int // the items of out, by position
	used := 0
	add := func(r ranked, tok int, path []string) {
		used += tok
		it := &e.items[r.c.doc]
		o := Out{ID: it.ID, Kind: it.Kind, Title: it.Title, Text: it.Text, Source: it.Source,
			Tier: tierNames[r.tier], Rank: r.rank, Tokens: tok, Path: path, Parent: it.Parent}
		if it.Status != "active" {
			o.Status = "retired" // any status the record does not name as active or superseded
			if it.Status == "superseded" {
				o.Status = "superseded"
			}
		}
		if req.Explain {
			w := Why{Keyword: r.c.kw, Meaning: r.c.vec, Relevance: r.c.rel}
			if r.c.rel > 0 {
				w.Freshness = r.rank / r.c.rel
			}
			o.Why = &w
		}
		out = append(out, o)
		kept = append(kept, r.c.doc)
	}
	noteSeen := map[string]bool{}
	for i, r := range rs {
		it := &e.items[r.c.doc]
		// One piece per note: the best-ranked chunk stands for its note, so
		// a long note cannot crowd other notes out of the answer.
		if noteSeen[it.Note()] {
			st.SameNote++
			continue
		}
		noteSeen[it.Note()] = true
		tok := itemTokens(it)
		below := cut > 0 && len(out) > 0 && r.rank < cut*out[0].Rank
		if fill && len(out) > 0 && len(out) < MaxItems && used+tok > req.BudgetTokens {
			// Passed over, not returned: a later, smaller piece of the
			// same note may still stand for it.
			delete(noteSeen, it.Note())
			st.OverBudget++
			continue
		}
		if below || used+tok > req.BudgetTokens || len(out) == MaxItems {
			if len(out) == 0 {
				// With nothing returned yet, below is false and the item
				// limit is not met: the budget alone refused this item.
				st.needs = tok
			}
			delete(noteSeen, it.Note()) // this item is not returned
			added := map[int]bool{}
			if below && req.LinkedCut > 0 && e.LinksReady && (e.LinkedByMeaning || !e.byMeaning(req)) {
				paths := e.linkedTo(kept)
				for _, x := range rs[i:] {
					if len(added) == maxLinked || len(out) == MaxItems || x.rank < req.LinkedCut*out[0].Rank {
						break
					}
					xi := &e.items[x.c.doc]
					path := paths[x.c.doc]
					tok := itemTokens(xi)
					if path == nil || noteSeen[xi.Note()] || used+tok > req.BudgetTokens {
						continue
					}
					noteSeen[xi.Note()] = true
					added[x.c.doc] = true
					add(x, tok, path)
				}
			}
			if !req.Explain {
				break // the counts below are only for an explained answer
			}
			// The order is kept: never skip a better item to fit a worse
			// one. The rest is over budget, apart from further pieces of
			// notes already counted.
			for _, x := range rs[i:] {
				n := e.items[x.c.doc].Note()
				if added[x.c.doc] {
					continue
				}
				if noteSeen[n] {
					st.SameNote++
					continue
				}
				noteSeen[n] = true
				if below {
					st.BelowCut++
				} else {
					st.OverBudget++
				}
			}
			break
		}
		add(r, tok, r.c.path)
	}
	return out, st
}
