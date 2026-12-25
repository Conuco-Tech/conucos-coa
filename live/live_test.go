package live

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReloadKeepsTheOldOnFailure(t *testing.T) {
	var h Holder[string]
	if h.Current() != nil {
		t.Fatal("something in use before the first load")
	}
	ok := func(g string) func() (Loaded[string], error) {
		return func() (Loaded[string], error) { return Loaded[string]{Engine: "e-" + g, Generation: g, Items: 3}, nil }
	}
	if err := h.Reload(ok("g1")); err != nil {
		t.Fatal(err)
	}
	bad := errors.New("broken export")
	if err := h.Reload(func() (Loaded[string], error) { return Loaded[string]{Engine: "half", Generation: "g2"}, bad }); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	if c := h.Current(); c.Generation != "g1" || c.Engine != "e-g1" {
		t.Fatalf("a failed load replaced the record: %+v", c)
	}
	if s := h.Status(); s.Generation != "g1" || s.Items != 3 || s.Loads != 1 || s.Failed != 1 || !s.LastLoadFailed || s.LoadedAt == "" {
		t.Fatalf("status %+v", s)
	}
	if err := h.Reload(ok("g3")); err != nil {
		t.Fatal(err)
	}
	if s := h.Status(); s.Generation != "g3" || s.Loads != 2 || s.Failed != 1 || s.LastLoadFailed {
		t.Fatalf("status %+v", s)
	}
}

