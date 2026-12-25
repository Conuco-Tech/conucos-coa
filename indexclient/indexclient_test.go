package indexclient

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fake serves canned replies: reply(k, q) returns the raw response bytes.
func fake(t *testing.T, reply func(k uint32, q []float32) []byte) string {
	t.Helper()
	path := sockPath(t, "ix.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for {
					var head [8]byte
					if _, err := io.ReadFull(conn, head[:]); err != nil {
						return
					}
					k := binary.LittleEndian.Uint32(head[0:])
					raw := make([]byte, 4*binary.LittleEndian.Uint32(head[4:]))
					if _, err := io.ReadFull(conn, raw); err != nil {
						return
					}
					q := make([]float32, len(raw)/4)
					for i := range q {
						q[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
					}
					out := reply(k, q)
					if out == nil {
						return // hang up without answering
					}
					conn.Write(out)
				}
			}()
		}
	}()
	return path
}

// sockPath moves the test into a fresh temp folder and returns a relative
// socket path. The length limit of a Unix socket address applies to the
// string given to bind, so a relative name works however deep TMPDIR is,
// including inside the build sandbox. t.Chdir rules out t.Parallel.
func sockPath(t *testing.T, name string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	return name
}

type pair struct {
	row   uint32
	score float64
}

func resp(status uint32, hits ...pair) []byte {
	b := make([]byte, 8, 8+12*len(hits))
	binary.LittleEndian.PutUint32(b[0:], status)
	binary.LittleEndian.PutUint32(b[4:], uint32(len(hits)))
	for _, h := range hits {
		b = binary.LittleEndian.AppendUint32(b, h.row)
		b = binary.LittleEndian.AppendUint64(b, math.Float64bits(h.score))
	}
	return b
}

func TestSearch(t *testing.T) {
	path := fake(t, func(k uint32, q []float32) []byte {
		if k != 2 || len(q) != 3 || q[1] != 0.5 {
			return resp(1)
		}
		return resp(0, pair{4, 0.9}, pair{1, 0.25})
	})
	c := New(path, 5, time.Second)
	defer c.Close()
	for i := 0; i < 3; i++ { // the second and third calls reuse the connection
		got, err := c.Search([]float32{0, 0.5, 1}, 2)
		if err != nil || len(got) != 2 || got[0].Doc != 4 || got[0].Score != 0.9 || got[1].Doc != 1 {
			t.Fatalf("call %d: %v %v", i, got, err)
		}
	}
	if _, err := c.Search([]float32{0, 0.25, 1}, 2); !errors.Is(err, ErrAnswer) {
		t.Fatalf("refusal: %v", err)
	}
	if got, err := c.Search(nil, 2); got != nil || err != nil {
		t.Fatal("empty query must return nothing")
	}
	if _, err := c.Search([]float32{1}, MaxK+1); err == nil {
		t.Fatal("k over the limit accepted")
	}
}

func TestBadAnswers(t *testing.T) {
	bad := map[string][]byte{
		"more than k":    resp(0, pair{0, 3}, pair{1, 2}, pair{2, 1}),
		"row past end":   resp(0, pair{5, 1}),
		"not a number":   resp(0, pair{0, math.NaN()}),
		"infinite":       resp(0, pair{0, math.Inf(1)}),
		"out of order":   resp(0, pair{0, 1}, pair{1, 2}),
		"tie wrong way":  resp(0, pair{3, 1}, pair{2, 1}),
		"same row twice": resp(0, pair{2, 1}, pair{2, 1}),
		"count too big":  {0, 0, 0, 0, 255, 255, 255, 255},
	}
	for name, raw := range bad {
		path := fake(t, func(uint32, []float32) []byte { return raw })
		c := New(path, 5, time.Second)
		if got, err := c.Search([]float32{1}, 2); !errors.Is(err, ErrAnswer) {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
		c.Close()
	}
}

func TestDownAndStale(t *testing.T) {
	for _, p := range []string{"", "/tmp/" + strings.Repeat("x", MaxPath)} {
		if _, err := New(p, 5, time.Second).Search([]float32{1}, 1); !errors.Is(err, ErrPath) {
			t.Fatalf("path of %d bytes: %v", len(p), err)
		}
	}
	c := New(sockPath(t, "none.sock"), 5, 200*time.Millisecond)
	if _, err := c.Search([]float32{1}, 1); err == nil || errors.Is(err, ErrAnswer) {
		t.Fatalf("no server: %v", err)
	}
	// A server that answers once per connection and then hangs up: the
	// pooled connection is stale on the next call and one redial fixes it.
	var calls atomic.Int64
	path := fake(t, func(uint32, []float32) []byte {
		if calls.Add(1)%2 == 0 {
			return nil
		}
		return resp(0, pair{0, 1})
	})
	c = New(path, 5, time.Second)
	defer c.Close()
	for i := 0; i < 3; i++ {
		if got, err := c.Search([]float32{1}, 1); err != nil || len(got) != 1 {
			t.Fatalf("call %d: %v %v", i, got, err)
		}
	}
	// A server that never answers: the timeout ends the call.
	path = fake(t, func(uint32, []float32) []byte { time.Sleep(time.Second); return nil })
	c2 := New(path, 5, 100*time.Millisecond)
	defer c2.Close()
	start := time.Now()
	if _, err := c2.Search([]float32{1}, 1); err == nil || time.Since(start) > 900*time.Millisecond {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
}

// A closed client keeps no connection: neither the idle ones it had nor
// one handed back by a call that was still running.
func TestCloseKeepsNoConnection(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := New("x.sock", 1, time.Second)
	c.put(a)
	if len(c.idle) != 1 {
		t.Fatal("an open client should keep an idle connection")
	}
	c.Close()
	if len(c.idle) != 0 {
		t.Fatal("Close left an idle connection")
	}
	d, e := net.Pipe()
	defer e.Close()
	c.put(d)
	if len(c.idle) != 0 {
		t.Fatal("a closed client kept a connection handed back late")
	}
	if _, err := d.Write([]byte{1}); err == nil {
		t.Fatal("the late connection was not closed")
	}
}
