//go:build unix

package inbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// private returns a fresh folder closed to group and others.
func private(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

var at = time.Date(2026, 12, 22, 22, 30, 0, 0, time.UTC)

func good() Note {
	return Note{Caller: "bot-a", Kind: "knowledge", Title: "Sockets have a path limit", Text: "macOS allows 104 bytes.\nLinux allows 108.", SourceURL: "https://example.org/unix"}
}

func TestPut(t *testing.T) {
	dir := private(t)
	id, created, err := Put(dir, good(), at)
	if err != nil || !created || !strings.HasPrefix(id, "mem-") || len(id) != 28 {
		t.Fatalf("put: %q %v %v", id, created, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var s Stored
	if err := json.Unmarshal(b, &s); err != nil || s.ID != id || s.ReceivedAt != "2026-12-22T22:30:00Z" || s.Schema != Schema || s.Family != "unknown" || s.TextSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(good().Text))) || s.Class != "unknown" || s.Note.Text != good().Text {
		t.Fatalf("stored: %+v %v", s, err)
	}
	fi, _ := os.Stat(filepath.Join(dir, id+".json"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", fi.Mode().Perm())
	}
	// The same note again, from another caller, is not written twice and
	// the first copy stays.
	n := good()
	n.Caller = "bot-b"
	id2, created, err := Put(dir, n, at.Add(time.Hour))
	if err != nil || created || id2 != id {
		t.Fatalf("second put: %q %v %v", id2, created, err)
	}
	b2, _ := os.ReadFile(filepath.Join(dir, id+".json"))
	if string(b2) != string(b) {
		t.Fatal("first copy was changed")
	}
	// No temp files are left behind.
	es, _ := os.ReadDir(dir)
	if len(es) != 1 {
		t.Fatalf("files in inbox: %d", len(es))
	}
}

func TestRefusals(t *testing.T) {
	dir := private(t)
	bad := map[string]func(*Note){
		"rule":             func(n *Note) { n.Kind = "rule" },
		"guardrail":        func(n *Note) { n.Kind = "guardrail" },
		"no kind":          func(n *Note) { n.Kind = "" },
		"class":            func(n *Note) { n.Class = "public" },
		"no source":        func(n *Note) { n.SourceURL = "" },
		"file source":      func(n *Note) { n.SourceURL = "file:///etc/passwd" },
		"no host":          func(n *Note) { n.SourceURL = "https://" },
		"path only":        func(n *Note) { n.SourceURL = "https:///etc/passwd" },
		"opaque":           func(n *Note) { n.SourceURL = "https:example.org" },
		"user info":        func(n *Note) { n.SourceURL = "https://user:pw@example.org/" },
		"loopback name":    func(n *Note) { n.SourceURL = "http://localhost:8080/x" },
		"loopback ip":      func(n *Note) { n.SourceURL = "http://127.0.0.1/x" },
		"loopback ip6":     func(n *Note) { n.SourceURL = "http://[::1]/x" },
		"private ip":       func(n *Note) { n.SourceURL = "http://192.168.1.5/x" },
		"mapped private":   func(n *Note) { n.SourceURL = "http://[::ffff:10.0.0.1]/x" },
		"metadata ip":      func(n *Note) { n.SourceURL = "http://169.254.169.254/latest" },
		"decimal host":     func(n *Note) { n.SourceURL = "https://2130706433/" },
		"hex host":         func(n *Note) { n.SourceURL = "https://0x7f.1/" },
		"hex host 2":       func(n *Note) { n.SourceURL = "https://0x7f000001/" },
		"short host":       func(n *Note) { n.SourceURL = "http://127.1/" },
		"octal host":       func(n *Note) { n.SourceURL = "http://0177.0.0.1/" },
		"bare name":        func(n *Note) { n.SourceURL = "https://intranet/x" },
		"trailing dots":    func(n *Note) { n.SourceURL = "https://example../x" },
		"tailnet range":    func(n *Note) { n.SourceURL = "http://100.100.100.100/" },
		"test range":       func(n *Note) { n.SourceURL = "http://198.18.0.1/" },
		"reserved range":   func(n *Note) { n.SourceURL = "http://240.0.0.1/" },
		"nat64":            func(n *Note) { n.SourceURL = "http://[64:ff9b::7f00:1]/" },
		"6to4":             func(n *Note) { n.SourceURL = "http://[2002:7f00:1::]/" },
		"port too big":     func(n *Note) { n.SourceURL = "https://example.org:65536/" },
		"port zero":        func(n *Note) { n.SourceURL = "https://example.org:0/" },
		"port leading 0":   func(n *Note) { n.SourceURL = "https://example.org:080/" },
		"port empty":       func(n *Note) { n.SourceURL = "https://example.org:/x" },
		"bare nip.io":      func(n *Note) { n.SourceURL = "https://nip.io/" },
		"bare localtest":   func(n *Note) { n.SourceURL = "https://localtest.me./x" },
		"bare home.arpa":   func(n *Note) { n.SourceURL = "http://home.arpa/" },
		"long host":        func(n *Note) { n.SourceURL = "https://" + strings.Repeat("a.", 130) + "org/" },
		"long label":       func(n *Note) { n.SourceURL = "https://" + strings.Repeat("a", 64) + ".org/" },
		"empty label":      func(n *Note) { n.SourceURL = "https://a..example.org/" },
		"address in name":  func(n *Note) { n.SourceURL = "https://127.0.0.1.nip.io/" },
		"address in name2": func(n *Note) { n.SourceURL = "https://10-0-0-1.sslip.io/" },
		"local ending":     func(n *Note) { n.SourceURL = "https://nas.local/x" },
		"internal ending":  func(n *Note) { n.SourceURL = "https://db.internal/x" },
		"bad percent":      func(n *Note) { n.SourceURL = "https://example.org/%zz" },
		"hangul filler":    func(n *Note) { n.Title = "a\u3164b" },
		"choseong filler":  func(n *Note) { n.Title = "a\u115fb" },
		"braille blank":    func(n *Note) { n.Text = "a\u2800b" },
		"grapheme joiner":  func(n *Note) { n.Text = "a\u034fb" },
		"replacement":      func(n *Note) { n.Text = "a\ufffdb" },
		"private use":      func(n *Note) { n.Text = "a\ue000b" },
		"unassigned":       func(n *Note) { n.Text = "a\U000e0fffb" },
		"no-break space":   func(n *Note) { n.Title = "a\u00a0b" },
		"wide space":       func(n *Note) { n.Title = "a\u3000b" },
		"variation sel":    func(n *Note) { n.Text = "a\ufe0fb" },
		"stacked marks":    func(n *Note) { n.Text = "a\u0301\u0301\u0301\u0301b" },
		"spaced source":    func(n *Note) { n.SourceURL = "https://example.org/a b" },
		"bad source id":    func(n *Note) { n.SourceID = "a\nb" },
		"family":           func(n *Note) { n.Family = "Some Maker" },
		"family start":     func(n *Note) { n.Family = "-maker" },
		"family long":      func(n *Note) { n.Family = strings.Repeat("a", MaxFamily+1) },
		"area":             func(n *Note) { n.Area = "../x" },
		"long quote":       func(n *Note) { n.Quote = strings.Repeat("w ", 25) + "w" },
		"quote lines":      func(n *Note) { n.Quote = "a\nb" },
		"many points":      func(n *Note) { n.Points = make([]string, MaxPoints+1) },
		"empty point":      func(n *Note) { n.Points = []string{"a", ""} },
		"no title":         func(n *Note) { n.Title = "" },
		"no text":          func(n *Note) { n.Text = "" },
		"no caller":        func(n *Note) { n.Caller = "" },
		"long title":       func(n *Note) { n.Title = strings.Repeat("x", MaxTitle+1) },
		"long text":        func(n *Note) { n.Text = strings.Repeat("x", MaxText+1) },
		"long source":      func(n *Note) { n.SourceURL = "https://" + strings.Repeat("x", MaxSource) },
		"newline title":    func(n *Note) { n.Title = "a\nb" },
		"control in text":  func(n *Note) { n.Text = "a\x00b" },
		"escape in text":   func(n *Note) { n.Text = "a\x1b[31mb" },
		"rtl override":     func(n *Note) { n.Title = "safe\u202egnp.exe" },
		"zero width":       func(n *Note) { n.Text = "pass\u200bword" },
		"line separator":   func(n *Note) { n.Text = "a\u2028b" },
		"para separator":   func(n *Note) { n.Text = "a\u2029b" },
		"bom":              func(n *Note) { n.Text = "a\ufeffb" },
		"c1 control":       func(n *Note) { n.Text = "a\u0085b" },
		"soft hyphen":      func(n *Note) { n.SourceURL = "https://exa\u00admple.org" },
		"hidden in point":  func(n *Note) { n.Points = []string{"a\u200fb"} },
		"hidden in quote":  func(n *Note) { n.Quote = "a\u2066b" },
		"tab in title":     func(n *Note) { n.Title = "a\tb" },
		"bad utf8":         func(n *Note) { n.Text = "a\xffb" },
		"padded":           func(n *Note) { n.Title = " padded " },
	}
	for name, f := range bad {
		n := good()
		f(&n)
		if _, _, err := Put(dir, n, at); !errors.Is(err, ErrNote) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatalf("a refused note left %d files", len(es))
	}
	// The text of a note cannot choose its file name: the id is a hash.
	n := good()
	n.Title = "../../etc/passwd"
	id, _, err := Put(dir, n, at)
	if err != nil || strings.ContainsAny(id, "/.") {
		t.Fatalf("id %q %v", id, err)
	}
}

func TestFolderAndFull(t *testing.T) {
	dir := private(t)
	for _, mode := range []os.FileMode{0o777, 0o755, 0o750, 0o702} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Put(dir, good(), at); !errors.Is(err, ErrFolder) {
			t.Fatalf("folder mode %o: %v", mode, err)
		}
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Put(filepath.Join(dir, "missing"), good(), at); err == nil {
		t.Fatal("missing folder accepted")
	}
	// One place is left: of many different notes handed in at once,
	// exactly one gets it.
	for i := 0; i < MaxPending-1; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d.json", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	var made, full atomic.Int32
	for i := 0; i < 48; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := good()
			n.Title = fmt.Sprintf("note %d", i)
			_, created, err := Put(dir, n, at)
			switch {
			case errors.Is(err, ErrFull):
				full.Add(1)
			case err == nil && created:
				made.Add(1)
			default:
				t.Error(created, err)
			}
		}()
	}
	wg.Wait()
	es, _ := os.ReadDir(dir)
	if made.Load() != 1 || full.Load() != 47 || len(es) != MaxPending {
		t.Fatalf("at the cap: %d made, %d refused, %d files", made.Load(), full.Load(), len(es))
	}
	if _, _, err := Put(dir, good(), at); !errors.Is(err, ErrFull) {
		t.Fatalf("full inbox: %v", err)
	}
}

