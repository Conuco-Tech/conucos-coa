//go:build unix

package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// What a fact question carries to the service: nothing extra by default,
// the whole set with -tuned, and a setting named on the command line as it
// was named.
func TestTunedSettingsReachTheService(t *testing.T) {
	// A socket path has a short limit, so not t.TempDir().
	dir, err := os.MkdirTemp("", "coa")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan map[string]any, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		got <- b
		_, _ = w.Write([]byte(`{"items":[],"not_found":true,"generation":"g"}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	for _, c := range []struct {
		args                string
		cut, linked, budget any
	}{
		{"", nil, nil, 1000.0},
		{"-tuned", 0.95, 0.8, 2000.0},
		{"-tuned -linked-cut=0", 0.95, nil, 2000.0},
		{"-tuned -linked-cut=0.5", 0.95, 0.5, 2000.0},
		{"-tuned -cut=0", nil, nil, 2000.0},
	} {
		p := exec.Command(os.Args[0], append([]string{"-socket", sock, "-audience", "public"}, strings.Fields(c.args)...)...)
		p.Env = append(os.Environ(), "COA_TEST_RUN_MAIN=1")
		p.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"recall","arguments":{"text":"a question"}}}
`)
		if out, err := p.CombinedOutput(); err != nil || len(got) != 1 {
			t.Fatalf("%q: %v, %d requests: %s", c.args, err, len(got), out)
		}
		if b := <-got; b["intent"] != "fact" || b["cut"] != c.cut || b["linked_cut"] != c.linked || b["budget_tokens"] != c.budget {
			t.Fatalf("%q sent %v", c.args, b)
		}
	}
}
