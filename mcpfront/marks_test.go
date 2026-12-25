package mcpfront

import (
	"strings"
	"testing"
)

// A note that is no longer current, and a note that is only a part, each
// say so on their header line, in the program's own words.
func TestPartAndStatusAreSaid(t *testing.T) {
	ans := `{"route":"SEARCH","items":[
	 {"id":"a","kind":"lesson","title":"A","text":"one","source":"s","tier":"masked","status":"superseded"},
	 {"id":"b#2","kind":"knowledge","title":"B","text":"two","source":"s","tier":"hot","parent":"b"},
	 {"id":"c","kind":"knowledge","title":"C","text":"three","source":"s","tier":"hot","parent":"c"},
	 {"id":"d","kind":"knowledge","title":"D","text":"four","source":"s","tier":"hot"}],"tokens_out":9,"meaning":true}`
	out, ok := renderRecall([]byte(ans), 4000, false)
	if !ok {
		t.Fatal(out)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "id: ") {
			lines[strings.SplitN(l[4:], " ", 2)[0]] = l
		}
	}
	if l := lines["a"]; !strings.Contains(l, " | status: superseded, no longer current") || strings.Contains(l, "freshness") || strings.Contains(l, "part of") {
		t.Errorf("a: %s", l)
	}
	if l := lines["b#2"]; !strings.HasSuffix(l, " | part of a longer note: b") {
		t.Errorf("b#2: %s", l)
	}
	if l := lines["c"]; !strings.HasSuffix(l, " | part of a longer note: c") {
		t.Errorf("c: %s", l)
	}
	if l := lines["d"]; strings.Contains(l, "part of") || strings.Contains(l, "status") {
		t.Errorf("d: %s", l)
	}
}