// Many callers handing in the same note at once produce one file.
func TestSameNoteAtOnce(t *testing.T) {
	dir := private(t)
	var wg sync.WaitGroup
	made := make(chan bool, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created, err := Put(dir, good(), at)
			if err != nil {
				t.Error(err)
			}
			made <- created
		}()
	}
	wg.Wait()
	close(made)
	n := 0
	for c := range made {
		if c {
			n++
		}
	}
	es, _ := os.ReadDir(dir)
	if n != 1 || len(es) != 1 {
		t.Fatalf("created %d times, %d files", n, len(es))
	}
}

// Every optional field is taken, and the id follows the content, not the
// class, area, family or caller.
func TestFullNoteAndID(t *testing.T) {
	dir := private(t)
	n := good()
	n.SourceID, n.Family, n.Area, n.Class = "src-unix-01", "claude", "networking", "internal"
	n.Quote = "The path is limited to 104 bytes."
	n.Points = []string{"macOS: 104 bytes", "Linux: 108 bytes"}
	id, created, err := Put(dir, n, at)
	if err != nil || !created {
		t.Fatal(id, created, err)
	}
	m := n
	m.Caller, m.Family, m.Area = "other", "openai", ""
	if ID(m) != id {
		t.Fatal("id depends on caller, family or area")
	}
	// The same note under another class is a note of its own: handing it
	// in as internal after open keeps both, so the stricter label stays.
	open := n
	open.Class = "open"
	oid, created, err := Put(dir, open, at)
	if err != nil || !created || oid == id {
		t.Fatal("class is not part of the id:", oid, created, err)
	}
	if err := os.Remove(filepath.Join(dir, oid+".json")); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(*Note){
		"text":   func(x *Note) { x.Text += "." },
		"quote":  func(x *Note) { x.Quote = "" },
		"points": func(x *Note) { x.Points = []string{"macOS: 104 bytes"} },
		"split":  func(x *Note) { x.Points = []string{"macOS: 104 bytes", "Linux:", "108 bytes"} },
		"source": func(x *Note) { x.SourceID = "" },
	} {
		x := n
		f(&x)
		if ID(x) == id {
			t.Errorf("%s does not change the id", name)
		}
	}
	// A handled note moved to a subfolder does not block or count.
	if err := os.Mkdir(filepath.Join(dir, "done"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, id+".json"), filepath.Join(dir, "done", id+".json")); err != nil {
		t.Fatal(err)
	}
	if _, created, err := Put(dir, n, at); err != nil || !created {
		t.Fatal("after move:", created, err)
	}
}

