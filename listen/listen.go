//go:build unix

// Package listen opens the service's local socket. A Unix socket is how a
// caller is told apart without any password or key: who may reach the
// socket file decides who can connect, and each socket serves one audience
// ceiling. The socket has mode 0600 and must sit in a folder owned by the
// service user with mode 0700, which Unix checks once at start.
package listen

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// MaxPath is the longest socket path accepted. macOS allows 104 bytes for
// a Unix socket address and Linux 108, including the final zero byte.
const MaxPath = 100

var (
	// ErrPath means the socket path is empty or longer than MaxPath bytes.
	ErrPath = errors.New("listen: socket path is empty or over 100 bytes; use a shorter path")
	// ErrInUse means another process holds the lock for this socket path.
	ErrInUse = errors.New("listen: another server holds this socket")
	// ErrFolder means the folder that would hold the socket is not safe:
	// it is not a folder owned by the user running the service, or it is
	// open to group or others in any way.
	ErrFolder = errors.New("listen: the socket's folder must be owned by the service user with mode 0700")
	// ErrNotSocket means the path exists and is not a socket, so it is
	// left alone.
	ErrNotSocket = errors.New("listen: the path exists and is not a socket")
)

// umaskMu serialises the short umask change in Unix; the umask belongs to
// the whole process.
var umaskMu sync.Mutex

// locked is a listener that owns the lock file of its socket path. The
// listener keeps the file reachable: an *os.File that nothing refers to is
// closed by the garbage collector, and closing it drops the lock.
type locked struct {
	net.Listener
	lock *os.File
}

// Close closes the socket, then gives up the lock.
func (l *locked) Close() error {
	err := l.Listener.Close()
	if e := l.lock.Close(); err == nil {
		err = e
	}
	return err
}

// Unix listens on a Unix socket that only the owner can connect to (mode
// 0600). One server per path: an exclusive lock on path+".lock" decides
// who may touch the socket file, so a stale socket is removed only by the
// process that holds the lock. The returned listener holds the lock for as
// long as it is in use, and Close gives it up.
func Unix(path string) (net.Listener, error) {
	if path == "" || len(path) > MaxPath {
		return nil, ErrPath
	}
	// The folder is the real guard. Whoever can write to it can remove or
	// swap the socket and the lock file whatever their modes are, and a
	// new server would then take a fresh lock and remove a live socket as
	// stale. Some systems also do not check a socket file's mode on
	// connect, so the folder's mode is what keeps other users out: it must
	// be closed to group and others altogether (mode 0700). The check runs
	// once, here at start; it looks at the folder itself (following a
	// symlink to it) and not at the folders above it. Deploy on a path
	// that only the service user can change all the way down, such as a
	// folder under that user's home.
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("listen: socket folder: %w", err)
	}
	st, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || !dir.IsDir() || int(st.Uid) != os.Geteuid() || dir.Mode().Perm()&0o077 != 0 {
		return nil, ErrFolder
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("listen: lock file: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrInUse
		}
		return nil, fmt.Errorf("listen: lock: %w", err)
	}
	release := func() { lock.Close() } // closing the file drops the lock
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			release()
			return nil, ErrNotSocket
		}
		// We hold the lock, so no live server owns this socket file.
		if err := os.Remove(path); err != nil {
			release()
			return nil, fmt.Errorf("listen: stale socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		release()
		return nil, fmt.Errorf("listen: %w", err)
	}
	// The socket file is created with the mode the umask leaves, so the
	// umask is tightened for the bind itself: there is no moment at which
	// another user could connect. The umask belongs to the whole process,
	// so a file another goroutine creates during these few lines would
	// also get the tight mode; call Unix at start-up, before other work.
	umaskMu.Lock()
	old := syscall.Umask(0o177)
	ln, err := net.Listen("unix", path)
	syscall.Umask(old)
	umaskMu.Unlock()
	if err != nil {
		release()
		return nil, fmt.Errorf("listen: %w", err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm() != 0o600 {
		ln.Close()
		release()
		return nil, errors.New("listen: socket was not created with mode 0600")
	}
	return &locked{Listener: ln, lock: lock}, nil
}
