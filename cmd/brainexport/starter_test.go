package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/brainnote"
	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/recall"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
)

// The starter notes do what the quick start says: exported with the real
// program, they answer a fact question from the current note, give every
// standing rule word for word, and answer a linked question over links.
func TestStarterNotes(t *testing.T) {
	examples := filepath.Join("..", "..", "examples")
	notes := filepath.Join(examples, "starter-notes")
	var dirs []string
	for _, d := range []string{"rules", "people", "projects", "lessons"} {
		dirs = append(dirs, filepath.Join(notes, d))
	}
	tmp := t.TempDir()
	bin, out := filepath.Join(tmp, "brainexport"), filepath.Join(tmp, "notes.jsonl")
	if b, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	log, err := exec.Command(bin, append([]string{"-out", out}, dirs...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("export: %v\n%s", err, log)
	}
	if strings.Contains(string(log), "skipped") {
		t.Fatalf("a starter note was skipped:\n%s", log)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	items, err := record.Load(f)
	if err != nil {
		t.Fatal(err)
	}
	// Every note is read here too, so that go test sees them change: files
	// that only the program opens do not refresh a cached test result.
	all, _, err := shelfFiles(dirs)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if _, err := os.ReadFile(p); err != nil {
			t.Fatal(err)
		}
	}
	if len(items) != len(all) {
		t.Fatalf("%d notes, %d exported", len(all), len(items))
	}
	e, err := recall.New("starter", items, true, decay.Flat())
	if err != nil {
		t.Fatal(err)
	}
	const today = 21000

	// The requests are the ones the script sends, read from its dry run.
	// The script is read here for the same reason as the notes above.
	script := filepath.Join(examples, "try-starter-notes.sh")
	if _, err := os.ReadFile(script); err != nil {
		t.Fatal(err)
	}
	dry, err := exec.Command("bash", script, "--dry-run").Output()
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	var bodies []string
	for _, l := range strings.Split(string(dry), "\n") {
		if strings.HasPrefix(l, "{") {
			bodies = append(bodies, l)
		}
	}
	if len(bodies) != 3 {
		t.Fatalf("the script sends %d requests, want 3", len(bodies))
	}
	var fact, linked recall.Request
	var rules recall.RulesRequest
	for i, to := range []any{&fact, &rules, &linked} {
		if err := json.Unmarshal([]byte(bodies[i]), to); err != nil {
			t.Fatal(err)
		}
	}
	if fact.Intent != router.Fact || linked.Intent != router.MultiHop {
		t.Fatalf("the script asks with intents %q and %q", fact.Intent, linked.Intent)
	}
	ask := func(q recall.Request) recall.Response {
		t.Helper()
		r, err := e.Recall(q, today)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// has says that an answer holds a note with this text and a source.
	has := func(r recall.Response, id, text string) bool {
		for _, it := range r.Items {
			if it.ID == id {
				return strings.Contains(it.Text, text) && it.Source != ""
			}
		}
		return false
	}
	ids := func(r recall.Response) []string {
		var s []string
		for _, it := range r.Items {
			s = append(s, it.ID)
		}
		return s
	}

	// The replacement names the note it replaces, and the lesson is one.
	kinds, replaces := map[string]string{}, false
	for _, it := range items {
		kinds[it.ID] = it.Kind
		replaces = replaces || it.ID == "loan-length" && slices.Contains(it.Links, record.Link{Rel: "supersedes", To: "loan-length-old"})
	}
	if !replaces {
		t.Error("loan-length does not name loan-length-old in supersedes")
	}
	if kinds["lesson-order-spares"] != "lesson" {
		t.Errorf("lesson-order-spares has kind %q", kinds["lesson-order-spares"])
	}

	// Fact: the current note alone, and with no cut and a large budget
	// the replaced note is still never served. History shows it, marked.
	r := ask(fact)
	if got := ids(r); !slices.Equal(got, []string{"loan-length"}) || !has(r, "loan-length", "A member can keep a tool for 14 days.") {
		t.Errorf("fact answer: %v", r.Items)
	}
	wide := fact
	wide.Cut, wide.BudgetTokens = 0, 20000
	for _, in := range []router.Intent{router.Fact, router.MultiHop} {
		wide.Intent = in
		if got := ids(ask(wide)); slices.Contains(got, "loan-length-old") {
			t.Errorf("%s served the replaced note as current: %v", in, got)
		}
	}
	wide.Intent = router.History
	old := false
	for _, it := range ask(wide).Items {
		old = old || it.ID == "loan-length-old" && it.Status == "superseded" && strings.HasPrefix(it.Text, "A member can keep a tool for 7 days.")
	}
	if !old {
		t.Error("history does not show the replaced note as superseded")
	}

	// Rules: the body of every file in rules/, as written.
	pack, err := e.Rules(rules)
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := shelfFiles(dirs[:1])
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 2 || pack.Items != len(files) {
		t.Errorf("%d rules in the pack, %d rule files", pack.Items, len(files))
	}
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		it, err := brainnote.Parse(string(b))
		if err != nil || it.Source == "" {
			t.Errorf("%s: source %q, %v", p, it.Source, err)
		}
		_, body, _ := strings.Cut(string(b)[4:], "\n---\n")
		if !strings.Contains(pack.Text, "]\n"+strings.TrimSpace(body)+"\nSource: "+it.Source+"\n") {
			t.Errorf("%s is not in the pack word for word with its source", p)
		}
	}

	// Linked: the job and the person who does it are reached over links.
	r = ask(linked)
	if r.Route != router.WALK || r.FellBack {
		t.Errorf("linked answer: route %s, fell_back %v", r.Route, r.FellBack)
	}
	if !has(r, "guard-repair", "due 22 May.\nThe [[repair-lead]] fits them the same week.") || !has(r, "repair-lead", "Fits parts") {
		t.Errorf("the linked answer lacks its date, its person or a source: %v", r.Items)
	}
	want := map[string]string{
		"guard-repair": "band-saw links_to>guard-repair",
		"repair-lead":  "band-saw links_to>guard-repair links_to>repair-lead",
	}
	for _, it := range r.Items {
		if p, ok := want[it.ID]; ok && strings.Join(it.Path, " ") == p {
			delete(want, it.ID)
		}
	}
	if len(want) != 0 {
		t.Errorf("not reached over links: %v in %v", want, ids(r))
	}

	// The template explains every field, is skipped while its id is
	// empty, and is a plain current note once it has one.
	b, err := os.ReadFile(filepath.Join(notes, "TEMPLATE.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "title", "status", "created", "source", "source_class", "kind", "type", "related", "supersedes"} {
		if !strings.Contains(string(b), "\n# "+k+": ") || !strings.Contains(string(b), "\n"+k+":") {
			t.Errorf("the template does not explain or hold the field %s", k)
		}
	}
	if _, err := brainnote.Parse(string(b)); !errors.Is(err, brainnote.ErrNoID) {
		t.Errorf("blank template: %v", err)
	}
	it, err := brainnote.Parse(strings.Replace(string(b), "\nid:\n", "\nid: mine\n", 1))
	if err != nil || it.Kind != "knowledge" || it.Status != "active" || it.Class != record.Internal || len(it.Links) != 0 {
		t.Errorf("filled template: %+v, %v", it, err)
	}
}
