// Package live lets the service take a new generation of the record while
// it runs. A new generation is loaded beside the one in use and put in its
// place in one step; a load that fails changes nothing, so a bad export
// can never take a working service down. Calls already running finish on
// the generation they started with.
package live

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Loaded is one generation, ready to answer.
type Loaded[E any] struct {
	Engine     E
	Generation string
	Items      int
	At         time.Time
}

// Holder keeps the generation in use.
type Holder[E any] struct {
	cur     atomic.Pointer[Loaded[E]]
	mu      sync.Mutex // one load at a time
	swaps   atomic.Int64
	failed  atomic.Int64
	lastErr atomic.Pointer[string]
}

// Current returns the generation in use, or nil before the first load.
func (h *Holder[E]) Current() *Loaded[E] { return h.cur.Load() }

// Reload runs load and, if it succeeds, puts the result in use. On an
// error the generation in use stays, and the error is kept for Status.
func (h *Holder[E]) Reload(load func() (Loaded[E], error)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	l, err := load()
	if err != nil {
		h.failed.Add(1)
		msg := err.Error()
		h.lastErr.Store(&msg)
		return err
	}
	if l.At.IsZero() {
		l.At = time.Now()
	}
	h.cur.Store(&l)
	h.swaps.Add(1)
	h.lastErr.Store(nil)
	return nil
}

// Status is what the service says about its own record.
type Status struct {
	Generation string `json:"generation"`
	Items      int    `json:"items"`
	LoadedAt   string `json:"loaded_at"`
	Loads      int64  `json:"loads"`        // generations put in use since start, the first included
	Failed     int64  `json:"failed_loads"` // loads that were refused; the record in use stayed
	// LastLoadFailed is true while the newest attempt was a failure. The
	// cause is in the service log, not here.
	LastLoadFailed bool `json:"last_load_failed"`
}

// Status reports the generation in use.
func (h *Holder[E]) Status() Status {
	s := Status{Loads: h.swaps.Load(), Failed: h.failed.Load(), LastLoadFailed: h.lastErr.Load() != nil}
	if c := h.cur.Load(); c != nil {
		s.Generation, s.Items, s.LoadedAt = c.Generation, c.Items, c.At.UTC().Format(time.RFC3339)
	}
	return s
}

// Pointer names the files of one generation. It is the small file a
// publisher replaces (write a new file, then rename it over the old one)
// to tell the service that a new generation is ready.
type Pointer struct {
	Generation string `json:"generation"`
	Items      string `json:"items"`             // JSON Lines export
	Vectors    string `json:"vectors,omitempty"` // float32 rows in export order
	Dim        int    `json:"dim,omitempty"`     // vector size; 0 means the service's -dim
	LinksReady bool   `json:"links_ready,omitempty"`
	// The three below tie the pointer to the exact files and to how the
	// vectors were made. Each is optional; one that is given is checked.
	ItemsSHA256   string `json:"items_sha256,omitempty"`   // SHA-256 of the items file, lower-case hex
	VectorsSHA256 string `json:"vectors_sha256,omitempty"` // SHA-256 of the vectors file
	Embedder      string `json:"embedder,omitempty"`       // model name the vectors were made with
}

// ErrHash marks a file whose bytes are not the ones the pointer names.
var ErrHash = errors.New("file does not match the hash in the pointer")

// Checked runs load over r. If want is not empty it also hashes every
// byte of r, the ones load left unread included, and returns ErrHash when
// the SHA-256 is not want. What load built must then be thrown away. The
// check is made on the bytes that were loaded, not on a second read of
// the file, so a file replaced in between cannot pass.
func Checked(r io.Reader, want string, load func(io.Reader) error) error {
	if want == "" {
		return load(r)
	}
	h := sha256.New()
	if err := load(io.TeeReader(r, h)); err != nil {
		return err
	}
	if _, err := io.Copy(h, r); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return ErrHash
	}
	return nil
}

func hexHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// MaxPointer is the most a pointer file may hold.
const MaxPointer = 16 << 10

// ErrPointer marks a pointer file that is not taken.
var ErrPointer = errors.New("pointer file not valid")

