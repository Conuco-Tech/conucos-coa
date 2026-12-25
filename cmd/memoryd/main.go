// Command memoryd serves the memory layer's recall call over HTTP on the
// loopback address. It loads one JSON Lines export of the record at start.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/embed"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/inbox"
	"github.com/Conuco-Tech/conucos-coa/indexclient"
	"github.com/Conuco-Tech/conucos-coa/listen"
	"github.com/Conuco-Tech/conucos-coa/live"
	"github.com/Conuco-Tech/conucos-coa/recall"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/search"
	"github.com/Conuco-Tech/conucos-coa/store"
	"github.com/Conuco-Tech/conucos-coa/store/pgstore"
	"github.com/Conuco-Tech/conucos-coa/store/sqlitestore"
	"github.com/Conuco-Tech/conucos-coa/tuned"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

// atEnd reports whether nothing but white space follows the value just
// decoded. dec.More alone misses a stray closing bracket.
func atEnd(dec *json.Decoder) bool {
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

// maxBody is the largest request body read; each call has its own,
// smaller limit on top.
const maxBody = 256 << 10

// maxHeldBytes is the most bytes of finished answers kept for callers
// that have not read them yet, all callers together.
const maxHeldBytes = 64 << 20

// storeLoadWait is the longest one load from the database may take.
const storeLoadWait = 5 * time.Minute

// maxConns is the most connections open at once; further ones wait in
// the system's queue. Each open connection may hold a request body of up
// to maxBody while it is being read, so this bounds that memory too.
const maxConns = 512

// capped lets at most cap(places) connections be open at once.
type capped struct {
	net.Listener
	places chan struct{}
}

func (l capped) Accept() (net.Conn, error) {
	l.places <- struct{}{}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.places
		return nil, err
	}
	return &counted{Conn: c, places: l.places}, nil
}

// counted gives its place back when it is closed, once.
type counted struct {
	net.Conn
	places chan struct{}
	once   sync.Once
}

func (c *counted) Close() error {
	c.once.Do(func() { <-c.places })
	return c.Conn.Close()
}

// held keeps an answer in memory until the place it was worked out in
// has been given back.
type held struct {
	head http.Header
	code int
	buf  bytes.Buffer
}

func (h *held) Header() http.Header { return h.head }

func (h *held) WriteHeader(code int) {
	if h.code == 0 {
		h.code = code
	}
}

func (h *held) Write(p []byte) (int, error) {
	if h.code == 0 {
		h.code = http.StatusOK
	}
	return h.buf.Write(p)
}

