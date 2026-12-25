package recall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
)

// RulesRequest is one load_rules call.
type RulesRequest struct {
	Caller   string        `json:"caller"`
	Audience gate.Audience `json:"audience"`
	// ModelBuild names the model that will read the pack. It is logged
	// with the load; the pack text does not depend on it.
	ModelBuild string `json:"model_build"`
	// BudgetTokens is the most the caller can take; 0 means no limit. A
	// pack is never cut: one that does not fit is an error.
	BudgetTokens int `json:"budget_tokens,omitempty"`
	// Task, when set, asks for a selected pack in place of the whole one:
	// every guardrail, every rule named in Always, and then the rules
	// closest to the task, best first, for as long as whole rules fit the
	// budget. Each rule in a selected pack is the same bytes as in the
	// whole pack; none is cut or reworded, and the ids of the rules left
	// out are returned.
	Task string `json:"task,omitempty"`
	// Vector is the meaning of Task, from the same embedder as the stored
	// vectors. Without it the rules are ranked by keyword search alone.
	Vector []float32 `json:"vector,omitempty"`
	// Always names rules that are in a selected pack whatever the task.
	// The list is the caller's: the service does not decide which rules
	// are the hard ones. It is read only together with Task.
	Always []string `json:"always,omitempty"`
}

// MaxAlways is the most ids one request may name in Always.
const MaxAlways = 200

// Pack is every active rule and guardrail the audience may see, as one
// text. For one generation and one audience the text is the same bytes on
// every call, so a model-side prompt cache keyed on it always hits, and
// PackID changes exactly when the text does.
type Pack struct {
	PackID     string `json:"pack_id"`
	Text       string `json:"text"`
	Items      int    `json:"items"`
	TokensOut  int    `json:"tokens_out"`
	Generation string `json:"generation"`
	// Unverified is set when the service runs with a trust level that
	// keeps rules from this audience. It is absent when none is kept, so
	// a pack with nothing withheld is the same bytes as before.
	Unverified *Unverified `json:"unverified,omitempty"`
	// Selection is set only on a selected pack (a request with a task),
	// so the whole pack's answer is the same bytes as before.
	Selection *Selection `json:"selection,omitempty"`
}

// Unverified names the rules a trust level keeps out of every pack.
type Unverified struct {
	// LeftOut lists the ids of the active rules and guardrails this
	// audience may see by class that are in no pack because the record
	// does not mark them verified, in pack order.
	LeftOut []string `json:"left_out"`
}

// Selection says how a selected pack was made.
type Selection struct {
	// AlwaysItems counts the items that are in the pack whatever the task.
	AlwaysItems int `json:"always_items"`
	// AlwaysMissing lists the requested Always ids that are not an active
	// rule or guardrail this audience may see, as the request wrote them.
	AlwaysMissing []string `json:"always_missing"`
	// LeftOut lists the ids of the active rules this audience may see
	// that are not in this pack, in pack order. It is null on the answer
	// to a call that failed because the always part is over the budget:
	// no pack was made, so nothing is said about what one would lack.
	LeftOut []string `json:"left_out"`
	// Meaning says meaning search ranked rules for this pack: the request
	// brought a vector, the service holds vectors, its keyword share is
	// below 1 and at least one rule was left to rank after the always
	// part. Otherwise it is false.
	Meaning bool `json:"meaning"`
}

// PackTooLarge is returned when a pack does not fit the caller's budget.
type PackTooLarge struct{ Tokens, Budget int }

func (e PackTooLarge) Error() string {
	return fmt.Sprintf("rules pack is %d tokens, over the budget of %d; packs are never cut", e.Tokens, e.Budget)
}

// ErrModelBuild is returned when model_build is empty or too long.
var ErrModelBuild = errors.New("model_build empty or too long")

// ErrTask is returned when task is too long, or always is given without a
// task, names too many ids or holds an empty or too long id.
var ErrTask = errors.New("task too long, or always without a task, with too many ids or with an empty or too long id")

