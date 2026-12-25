package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A stop signal lets a call in flight finish, refuses new ones and
// returns without an error.
func TestStopFinishesCallsInFlight(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("done"))
	})
	srv := &http.Server{Handler: mux}
	stop := make(chan os.Signal, 1)
	ended := make(chan error, 1)
	go func() { ended <- serveUntil(srv, ln, stop, 5*time.Second) }()
	url := "http://" + ln.Addr().String()
	got := make(chan string, 1)
	go func() {
		r, err := http.Get(url + "/slow")
		if err != nil {
			got <- "error: " + err.Error()
			return
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}()
	<-started
	stop <- syscall.SIGTERM
	// The listener closes first; a new call is refused while the old one
	// is still held.
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("new connections were still accepted after the stop signal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-ended:
		t.Fatalf("returned before the call in flight finished: %v", err)
	default:
	}
	close(release)
	if s := <-got; s != "done" {
		t.Fatalf("the call in flight got %q", s)
	}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}

// A call that outlasts the grace is cut, and the stop still returns.
func TestStopCutsCallsAfterTheGrace(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	mux := http.NewServeMux()
	mux.HandleFunc("/stuck", func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})
	srv := &http.Server{Handler: mux}
	stop := make(chan os.Signal, 1)
	ended := make(chan error, 1)
	go func() { ended <- serveUntil(srv, ln, stop, 50*time.Millisecond) }()
	go func() {
		if r, err := http.Get("http://" + ln.Addr().String() + "/stuck"); err == nil {
			r.Body.Close()
		}
	}()
	<-started
	stop <- syscall.SIGTERM
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stop did not return after the grace")
	}
}

// A second signal ends the wait for calls in flight at once.
func TestSecondSignalHurriesTheStop(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	mux := http.NewServeMux()
	mux.HandleFunc("/stuck", func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})
	srv := &http.Server{Handler: mux}
	stop := make(chan os.Signal, 1)
	ended := make(chan error, 1)
	go func() { ended <- serveUntil(srv, ln, stop, time.Hour) }()
	go func() {
		if r, err := http.Get("http://" + ln.Addr().String() + "/stuck"); err == nil {
			r.Body.Close()
		}
	}()
	<-started
	stop <- syscall.SIGTERM
	stop <- syscall.SIGTERM
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a second signal did not end the wait")
	}
}

// A failing server is reported, not hidden.
func TestServeFailureIsReturned(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	if err := serveUntil(&http.Server{}, ln, make(chan os.Signal), time.Second); err == nil {
		t.Fatal("no error from a closed listener")
	}
}

// Rotation: after the file is renamed and reopened, new lines go to a new
// file at the old path and the renamed file keeps the earlier lines. A
// reopen that fails keeps writing to the file already open.
func TestMeterRotates(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "meter.jsonl")
	m, err := openMeter(p)
	if err != nil {
		t.Fatal(err)
	}
	m.Line([]byte("one"))
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	m.Line([]byte("two")) // still the renamed file
	if err := m.Reopen(); err != nil {
		t.Fatal(err)
	}
	m.Line([]byte("three"))
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read(p + ".1"); got != "one\ntwo\n" {
		t.Fatalf("rotated file: %q", got)
	}
	if got := read(p); got != "three\n" {
		t.Fatalf("new file: %q", got)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("new file mode: %v %v", fi.Mode().Perm(), err)
	}
	// A path that cannot be opened: the old file stays in use.
	m.path = filepath.Join(dir, "missing", "meter.jsonl")
	if err := m.Reopen(); err == nil {
		t.Fatal("reopen of an impossible path gave no error")
	}
	m.Line([]byte("four"))
	if got := read(p); !bytes.Equal([]byte(got), []byte("three\nfour\n")) {
		t.Fatalf("after a failed reopen: %q", got)
	}
	m.Close()
	m.Line([]byte("five")) // dropped, no panic
	m.path = p
	if err := m.Reopen(); err != nil { // after Close a reopen opens nothing for writing
		t.Fatal(err)
	}
	if got := read(p); got != "three\nfour\n" {
		t.Fatalf("after close: %q", got)
	}
}
