package main

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSplit(t *testing.T) {
	if got := split(" a, ,b,, c "); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("%q", got)
	}
	if got := split(""); got != nil {
		t.Fatalf("%q", got)
	}
}

// A write that fails leaves the old file whole and no temporary file; a
// write that works replaces it, owner-only.
func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "out.jsonl")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := writeFile(p, func(w *bufio.Writer) error {
		_, _ = w.WriteString("half")
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want the writer's error, got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Fatalf("a failed write changed the file: %q", b)
	}
	if err := writeFile(p, func(w *bufio.Writer) error {
		_, err := w.WriteString("new")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Fatalf("%q", b)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", fi.Mode(), err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 1 {
		t.Fatalf("temporary files left behind: %d entries", len(left))
	}
}

// prune keeps the newest exports, the one just written and the one the
// pointer names, and never touches a file this program did not name.
func TestPrune(t *testing.T) {
	dir := t.TempDir()
	name := func(c string) string { return "git-" + strings.Repeat(c, 40) + ".jsonl" }
	base := time.Now().Add(-time.Hour)
	mk := func(n string, age int) {
		t.Helper()
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		when := base.Add(-time.Duration(age) * time.Minute)
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	// a is the oldest and the pointer names it; b is the export just
	// written; c, d, e are earlier exports, c the newest of them.
	mk(name("a"), 50)
	mk(name("b"), 40)
	mk(name("c"), 10)
	mk(name("d"), 20)
	mk(name("e"), 30)
	mk(strings.TrimSuffix(name("e"), ".jsonl")+".f32", 30)
	mk("git-notes.jsonl", 90)                       // not a commit id
	mk("git-"+strings.Repeat("G", 40)+".jsonl", 90) // not hex
	mk("other.jsonl", 90)
	ptr := `{"generation":"g","items":"` + name("a") + `"}`
	if err := os.WriteFile(filepath.Join(dir, "current.json"), []byte(ptr), 0o600); err != nil {
		t.Fatal(err)
	}
	prune(dir, name("b"), 1)
	want := map[string]bool{
		name("a"): true, name("b"): true, name("c"): true, name("d"): false, name("e"): false,
		strings.TrimSuffix(name("e"), ".jsonl") + ".f32": false,
		"git-notes.jsonl": true, "git-" + strings.Repeat("G", 40) + ".jsonl": true, "other.jsonl": true, "current.json": true,
	}
	for n, keep := range want {
		_, err := os.Lstat(filepath.Join(dir, n))
		if keep && err != nil {
			t.Errorf("%s was removed", n)
		}
		if !keep && err == nil {
			t.Errorf("%s was kept", n)
		}
	}
}

// prune never reads the folder's name as a pattern: with the exports in
// a folder named "[a]", the folder "a" beside it is left alone.
func TestPruneStaysInItsFolder(t *testing.T) {
	root := t.TempDir()
	odd, plain := filepath.Join(root, "[a]"), filepath.Join(root, "a")
	past := time.Now().Add(-time.Hour)
	var all []string
	for _, d := range []string{odd, plain} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, c := range []string{"c", "d"} {
			p := filepath.Join(d, "git-"+strings.Repeat(c, 40)+".jsonl")
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, past, past); err != nil {
				t.Fatal(err)
			}
			all = append(all, p)
		}
	}
	prune(odd, "", 0)
	for _, p := range all {
		_, err := os.Lstat(p)
		if inOdd := filepath.Dir(p) == odd; inOdd == (err == nil) {
			t.Errorf("%s: there=%v", p, err == nil)
		}
	}
}
