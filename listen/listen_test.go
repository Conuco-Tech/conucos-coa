//go:build unix

package listen

import (
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
)

// The tests bind a relative name inside a fresh temp folder, because a
// build sandbox can make the absolute temp path longer than a socket
// address may be. t.Chdir rules out t.Parallel.
func TestUnix(t *testing.T) {
	private(t)
	ln, err := Unix("m.sock")
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat("m.sock")
	if err != nil || fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket file: %v %v", fi, err)
	}
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_, _ = c.Write([]byte("ok"))
			c.Close()
		}
	}()
	c, err := net.Dial("unix", "m.sock")
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := c.Read(buf); err != nil || string(buf) != "ok" {
		t.Fatalf("read: %q %v", buf, err)
	}
	c.Close()
	// A second server on the same path is refused while the first holds
	// the lock, and the live socket file is not touched.
	if _, err := Unix("m.sock"); !errors.Is(err, ErrInUse) {
		t.Fatalf("second server: %v", err)
	}
	if _, err := os.Lstat("m.sock"); err != nil {
		t.Fatal("live socket was removed")
	}
	ln.Close()
	if _, err := os.Lstat("m.sock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket file still there after Close: %v", err)
	}
	// After Close, a stale socket file is replaced.
	stale, err := net.Listen("unix", "m.sock")
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()
	ln2, err := Unix("m.sock")
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	ln2.Close()
}

func TestUnixRefusals(t *testing.T) {
	private(t)
	for _, p := range []string{"", strings.Repeat("x", MaxPath+1)} {
		if _, err := Unix(p); !errors.Is(err, ErrPath) {
			t.Fatalf("path of %d bytes: %v", len(p), err)
		}
	}
	// A regular file at the path is left alone.
	if err := os.WriteFile("data", []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Unix("data"); !errors.Is(err, ErrNotSocket) {
		t.Fatalf("regular file: %v", err)
	}
	if b, err := os.ReadFile("data"); err != nil || string(b) != "keep" {
		t.Fatalf("file was touched: %q %v", b, err)
	}
	// A lock file that is a symlink is not followed.
	if err := os.Symlink("data", "s.sock.lock"); err != nil {
		t.Fatal(err)
	}
	if _, err := Unix("s.sock"); err == nil {
		t.Fatal("symlinked lock file was followed")
	}
	// A path of exactly MaxPath bytes passes the length check (it fails
	// later only if the folder does not exist).
	ln, err := Unix(strings.Repeat("y", MaxPath))
	if err != nil {
		t.Fatalf("MaxPath bytes: %v", err)
	}
	ln.Close()
}

// The lock lasts as long as the listener, even when the caller keeps
// nothing but the listener and the garbage collector runs: a lock file
// that nothing refers to would be closed by a finalizer and the lock lost,
// and a second server would then remove the live socket as stale.
func TestLockOutlivesGC(t *testing.T) {
	private(t)
	ln, err := Unix("g.sock")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		runtime.GC()
	}
	if _, err := Unix("g.sock"); !errors.Is(err, ErrInUse) {
		t.Fatalf("second server after GC: %v", err)
	}
	if _, err := os.Lstat("g.sock"); err != nil {
		t.Fatal("live socket was removed")
	}
	c, err := net.Dial("unix", "g.sock")
	if err != nil {
		t.Fatalf("live server unreachable: %v", err)
	}
	c.Close()
	ln.Close()
	// Close gave the lock up.
	ln2, err := Unix("g.sock")
	if err != nil {
		t.Fatalf("after Close: %v", err)
	}
	ln2.Close()
}

// A folder open to group or others in any way is refused, and so is a
// missing one.
func TestUnixFolder(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, mode := range []os.FileMode{0o777, 0o770, 0o707, 0o720, 0o702, 0o750, 0o755, 0o710, 0o701, 0o704} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Unix("f.sock"); !errors.Is(err, ErrFolder) {
			t.Fatalf("folder mode %o: %v", mode, err)
		}
		if _, err := os.Lstat("f.sock.lock"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("folder mode %o: a lock file was made in a refused folder", mode)
		}
	}
	for _, mode := range []os.FileMode{0o700} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		ln, err := Unix("f.sock")
		if err != nil {
			t.Fatalf("folder mode %o: %v", mode, err)
		}
		ln.Close()
	}
	if _, err := Unix("missing/f.sock"); err == nil || errors.Is(err, ErrFolder) {
		t.Fatalf("missing folder: %v", err)
	}
	if err := os.WriteFile("plain", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Unix("plain/f.sock"); err == nil {
		t.Fatal("a file as the folder was accepted")
	}
}

// private moves the test into a fresh folder closed to group and others,
// whatever the umask gave it.
func private(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
}