// kindOrder puts guardrails ahead of rules; nothing else is in a pack.
func kindOrder(kind string) int {
	switch kind {
	case "guardrail":
		return 0
	case "rule":
		return 1
	}
	return -1
}

var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\f", "\n", "\v", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// body returns an item's text for a pack. A body line that starts like an
// item header ("### ") is pushed one heading level down, so only real
// headers start with exactly three hashes and a reader, or a program that
// splits the pack on headers, cannot mistake body text for another item.
//
// Every kind of line break counts as one (carriage return, form feed,
// vertical tab, next line, line and paragraph separator), and a body line
// that starts with "Source:" is quoted with "> ", so the only unquoted
// Source line of an item is the one written from its source field.
func body(s string) string {
	lines := strings.Split(strings.TrimSpace(lineBreaks.Replace(s)), "\n")
	for i, l := range lines {
		t := strings.TrimLeft(l, " \t")
		switch {
		case strings.HasPrefix(t, "### "), strings.HasPrefix(t, "###\t"), t == "###":
			lines[i] = "#" + t
		case len(t) >= 7 && strings.EqualFold(t[:7], "source:"):
			lines[i] = "> " + t
		}
	}
	return strings.Join(lines, "\n")
}

// CheckRules says whether Rules would refuse the request before making a
// pack. The service calls it before it embeds a task, so a request that
// will be refused never costs an embedder call. It looks at the request's
// vector too, when one is there.
func (e *Engine) CheckRules(req RulesRequest) error {
	if !gate.Valid(req.Audience) {
		return ErrAudience
	}
	if strings.TrimSpace(req.ModelBuild) == "" || len(req.ModelBuild) > 200 {
		return ErrModelBuild
	}
	if req.BudgetTokens < 0 || req.BudgetTokens > MaxBudget {
		return ErrBudget
	}
	if len(req.Caller) > MaxCaller {
		return ErrCaller
	}
	if e.views[req.Audience] == nil {
		return ErrAudience
	}
	if len(req.Task) > MaxText || (strings.TrimSpace(req.Task) == "" && (len(req.Always) != 0 || len(req.Vector) != 0)) || len(req.Always) > MaxAlways {
		return ErrTask
	}
	for _, id := range req.Always {
		if id == "" || len(id) > 200 {
			return ErrTask
		}
	}
	if len(req.Vector) != 0 && e.vecs != nil && len(req.Vector) != e.vecs.Dim {
		return ErrVector
	}
	return nil
}

// Rules answers one load_rules call. Without a task it involves no search
// and no ranking: the pack is the whole set, in a fixed order (guardrails,
// then rules, each by id), after the audience gate. With a task the pack
// is a part of that set, chosen by selectPack. Superseded and retired
// items are left out. Decay does not apply: a rule is in force until its
// status says otherwise.
func (e *Engine) Rules(req RulesRequest) (Pack, error) {
	p := Pack{Generation: e.Generation}
	if err := e.CheckRules(req); err != nil {
		return p, err
	}
	p, err := e.rules(req)
	// What the trust level keeps out is the same for every pack of one
	// audience, whole, selected or refused as too large.
	// The list is the answer's own copy.
	if held := e.withheld[req.Audience].Rules; len(held) != 0 {
		p.Unverified = &Unverified{LeftOut: slices.Clone(held)}
	}
	return p, err
}

// rules makes the pack for a request that CheckRules has passed.
func (e *Engine) rules(req RulesRequest) (Pack, error) {
	p := Pack{Generation: e.Generation}
	v := e.views[req.Audience]
	task := strings.TrimSpace(req.Task)
	if task != "" {
		return e.selectPack(req, v)
	}
	// The pack is the same for every call of one generation and view, so
	// it is built once and kept.
	v.packOnce.Do(func() { v.pack = e.buildPack(req.Audience) })
	p = v.pack
	// No budget named means the largest one: a pack is never unbounded.
	limit := req.budget()
	if p.TokensOut > limit {
		return Pack{Generation: e.Generation, PackID: p.PackID, Items: p.Items, TokensOut: p.TokensOut},
			PackTooLarge{Tokens: p.TokensOut, Budget: limit}
	}
	return p, nil
}

