package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// slowBody hands over its first part, then waits until it is released.
type slowBody struct {
	first   io.Reader
	started chan struct{}
	release chan struct{}
	rest    io.Reader
	waited  bool
}

func (s *slowBody) Read(p []byte) (int, error) {
	if n, _ := s.first.Read(p); n > 0 {
		return n, nil
	}
	if !s.waited {
		s.waited = true
		close(s.started)
		<-s.release
	}
	return s.rest.Read(p)
}

func (s *slowBody) Close() error { return nil }

// A caller still sending its body holds no place: with one place, a second
// caller is served while the first is stalled, and the first is served
// once its body is complete.
func TestSlowBodyHoldsNoPlace(t *testing.T) {
	h := limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Seen", "yes")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write(b)
	}), 1, 1<<20)
	slow := &slowBody{first: strings.NewReader("ab"), rest: strings.NewReader("cd"), started: make(chan struct{}), release: make(chan struct{})}
	first := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/v1/recall", slow))
	}()
	<-slow.started
	second := httptest.NewRecorder()
	h.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader("xy")))
	if second.Code != http.StatusAccepted || second.Body.String() != "xy" {
		t.Fatalf("second caller while the first is stalled: %d %q", second.Code, second.Body.String())
	}
	close(slow.release)
	<-done
	if first.Code != http.StatusAccepted || first.Body.String() != "abcd" || first.Header().Get("X-Seen") != "yes" {
		t.Fatalf("first caller: %d %q %v", first.Code, first.Body.String(), first.Header())
	}
}

// With every place taken a further call is refused at once, the status
// page still answers, and a body over the limit is refused unread.
func TestFullAndStatusAndLargeBody(t *testing.T) {
	inside := make(chan struct{})
	leave := make(chan struct{})
	h := limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		close(inside)
		<-leave
	}), 1, 1<<20)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader("{}")))
	}()
	<-inside
	busy := httptest.NewRecorder()
	h.ServeHTTP(busy, httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader("{}")))
	if busy.Code != http.StatusServiceUnavailable || busy.Header().Get("Retry-After") == "" {
		t.Fatalf("over the cap: %d", busy.Code)
	}
	st := httptest.NewRecorder()
	h.ServeHTTP(st, httptest.NewRequest(http.MethodGet, "/v1/status", nil))
	if st.Code != http.StatusOK || st.Body.String() != "ok" {
		t.Fatalf("status with every place taken: %d", st.Code)
	}
	close(leave)
	<-done
	big := httptest.NewRecorder()
	h.ServeHTTP(big, httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader(strings.Repeat("x", maxBody+1))))
	if big.Code != http.StatusBadRequest {
		t.Fatalf("a body over the limit: %d", big.Code)
	}
}

// stuck is a caller that does not read: its Write blocks until released.
type stuck struct {
	*httptest.ResponseRecorder
	writing chan struct{}
	release chan struct{}
}

func (s *stuck) Write(p []byte) (int, error) {
	close(s.writing)
	<-s.release
	return s.ResponseRecorder.Write(p)
}

// Answers waiting for slow readers are bounded together: one over the
// bound is dropped with 503, and the room comes back once a reader is done.
func TestHeldAnswersAreBounded(t *testing.T) {
	h := limit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 600))
	}), 4, 1000)
	slow := &stuck{ResponseRecorder: httptest.NewRecorder(), writing: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(slow, httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader("{}")))
	}()
	<-slow.writing
	over := httptest.NewRecorder()
	h.ServeHTTP(over, httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader("{}")))
	if over.Code != http.StatusServiceUnavailable {
		t.Fatalf("an answer over the bound was kept: %d", over.Code)
	}
	close(slow.release)
	<-done
	if slow.Code != http.StatusOK || slow.Body.Len() != 600 {
		t.Fatalf("slow reader: %d, %d bytes", slow.Code, slow.Body.Len())
	}
	after := httptest.NewRecorder()
	h.ServeHTTP(after, httptest.NewRequest(http.MethodPost, "/v1/recall", strings.NewReader("{}")))
	if after.Code != http.StatusOK || after.Body.Len() != 600 {
		t.Fatalf("the room did not come back: %d", after.Code)
	}
}

// The listener lets only so many connections be open; a place comes back
// when a connection is closed, however often Close is called.
func TestCappedListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("no loopback listener here: %v", err)
	}
	c := capped{Listener: ln, places: make(chan struct{}, 1)}
	defer c.Close()
	dial := func() net.Conn {
		t.Helper()
		k, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	k1 := dial()
	defer k1.Close()
	first, err := c.Accept()
	if err != nil {
		t.Fatal(err)
	}
	k2 := dial()
	defer k2.Close()
	got := make(chan net.Conn, 1)
	go func() {
		s, err := c.Accept()
		if err == nil {
			got <- s
		}
	}()
	select {
	case <-got:
		t.Fatal("a second connection was accepted over the cap")
	case <-time.After(150 * time.Millisecond):
	}
	first.Close()
	first.Close()
	select {
	case s := <-got:
		s.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("the place did not come back after Close")
	}
	if len(c.places) != 0 {
		t.Fatalf("%d places still taken", len(c.places))
	}
}
