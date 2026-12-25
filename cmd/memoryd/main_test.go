package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Only white space may follow the value of a request body.
func TestAtEnd(t *testing.T) {
	for body, want := range map[string]bool{
		`{"a":1}`:        true,
		"{\"a\":1} \n\t": true,
		`{"a":1}}`:       false,
		`{"a":1}]`:       false,
		`{"a":1}{"b":2}`: false,
		`{"a":1} x`:      false,
	} {
		dec := json.NewDecoder(strings.NewReader(body))
		var v map[string]any
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if got := atEnd(dec); got != want {
			t.Errorf("atEnd after %q = %v, want %v", body, got, want)
		}
	}
}

// A held answer keeps the first status and defaults to 200 on a write.
func TestHeld(t *testing.T) {
	h := &held{head: http.Header{}}
	h.WriteHeader(http.StatusForbidden)
	h.WriteHeader(http.StatusOK)
	_, _ = h.Write([]byte("a"))
	_, _ = h.Write([]byte("b"))
	if h.code != http.StatusForbidden || h.buf.String() != "ab" {
		t.Fatalf("%d %q", h.code, h.buf.String())
	}
	h = &held{head: http.Header{}}
	_, _ = h.Write([]byte("x"))
	h.WriteHeader(http.StatusTeapot)
	if h.code != http.StatusOK {
		t.Fatalf("%d", h.code)
	}
}