// packDocs returns the positions of the items a rules pack for one
// audience is made from, in pack order: guardrails, then rules, each by id.
func (e *Engine) packDocs(a gate.Audience) []int { return e.packCandidates(a, true) }

// packCandidates returns, in pack order, the active rules and guardrails
// the audience may see by class that the trust level serves (served true)
// or withholds (served false).
func (e *Engine) packCandidates(a gate.Audience, served bool) []int {
	var in []int
	for d, it := range e.items {
		if kindOrder(it.Kind) >= 0 && it.Status == "active" && it.Parent == "" && gate.Allowed(it.Class, a) && e.trusted(&e.items[d]) == served {
			in = append(in, d)
		}
	}
	sort.Slice(in, func(a, b int) bool {
		x, y := e.items[in[a]], e.items[in[b]]
		if ka, kb := kindOrder(x.Kind), kindOrder(y.Kind); ka != kb {
			return ka < kb
		}
		if x.ID != y.ID {
			return x.ID < y.ID
		}
		return in[a] < in[b]
	})
	return in
}

// block renders one item of a pack. Title, id and source are flattened to
// one line each and body lines that look like a header are demoted, so
// text from an item cannot forge the header of another.
func block(it record.Item) string {
	return fmt.Sprintf("### %s: %s [%s]\n%s\nSource: %s\n\n", it.Kind, oneLine(it.Title), oneLine(it.ID), body(it.Text), oneLine(it.Source))
}

// render makes a pack of the given items, in the order given.
func (e *Engine) render(docs []int) Pack {
	var b strings.Builder
	for _, d := range docs {
		b.WriteString(block(e.items[d]))
	}
	p := Pack{Generation: e.Generation}
	p.Text = b.String()
	p.Items = len(docs)
	p.TokensOut = EstTokens(p.Text)
	sum := sha256.Sum256([]byte(p.Text))
	p.PackID = hex.EncodeToString(sum[:8])
	return p
}

// buildPack renders the rules pack one audience may see.
func (e *Engine) buildPack(a gate.Audience) Pack { return e.render(e.packDocs(a)) }

// part is one item a selected pack can hold: its position and the size of
// its block in bytes.
type part struct {
	doc, size int
	guard     bool
}

// partsOf returns the parts of the view, in pack order. They are the same
// for every call of one generation and view, so they are built once.
func (e *Engine) partsOf(a gate.Audience, v *view) []part {
	v.partsOnce.Do(func() {
		for _, d := range e.packDocs(a) {
			v.parts = append(v.parts, part{d, len(block(e.items[d])), e.items[d].Kind == "guardrail"})
		}
	})
	return v.parts
}

// budget is the request's budget in tokens; none named means the largest.
func (r RulesRequest) budget() int {
	if r.BudgetTokens == 0 {
		return MaxBudget
	}
	return r.BudgetTokens
}

// tokensOf is EstTokens for a text of n bytes.
func tokensOf(n int) int { return (n + 3) / 4 }

// AlwaysFits says whether the always part of the pack the request asks for
// is within its budget. When it is not, Rules refuses the request, so the
// service asks this before it embeds a task. It is false for an audience
// that is not one of the three.
func (e *Engine) AlwaysFits(req RulesRequest) bool {
	v := e.views[req.Audience]
	if v == nil {
		return false
	}
	want := make(map[string]bool, len(req.Always))
	for _, id := range req.Always {
		want[id] = true
	}
	bytes := 0
	for _, p := range e.partsOf(req.Audience, v) {
		if p.guard || want[e.items[p.doc].ID] {
			bytes += p.size
		}
	}
	return tokensOf(bytes) <= req.budget()
}

