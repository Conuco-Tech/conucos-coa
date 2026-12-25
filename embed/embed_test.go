package embed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// server answers like an embeddings server; reply shapes what it sends.
func server(t *testing.T, reply func(inputs []string) (int, string)) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "m" {
			w.WriteHeader(400)
			return
		}
		seen = append(seen, req.Input...)
		code, body := reply(req.Input)
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return s, &seen
}

func good(inputs []string) (int, string) {
	var parts []string
	// Sent last first with explicit positions, to check they are honoured.
	for i := len(inputs) - 1; i >= 0; i-- {
		parts = append(parts, fmt.Sprintf(`{"index":%d,"embedding":[%d,0,4]}`, i, 3*(i+1)))
	}
	return 200, `{"data":[` + strings.Join(parts, ",") + `]}`
}

func client(t *testing.T, url string) *Client {
	t.Helper()
	c, err := New(Config{URL: url, Model: "m", QueryPrefix: "q: ", DocPrefix: "title: {title} | text: ", DocChars: 5, Dim: 3, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEmbed(t *testing.T) {
	s, seen := server(t, good)
	c := client(t, s.URL)
	v, err := c.Embed(context.Background(), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	// Text 0 got [3,0,4] and text 1 got [6,0,4], each scaled to length 1.
	if math.Abs(float64(v[0][0])-0.6) > 1e-6 || math.Abs(float64(v[0][2])-0.8) > 1e-6 || v[1][0] <= v[0][0] {
		t.Fatalf("%v", v)
	}
	for _, x := range v {
		var sum float64
		for _, f := range x {
			sum += float64(f) * float64(f)
		}
		if math.Abs(sum-1) > 1e-6 {
			t.Fatalf("length %v", sum)
		}
	}
	q, err := c.Query(context.Background(), "where?")
	if err != nil || len(q) != 3 {
		t.Fatal(err)
	}
	if got := (*seen)[2]; got != "q: where?" {
		t.Fatalf("sent %q", got)
	}
	if got := c.DocText("T", "héllo wörld"); got != "title: T | text: héllo" {
		t.Fatalf("doc text %q", got)
	}
	if got := c.DocText("T", "abc"); got != "title: T | text: abc" {
		t.Fatalf("doc text %q", got)
	}
}

func TestBadAnswers(t *testing.T) {
	for name, body := range map[string]string{
		"not json":      `oops`,
		"too few":       `{"data":[{"index":0,"embedding":[1,0,0]}]}`,
		"wrong size":    `{"data":[{"index":0,"embedding":[1,0]},{"index":1,"embedding":[1,0,0]}]}`,
		"same position": `{"data":[{"index":0,"embedding":[1,0,0]},{"index":0,"embedding":[1,0,0]}]}`,
		"out of range":  `{"data":[{"index":0,"embedding":[1,0,0]},{"index":5,"embedding":[1,0,0]}]}`,
		"zero vector":   `{"data":[{"index":0,"embedding":[0,0,0]},{"index":1,"embedding":[1,0,0]}]}`,
		"huge value":    `{"data":[{"index":0,"embedding":[1e308,1e308,1e308]},{"index":1,"embedding":[1,0,0]}]}`,
		"empty":         `{}`,
	} {
		s, _ := server(t, func([]string) (int, string) { return 200, body })
		if v, err := client(t, s.URL).Embed(context.Background(), []string{"a", "b"}); err == nil || v != nil {
			t.Errorf("%s: taken", name)
		}
	}
	s, _ := server(t, func([]string) (int, string) { return 500, `{"data":[]}` })
	if _, err := client(t, s.URL).Embed(context.Background(), []string{"a"}); !errors.Is(err, ErrAnswer) {
		t.Errorf("status 500: %v", err)
	}
	// A redirect is not followed: the text must not go to another host.
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer other.Close()
	red := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/embeddings", http.StatusTemporaryRedirect)
	}))
	defer red.Close()
	if _, err := client(t, red.URL).Embed(context.Background(), []string{"a"}); err == nil || hit {
		t.Errorf("redirect followed: %v %v", err, hit)
	}
	// Slow server: the caller's time limit ends the wait.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	if _, err := client(t, slow.URL).Embed(ctx, []string{"a"}); err == nil || time.Since(t0) > 250*time.Millisecond {
		t.Errorf("slow server: %v after %s", err, time.Since(t0))
	}
	c := client(t, slow.URL)
	if _, err := c.Embed(context.Background(), nil); err == nil {
		t.Error("no texts taken")
	}
	if _, err := c.Embed(context.Background(), make([]string, MaxBatch+1)); err == nil {
		t.Error("too many texts taken")
	}
}

