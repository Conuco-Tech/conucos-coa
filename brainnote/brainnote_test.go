package brainnote

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Conuco-Tech/conucos-coa/record"
)

const note = "---\nid: n-1\ntitle: \"A: title\"\ntype: reference\nkind: standing-rule\nstatus: superseded\ncreated: 2026-12-17\nmodified: 2026-12-20\nsource: card:EX-1\nsource_class: internal\nrelated: [n-2, \"n-3\"]\nsources:\n  - https://example.org\n---\n# Heading\n\nBody text with [[n-4]] and [[n-2|again]] and [[n-1]].\n\n## Sources\n\n- hidden\n"

func TestParse(t *testing.T) {
	it, err := Parse(note)
	if err != nil {
		t.Fatal(err)
	}
	if it.ID != "n-1" || it.Title != "A: title" || it.Kind != "rule" || it.Status != "superseded" ||
		it.Class != record.Internal || it.Source != "card:EX-1" || it.CreatedDay != Day("2026-12-17") {
		t.Fatalf("fields wrong: %+v", it)
	}
	if it.Text != "# Heading\n\nBody text with [[n-4]] and [[n-2|again]] and [[n-1]]." {
		t.Fatalf("body wrong: %q", it.Text)
	}
	want := []record.Link{{Rel: "related", To: "n-2"}, {Rel: "related", To: "n-3"}, {Rel: "links_to", To: "n-4"}}
	if len(it.Links) != len(want) {
		t.Fatalf("links wrong: %+v", it.Links)
	}
	for i := range want {
		if it.Links[i] != want[i] {
			t.Fatalf("link %d wrong: %+v", i, it.Links[i])
		}
	}
}

func TestDefaultsAreStrict(t *testing.T) {
	it, err := Parse("---\nid: x\ntitle: T\nmodified: 2026-01-02\nstatus: draft\n---\nbody")
	if err != nil {
		t.Fatal(err)
	}
	if it.Class != record.Unknown || it.Status != "retired" || it.Kind != "knowledge" || it.CreatedDay != Day("2026-01-02") || it.Text != "body" {
		t.Fatalf("defaults wrong: %+v", it)
	}
	if _, err := Parse("no front matter"); err != ErrNoFrontMatter {
		t.Fatal("missing front matter accepted")
	}
	if _, err := Parse("---\ntitle: T\n---\nb"); err != ErrNoID {
		t.Fatal("missing id accepted")
	}
	if Day("not a date") != 0 || Day("1969-01-01") != 0 || Day("1970-01-02") != 1 {
		t.Fatal("Day wrong")
	}
}

