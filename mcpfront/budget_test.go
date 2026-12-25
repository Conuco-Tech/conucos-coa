package mcpfront

import (
	"encoding/json"
	"strings"
	"testing"
)

// An empty answer that names a needed budget is passed on as that, not as
// "nothing matches".
func TestRenderNeedsBudget(t *testing.T) {
	out, ok := renderRecall([]byte(`{"items":[],"not_found":true,"needs_budget_tokens":812}`), 4000, false)
	if !ok || !strings.Contains(out, "at least 812") || strings.Contains(out, "Nothing in memory") {
		t.Fatalf("got %q %v", out, ok)
	}
	// A note larger than this front's own limit: asking again cannot help,
	// and the text must not tell the model to try.
	out, ok = renderRecall([]byte(`{"items":[],"not_found":true,"needs_budget_tokens":4001}`), 4000, false)
	if !ok || !strings.Contains(out, "4001 tokens") || !strings.Contains(out, "at most 4000") || strings.Contains(out, "Ask again") {
		t.Fatalf("got %q %v", out, ok)
	}
	out, ok = renderRecall([]byte(`{"items":[],"not_found":true,"needs_budget_tokens":4000}`), 4000, false)
	if !ok || !strings.Contains(out, "at least 4000") {
		t.Fatalf("got %q %v", out, ok)
	}
	out, ok = renderRecall([]byte(`{"items":[],"not_found":true}`), 4000, false)
	if !ok || !strings.Contains(out, "Nothing in memory") {
		t.Fatalf("got %q %v", out, ok)
	}
}

// A weak match is said in the first line; the notes follow unchanged.
func TestRenderWeakMatch(t *testing.T) {
	ans := `{"items":[{"id":"a","kind":"knowledge","title":"T","text":"stored words","tokens":3}],"tokens_out":3,"meaning":true`
	weak, ok := renderRecall([]byte(ans+`,"weak_match":true}`), 4000, false)
	plain, ok2 := renderRecall([]byte(ans+`}`), 4000, false)
	if !ok || !ok2 || !strings.HasPrefix(weak, "No close match in memory.") || strings.Contains(plain, "No close match") {
		t.Fatalf("got %q / %q", weak, plain)
	}
	if !strings.HasSuffix(weak, plain) {
		t.Fatalf("the mark changed the notes:\n%s\n%s", weak, plain)
	}
}

// Without TellNothing no text the front writes asks for the sentence; with it
// the instructions, the recall description and a weak answer's first line do,
// and nothing else in them changes.
func TestTellNothingIsOptIn(t *testing.T) {
	const say = "\"I have nothing on that\""
	ans := []byte(`{"items":[{"id":"a","title":"t","text":"x","tokens":1}],"tokens_out":1,"weak_match":true}`)
	texts := func(on bool) (string, string, string) {
		cfg := Config{Name: "m", Version: "1", MaxBudget: 4000, DefaultBudget: 1000, TellNothing: on}
		var out strings.Builder
		in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}` + "\n"
		if err := Serve(strings.NewReader(in), &out, nil, cfg); err != nil {
			t.Fatal(err)
		}
		var got struct{ Result struct{ Instructions string } }
		if err := json.Unmarshal([]byte(out.String()), &got); err != nil || got.Result.Instructions == "" {
			t.Fatalf("initialize gave %q, %v", out.String(), err)
		}
		weak, ok := renderRecall(ans, 4000, on)
		if !ok {
			t.Fatal("a weak answer was not rendered")
		}
		return got.Result.Instructions, tools(cfg)[0]["description"].(string), weak
	}
	i0, d0, w0 := texts(false)
	i1, d1, w1 := texts(true)
	for _, s := range []string{i0, d0, w0} {
		if strings.Contains(s, "nothing on that") {
			t.Fatalf("asked for without the setting: %q", s)
		}
	}
	first := func(s string) string { return strings.SplitN(s, "\n", 2)[0] }
	for _, s := range []string{i1, d1, first(w1)} {
		if !strings.Contains(s, say) {
			t.Fatalf("not asked for with the setting: %q", s)
		}
	}
	if !strings.HasPrefix(i1, i0) || !strings.HasPrefix(d1, d0) || strings.TrimPrefix(w0, first(w0)) != strings.TrimPrefix(w1, first(w1)) {
		t.Fatal("the setting changed other text")
	}
}