// ReadPointer reads and checks a pointer file. File names in it are taken
// relative to the pointer's own folder and must stay inside it, so a
// pointer cannot make the service read a file from somewhere else. The
// returned Items and Vectors are full paths.
func ReadPointer(path string) (Pointer, error) {
	var p Pointer
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxPointer+1))
	if err != nil {
		return p, err
	}
	if len(b) > MaxPointer {
		return p, fmt.Errorf("%w: larger than %d bytes", ErrPointer, MaxPointer)
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, fmt.Errorf("%w: %v", ErrPointer, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return p, fmt.Errorf("%w: text after the value", ErrPointer)
	}
	if p.Generation == "" || len(p.Generation) > 200 || strings.TrimSpace(p.Generation) != p.Generation || strings.ContainsAny(p.Generation, "\n\r\t") {
		return p, fmt.Errorf("%w: generation is empty or not a plain id", ErrPointer)
	}
	if p.Dim < 0 || p.Dim > 65536 {
		return p, fmt.Errorf("%w: dim", ErrPointer)
	}
	if (p.ItemsSHA256 != "" && !hexHash(p.ItemsSHA256)) || (p.VectorsSHA256 != "" && !hexHash(p.VectorsSHA256)) {
		return p, fmt.Errorf("%w: a hash is not 64 lower-case hex digits", ErrPointer)
	}
	if p.VectorsSHA256 != "" && p.Vectors == "" {
		return p, fmt.Errorf("%w: a vectors hash with no vectors file", ErrPointer)
	}
	if len(p.Embedder) > 200 || strings.TrimSpace(p.Embedder) != p.Embedder || strings.ContainsAny(p.Embedder, "\n\r\t") {
		return p, fmt.Errorf("%w: embedder is not a plain name", ErrPointer)
	}
	dir := filepath.Dir(path)
	if p.Items, err = inside(dir, p.Items); err != nil || p.Items == "" {
		return p, fmt.Errorf("%w: items must name a file in the pointer's folder", ErrPointer)
	}
	if p.Vectors, err = inside(dir, p.Vectors); err != nil {
		return p, fmt.Errorf("%w: vectors must name a file in the pointer's folder", ErrPointer)
	}
	return p, nil
}

// inside joins name to dir and refuses a name that is absolute or leaves
// dir. An empty name stays empty.
func inside(dir, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if !filepath.IsLocal(name) {
		return "", ErrPointer
	}
	// The name must be a plain file in the folder itself: a link there
	// could lead out of it, and a pipe or device could hold the load.
	p := filepath.Join(dir, name)
	if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
		return "", ErrPointer
	}
	// No folder on the way may be a link either: with every link
	// resolved, the file must still be at the same place under dir.
	rd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", ErrPointer
	}
	rp, err := filepath.EvalSymlinks(p)
	if err != nil || rp != filepath.Join(rd, name) {
		return "", ErrPointer
	}
	return p, nil
}

// Stamp tells one state of a file from another without reading it.
type Stamp struct {
	Size  int64
	Mod   time.Time
	Found bool
	info  os.FileInfo // tells a replaced file from the same file
}

// StampOf returns the stamp of path. A file that cannot be seen has the
// zero stamp.
func StampOf(path string) Stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{Size: fi.Size(), Mod: fi.ModTime(), Found: true, info: fi}
}

// same reports whether two stamps are of the same, unchanged file. A
// publisher replaces the file by rename, which makes a new file even when
// its size and time happen to match the old one's.
func (s Stamp) same(o Stamp) bool {
	if s.Found != o.Found || s.Size != o.Size || !s.Mod.Equal(o.Mod) {
		return false
	}
	if s.info != nil && o.info != nil {
		return os.SameFile(s.info, o.info)
	}
	return true
}

// Watch calls changed each time the stamp of path differs from the one
// seen last, checking every interval, until ctx ends. The first stamp is
// the one given, so a caller that has just loaded passes the stamp it took
// before loading and misses nothing. A file that is gone is not a change:
// the publisher is between two renames, or the file was removed, and
// either way the generation in use stays.
//
// changed reports whether the new state was taken. If not (the load
// failed), the same state is tried again, first after one more interval and
// then at gaps that double up to MaxRetryGap intervals, so a fault that
// clears by itself (a file that was not readable yet) does not leave the
// old generation in use until the next publish.
func Watch(ctx context.Context, path string, every time.Duration, seen Stamp, changed func() bool) {
	t := time.NewTicker(every)
	defer t.Stop()
	var failed Stamp // the state whose load failed last, if any
	wait, gap := 0, 1
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			now := StampOf(path)
			if !now.Found || now.same(seen) {
				continue
			}
			if failed.Found && now.same(failed) {
				if wait > 0 {
					wait--
					continue
				}
			} else {
				gap = 1
			}
			if changed() {
				seen, failed = now, Stamp{}
				continue
			}
			failed, wait = now, gap
			if gap < MaxRetryGap {
				gap *= 2
			}
		}
	}
}

// MaxRetryGap is the longest wait, in intervals, between two tries of a
// state whose load failed.
const MaxRetryGap = 32
