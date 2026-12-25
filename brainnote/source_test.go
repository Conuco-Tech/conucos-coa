package brainnote

import (
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/record"
)

const head = "---\nid: n1\ntitle: T\n---\n"

// Only the Sources and Provenance sections are left out. A section that
// follows them is part of the note and stays.
func TestSectionsAfterSourcesStay(t *testing.T) {
	src := head + "Lead.\n\n## Sources\n- a book\n\n## Caveats\nDo not use on Fridays.\n\n## Provenance\nrun 7\n### detail\nx\n\n## What it changes\nMuch.\n\n## Sources: \nmore\n# Top\nEnd.\n\n## Sources of error\nKept."
	it, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	want := "Lead.\n\n## Caveats\nDo not use on Fridays.\n\n## What it changes\nMuch.\n\n# Top\nEnd.\n\n## Sources of error\nKept."
	if it.Text != want || it.Parent != "" {
		t.Fatalf("got %q parent %q", it.Text, it.Parent)
	}
	// A note with neither section is served as written.
	plain := "One.\n\n## Caveats\nTwo.\n\n### Sources inside\nThree."
	if it, _ := Parse(head + plain); it.Text != plain {
		t.Fatalf("plain note changed: %q", it.Text)
	}
}

// A note over the limit is cut at a paragraph, never inside a word, and
// says that it is a part. A rule is never cut.
func TestACutIsMarked(t *testing.T) {
	para := strings.TrimSpace(strings.Repeat("word ", 40))
	body := strings.Repeat(para+"\n\n", 60) // 12,060 bytes
	it, err := ParseMax(head+body, 6000)
	if err != nil {
		t.Fatal(err)
	}
	if it.Parent != "n1" || len(it.Text) > 6000 || len(it.Text) < 3000 || !strings.HasSuffix(it.Text, "word") ||
		!strings.HasPrefix(body, it.Text+"\n\n") {
		t.Fatalf("cut wrong: parent %q, %d bytes, ends %q", it.Parent, len(it.Text), it.Text[len(it.Text)-12:])
	}
	// One long run with no break still ends on a whole character.
	long := strings.Repeat("\u00e9", 5000)
	if it, _ := ParseMax(head+long, 6001); it.Parent != "n1" || len(it.Text) != 6000 || strings.ToValidUTF8(it.Text, "") != it.Text {
		t.Fatalf("run cut wrong: %d bytes", len(it.Text))
	}
	// A note that fits is whole and unmarked.
	if it, _ := ParseMax(head+para, 6000); it.Parent != "" || it.Text != para {
		t.Fatalf("whole note marked: %+v", it)
	}
	rule := "---\nid: r1\nkind: standing-rule\n---\n" + body
	if it, _ := ParseMax(rule, 6000); it.Parent != "" || it.Text != strings.TrimSpace(body) {
		t.Fatalf("rule was cut: parent %q, %d bytes", it.Parent, len(it.Text))
	}
}

func TestSupersedesIsALink(t *testing.T) {
	it, err := Parse("---\nid: new\nsupersedes: [old-1, \"old-2\", new]\nrelated: old-1\n---\nText.")
	if err != nil {
		t.Fatal(err)
	}
	// old-1 is already linked as related; one link per target.
	want := []record.Link{{Rel: "related", To: "old-1"}, {Rel: "supersedes", To: "old-2"}}
	if len(it.Links) != 2 || it.Links[0] != want[0] || it.Links[1] != want[1] {
		t.Fatalf("links %+v", it.Links)
	}
}

// Every piece of a split note says it is a part; a note that fits does not.
func TestEveryPieceIsMarked(t *testing.T) {
	it := record.Item{ID: "n", Kind: "knowledge", Text: strings.TrimSpace(strings.Repeat("alpha beta gamma\n\n", 40))}
	for i, c := range Chunks(it, 200) {
		if c.Parent != "n" {
			t.Fatalf("piece %d has parent %q", i, c.Parent)
		}
	}
	small := record.Item{ID: "s", Kind: "knowledge", Text: "short"}
	if cs := Chunks(small, 200); len(cs) != 1 || cs[0].Parent != "" {
		t.Fatalf("small item marked: %+v", cs)
	}
	// A note already cut at the size limit keeps its mark when it fits.
	small.Parent = "s"
	if cs := Chunks(small, 200); len(cs) != 1 || cs[0].Parent != "s" {
		t.Fatalf("cut note lost its mark: %+v", cs)
	}
}
