package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// shutdownGrace is how long calls in flight get to finish after a stop
// signal. A search takes milliseconds; the longest call is bounded by the
// server's write timeout.
const shutdownGrace = 10 * time.Second

// serveUntil serves on ln until the server fails or a stop signal comes.
// On a signal it stops taking calls, lets those in flight finish within
// grace, cuts what is left, and returns nil. A server failure is returned.
func serveUntil(srv *http.Server, ln net.Listener, stop <-chan os.Signal, grace time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case s := <-stop:
		log.Printf("memoryd: %v: no new calls, finishing those in flight", s)
		ctx, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		// A second signal ends the wait at once.
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("memoryd: calls still running were cut (wait of %s, or a second signal): %v", grace, err)
			_ = srv.Close()
		}
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

// meterFile is the token meter: one line per call, appended. Reopen lets
// the file be rotated by renaming it and sending the hangup signal.
type meterFile struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

func openMeter(path string) (*meterFile, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return &meterFile{path: path, f: f}, nil
}

// Line appends one line. After Close it does nothing.
func (m *meterFile) Line(line []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.f != nil {
		_, _ = m.f.Write(append(line, '\n'))
	}
}

// Reopen opens the path again and writes there from now on. If that
// fails, the file already open stays in use and the error is returned.
func (m *meterFile) Reopen() error {
	f, err := os.OpenFile(m.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.f == nil { // closed meanwhile
		return f.Close()
	}
	old := m.f
	m.f = f
	return old.Close()
}

// Close ends the meter; later lines are dropped.
func (m *meterFile) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.f != nil {
		_ = m.f.Close()
		m.f = nil
	}
}
