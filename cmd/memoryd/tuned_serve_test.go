//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The program itself, asked what a tuned front asks (cut and linked_cut)
// with a question vector: only with -tuned does the linked note come too.
func TestTunedServiceAddsLinkedNotesByMeaning(t *testing.T) {
	dir, err := os.MkdirTemp("", "coa") // a socket path has a short limit
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	var items, vecs bytes.Buffer
	for i, link := range []string{`,"links":[{"rel":"related","to":"n-1"}]`, "", ""} {
		fmt.Fprintf(&items, `{"id":"n-%d","kind":"knowledge","status":"active","class":"open","title":"t","text":"quokka %d","source":"s","created_day":%d%s}`+"\n",
			i, i, time.Now().Unix()/86400, link)
		_ = binary.Write(&vecs, binary.LittleEndian, [][]float32{{1, 0}, {0.9, 0.4}, {0.95, 0.3}}[i])
	}
	ip, vp := filepath.Join(dir, "i"), filepath.Join(dir, "v")
	if err := os.WriteFile(ip, items.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vp, vecs.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	for n, c := range []struct {
		args string
		want []string
	}{
		{"", []string{"n-0"}},
		{"-tuned", []string{"n-0", "n-1"}},
		{"-tuned -linked-cut-by-meaning=false", []string{"n-0"}},
	} {
		sock := filepath.Join(dir, fmt.Sprint(n))
		var log bytes.Buffer
		p := exec.Command(os.Args[0], append([]string{"-items", ip, "-vectors", vp, "-dim", "2", "-links-ready", "-socket", sock, "-max-audience", "public"}, strings.Fields(c.args)...)...)
		p.Env = append(os.Environ(), "COA_TEST_RUN_MAIN=1")
		p.Stderr = &log
		if err := p.Start(); err != nil {
			t.Fatal(err)
		}
		cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", sock) }}}
		var resp *http.Response
		for range 100 {
			resp, err = cl.Post("http://coa/v1/recall", "application/json", strings.NewReader(
				`{"caller":"t","audience":"public","intent":"fact","text":"quokka","vector":[1,0],"budget_tokens":2000,"cut":1,"linked_cut":0.01}`))
			if err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		var a struct {
			Meaning bool
			Items   []struct{ ID string }
		}
		if err == nil {
			err = json.NewDecoder(resp.Body).Decode(&a)
			resp.Body.Close()
		}
		_ = p.Process.Signal(syscall.SIGTERM)
		werr := p.Wait()
		var ids []string
		for _, it := range a.Items {
			ids = append(ids, it.ID)
		}
		if err != nil || werr != nil || !a.Meaning || !slices.Equal(ids, c.want) {
			t.Fatalf("%q: %v (meaning %v), want %v; %v %v %s", c.args, ids, a.Meaning, c.want, err, werr, log.String())
		}
	}
}
