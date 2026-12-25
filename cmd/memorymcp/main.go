//go:build unix

// Command memorymcp is the Model Context Protocol front of the memory
// service. A tool starts it as a child process and speaks to it over
// standard input and output; it passes each call to the memory service on
// its owner-only Unix socket. It holds no data and no secrets.
package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/indexclient"
	"github.com/Conuco-Tech/conucos-coa/mcpfront"
	"github.com/Conuco-Tech/conucos-coa/tuned"
)

// unixBackend posts to the memory service over its Unix socket.
type unixBackend struct{ c *http.Client }

func (b unixBackend) Post(path string, body []byte) (int, []byte, error) {
	resp, err := b.c.Post("http://memory"+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	// The largest answer is a full budget of text; 8 MB is far above it.
	const most = 8 << 20
	ans, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err == nil && len(ans) > most {
		return 0, nil, mcpfront.ErrTooLarge
	}
	return resp.StatusCode, ans, err
}

func main() {
	sock := flag.String("socket", "", "Unix socket of the memory service (required)")
	aud := flag.String("audience", "public", "audience this front asks for: public, partner or internal; the service refuses more than its socket allows")
	caller := flag.String("caller", "mcp", "caller name written to the service's meter")
	remember := flag.Bool("remember", false, "offer the remember tool (the service must run with -inbox)")
	maxBudget := flag.Int("max-budget", 8000, "most tokens a model may ask for in one call")
	defBudget := flag.Int("default-budget", 1000, "token budget when the model names none")
	factBudget := flag.Int("fact-budget", 0, "token budget for a fact question when the model names none (0 = -default-budget); rules and history keep -default-budget")
	linkBudget := flag.Int("linked-budget", 0, "token budget for a multi_hop question when the model names none (0 = -default-budget)")
	cut := flag.Float64("cut", 0, "end a search answer early when the first item is clearly ahead: items ranked below this share of the first item's rank are left out (0 to 1; 0 = off)")
	linkedCut := flag.Float64("linked-cut", 0, "with -cut: add up to two items that are linked to the answer's items and rank at least at this share of the first item's rank (0 to 1; 0 = off)")
	tell := flag.Bool("tell-nothing", false, "tell the calling model to say \"I have nothing on that\" when the notes do not answer. A small local model that was measured then refused most questions whose answer was in its notes; try it on your model first")
	useTuned := flag.Bool("tuned", false, "use the measured set of request settings: "+tuned.List(tuned.Front())+". A setting named on the command line keeps the value given there; start the service with its own -tuned as well (off by default)")
	flag.Parse()
	// Standard output carries protocol messages only; everything else
	// goes to standard error.
	log.SetOutput(os.Stderr)
	if *useTuned {
		applied, kept, err := tuned.Apply(flag.CommandLine, tuned.Front())
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("memorymcp: -tuned sets %s; named on the command line: %s", tuned.List(applied), tuned.List(kept))
	}
	if *sock == "" || len(*sock) > indexclient.MaxPath {
		log.Fatal("-socket is required and must be at most ", indexclient.MaxPath, " bytes")
	}
	if !gate.Valid(gate.Audience(*aud)) {
		log.Fatal("-audience must be public, partner or internal")
	}
	if !(*cut >= 0 && *cut <= 1 && *linkedCut >= 0 && *linkedCut <= 1) {
		log.Fatal("-cut and -linked-cut must be between 0 and 1")
	}
	if *caller == "" || len(*caller) > 100 {
		log.Fatal("-caller must be 1 to 100 bytes")
	}
	if *defBudget < 1 || *maxBudget < *defBudget || *maxBudget > 200000 {
		log.Fatal("budgets must satisfy 1 <= default <= max <= 200000")
	}
	if *factBudget < 0 || *factBudget > *maxBudget {
		log.Fatal("-fact-budget must be between 0 and -max-budget (with -tuned it is 2000 unless you name it)")
	}
	if *linkBudget < 0 || *linkBudget > *maxBudget {
		log.Fatal("-linked-budget must be between 0 and -max-budget (with -tuned it is 2000 unless you name it)")
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	be := unixBackend{&http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", *sock)
			},
			MaxIdleConns: 2, IdleConnTimeout: 60 * time.Second,
		},
	}}
	cfg := mcpfront.Config{Name: "memory", Version: "0.1.0", Caller: *caller, Audience: *aud, Remember: *remember,
		MaxBudget: *maxBudget, DefaultBudget: *defBudget, FactBudget: *factBudget, LinkedBudget: *linkBudget, Cut: *cut, LinkedCut: *linkedCut, TellNothing: *tell}
	if err := mcpfront.Serve(os.Stdin, os.Stdout, be, cfg); err != nil {
		log.Fatal(err)
	}
}