// Readers never see a half-made generation and are never blocked by a load.
func TestReadersDuringReloads(t *testing.T) {
	var h Holder[[]int]
	mk := func(n int) func() (Loaded[[]int], error) {
		return func() (Loaded[[]int], error) {
			e := make([]int, 100)
			for i := range e {
				e[i] = n
			}
			return Loaded[[]int]{Engine: e, Items: n}, nil
		}
	}
	if err := h.Reload(mk(0)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c := h.Current()
				for _, v := range c.Engine {
					if v != c.Items {
						t.Errorf("mixed generation: %d in %d", v, c.Items)
						return
					}
				}
			}
		}()
	}
	for n := 1; n <= 200; n++ {
		if err := h.Reload(mk(n)); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

func TestReadPointer(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "current.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The files a pointer names must be there, so that each refusal
	// below is for the reason its name gives.
	if err := os.Mkdir(filepath.Join(dir, "g"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"g/items.jsonl", "g/v.f32", "items.jsonl", "a"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := ReadPointer(write(`{"generation":"abc123","items":"g/items.jsonl","vectors":"g/v.f32","dim":768,"links_ready":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Items != filepath.Join(dir, "g", "items.jsonl") || p.Vectors != filepath.Join(dir, "g", "v.f32") || p.Dim != 768 || !p.LinksReady || p.Generation != "abc123" {
		t.Fatalf("%+v", p)
	}
	if p, err := ReadPointer(write(`{"generation":"g","items":"items.jsonl"}`)); err != nil || p.Vectors != "" {
		t.Fatal(p, err)
	}
	for name, body := range map[string]string{
		"empty":            ``,
		"not json":         `generation: g`,
		"no generation":    `{"items":"a"}`,
		"spaced id":        `{"generation":" g","items":"a"}`,
		"id with a line":   `{"generation":"g\nh","items":"a"}`,
		"no items":         `{"generation":"g"}`,
		"absolute items":   `{"generation":"g","items":"/etc/passwd"}`,
		"items leave":      `{"generation":"g","items":"../x.jsonl"}`,
		"items leave deep": `{"generation":"g","items":"a/../../x.jsonl"}`,
		"vectors leave":    `{"generation":"g","items":"a","vectors":"../v.f32"}`,
		"absolute vectors": `{"generation":"g","items":"a","vectors":"/tmp/v.f32"}`,
		"unknown field":    `{"generation":"g","items":"a","run":"x"}`,
		"text after":       `{"generation":"g","items":"a"} {"generation":"h","items":"b"}`,
		"stray bracket":    `{"generation":"g","items":"a"}}`,
		"bad dim":          `{"generation":"g","items":"a","dim":-1}`,
		"huge dim":         `{"generation":"g","items":"a","dim":70000}`,
		"too large":        `{"generation":"g","items":"a"}` + strings.Repeat(" ", MaxPointer),
	} {
		if _, err := ReadPointer(write(body)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if _, err := ReadPointer(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file taken")
	}
}

func TestWatch(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "current.json")
	put := func(body string) {
		tmp := p + ".new"
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
	}
	put("one")
	seen := StampOf(p)
	ctx, cancel := context.WithCancel(context.Background())
	hits := make(chan struct{}, 10)
	done := make(chan struct{})
	go func() {
		Watch(ctx, p, 5*time.Millisecond, seen, func() bool { hits <- struct{}{}; return true })
		close(done)
	}()
	wait := func(want bool) {
		t.Helper()
		select {
		case <-hits:
			if !want {
				t.Fatal("change reported where there was none")
			}
		case <-time.After(300 * time.Millisecond):
			if want {
				t.Fatal("change not reported")
			}
		}
	}
	wait(false) // unchanged
	put("two, longer")
	wait(true)
	wait(false) // reported once
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	wait(false) // gone is not a change
	put("three, longer still")
	wait(true)
	cancel()
	<-done
}

func TestStampOfMissing(t *testing.T) {
	if s := StampOf(filepath.Join(t.TempDir(), "none")); s.Found {
		t.Fatal(s)
	}
}

// A pointer replaced by rename is seen as changed even when the new file
// has the same size and the same time as the old one.
func TestWatchSeesAReplacedFileOfTheSameSizeAndTime(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "current.json")
	when := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	write := func(name, body string) {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, when, when); err != nil {
			t.Fatal(err)
		}
	}
	write(p, "aaaa")
	seen := StampOf(p)
	write(p+".new", "bbbb")
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
	if now := StampOf(p); now.same(seen) {
		t.Fatal("a replaced file passed for the same file")
	}
	if !StampOf(p).same(StampOf(p)) {
		t.Fatal("an unchanged file passed for a changed one")
	}
}

// A state whose load failed is tried again without a new publish, and
// taken once the load works.
func TestWatchTriesAFailedStateAgain(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "current.json")
	if err := os.WriteFile(p, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := StampOf(p)
	if err := os.WriteFile(p+".new", []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".new", p); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := make(chan int, 100)
	n := 0
	go Watch(ctx, p, 2*time.Millisecond, seen, func() bool {
		n++
		calls <- n
		return n >= 3 // fails twice, then works
	})
	deadline := time.After(2 * time.Second)
	for got := 0; got < 3; {
		select {
		case got = <-calls:
		case <-deadline:
			t.Fatalf("the failed state was tried %d times, want 3", got)
		}
	}
	select {
	case c := <-calls:
		t.Fatalf("a state that was taken was loaded again (call %d)", c)
	case <-time.After(150 * time.Millisecond):
	}
}

// A pointer may only name plain files in its own folder: not a link,
// which could lead anywhere, and not a missing file.
func TestPointerNamesPlainFilesOnly(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "items.jsonl")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "current.json")
	if err := os.WriteFile(p, []byte(`{"generation":"g","items":"items.jsonl"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPointer(p); !errors.Is(err, ErrPointer) {
		t.Fatalf("a link was taken as an items file: %v", err)
	}
	if err := os.WriteFile(p, []byte(`{"generation":"g","items":"gone.jsonl"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPointer(p); !errors.Is(err, ErrPointer) {
		t.Fatalf("a missing items file was taken: %v", err)
	}
}

func TestChecked(t *testing.T) {
	body := "one line\nand a tail the loader does not read"
	sum := sha256.Sum256([]byte(body))
	want := hex.EncodeToString(sum[:])
	first := func(r io.Reader) error { // reads only part of the input
		_, err := io.ReadFull(r, make([]byte, 8))
		return err
	}
	if err := Checked(strings.NewReader(body), want, first); err != nil {
		t.Fatalf("the right bytes were refused: %v", err)
	}
	if err := Checked(strings.NewReader(body+"x"), want, first); !errors.Is(err, ErrHash) {
		t.Fatalf("a byte added after what the loader read passed: %v", err)
	}
	if err := Checked(strings.NewReader("X"+body[1:]), want, first); !errors.Is(err, ErrHash) {
		t.Fatalf("a changed byte passed: %v", err)
	}
	if err := Checked(strings.NewReader("anything"), "", first); err != nil {
		t.Fatalf("no hash given means no check: %v", err)
	}
	boom := errors.New("boom")
	if err := Checked(strings.NewReader(body), want, func(io.Reader) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("the loader's own error was lost: %v", err)
	}
}

func TestPointerHashesAndEmbedder(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a", "v"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(dir, "current.json")
	h := strings.Repeat("ab", 32)
	read := func(body string) (Pointer, error) {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return ReadPointer(p)
	}
	pt, err := read(`{"generation":"g","items":"a","vectors":"v","dim":4,"items_sha256":"` + h + `","vectors_sha256":"` + h + `","embedder":"model:1"}`)
	if err != nil || pt.ItemsSHA256 != h || pt.VectorsSHA256 != h || pt.Embedder != "model:1" {
		t.Fatalf("%+v %v", pt, err)
	}
	for name, body := range map[string]string{
		"short hash":            `{"generation":"g","items":"a","items_sha256":"abcd"}`,
		"upper-case hash":       `{"generation":"g","items":"a","items_sha256":"` + strings.ToUpper(h) + `"}`,
		"not hex":               `{"generation":"g","items":"a","items_sha256":"` + strings.Repeat("zz", 32) + `"}`,
		"vectors hash, no file": `{"generation":"g","items":"a","vectors_sha256":"` + h + `"}`,
		"embedder with a line":  `{"generation":"g","items":"a","embedder":"m\nx"}`,
		"long embedder":         `{"generation":"g","items":"a","embedder":"` + strings.Repeat("m", 201) + `"}`,
	} {
		if _, err := read(body); !errors.Is(err, ErrPointer) {
			t.Errorf("%s: taken (%v)", name, err)
		}
	}
}

// A pointer may not reach its files through a folder that is a link.
func TestPointerRefusesALinkedFolder(t *testing.T) {
	dir := t.TempDir()
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "items.jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real", "items.jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, "away")); err != nil {
		t.Skipf("no links here: %v", err)
	}
	p := filepath.Join(dir, "current.json")
	write := func(items string) {
		if err := os.WriteFile(p, []byte(`{"generation":"g","items":"`+items+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("away/items.jsonl")
	if _, err := ReadPointer(p); !errors.Is(err, ErrPointer) {
		t.Fatalf("a file behind a linked folder was accepted: %v", err)
	}
	write("real/items.jsonl")
	if _, err := ReadPointer(p); err != nil {
		t.Fatalf("a file in a real folder was refused: %v", err)
	}
}