func busy(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "1")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"error":"busy, try again"}` + "\n"))
}

// limit lets at most places calls be worked on at once by next and
// refuses the rest at once. Searches hold a processor each and are not
// cut short when a caller goes away, so they are capped, not queued.
//
// An answer waits in memory from the moment its place is given back until
// its caller has read it. maxHeld bounds the bytes of all answers waiting
// so; an answer that would go over it is dropped and its caller told to
// try again, so slow readers cannot make the process grow without limit.
func limit(next http.Handler, places int, maxHeld int64) http.Handler {
	slots := make(chan struct{}, places)
	var heldBytes atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The status page does no search and must answer when the slots
		// are full, which is when it is needed most.
		if r.URL.Path == "/v1/status" {
			next.ServeHTTP(w, r)
			return
		}
		// A place is held only while the call is worked on. The body is
		// read before one is taken and the answer is written after it is
		// given back, so a caller that sends or reads slowly holds its
		// own connection, for as long as the server's timeouts allow,
		// and no place.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad request body"}` + "\n"))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		select {
		case slots <- struct{}{}:
			h := &held{head: http.Header{}}
			func() {
				defer func() { <-slots }()
				next.ServeHTTP(h, r)
			}()
			n := int64(h.buf.Len())
			if heldBytes.Add(n) > maxHeld {
				heldBytes.Add(-n)
				busy(w)
				return
			}
			defer heldBytes.Add(-n)
			for k, v := range h.head {
				w.Header()[k] = v
			}
			if h.code == 0 {
				h.code = http.StatusOK
			}
			w.WriteHeader(h.code)
			_, _ = w.Write(h.buf.Bytes())
		default:
			busy(w)
		}
	})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:11470", "listen address (loopback only by default)")
	path := flag.String("items", "", "JSON Lines export of the record")
	gen := flag.String("generation", "unknown", "record generation id")
	links := flag.Bool("links-ready", false, "links in the export are of this generation")
	meter := flag.String("meter", "", "append one JSON line per call to this file")
	spath := flag.String("store", "", "single-file store made by memorypack (instead of -items and -vectors)")
	pgschema := flag.String("pg-schema", "", "load from this PostgreSQL schema (instead of -items or -store); connection settings come from the PG* environment variables and ~/.pgpass, never from a flag")
	stem := flag.Bool("stem", false, "reduce English words to their stem in keyword search (off by default)")
	share := flag.Float64("keyword-share", recall.DefaultKeywordShare, "keyword share of the fused score, 0 to 1")
	ixsock := flag.String("index-socket", "", "Unix socket of the index process (optional; speeds up the vector scan)")
	vpath := flag.String("vectors", "", "little-endian float32 vectors, one row per item in export order (optional)")
	dim := flag.Int("dim", 768, "vector size")
	ceil := flag.String("max-audience", "public", "widest audience this listener may serve: public, partner or internal")
	sock := flag.String("socket", "", "serve on this Unix socket instead of -addr; only the user that runs the service can connect (mode 0600)")
	inboxDir := flag.String("inbox", "", "folder for notes handed in by POST /v1/remember (needs -socket; the folder must be the service user's, mode 0700)")
	current := flag.String("current", "", "pointer file naming the generation to serve (instead of -items, -store or -pg-schema): JSON with generation, items, and optionally vectors, dim and links_ready, file names relative to the pointer's folder; replace it by rename to publish a new generation, and the service takes it without a restart")
	needHash := flag.Bool("require-hashes", false, "with -current: refuse a pointer that does not carry the hash of every file it names")
	inflight := flag.Int("max-inflight", 64, "most calls worked on at once; further calls are answered 503 at once")
	every := flag.Duration("reload-every", 2*time.Second, "how often to look for a changed -current or -store file; 0 turns the watch off (a hangup signal still reloads)")
	embURL := flag.String("embed-url", "", "local embedding server (http on a loopback IP address, for example http://127.0.0.1:11450); when set, a recall that brings no vector has its question embedded here so meaning search takes part")
	embModel := flag.String("embed-model", "", "model name sent to the embedding server (needed with -embed-url)")
	embPrefix := flag.String("embed-query-prefix", embed.DefaultQueryPrefix, "text put in front of a question before embedding; must match how the stored vectors were made")
	embWait := flag.Duration("embed-timeout", 400*time.Millisecond, "longest wait for the embedding server per question; past it the answer is by keyword search only")
	walkIn := flag.Bool("walk-inbound", false, "a walk over links also follows a link back from the item it names to the item that names it (off by default: links are followed one way)")
	walkNear := flag.Bool("walk-linked-first", false, "order a walk answer by closeness: each start item is followed by the items one link away from it (off by default: the answer is ordered by rank, so weaker start items come before linked items)")
	linkMean := flag.Bool("linked-cut-by-meaning", false, "let a request's linked_cut act on answers that search by meaning took part in too; off, it acts on keyword search only")
	walkByQ := flag.Bool("walk-by-question", false, "with -walk-linked-first: put the items linked to a start item in the order of their own search score for the question")
	walkLead := flag.Int("walk-lead", 0, "with -walk-linked-first: how many start items come before any linked item (0 = 1)")
	walkFill := flag.Bool("walk-fill", false, "with -walk-linked-first: pass over an item that does not fit the rest of the budget and go on to later items (fuller answers, more tokens)")
	weak := flag.Float64("weak-below", 0, "weak-match mark from 0 to 1: a fact or multi_hop answer whose best meaning-search score is below it is returned unchanged with weak_match set, so the caller can say that nothing close was found (0, the default, is off)")
	floor := flag.Float64("min-meaning", 0, "meaning floor from 0 to 1: a fact or multi_hop question whose best meaning-search score is below it gets an empty answer in place of the nearest far items (0, the default, is off; acts only when meaning search takes part)")
	exactID := flag.Bool("exact-id", false, "a fact or multi_hop question that is only the id of an item puts that item first, and neither -min-meaning nor -weak-below acts on that answer (off by default)")
	age := flag.Bool("age-ranking", false, "lower the rank of items that were not confirmed for a long time (off by default: what is current is decided by the record's own status, and an item ranks by relevance alone)")
	trustFlag := flag.String("verified-only", "off", "trust level: off serves every item; rules keeps a rule or guardrail the record does not mark verified out of every pack and answer; all serves verified items only. An item is verified when its verified_day is set in the export. What is kept back is counted in each answer and the kept-back rules are named in each pack. While a level keeps anything back, the outside index (-index-socket) is not used and search scans in process")
	remote := flag.Bool("allow-remote", false, "allow a listen address that is not loopback (public audience only)")
	useTuned := flag.Bool("tuned", false, "use the measured set of search settings: "+tuned.List(tuned.Service())+". A setting named on the command line keeps the value given there (off by default)")
	flag.Parse()
	if *useTuned {
		applied, kept, err := tuned.Apply(flag.CommandLine, tuned.Service())
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("memoryd: -tuned sets %s; named on the command line: %s", tuned.List(applied), tuned.List(kept))
	}
	trust, terr := recall.ParseTrust(*trustFlag)
	if terr != nil {
		log.Fatalf("-verified-only: %v", terr)
	}
	policy := decay.Flat()
	if *age {
		policy = decay.Default()
	}
	// A remembered note is written under the service user's name, so the
	// call is offered only where the caller is known to be that user: on
	// the owner-only socket, never on a network address.
	if *inboxDir != "" && *sock == "" {
		log.Fatal("-inbox needs -socket")
	}
	sources := 0
	for _, s := range []string{*path, *spath, *pgschema, *current} {
		if s != "" {
			sources++
		}
	}
	if sources != 1 {
		log.Fatal("give exactly one of -items, -store, -pg-schema or -current")
	}
	if *path == "" && *vpath != "" {
		log.Fatal("-vectors goes with -items; a store carries its own vectors and a pointer names its own")
	}
	if *ixsock != "" && len(*ixsock) > indexclient.MaxPath {
		log.Fatal(indexclient.ErrPath)
	}
	var emb *embed.Client
	if *embURL != "" {
		if *embWait <= 0 {
			log.Fatal("-embed-timeout must be positive")
		}
		var err error
		if emb, err = embed.New(embed.Config{URL: *embURL, Model: *embModel, QueryPrefix: *embPrefix, Dim: *dim, Timeout: *embWait}); err != nil {
			log.Fatal(err)
		}
	}
	var embFails atomic.Int64
	if *every < 0 {
		log.Fatal("-reload-every must not be negative")
	}
	if *inflight < 1 || *inflight > 4096 {
		log.Fatal("-max-inflight must be between 1 and 4096")
	}
	// The audience in a request is only a request. The operator sets the
	// ceiling per listener; a wider ask is refused. A listener that is not
	// on loopback may serve the public audience only.
	ceiling := gate.Audience(*ceil)
	if !gate.Valid(ceiling) {
		log.Fatal("-max-audience must be public, partner or internal")
	}
	var err error
	if *sock != "" {
		// A socket is local and owner-only, so it needs no address check.
		if *remote {
			log.Fatal("-allow-remote does not go with -socket")
		}
	} else {
		host, _, e := net.SplitHostPort(*addr)
		if e != nil {
			log.Fatal(e)
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			if !*remote || ceiling != gate.Public {
				log.Fatal("a listen address that is not a loopback IP needs -allow-remote and -max-audience public")
			}
		}
	}
	// Each generation gets its own client for the index process. made is
	// the one the last load built; inUse is the one of the generation
	// being served. swap runs one load at a time and, once a new
	// generation serves, closes the client of the one before, so its
	// idle connections do not stay open for the life of the process.
	var made, inUse *indexclient.Client
	var swapMu sync.Mutex
	// load builds one generation from the configured source. It runs at
	// start and again for every live update; it never ends the process.
	load := func() (live.Loaded[*recall.Engine], error) {
		var out live.Loaded[*recall.Engine]
		ipath, vp, g, lr, d := *path, *vpath, *gen, *links, *dim
		var pt live.Pointer
		if *current != "" {
			var err error
			if pt, err = live.ReadPointer(*current); err != nil {
				return out, err
			}
			if *needHash && (pt.ItemsSHA256 == "" || (pt.Vectors != "" && pt.VectorsSHA256 == "")) {
				return out, fmt.Errorf("generation %s: the pointer carries no hash for a file it names (-require-hashes)", pt.Generation)
			}
			// Vectors made with one model cannot be searched with a
			// question embedded by another, even at the same size: the
			// answers would look fine and be wrong.
			if pt.Embedder != "" && *embURL != "" && pt.Embedder != *embModel {
				return out, fmt.Errorf("generation %s has vectors made with %q, but questions are embedded with %q", pt.Generation, pt.Embedder, *embModel)
			}
			ipath, vp, g, lr = pt.Items, pt.Vectors, pt.Generation, pt.LinksReady
			if pt.Dim != 0 {
				d = pt.Dim
			}
		}
		var items []record.Item
		var stored *store.Snapshot
		if *spath != "" || *pgschema != "" {
			var src store.Reader = sqlitestore.File{Path: *spath}
			if *pgschema != "" {
				// Read-only session; the role should hold SELECT only.
				src = pgstore.DB{Schema: *pgschema}
			}
			var err error
			if *pgschema != "" {
				// A database that does not answer must not hold a
				// live update, and every later one, for ever.
				lctx, done := context.WithTimeout(context.Background(), storeLoadWait)
				stored, err = pgstore.DB{Schema: *pgschema}.LoadContext(lctx)
				done()
			} else {
				stored, err = src.Load()
			}
			if err != nil {
				return out, err
			}
			items, g = stored.Items, stored.Generation
			// The same rule as for a pointer: vectors made with one
			// model are not searched with questions from another.
			if stored.Vectors != nil && stored.Embedder != "" && *embURL != "" && stored.Embedder != *embModel {
				return out, fmt.Errorf("generation %s has vectors made with %q, but questions are embedded with %q", g, stored.Embedder, *embModel)
			}
		} else {
			f, err := os.Open(ipath)
			if err != nil {
				return out, err
			}
			err = live.Checked(f, pt.ItemsSHA256, func(r io.Reader) (e error) { items, e = record.Load(r); return })
			f.Close()
			if err != nil {
				return out, fmt.Errorf("items file: %w", err)
			}
		}
		eng, err := recall.NewTrusted(g, items, lr, policy, search.Options{Stem: *stem}, trust)
		if err != nil {
			return out, err
		}
		if trust != recall.TrustOff {
			// Counts only: ids and text stay out of the log.
			h := eng.Withheld(gate.Internal)
			log.Printf("memoryd: -verified-only %s: generation %s keeps back %d unverified active items, %d of them rules or guardrails", *trustFlag, g, h.Items, len(h.Rules))
		}
		if err := eng.SetKeywordShare(*share); err != nil {
			return out, err
		}
		eng.SetWalk(recall.Walk{Inbound: *walkIn, LinkedFirst: *walkNear, ByQuestion: *walkByQ, Lead: *walkLead, Fill: *walkFill})
		eng.LinkedByMeaning = *linkMean
		eng.SetExactID(*exactID)
		if err := eng.SetMeaningFloor(*floor); err != nil {
			return out, err
		}
		if err := eng.SetWeakBelow(*weak); err != nil {
			return out, err
		}
		if stored != nil && stored.Vectors != nil {
			vs, err := vector.FromSlice(stored.Vectors, stored.Dim)
			if err != nil {
				return out, err
			}
			if err := eng.SetVectors(vs); err != nil {
				return out, err
			}
		}
		if vp != "" {
			vf, err := os.Open(vp)
			if err != nil {
				return out, err
			}
			var vs *vector.Set
			err = live.Checked(vf, pt.VectorsSHA256, func(r io.Reader) (e error) { vs, e = vector.Load(r, d, len(items)); return })
			vf.Close()
			if err != nil {
				return out, fmt.Errorf("vectors file: %w", err)
			}
			if err := eng.SetVectors(vs); err != nil {
				return out, err
			}
		}
		if *ixsock != "" {
			if !eng.HasVectors() {
				return out, errors.New("-index-socket needs vectors (-vectors, a pointer that names them, or a store that carries them)")
			}
			// The index process only speeds up the vector scan. Every answer
			// is confirmed against this process's own vectors, and a failed
			// or unconfirmed answer falls back to the scan here. After a
			// live update the index process may still hold the generation
			// before; its answers then fail that check and the scan here
			// answers, until the index process is given the new vectors.
			made = indexclient.New(*ixsock, len(items), 2*time.Second)
			eng.SetNearest(made)
		}
		return live.Loaded[*recall.Engine]{Engine: eng, Generation: g, Items: len(items)}, nil
	}
	// The watched file's stamp is taken before the first load, so a
	// change that lands while loading is still seen afterwards.
	watched := *current
	if watched == "" {
		watched = *spath
	}
	stamp := live.StampOf(watched)
	var hold live.Holder[*recall.Engine]
	swap := func() error {
		// A load leaves behind the files as read and the generation that was
		// replaced. The runtime would hold on to that memory for the next
		// load, hours away, so it is given back to the system: last, after
		// the lock is released.
		defer debug.FreeOSMemory()
		swapMu.Lock()
		defer swapMu.Unlock()
		made = nil
		if err := hold.Reload(load); err != nil {
			return err
		}
		if inUse != nil {
			inUse.Close()
		}
		inUse = made
		return nil
	}
	if err := swap(); err != nil {
		log.Fatal(err)
	}
	if *ixsock != "" {
		log.Printf("memoryd: vector scan via index process at %s, in-process scan as fallback", *ixsock)
	}
	reload := func(why string) bool {
		before := hold.Current().Generation
		t0 := time.Now()
		if err := swap(); err != nil {
			log.Printf("memoryd: live update refused (%s), still serving generation %s: %v", why, before, err)
			return false
		}
		c := hold.Current()
		log.Printf("memoryd: live update (%s): generation %s -> %s, %d items, loaded in %s", why, before, c.Generation, c.Items, time.Since(t0).Round(time.Millisecond))
		return true
	}
	// A hangup signal asks for a reload from any source. A pointer file
	// or a store file is also watched, so publishing a new generation is
	// enough on its own.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			reload("signal")
		}
	}()
	if watched != "" && *every > 0 {
		go live.Watch(context.Background(), watched, *every, stamp, func() bool { return reload("file changed") })
	}
	var mf *meterFile
	if *meter != "" {
		if mf, err = openMeter(*meter); err != nil {
			log.Fatal(err)
		}
		// The same hangup signal reopens the meter file, so it can be
		// rotated: rename the file, then send the signal.
		rot := make(chan os.Signal, 1)
		signal.Notify(rot, syscall.SIGHUP)
		go func() {
			for range rot {
				if err := mf.Reopen(); err != nil {
					log.Printf("memoryd: meter file not reopened, still writing to the old one: %v", err)
				}
			}
		}()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/recall", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var req recall.Request
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, `{"error":"bad request body"}`, http.StatusBadRequest)
			return
		}
		if !atEnd(dec) {
			http.Error(w, `{"error":"bad request body"}`, http.StatusBadRequest)
			return
		}
		if gate.Valid(req.Audience) && !gate.Within(req.Audience, ceiling) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"audience not allowed on this listener"}` + "\n"))
			return
		}
		today := time.Now().UTC().Unix() / 86400
		// One generation answers the whole call, even if a live update
		// lands while it runs.
		eng := hold.Current().Engine
		// A caller that brings no vector gets its question embedded here,
		// on this machine, so meaning search takes part. If the embedding
		// server is slow, down or answers with another vector size, the
		// call is answered by keyword search and says so ("meaning":false).
		embedded := false
		if emb != nil && len(req.Vector) == 0 && strings.TrimSpace(req.Text) != "" && len(req.Text) <= recall.MaxText && router.Valid(req.Intent) && req.Intent != router.Rules && eng.VectorDim() == emb.Dim() {
			ctx, cancel := context.WithTimeout(r.Context(), *embWait)
			v, err := emb.Query(ctx, req.Text)
			cancel()
			if err == nil {
				req.Vector, embedded = v, true
			} else if n := embFails.Add(1); n == 1 || n%100 == 0 {
				log.Printf("memoryd: question not embedded, answered by keyword search (%d so far): %v", n, err)
			}
		}
		resp, err := eng.Recall(req, today)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
		if mf != nil {
			line, _ := json.Marshal(map[string]any{
				"ts": start.UTC().Format(time.RFC3339), "caller": req.Caller, "call": "recall",
				"route": resp.Route, "fell_back": resp.FellBack, "items": len(resp.Items),
				"tokens_out": resp.TokensOut, "meaning": resp.Meaning, "embedded_here": embedded, "generation": resp.Generation,
				"ms": time.Since(start).Milliseconds(),
			})
			mf.Line(line)
		}
	})
	mux.HandleFunc("POST /v1/rules", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var req recall.RulesRequest
		// The same size limit as a recall body: a request with a task may
		// carry the task's vector.
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || !atEnd(dec) {
			http.Error(w, `{"error":"bad request body"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if gate.Valid(req.Audience) && !gate.Within(req.Audience, ceiling) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"audience not allowed on this listener"}` + "\n"))
			return
		}
		eng := hold.Current().Engine
		// A task that comes with no vector is embedded here, as a recall
		// question is; if that fails the rules are ranked by keyword
		// search and the answer says so ("meaning":false).
		embedded := false
		// The request is checked first: one that will be refused is not embedded.
		if emb != nil && len(req.Vector) == 0 && strings.TrimSpace(req.Task) != "" && eng.VectorDim() == emb.Dim() && eng.CheckRules(req) == nil && eng.AlwaysFits(req) {
			ctx, cancel := context.WithTimeout(r.Context(), *embWait)
			v, err := emb.Query(ctx, req.Task)
			cancel()
			if err == nil {
				req.Vector, embedded = v, true
			} else if n := embFails.Add(1); n == 1 || n%100 == 0 {
				log.Printf("memoryd: task not embedded, rules ranked by keyword search (%d so far): %v", n, err)
			}
		}
		pack, err := eng.Rules(req)
		if err != nil {
			status := http.StatusBadRequest
			var big recall.PackTooLarge
			if errors.As(err, &big) {
				status = http.StatusRequestEntityTooLarge
			}
			w.WriteHeader(status)
			body := map[string]any{"error": err.Error(), "pack_id": pack.PackID, "tokens_out": pack.TokensOut}
			if pack.Selection != nil {
				body["error"] = "the always part of the pack does not fit: " + err.Error()
				body["selection"] = pack.Selection
			}
			if pack.Unverified != nil {
				body["unverified"] = pack.Unverified
			}
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		_ = json.NewEncoder(w).Encode(pack)
		if mf != nil {
			m := map[string]any{
				"ts": start.UTC().Format(time.RFC3339), "caller": req.Caller, "call": "load_rules",
				"model_build": req.ModelBuild, "audience": req.Audience, "pack_id": pack.PackID, "items": pack.Items,
				"tokens_out": pack.TokensOut, "generation": pack.Generation, "ms": time.Since(start).Milliseconds(),
			}
			// A selected pack adds counts only; the task text is not logged.
			if sel := pack.Selection; sel != nil {
				m["selected"], m["always_items"], m["always_missing"], m["left_out"] = true, sel.AlwaysItems, len(sel.AlwaysMissing), len(sel.LeftOut)
				m["meaning"], m["embedded_here"] = sel.Meaning, embedded
			}
			line, _ := json.Marshal(m)
			mf.Line(line)
		}
	})
	// Status says which generation is in use, so a publisher can see that
	// its update was taken. It carries counts and times only.
	// A listener opened to other machines does not serve it: the item
	// count takes in items its callers may not see.
	if !*remote {
		mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(hold.Status())
		})
	}
	if *inboxDir != "" {
		mux.HandleFunc("POST /v1/remember", func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			var n inbox.Note
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&n); err != nil || !atEnd(dec) {
				http.Error(w, `{"error":"bad request body; fields: caller, kind, title, text, source_id or source_url, and optionally family, class, area, points, quote"}`, http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			id, created, err := inbox.Put(*inboxDir, n, time.Now())
			if err != nil {
				status, msg := http.StatusInternalServerError, "the inbox is not available"
				switch {
				case errors.Is(err, inbox.ErrNote):
					status, msg = http.StatusBadRequest, err.Error()
				case errors.Is(err, inbox.ErrFull):
					status, msg = http.StatusInsufficientStorage, err.Error()
				default:
					log.Printf("remember: %v", err) // the cause stays in the log, not in the answer
				}
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
				return
			}
			// "pending" says it plainly: the note waits for review and
			// is not part of the record or of any search.
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "created": created, "status": "pending"})
			if mf != nil {
				line, _ := json.Marshal(map[string]any{
					"ts": start.UTC().Format(time.RFC3339), "caller": n.Caller, "call": "remember",
					"id": id, "created": created, "kind": n.Kind, "ms": time.Since(start).Milliseconds(),
				})
				mf.Line(line)
			}
		})
	}
	// Searches hold a processor each and are not cut short when a caller
	// goes away, so the number worked on at once is capped; a call over
	// the cap is refused at once instead of queueing behind the others.
	limited := limit(mux, *inflight, maxHeldBytes)
	srv := &http.Server{Addr: *addr, Handler: limited, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second}
	// A stop signal ends the service in order: no new calls, calls in
	// flight get shutdownGrace to finish, then the index connection and
	// the meter file are closed. A socket listener removes its socket.
	serve := func(ln net.Listener) {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
		err := serveUntil(srv, capped{Listener: ln, places: make(chan struct{}, maxConns)}, stop, shutdownGrace)
		swapMu.Lock()
		if inUse != nil {
			inUse.Close()
		}
		swapMu.Unlock()
		if mf != nil {
			mf.Close()
		}
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("memoryd: stopped")
	}
	if *sock != "" {
		ln, err := listen.Unix(*sock) // the listener holds the path lock while it serves
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("memoryd: %d items, generation %s, max audience %s, listening on socket %s", hold.Current().Items, hold.Current().Generation, ceiling, *sock)
		serve(ln)
		return
	}
	log.Printf("memoryd: %d items, generation %s, max audience %s, listening on %s", hold.Current().Items, hold.Current().Generation, ceiling, *addr)
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	serve(ln)
}
