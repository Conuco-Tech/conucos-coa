package record

import (
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/decay"
)

func TestLoad(t *testing.T) {
	in := `{"id":"a","kind":"rule","status":"active","class":"open","title":"T","text":"x"}

{"id":"b","kind":"odd","status":"weird","class":"secret","parent":"a"}
`
	items, err := Load(strings.NewReader(in))
	if err != nil || len(items) != 2 {
		t.Fatal(err, len(items))
	}
	if items[0].Class != Open || !items[0].IsRule() || items[0].Note() != "a" {
		t.Fatalf("first item wrong: %+v", items[0])
	}
	// Anything unlisted is treated the strict way.
	b := items[1]
	if b.Class != Unknown || b.IsRule() || b.Note() != "a" {
		t.Fatalf("second item wrong: %+v", b)
	}
	if d := b.Decay(); d.Status != decay.Retired || d.Kind != decay.Kind(-1) {
		t.Fatalf("strict mapping wrong: %+v", d)
	}
	for _, bad := range []string{`{"id":""}`, `{"id":"a"}` + "\n" + `{"id":"a"}`, `{not json`, `{"id":"a"}` + "\n" + `[]`} {
		if _, err := Load(strings.NewReader(bad)); err == nil {
			t.Errorf("bad export accepted: %q", bad)
		}
	}
	if _, err := Load(strings.NewReader(`{"id":"a","text":"` + strings.Repeat("x", MaxLine) + `"}`)); err == nil {
		t.Error("oversized line accepted")
	}
}