// selectPack answers a load_rules call that names a task. The always part
// is every guardrail and every rule the request names in Always; if that
// part alone is over the budget the call fails, as a whole pack over the
// budget does. The other rules are ranked against the task the way search
// ranks notes, among the rules only, and taken best first while a whole
// rule still fits; one that does not fit is passed over and a smaller one
// further down may still be taken. A rule the task does not match at all
// is left out. The pack is then written in pack order, so one set of
// rules is always the same bytes.
func (e *Engine) selectPack(req RulesRequest, v *view) (Pack, error) {
	parts := e.partsOf(req.Audience, v)
	limit := req.budget()
	want := map[string]bool{}
	for _, id := range req.Always {
		want[id] = true
	}
	found := map[string]bool{}
	in := map[int]bool{}
	size := map[int]int{}
	bytes, always := 0, 0
	for _, p := range parts {
		id := e.items[p.doc].ID
		size[p.doc] = p.size
		if p.guard || want[id] {
			in[p.doc] = true
			bytes += p.size
			always++
		}
		if want[id] {
			found[id] = true
		}
	}
	missing := []string{}
	seen := map[string]bool{}
	for _, id := range req.Always {
		if !found[id] && !seen[id] {
			missing = append(missing, id)
		}
		seen[id] = true
	}
	if tok := tokensOf(bytes); tok > limit {
		return Pack{Generation: e.Generation, TokensOut: tok, Selection: &Selection{AlwaysItems: always, AlwaysMissing: missing}},
			PackTooLarge{Tokens: tok, Budget: limit}
	}
	// Rank the rest among themselves: both lists are scaled by their best
	// score among these rules. The keyword scores themselves come from the
	// audience's whole index, so how rare a word is, and so the order of
	// two rules, depends on the notes that audience may see as well.
	rest := map[int]bool{}
	var rows []int
	for _, p := range parts {
		if !in[p.doc] {
			rest[p.doc] = true
			rows = append(rows, p.doc)
		}
	}
	sort.Ints(rows)
	score := map[int]float64{}
	kwBest := 0.0
	kw := map[int]float64{}
	for _, h := range v.index.Search(req.Task) {
		d := v.rows[h.Doc]
		if !rest[d] || h.Score <= 0 {
			continue
		}
		if kwBest == 0 {
			kwBest = h.Score // hits are sorted best first
		}
		kw[d] = h.Score / kwBest
	}
	meaning := e.vecs != nil && len(req.Vector) != 0 && e.keywordShare() < 1 && len(rows) > 0
	if !meaning {
		for d, s := range kw {
			score[d] = s
		}
	} else {
		share := e.keywordShare()
		if share > 0 {
			for d, s := range kw {
				score[d] = share * s
			}
		}
		best := 0.0
		for _, h := range e.vecs.SearchRows(req.Vector, len(rows), rows) {
			if h.Score <= 0 {
				continue
			}
			if best == 0 {
				best = h.Score // nearest returns best first
			}
			score[h.Doc] += (1 - share) * h.Score / best
		}
	}
	order := make([]int, 0, len(score))
	for d := range score {
		order = append(order, d)
	}
	sort.Slice(order, func(i, j int) bool {
		if score[order[i]] != score[order[j]] {
			return score[order[i]] > score[order[j]]
		}
		return order[i] < order[j]
	})
	for _, d := range order {
		if tokensOf(bytes+size[d]) <= limit {
			in[d] = true
			bytes += size[d]
		}
	}
	var chosen []int
	left := []string{}
	for _, p := range parts {
		if in[p.doc] {
			chosen = append(chosen, p.doc)
		} else {
			left = append(left, e.items[p.doc].ID)
		}
	}
	p := e.render(chosen)
	p.Selection = &Selection{AlwaysItems: always, AlwaysMissing: missing, LeftOut: left, Meaning: meaning}
	return p, nil
}
