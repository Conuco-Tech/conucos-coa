package main

import (
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/record"
)

func TestSupersede(t *testing.T) {
	sup := func(to ...string) []record.Link {
		var l []record.Link
		for _, x := range to {
			l = append(l, record.Link{Rel: "supersedes", To: x})
		}
		return l
	}
	items := []record.Item{
		{ID: "old", Status: "active"},
		{ID: "new", Status: "active", Links: sup("old", "gone", "new")},
		{ID: "draft", Status: "retired", Links: sup("keep")}, // a draft or retired note supersedes nothing
		{ID: "keep", Status: "active", Links: []record.Link{{Rel: "related", To: "other"}}},
		{ID: "other", Status: "active"},
		{ID: "c", Status: "active"},
		{ID: "b", Status: "superseded", Links: sup("c")}, // once current: what it replaced stays replaced
		{ID: "a", Status: "active", Links: sup("b")},
		{ID: "late", Status: "active"},
		{ID: "x", Status: "active", Links: sup("y")}, // two notes naming each other: the record contradicts itself
		{ID: "y", Status: "active", Links: sup("x", "late")},
		{ID: "p", Status: "active", Links: sup("q")}, // a circle of three
		{ID: "q", Status: "superseded", Links: sup("r")},
		{ID: "r", Status: "active", Links: sup("p")},
	}
	marked, loops := supersede(items)
	if got := strings.Join(marked, " "); got != "old c" {
		t.Fatalf("marked %q", got)
	}
	if got := strings.Join(loops, " "); got != "x y p q r" {
		t.Fatalf("loops %q", got)
	}
	// A note in a circle keeps its status as written and supersedes
	// nothing, so "late" stays current.
	want := map[string]string{"old": "superseded", "new": "active", "draft": "retired", "keep": "active", "other": "active",
		"c": "superseded", "b": "superseded", "a": "active", "late": "active", "x": "active", "y": "active",
		"p": "active", "q": "superseded", "r": "active"}
	for _, it := range items {
		if it.Status != want[it.ID] {
			t.Errorf("%s is %s, want %s", it.ID, it.Status, want[it.ID])
		}
	}
	if m, l := supersede(items); len(m) != 0 || len(l) != 5 {
		t.Fatalf("second pass: marked %v loops %v", m, l)
	}
}
