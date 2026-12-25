// Package brainnote turns one Markdown note with YAML-style front matter
// (the Brain's shelf format) into a record.Item. It reads only the flat
// "key: value" lines it needs; it is not a YAML parser.
package brainnote

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Conuco-Tech/conucos-coa/record"
)

// MaxText is the most body text kept per item, in bytes.
const MaxText = 6000

var (
	// ErrNoFrontMatter means the file does not start with a front matter block.
	ErrNoFrontMatter = errors.New("no front matter")
	// ErrNoID means the front matter has no id.
	ErrNoID  = errors.New("no id in front matter")
	wikiLink = regexp.MustCompile(`\[\[([A-Za-z0-9._-]+)(?:\|[^\]]*)?\]\]`)
)

// Day converts YYYY-MM-DD to whole days since 1970-01-01 UTC, or 0 if the
// value is not a date.
func Day(s string) int64 {
	s = strings.Trim(strings.TrimSpace(s), `"'`)
	if len(s) > 10 {
		s = s[:10]
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return 0
	}
	d := t.Unix() / 86400
	if d < 1 {
		return 0
	}
	return d
}

func unquote(s string) string { return strings.Trim(strings.TrimSpace(s), `"'`) }

func list(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = unquote(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Parse converts one note. Links are returned unfiltered; the caller drops
// links whose target is not in the export.
func Parse(src string) (record.Item, error) { return ParseMax(src, MaxText) }

// ParseMax is Parse with another limit on the body text, for exports that
// split long notes into chunks afterwards.
func ParseMax(src string, maxText int) (record.Item, error) { return ParseWith(src, maxText, "") }

// ParseWith is ParseMax that also reads the day a note was verified from
// the front matter key verifiedKey, a date as YYYY-MM-DD. The owner of the
// notes chooses the key and what "verified" means there; this package only
// copies the date. An empty key, a missing value or one that is not a date
// leaves the note unverified.
func ParseWith(src string, maxText int, verifiedKey string) (record.Item, error) {
	var it record.Item
	if maxText < 1 {
		maxText = MaxText
	}
	src = strings.ReplaceAll(src, "\r\n", "\n")
	if !strings.HasPrefix(src, "---\n") {
		return it, ErrNoFrontMatter
	}
	// The block ends at a line that is exactly "---".
	// at is the index of the newline before that line.
	at, found := 0, false
	for from := 3; ; {
		i := strings.Index(src[from:], "\n---")
		if i < 0 {
			break
		}
		j := from + i
		if rest := src[j+4:]; rest == "" || rest[0] == '\n' {
			at, found = j, true
			break
		}
		from = j + 4
	}
	if !found {
		return it, ErrNoFrontMatter
	}
	fm := map[string]string{}
	block := "" // empty when the closing line directly follows the opening one
	if at > 4 {
		block = src[4:at]
	}
	for _, line := range strings.Split(block, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '-' || line[0] == '#' {
			continue // nested or list lines are not needed
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if _, dup := fm[k]; !dup {
			fm[k] = strings.TrimSpace(v)
		}
	}
	body := strings.TrimPrefix(src[at+4:], "\n") // at+4 <= len(src): the loop saw src[at:at+4]
	it.ID = unquote(fm["id"])
	if it.ID == "" {
		return it, ErrNoID
	}
	it.Title = unquote(fm["title"])
	it.Source = unquote(fm["source"])

	// Kind: standing rules and guardrails are named in "kind"; lessons in
	// "type". Everything else on the shelf is knowledge.
	switch k, t := unquote(fm["kind"]), unquote(fm["type"]); {
	case k == "standing-rule":
		it.Kind = "rule"
	case k == "guardrail" || t == "guardrail":
		it.Kind = "guardrail"
	case t == "lesson":
		it.Kind = "lesson"
	default:
		it.Kind = "knowledge"
	}
	// Status: the shelf index treats a note with no status as active.
	switch s := unquote(fm["status"]); s {
	case "", "active":
		it.Status = "active"
	case "superseded":
		it.Status = "superseded"
	default:
		it.Status = "retired"
	}
	// Source class: only an explicit label opens an item beyond internal use.
	switch unquote(fm["source_class"]) {
	case "open":
		it.Class = record.Open
	case "internal":
		it.Class = record.Internal
	default:
		it.Class = record.Unknown
	}
	it.CreatedDay = Day(fm["created"])
	if it.CreatedDay == 0 {
		it.CreatedDay = Day(fm["modified"])
	}
	if verifiedKey != "" {
		it.VerifiedDay = Day(fm[verifiedKey])
	}

	body = strings.TrimSpace(dropSections(body))
	// A rule or guardrail is never cut: it is served whole or not at all.
	if len(body) > maxText && !it.IsRule() {
		body = strings.TrimSpace(body[:cutAt(body, maxText)])
		it.Parent = it.ID // only a part of the note: say so
	}
	it.Text = body

	seen := map[string]bool{it.ID: true}
	add := func(rel, to string) {
		if to != "" && !seen[to] {
			seen[to] = true
			it.Links = append(it.Links, record.Link{Rel: rel, To: to})
		}
	}
	for _, to := range list(fm["related"]) {
		add("related", strings.Trim(to, "[]"))
	}
	for _, to := range list(fm["supersedes"]) {
		add("supersedes", strings.Trim(to, "[]"))
	}
	for _, m := range wikiLink.FindAllStringSubmatch(body, -1) {
		add("links_to", m[1])
	}
	return it, nil
}

// dropSections takes the "## Sources" and "## Provenance" sections out of a
// note body: each from its heading line to the next heading of the same or
// a higher level ("## " or "# "), or to the end. Every other section stays,
// also one that follows them. The citation itself is the item's Source.
// The heading must be exactly that word (spaces and one colon may follow):
// "## Sources of error" or "## Provenance and lineage" is a section of the
// note's own and stays.
func dropSections(body string) string {
	lines := strings.Split(body, "\n")
	out := lines[:0:0]
	skip := false
	for _, l := range lines {
		if strings.HasPrefix(l, "## ") || strings.HasPrefix(l, "# ") {
			h := strings.TrimSuffix(strings.TrimRight(l, " \t"), ":")
			skip = h == "## Sources" || h == "## Provenance"
		}
		if !skip {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// cutAt returns where to end a text longer than max bytes: at the last
// paragraph break in the second half of the first max bytes, else the last
// line break there, else the last space, else at max itself, moved back so
// that no character is cut. It expects len(s) > max >= 1.
func cutAt(s string, max int) int {
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	for _, sep := range []string{"\n\n", "\n", " "} {
		if i := strings.LastIndex(s[:cut], sep); i > max/2 {
			return i
		}
	}
	return cut
}

// Chunks splits a long item into pieces of at most max bytes, cutting at
// paragraph breaks, then line breaks, then spaces, and only inside a word
// when a single word is longer than max. The first piece keeps the item's
// id and links; later pieces get the id "<id>#<n>". Every piece of a split
// item, the first one too, has Parent set to the item's id, so each says
// that it is a part. Rules and guardrails are never split. An item that
// fits is returned alone and unchanged.
func Chunks(it record.Item, max int) []record.Item {
	if max < 1 || len(it.Text) <= max || it.IsRule() {
		return []record.Item{it}
	}
	var out []record.Item
	rest := it.Text
	for n := 1; rest != ""; n++ {
		cut := len(rest)
		if cut > max {
			cut = max // len(rest) > max here, so rest[cut] below is in range
			for cut > 0 && !utf8.RuneStart(rest[cut]) {
				cut-- // never cut inside a character; stops at 0 on text that is not UTF-8
			}
			for _, sep := range []string{"\n\n", "\n", " "} {
				if i := strings.LastIndex(rest[:cut], sep); i > max/2 {
					cut = i
					break
				}
			}
			if cut == 0 { // one character wider than max: take it whole
				_, cut = utf8.DecodeRuneInString(rest)
			}
		}
		piece := strings.TrimSpace(rest[:cut])
		rest = strings.TrimSpace(rest[cut:])
		if piece == "" {
			continue
		}
		c := it
		c.Text = piece
		c.Parent = it.Note()
		if len(out) > 0 {
			c.ID = it.ID + "#" + strconv.Itoa(len(out)+1)
			c.Links = nil
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return []record.Item{it}
	}
	if len(out) == 1 && out[0].Text == it.Text {
		return []record.Item{it} // nothing was split off: not a part
	}
	return out
}
