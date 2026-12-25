package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/record"
)

func TestAddLinks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l.jsonl")
	lines := `{"src":"a","dst":"b","rel":"related"}
{"src":"a","dst":"b","rel":"links_to"}
{"src":"a","dst":"a","rel":"related"}
{"src":"a","dst":"zz","rel":"related"}
{"src":"b","dst":"a","rel":"cites"}
{"src":"b","dst":"c","rel":"depends_on"}

{"src":"c","dst":"a","rel":"shares_source"}
`
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	items := []record.Item{{ID: "a"}, {ID: "b"}, {ID: "c", Links: []record.Link{{Rel: "links_to", To: "a"}}}}
	ids := map[string]bool{"a": true, "b": true, "c": true}
	added, ignored, err := addLinks(p, items, ids)
	if err != nil || added != 2 || ignored != 5 {
		t.Fatalf("added %d ignored %d err %v", added, ignored, err)
	}
	if len(items[0].Links) != 1 || items[0].Links[0] != (record.Link{Rel: "related", To: "b"}) ||
		len(items[1].Links) != 1 || items[1].Links[0].To != "c" || len(items[2].Links) != 1 {
		t.Fatalf("links wrong: %+v", items)
	}
	if err := os.WriteFile(p, []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addLinks(p, items, ids); err == nil {
		t.Fatal("bad line accepted")
	}
}

// A shelf folder that does not exist is passed over and reported; a
// folder name is not a pattern; another read failure, or no folder at
// all, is an error.
func TestShelfFiles(t *testing.T) {
	root := t.TempDir()
	odd, plain := filepath.Join(root, "[a]"), filepath.Join(root, "a")
	for d, names := range map[string][]string{odd: {"z.md", "b.md", "skip.txt"}, plain: {"other.md"}} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if err := os.WriteFile(filepath.Join(d, n), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	gone := filepath.Join(root, "gone")
	paths, missing, err := shelfFiles([]string{gone, odd})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(odd, "b.md"), filepath.Join(odd, "z.md")}
	if !reflect.DeepEqual(paths, want) || !reflect.DeepEqual(missing, []string{gone}) {
		t.Fatalf("paths %v, missing %v", paths, missing)
	}
	if _, missing, err := shelfFiles([]string{gone, filepath.Join(root, "gone2")}); err == nil || len(missing) != 2 {
		t.Fatalf("no folder at all: err %v, missing %v", err, missing)
	}
	file := filepath.Join(plain, "other.md")
	if _, _, err := shelfFiles([]string{odd, file}); err == nil {
		t.Fatal("a file given as a shelf folder was accepted")
	}
}
