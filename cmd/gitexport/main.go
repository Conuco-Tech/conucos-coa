// Command gitexport reads a local git repository at a commit (read-only)
// and writes one JSON Lines export for memoryd, named by the commit id.
// With -publish it also replaces the pointer file that a running memoryd
// watches (-current), so a new commit becomes searchable without a
// restart. With -every it keeps watching the revision and publishes each
// new commit.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Conuco-Tech/conucos-coa/embed"
	"github.com/Conuco-Tech/conucos-coa/gitread"
	"github.com/Conuco-Tech/conucos-coa/live"
	"github.com/Conuco-Tech/conucos-coa/record"
)

// writeFile writes b to path through a temporary file in the same folder,
// synced and renamed, so a reader sees the old file or the whole new one.
func writeFile(path string, write func(*bufio.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no effect once renamed
	w := bufio.NewWriter(f)
	if err := write(w); err != nil {
		f.Close()
		return err
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func main() {
	repo := flag.String("repo", "", "path of the local git repository (a work tree or a bare repository)")
	rev := flag.String("rev", "HEAD", "branch, tag or commit to read")
	dir := flag.String("out-dir", "", "folder for the exports; each is named git-<commit>.jsonl")
	publish := flag.Bool("publish", false, "also replace <out-dir>/current.json, the pointer file a running memoryd -current watches")
	every := flag.Duration("every", 0, "keep running and look at -rev this often, exporting each new commit (0 = run once)")
	keep := flag.Int("keep", 3, "exports of earlier commits to keep in -out-dir (only files this program named)")
	exts := flag.String("ext", "", "file endings to take, comma separated (default: Markdown, text and common source files)")
	paths := flag.String("path", "", "folders or files inside the repository to take, comma separated (default: all)")
	class := flag.String("class", "unknown", "source class for the items: open, internal or unknown; with -notes it is also the most open class a note may declare")
	notes := flag.Bool("notes", false, "the repository holds notes written for this record: a Markdown file's front matter may declare its id, kind (rule included), status, class and links")
	chunk := flag.Int("chunk-bytes", gitread.DefaultChunk, "split longer files into pieces of at most this many bytes")
	maxFile := flag.Int64("max-file-bytes", gitread.DefaultMaxFile, "leave out files larger than this")
	embURL := flag.String("embed-url", "", "local embedding server (http on a loopback IP address); when set, each export gets a vector file so meaning search covers it, and only new or changed text is sent")
	readWait := flag.Duration("read-timeout", 10*time.Minute, "longest one read of the repository may take")
	embModel := flag.String("embed-model", "", "model name sent to the embedding server (needed with -embed-url)")
	embPrefix := flag.String("embed-doc-prefix", embed.DefaultDocPrefix, "text put in front of each piece before embedding; {title} is replaced by its title")
	embChars := flag.Int("embed-doc-chars", embed.DefaultDocChars, "characters of each piece sent for embedding")
	dim := flag.Int("dim", 768, "vector size the embedding server returns")
	embWait := flag.Duration("embed-timeout", 120*time.Second, "longest wait for one batch from the embedding server")
	hard := flag.Bool("allow-hardlinks", false, "accept object files that have a second name elsewhere, as in a plain local git clone; only for a repository of your own")
	name := flag.String("name", "", "name used in each item's source (default: the repository folder's name)")
	flag.Parse()
	if *repo == "" || *dir == "" || flag.NArg() != 0 {
		log.Fatal("usage: gitexport -repo PATH -out-dir DIR [-rev REV] [-publish] [-every 5s] [-path a,b] [-ext .md,.go] [-class open] [-notes]")
	}
	if *class != "open" && *class != "internal" && *class != "unknown" {
		log.Fatal("-class must be open, internal or unknown")
	}
	if *keep < 0 || *every < 0 {
		log.Fatal("-keep and -every must not be negative")
	}
	if *readWait <= 0 {
		log.Fatal("-read-timeout must be positive")
	}
	opt := gitread.Options{Prefixes: split(*paths), MaxFile: *maxFile, ChunkBytes: *chunk,
		Class: record.SourceClass(*class), Notes: *notes, Name: *name, HardLinks: *hard}
	if e := split(*exts); len(e) > 0 {
		for i := range e {
			if !strings.HasPrefix(e[i], ".") {
				e[i] = "." + e[i]
			}
		}
		opt.Exts = e
	}
	var emb *embed.Client
	if *embURL != "" {
		var err error
		if emb, err = embed.New(embed.Config{URL: *embURL, Model: *embModel, DocPrefix: *embPrefix, DocChars: *embChars, Dim: *dim, Timeout: *embWait}); err != nil {
			log.Fatal(err)
		}
	}
	cachePath := filepath.Join(*dir, "embed-cache.bin")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	once := func(last string) (string, error) {
		// Every look at the repository has a deadline, this first one too.
		lctx, done := context.WithTimeout(ctx, *readWait)
		id, _, err := gitread.Resolve(lctx, *repo, *rev, opt)
		done()
		if err != nil {
			return last, err
		}
		if id == last {
			return last, nil
		}
		t0 := time.Now()
		// One read has a deadline, so nothing in a repository can hold
		// the exporter for ever; the next look starts afresh.
		rctx, stop := context.WithTimeout(ctx, *readWait)
		res, err := gitread.Read(rctx, *repo, id, opt)
		stop()
		if err != nil {
			return last, err
		}
		if len(res.Items) == 0 {
			return last, fmt.Errorf("commit %s: nothing selected; the export in use stays", id[:12])
		}
		file := "git-" + res.Commit + ".jsonl"
		ih, vh := sha256.New(), sha256.New()
		err = writeFile(filepath.Join(*dir, file), func(w *bufio.Writer) error {
			enc := json.NewEncoder(io.MultiWriter(w, ih))
			for _, it := range res.Items {
				if err := enc.Encode(it); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return last, err
		}
		// Links come only from notes, are read from this same commit and
		// are kept only when their target is in it, so with -notes they
		// are of this generation and graph recall may use them.
		// The pointer carries the hash of each file it names, so the
		// service loads exactly these bytes or keeps what it has.
		pt := live.Pointer{Generation: res.Commit, Items: file, LinksReady: *notes, ItemsSHA256: hex.EncodeToString(ih.Sum(nil))}
		sent := 0
		if emb != nil {
			// Vectors for every item, or no export: a generation with
			// some vectors missing is never published. On a fault the
			// generation in use stays and the next look tries again.
			cache, err := embed.LoadCache(cachePath, emb.Dim())
			if err != nil {
				log.Printf("gitexport: vector cache set aside, embedding afresh: %v", err)
			}
			docs := make([]embed.Doc, len(res.Items))
			for i, it := range res.Items {
				docs[i] = embed.Doc{Title: it.Title, Text: it.Text}
			}
			vecs, keys, n, err := emb.Docs(ctx, docs, cache)
			if err != nil {
				return last, fmt.Errorf("commit %s: vectors not made, the export in use stays: %w", id[:12], err)
			}
			sent = n
			vfile := "git-" + res.Commit + ".f32"
			if err := writeFile(filepath.Join(*dir, vfile), func(w *bufio.Writer) error { return embed.WriteVectors(io.MultiWriter(w, vh), vecs) }); err != nil {
				return last, err
			}
			pt.Vectors, pt.Dim = vfile, emb.Dim()
			pt.VectorsSHA256, pt.Embedder = hex.EncodeToString(vh.Sum(nil)), *embModel
			// The cache keeps the vectors of this commit only, so it
			// cannot grow without end; text that comes back later is
			// embedded again.
			seen := map[embed.Key]bool{}
			var uk []embed.Key
			var uv [][]float32
			for i, k := range keys {
				if !seen[k] {
					seen[k] = true
					uk, uv = append(uk, k), append(uv, vecs[i])
				}
			}
			if err := writeFile(cachePath, func(w *bufio.Writer) error { return embed.WriteCache(w, emb.Dim(), uk, uv) }); err != nil {
				log.Printf("gitexport: vector cache not saved: %v", err)
			}
		}
		if *publish {
			// The data files are complete and synced before the pointer
			// names them.
			err = writeFile(filepath.Join(*dir, "current.json"), func(w *bufio.Writer) error {
				return json.NewEncoder(w).Encode(pt)
			})
			if err != nil {
				return last, err
			}
		}
		reasons := make([]string, 0, len(res.Skipped))
		for k, v := range res.Skipped {
			reasons = append(reasons, fmt.Sprintf("%s %d", k, v))
		}
		sort.Strings(reasons)
		vnote := "no vectors (keyword search only)"
		if emb != nil {
			vnote = fmt.Sprintf("vectors for all, %d newly embedded", sent)
		}
		left := "nothing left out"
		if len(reasons) > 0 {
			left = "left out: " + strings.Join(reasons, "; ")
		}
		if res.Tightened > 0 {
			left += fmt.Sprintf("; %d notes declare a more open class than -class allows and were taken as %s", res.Tightened, *class)
		}
		fmt.Fprintf(os.Stderr, "gitexport: commit %s, %d files, %d items, %s, %s; %s\n",
			res.Commit, res.Files, len(res.Items), vnote, time.Since(t0).Round(time.Millisecond), left)
		fmt.Println(res.Commit)
		prune(*dir, file, *keep)
		return res.Commit, nil
	}

	last, err := once("")
	if *every == 0 {
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if err != nil {
		log.Printf("gitexport: %v", err)
	}
	t := time.NewTicker(*every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if last, err = once(last); err != nil {
				log.Printf("gitexport: %v", err)
			}
		}
	}
}

// prune removes exports of earlier commits beyond the newest keep, by
// modification time. It touches only files named git-<hex>.jsonl and
// never the one just written.
func prune(dir, current string, keep int) {
	// The folder is listed, not matched: a folder name is never read as
	// a pattern, so only files in dir itself can be removed.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "git-") && strings.HasSuffix(e.Name(), ".jsonl") {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	// The export the pointer names is never removed, also when this run
	// did not publish: the service may be serving it, or load it next.
	named := ""
	if pt, err := live.ReadPointer(filepath.Join(dir, "current.json")); err == nil {
		named = filepath.Base(pt.Items)
	}
	type old struct {
		path string
		mod  time.Time
	}
	var olds []old
	for _, p := range names {
		base := filepath.Base(p)
		id := strings.TrimSuffix(strings.TrimPrefix(base, "git-"), ".jsonl")
		if base == current || base == named || (len(id) != 40 && len(id) != 64) || strings.Trim(id, "0123456789abcdef") != "" {
			continue
		}
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			olds = append(olds, old{p, fi.ModTime()})
		}
	}
	sort.Slice(olds, func(i, j int) bool { return olds[i].mod.After(olds[j].mod) })
	for i, o := range olds {
		if i >= keep {
			_ = os.Remove(o.path)
			_ = os.Remove(strings.TrimSuffix(o.path, ".jsonl") + ".f32")
		}
	}
}
