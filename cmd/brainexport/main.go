// Command brainexport reads Markdown notes from shelf folders (read-only)
// and writes one JSON Lines export for memoryd. It prints counts to stderr.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Conuco-Tech/conucos-coa/brainnote"
	"github.com/Conuco-Tech/conucos-coa/record"
)

// shelfFiles lists the note files (*.md) of the shelf folders, folder by
// folder in the order given and by name within a folder. A folder is
// listed, not matched, so its name is never read as a pattern. A folder
// that does not exist is passed over and returned in missing, so one
// shelf list fits stores that lack a shelf; any other failure to read a
// folder is an error, and so is a list of which no folder exists.
func shelfFiles(dirs []string) (paths, missing []string, err error) {
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, dir)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		var here []string
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".md") {
				here = append(here, filepath.Join(dir, e.Name()))
			}
		}
		sort.Strings(here)
		paths = append(paths, here...)
	}
	if len(dirs) > 0 && len(missing) == len(dirs) {
		return nil, missing, fmt.Errorf("none of the %d shelf folders exists", len(dirs))
	}
	return paths, missing, nil
}

func main() {
	out := flag.String("out", "", "output JSON Lines file")
	linksPath := flag.String("links", "", "optional JSON Lines of accepted links: {\"src\":..,\"dst\":..,\"rel\":..}")
	chunk := flag.Int("chunk-bytes", 0, "split notes longer than this into chunks (0 = keep each note whole; a note longer than 6,000 bytes is then cut at a paragraph end and marked as a part)")
	vkey := flag.String("verified-key", "", "front matter key that holds the date (YYYY-MM-DD) a note was verified; notes with a date there are exported as verified (empty = no note is)")
	flag.Parse()
	if *chunk < 0 || (*chunk > 0 && *chunk < 200) {
		log.Fatal("-chunk-bytes must be 0 or at least 200")
	}
	maxText := brainnote.MaxText
	if *chunk > 0 {
		maxText = 256 << 10 // whole note; it is split below
	}
	if *out == "" || flag.NArg() == 0 {
		log.Fatal("usage: brainexport -out items.jsonl [-links links.jsonl] SHELF_DIR...")
	}
	var items []record.Item
	ids := map[string]bool{}
	skipped := map[string]int{}
	paths, missing, err := shelfFiles(flag.Args())
	if err != nil {
		log.Fatal(err)
	}
	for _, dir := range missing {
		fmt.Fprintf(os.Stderr, "shelf folder not found, passed over: %s\n", dir)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			log.Fatal(err)
		}
		it, err := brainnote.ParseWith(string(b), maxText, *vkey)
		if err != nil {
			skipped[err.Error()]++
			continue
		}
		if ids[it.ID] {
			skipped["duplicate id"]++
			continue
		}
		ids[it.ID] = true
		items = append(items, it)
	}
	if *linksPath != "" {
		added, ignored, err := addLinks(*linksPath, items, ids)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Fprintf(os.Stderr, "links file: %d added, %d ignored (unknown type, unknown item, self or duplicate)\n", added, ignored)
	}
	cutNotes := 0
	for _, it := range items {
		if it.Parent != "" {
			cutNotes++
		}
	}
	if cutNotes > 0 {
		fmt.Fprintf(os.Stderr, "size limit: %d notes are longer than %d bytes; each is exported as its first part, cut at a paragraph and marked as a part\n", cutNotes, maxText)
	}
	for _, it := range items {
		if it.IsRule() && len(it.Text) > maxText {
			fmt.Fprintf(os.Stderr, "size limit: rule %s is %d bytes, over %d; a rule is never cut, so it is exported whole\n", it.ID, len(it.Text), maxText)
		}
	}
	marked, loops := supersede(items)
	if len(marked) > 0 {
		fmt.Fprintf(os.Stderr, "supersedes: %d notes were still marked active although a current note names them in its supersedes field; exported as superseded: %s\n", len(marked), strings.Join(marked, " "))
	}
	if len(loops) > 0 {
		fmt.Fprintf(os.Stderr, "supersedes: %d notes supersede each other in a circle; the record contradicts itself there, so their status is left as written: %s\n", len(loops), strings.Join(loops, " "))
	}
	counts := map[string]int{}
	links := 0
	for i := range items {
		kept := items[i].Links[:0]
		for _, l := range items[i].Links {
			if ids[l.To] {
				kept = append(kept, l)
			}
		}
		items[i].Links = kept
		links += len(kept)
		counts["kind:"+items[i].Kind]++
		counts["status:"+items[i].Status]++
		counts["class:"+string(items[i].Class)]++
	}
	if *chunk > 0 {
		var split []record.Item
		for _, it := range items {
			split = append(split, brainnote.Chunks(it, *chunk)...)
		}
		fmt.Fprintf(os.Stderr, "chunks: %d notes became %d items\n", len(items), len(split))
		// A piece is named "<note id>#<n>"; a note that already has such
		// an id would clash, and the service refuses an export with two
		// items of one id, so the export stops here and names it.
		final := map[string]bool{}
		for _, it := range split {
			if final[it.ID] {
				log.Fatalf("item id %q is both a note and a piece of another note; rename the note", it.ID)
			}
			final[it.ID] = true
		}
		items = split
	}
	// Written beside the target and renamed over it, so a reader never
	// sees a half-written export and a failed run leaves the old one.
	f, err := os.CreateTemp(filepath.Dir(*out), ".tmp-"+filepath.Base(*out)+"-*")
	if err != nil {
		log.Fatal(err)
	}
	tmp := f.Name()
	die := func(err error) {
		f.Close()
		os.Remove(tmp)
		log.Fatal(err)
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, it := range items {
		if err := enc.Encode(it); err != nil {
			die(err)
		}
	}
	if err := w.Flush(); err != nil {
		die(err)
	}
	if err := f.Chmod(0o600); err != nil {
		die(err)
	}
	if err := f.Sync(); err != nil {
		die(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		log.Fatal(err)
	}
	if err := os.Rename(tmp, *out); err != nil {
		os.Remove(tmp)
		log.Fatal(err)
	}
	// The new name is only safe across a power cut once the folder is
	// written too. A folder that cannot be synced is not an error here.
	if d, err := os.Open(filepath.Dir(*out)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(os.Stderr, "items %d, links kept %d\n", len(items), links)
	if *vkey != "" {
		verified := 0
		for _, it := range items {
			if it.VerifiedDay > 0 {
				verified++
			}
		}
		fmt.Fprintf(os.Stderr, "verified (a date under %q) %d of %d items\n", *vkey, verified, len(items))
	}
	for _, k := range keys {
		fmt.Fprintf(os.Stderr, "  %s %d\n", k, counts[k])
	}
	for k, v := range skipped {
		fmt.Fprintf(os.Stderr, "  skipped (%s) %d\n", k, v)
	}
}

// supersede follows the record's own supersede marks: a note that a
// current or once-current note names in its supersedes field is not
// current, also when its own status line was never changed. A note that is
// retired (or has a status this program does not know, such as a draft)
// supersedes nothing. Statuses are judged as they were read, so the order
// of the notes does not matter.
//
// Notes that supersede each other in a circle are a record that
// contradicts itself; which of them is current is not for this program to
// decide. Their status stays as written, and they are returned in loops.
// marked holds the ids of the active notes that were set to superseded.
// Both lists are in item order.
func supersede(items []record.Item) (marked, loops []string) {
	at := map[string]int{}
	for i, it := range items {
		at[it.ID] = i
	}
	// names[i]: the notes that note i supersedes, when i may supersede.
	names := map[int][]int{}
	for i, it := range items {
		if it.Status != "active" && it.Status != "superseded" {
			continue
		}
		for _, l := range it.Links {
			if j, ok := at[l.To]; ok && l.Rel == "supersedes" && j != i {
				names[i] = append(names[i], j)
			}
		}
	}
	// A note is in a circle when following the marks from it leads back
	// to it. Only notes that name something can be.
	inLoop := map[int]bool{}
	for start := range names {
		seen := map[int]bool{}
		stack := append([]int(nil), names[start]...)
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if n == start {
				inLoop[start] = true
				break
			}
			if !seen[n] {
				seen[n] = true
				stack = append(stack, names[n]...)
			}
		}
	}
	hit := map[int]bool{}
	for i, js := range names {
		if inLoop[i] {
			continue // a note in a circle supersedes nothing
		}
		for _, j := range js {
			if !inLoop[j] && items[j].Status == "active" {
				hit[j] = true
			}
		}
	}
	for i := range items {
		switch {
		case inLoop[i]:
			loops = append(loops, items[i].ID)
		case hit[i]:
			items[i].Status = "superseded"
			marked = append(marked, items[i].ID)
		}
	}
	return marked, loops
}

// linkRels is the fixed list of link types taken from a links file. Links
// to sources, cards and rule ids are not item-to-item links and are left out.
var linkRels = map[string]bool{
	"links_to": true, "related": true, "supersedes": true,
	"shares_source": true, "depends_on": true, "contradicts": true,
}

// addLinks merges accepted item-to-item links from a JSON Lines file into
// items. A line that does not parse is an error; a link of another type,
// to or from an unknown item, to itself, or already present is ignored.
// "Already present" is judged by the pair alone, on purpose: an item keeps
// one link to another item (the first seen), so a walk never reaches the
// same item twice from one start.
func addLinks(path string, items []record.Item, ids map[string]bool) (added, ignored int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	pos := make(map[string]int, len(items))
	have := map[[2]string]bool{}
	for i, it := range items {
		pos[it.ID] = i
		for _, l := range it.Links {
			have[[2]string{it.ID, l.To}] = true
		}
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		if len(sc.Bytes()) == 0 {
			continue
		}
		var l struct{ Src, Dst, Rel string }
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return added, ignored, fmt.Errorf("links line %d: %w", n, err)
		}
		k := [2]string{l.Src, l.Dst}
		if !linkRels[l.Rel] || !ids[l.Src] || !ids[l.Dst] || l.Src == l.Dst || have[k] {
			ignored++
			continue
		}
		have[k] = true
		i := pos[l.Src]
		items[i].Links = append(items[i].Links, record.Link{Rel: l.Rel, To: l.Dst})
		added++
	}
	return added, ignored, sc.Err()
}
