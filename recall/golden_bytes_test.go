package recall

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
	"github.com/Conuco-Tech/conucos-coa/gate"
	"github.com/Conuco-Tech/conucos-coa/record"
	"github.com/Conuco-Tech/conucos-coa/router"
	"github.com/Conuco-Tech/conucos-coa/vector"
)

// goldenRecall is the exact JSON of an answer from the engine as it stood
// before the explain option and before scores were scaled after the
// audience gate (core repo commit 493dbb9). A caller that sees every item
// and does not ask to explain must still get these bytes.
// goldenDay is the fixed day of the golden answer.
const goldenDay = int64(20810)

const goldenRecall = `{"route":"SEARCH","fell_back":false,"items":[{"id":"C","kind":"knowledge","title":"third","text":"other","source":"","tier":"hot","rank":0.6261680949145005,"tokens":4},{"id":"B","kind":"lesson","title":"unrelated words","text":"zebra keyword","source":"","tier":"warm","rank":0.6071554978566341,"tokens":8},{"id":"D","kind":"knowledge","title":"keyword keyword","text":"keyword","source":"","tier":"hot","rank":0.5596491977155257,"tokens":6},{"id":"A#2","kind":"knowledge","title":"keyword ranking","text":"keyword again","source":"","tier":"hot","rank":0.5328341246738044,"tokens":8,"parent":"A"}],"tokens_out":26,"generation":"g1","not_found":false,"meaning":true}`

func goldenAnswer(t *testing.T) []byte {
	t.Helper()
	items := []record.Item{
		{ID: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "bm25 scores words", Source: "s1", CreatedDay: goldenDay},
		{ID: "B", Kind: "lesson", Status: "active", Class: record.Internal, Title: "unrelated words", Text: "zebra keyword", CreatedDay: goldenDay - 400},
		{ID: "C", Kind: "knowledge", Status: "active", Class: record.Unknown, Title: "third", Text: "other", CreatedDay: goldenDay - 30},
		{ID: "A#2", Parent: "A", Kind: "knowledge", Status: "active", Class: record.Open, Title: "keyword ranking", Text: "keyword again", CreatedDay: goldenDay},
		{ID: "D", Kind: "knowledge", Status: "active", Class: record.Internal, Title: "keyword keyword", Text: "keyword", CreatedDay: goldenDay - 5},
	}
	raw := []float32{1, 0, 0, 0, 1, 0, 0, 0.9, 0.1, 0.3, 0.6, 0, 0.5, 0.5, 0.5}
	b := make([]byte, len(raw)*4)
	for i, x := range raw {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	e, err := New("g1", items, false, decay.Default())
	if err != nil {
		t.Fatal(err)
	}
	vs, err := vector.Load(bytes.NewReader(b), 3, len(items))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetVectors(vs); err != nil {
		t.Fatal(err)
	}
	r, err := e.Recall(Request{Caller: "t", Audience: gate.Internal, Intent: router.Fact, Text: "keyword words", BudgetTokens: 1000, Vector: []float32{0.1, 1, 0.2}}, goldenDay)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestGoldenBytes(t *testing.T) {
	got := goldenAnswer(t)
	if p := os.Getenv("MEMORY_WRITE_GOLDEN"); p != "" {
		if err := os.WriteFile(p, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if string(got) != goldenRecall {
		t.Fatalf("answer changed for a caller that sees everything with explain off:\n got %s\nwant %s", got, goldenRecall)
	}
}