func TestFrontMatterEnd(t *testing.T) {
	it, err := Parse("---\nid: a\ntitle: T\nnote: x\n---not the end\nkind: guardrail\n---\nbody ---\n")
	if err != nil || it.Kind != "guardrail" || it.Text != "body ---" {
		t.Fatalf("delimiter inside the block mishandled: %+v %v", it, err)
	}
	if _, err := Parse("---\n---\nbody"); err != ErrNoID {
		t.Fatalf("empty front matter: %v", err)
	}
	for _, src := range []string{"---\n---", "---\n---\n", "---\n", "---", "---\n\n---", "---\nid: a\n---"} {
		_, _ = Parse(src) // must not panic
	}
	if it, err := Parse("---\nid: a\n---"); err != nil || it.ID != "a" || it.Text != "" {
		t.Fatalf("note with no body: %+v %v", it, err)
	}
	if _, err := Parse("---\nid: a\n---oops"); err != ErrNoFrontMatter {
		t.Fatalf("unterminated front matter: %v", err)
	}
	long := "---\nid: a\n---\n" + strings.Repeat("\u00e9", MaxText)
	it, err = Parse(long)
	if err != nil || len(it.Text) > MaxText || !utf8.ValidString(it.Text) {
		t.Fatalf("long body cut badly: %d %v", len(it.Text), err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(note)
	f.Add("---\n---")
	f.Add("---\nid: a\n---x\n---\n")
	f.Fuzz(func(t *testing.T, src string) {
		it, err := Parse(src)
		if err == nil && (it.ID == "" || len(it.Text) > MaxText) {
			t.Fatalf("bad item accepted: %+v", it)
		}
	})
}

func TestChunks(t *testing.T) {
	para := strings.Repeat("word ", 30) // 150 bytes
	it := record.Item{ID: "n", Kind: "knowledge", Title: "T", Text: strings.TrimSpace(strings.Repeat(para+"\n\n", 10)),
		Links: []record.Link{{Rel: "related", To: "m"}}}
	cs := Chunks(it, 400)
	if len(cs) < 4 || cs[0].ID != "n" || cs[0].Parent != "n" || len(cs[0].Links) != 1 {
		t.Fatalf("first chunk wrong: %d %+v", len(cs), cs[0])
	}
	var joined []string
	for i, c := range cs {
		if len(c.Text) > 400 || c.Text == "" || c.Title != "T" || c.Note() != "n" {
			t.Fatalf("chunk %d wrong: %d bytes", i, len(c.Text))
		}
		if i > 0 && (c.Parent != "n" || c.ID != "n#"+strconv.Itoa(i+1) || c.Links != nil) {
			t.Fatalf("chunk %d ids wrong: %+v", i, c)
		}
		joined = append(joined, strings.Fields(c.Text)...)
	}
	if len(joined) != len(strings.Fields(it.Text)) {
		t.Fatalf("words lost: %d of %d", len(joined), len(strings.Fields(it.Text)))
	}
	if len(Chunks(it, 0)) != 1 || len(Chunks(it, len(it.Text))) != 1 {
		t.Fatal("item that fits was split")
	}
	// Text one byte longer than max, and exactly max: no panic, nothing lost.
	for _, text := range []string{strings.Repeat("a", 401), strings.Repeat("a", 400), strings.Repeat("\u00e9", 201), "a " + strings.Repeat("b", 400)} {
		n := 0
		for _, c := range Chunks(record.Item{ID: "e", Kind: "knowledge", Text: text}, 400) {
			n += len(c.Text)
		}
		if n < len(strings.ReplaceAll(text, " ", "")) {
			t.Fatalf("bytes lost at the edge: %d of %d", n, len(text))
		}
	}
	rule := it
	rule.Kind = "rule"
	if len(Chunks(rule, 400)) != 1 {
		t.Fatal("rule was split")
	}
}

func FuzzChunks(f *testing.F) {
	f.Add("a b c\n\nd e f", 4)
	f.Add(strings.Repeat("\u00e9", 50), 3)
	f.Add("x", 1)
	f.Fuzz(func(t *testing.T, text string, max int) {
		if max < 1 || max > 1000 || !utf8.ValidString(text) {
			return
		}
		cs := Chunks(record.Item{ID: "n", Kind: "knowledge", Text: text}, max)
		n := 0
		for _, c := range cs {
			if !utf8.ValidString(c.Text) || (len(cs) > 1 && len(c.Text) > max && utf8.RuneCountInString(c.Text) > 1) {
				t.Fatalf("bad chunk %q for max %d", c.Text, max)
			}
			n += len(strings.Fields(c.Text))
		}
		if len(cs) > 1 && n < len(strings.Fields(text)) {
			t.Fatalf("words lost: %d of %d", n, len(strings.Fields(text)))
		}
	})
}

// Text that is not UTF-8 (a shelf file read as raw bytes) must be split
// without a fault and without losing a byte.
func TestChunksOnTextThatIsNotUTF8(t *testing.T) {
	text := strings.Repeat("\x80", 500)
	cs := Chunks(record.Item{ID: "n", Kind: "knowledge", Text: text}, 100)
	total := 0
	for _, c := range cs {
		total += len(c.Text)
	}
	if len(cs) < 2 || total != len(text) {
		t.Fatalf("%d pieces holding %d of %d bytes", len(cs), total, len(text))
	}
}

// The verification date is copied from the key the owner names and from
// nowhere else; without a key, or without a date there, a note is unverified.
func TestVerifiedKey(t *testing.T) {
	src := "---\nid: v-1\ntitle: t\nkind: rule\napproved: 2026-12-20\nverified: not yet\n---\nbody\n"
	for _, c := range []struct {
		key  string
		want int64
	}{{"", 0}, {"approved", Day("2026-12-20")}, {"verified", 0}, {"missing", 0}} {
		it, err := ParseWith(src, MaxText, c.key)
		if err != nil || it.VerifiedDay != c.want {
			t.Errorf("key %q: verified day %d, want %d (%v)", c.key, it.VerifiedDay, c.want, err)
		}
	}
	if it, _ := Parse(src); it.VerifiedDay != 0 {
		t.Fatal("Parse must not mark a note verified")
	}
	// Every piece of a split note carries the note's date.
	it, _ := ParseWith("---\nid: v-2\ntitle: t\napproved: 2026-12-20\n---\n"+strings.Repeat("word ", 200), 256<<10, "approved")
	for _, p := range Chunks(it, 300) {
		if p.VerifiedDay != Day("2026-12-20") {
			t.Fatalf("piece %s lost the date", p.ID)
		}
	}
}