func TestAddressMustBeLoopback(t *testing.T) {
	base := Config{Model: "m", Dim: 3}
	for _, u := range []string{"", "http://localhost:11450", "http://example.org:80", "https://127.0.0.1:11450", "http://10.0.0.5:11450",
		"http://127.0.0.1", "http://user:pw@127.0.0.1:11450", "http://127.0.0.1:11450/other", "http://127.0.0.1:11450/?a=1",
		"http://0.0.0.0:11450", "http://[fe80::1%25en0]:11450", "http://2130706433:11450", "http://127.1:11450", "ftp://127.0.0.1:21"} {
		c := base
		c.URL = u
		if _, err := New(c); !errors.Is(err, ErrAddress) {
			t.Errorf("%q: %v", u, err)
		}
	}
	for _, u := range []string{"http://127.0.0.1:11450", "http://127.0.0.1:11450/", "http://[::1]:11450", "http://127.8.9.10:1"} {
		c := base
		c.URL = u
		if _, err := New(c); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	bad := base
	bad.URL = "http://127.0.0.1:1"
	bad.Model = ""
	if _, err := New(bad); err == nil {
		t.Error("no model taken")
	}
	bad = base
	bad.URL, bad.Dim = "http://127.0.0.1:1", 0
	if _, err := New(bad); err == nil {
		t.Error("no size taken")
	}
}

func TestDocsAndCache(t *testing.T) {
	calls := 0
	s, seen := server(t, func(in []string) (int, string) { calls++; return good(in) })
	c := client(t, s.URL)
	docs := []Doc{{"A", "one"}, {"B", "two"}, {"A", "one"}, {"C", "three"}}
	cache := map[Key][]float32{}
	v, keys, sent, err := c.Docs(context.Background(), docs, cache)
	if err != nil || len(v) != 4 || sent != 3 || calls != 1 || len(*seen) != 3 || keys[0] != keys[2] || keys[0] == keys[1] {
		t.Fatal(err, len(v), sent, calls, *seen)
	}
	if &v[0][0] != &v[2][0] {
		t.Fatal("the same text got two vectors")
	}
	// Round trip through a file, then nothing is sent for known text.
	path := t.TempDir() + "/cache.bin"
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	uniq, uv := []Key{keys[0], keys[1], keys[3]}, [][]float32{v[0], v[1], v[3]}
	if err := WriteCache(f, 3, uniq, uv); err != nil {
		t.Fatal(err)
	}
	f.Close()
	back, err := LoadCache(path, 3)
	if err != nil || len(back) != 3 || back[keys[1]][0] != v[1][0] {
		t.Fatal(err, len(back))
	}
	docs = append(docs, Doc{"D", "four"})
	v2, _, sent, err := c.Docs(context.Background(), docs, back)
	if err != nil || sent != 1 || calls != 2 || v2[1][0] != v[1][0] {
		t.Fatal(err, sent, calls)
	}
	// Another model or a changed title is another key.
	other, _ := New(Config{URL: s.URL, Model: "m2", Dim: 3})
	if c.KeyOf("x") == other.KeyOf("x") || c.KeyOf(c.DocText("A", "one")) == c.KeyOf(c.DocText("A2", "one")) {
		t.Fatal("keys collide")
	}
	// Damage is noticed; a missing file is an empty cache.
	if m, err := LoadCache(t.TempDir()+"/none", 3); err != nil || len(m) != 0 {
		t.Fatal(err)
	}
	if _, err := LoadCache(path, 4); !errors.Is(err, ErrCache) {
		t.Fatal("wrong size taken", err)
	}
	b, _ := os.ReadFile(path)
	for name, bad := range map[string][]byte{"cut": b[:len(b)-3], "magic": append([]byte("X"), b[1:]...), "nan": append(append([]byte{}, b[:len(b)-4]...), 0, 0, 0xc0, 0x7f)} {
		p := t.TempDir() + "/bad"
		os.WriteFile(p, bad, 0o600)
		if m, err := LoadCache(p, 3); !errors.Is(err, ErrCache) || len(m) != 0 {
			t.Errorf("%s: taken (%d entries, %v)", name, len(m), err)
		}
	}
	// A server fault returns nothing at all.
	down, _ := server(t, func([]string) (int, string) { return 500, "" })
	if v, _, _, err := client(t, down.URL).Docs(context.Background(), docs, map[Key][]float32{}); err == nil || v != nil {
		t.Fatal("partial vectors returned")
	}
	var buf strings.Builder
	if err := WriteVectors(&buf, [][]float32{{1, 0, 0}, {0, 1, 0}}); err != nil || buf.Len() != 24 {
		t.Fatal(err, buf.Len())
	}
}