// Ordinary text in other scripts, with accents and emoji-free symbols, is
// taken.
func TestOtherScriptsTaken(t *testing.T) {
	dir := private(t)
	n := good()
	n.Title = "Límite de ruta: 104 bytes — señal <b> & más"
	n.Text = "El conuco es la raíz.\n日本語のテキスト。\nTiếng Việt: ễ ậ (decomposed: e\u0302\u0303)"
	for _, ok := range []string{"https://8.8.8.8/x", "https://[2001:4860:4860::8888]/x", "https://example.org.:8443/x", "https://xn--r8jz45g.xn--zckzah/"} {
		n.SourceURL = ok
		if err := Check(&n); err != nil {
			t.Fatalf("%s refused", ok)
		}
	}
	n.SourceURL = "https://例え.jp/path?q=1#frag"
	id, created, err := Put(dir, n, at)
	if err != nil || !created {
		t.Fatal(created, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, id+".json"))
	var s Stored
	if err := json.Unmarshal(b, &s); err != nil || s.Title != n.Title || s.Text != n.Text || !bytes.Contains(b, []byte("<b> & más")) || !bytes.HasSuffix(b, []byte("}\n")) {
		t.Fatalf("stored: %v %s", err, b)
	}
}

// Any short maker label is taken: the service names no maker.
func TestFamilyIsAnyShortLabel(t *testing.T) {
	for _, f := range []string{"", "unknown", "some-maker", "maker.v2", "a_b", "0x"} {
		n := good()
		n.Family = f
		if err := Check(&n); err != nil {
			t.Fatalf("%q refused: %v", f, err)
		}
		if f == "" && n.Family != "unknown" {
			t.Fatalf("empty family became %q", n.Family)
		}
	}
}

// A refusal names the field that failed and nothing the field held.
func TestRefusalNamesField(t *testing.T) {
	ok := Note{Caller: "c", Kind: "lesson", Title: "t", Text: "x", SourceID: "s"}
	for field, change := range map[string]func(*Note){
		"kind":      func(n *Note) { n.Kind = "rule-SECRET" },
		"class":     func(n *Note) { n.Class = "SECRET" },
		"title":     func(n *Note) { n.Title = "" },
		"text":      func(n *Note) { n.Text = "SECRET\x00" },
		"source_id": func(n *Note) { n.SourceID, n.SourceURL = "", "" },
		"quote":     func(n *Note) { n.Quote = strings.Repeat("SECRET ", MaxQuoteWords+1) },
	} {
		n := ok
		change(&n)
		err := Check(&n)
		if !errors.Is(err, ErrNote) || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), "SECRET") {
			t.Fatalf("%s: %v", field, err)
		}
	}
	if err := Check(&ok); err != nil {
		t.Fatal(err)
	}
}
