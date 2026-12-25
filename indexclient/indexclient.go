// Package indexclient asks the separate index process for the nearest
// vectors over a Unix socket. The index process is an accelerator only: it
// holds no item text and makes no access decision, and every answer is
// checked here before it is used. On any error the caller falls back to the
// in-process scan in package vector, which gives the same result.
//
// Wire format, little-endian:
//
//	request:  uint32 k, uint32 dim, dim float32
//	response: uint32 status (0 ok), uint32 n, n times (uint32 row, float64 score)
package indexclient

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync"
	"time"

	"github.com/Conuco-Tech/conucos-coa/vector"
)

// MaxK is the largest k the index process accepts.
const MaxK = 10000

const maxIdle = 8

// MaxPath is the longest socket path used. macOS allows 104 bytes for a
// Unix socket address and Linux 108, including the final zero byte; a
// longer path fails there with an unhelpful "invalid argument".
const MaxPath = 100

// ErrPath means the socket path is empty or longer than MaxPath bytes.
var ErrPath = errors.New("indexclient: socket path is empty or over 100 bytes; use a shorter path")

// ErrAnswer means the index process answered, but not with a result that
// can be trusted: refused, malformed, out of range or out of order.
var ErrAnswer = errors.New("indexclient: unusable answer from the index process")

// Client talks to one index process. It is safe for concurrent use.
type Client struct {
	path    string
	rows    int
	timeout time.Duration

	mu     sync.Mutex
	idle   []net.Conn
	closed bool
}

// New returns a client for the socket at path. rows is the number of
// vectors the index must hold; an answer naming a row at or past it is
// rejected. timeout bounds one whole request.
func New(path string, rows int, timeout time.Duration) *Client {
	return &Client{path: path, rows: rows, timeout: timeout}
}

func (c *Client) dial() (net.Conn, error) {
	if c.path == "" || len(c.path) > MaxPath {
		return nil, ErrPath
	}
	return net.DialTimeout("unix", c.path, c.timeout)
}

func (c *Client) get() (conn net.Conn, pooled bool, err error) {
	c.mu.Lock()
	if n := len(c.idle); n > 0 {
		conn = c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.mu.Unlock()
		return conn, true, nil
	}
	c.mu.Unlock()
	conn, err = c.dial()
	return conn, false, err
}

func (c *Client) put(conn net.Conn) {
	c.mu.Lock()
	if !c.closed && len(c.idle) < maxIdle {
		c.idle = append(c.idle, conn)
		conn = nil
	}
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

// Close drops the idle connections and keeps none from then on. A call
// already running, or made afterwards, still works: it uses a connection
// of its own and closes it when done.
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	for _, conn := range c.idle {
		conn.Close()
	}
	c.idle = nil
	c.mu.Unlock()
}

// Search returns the k rows with the largest dot product, best first, as
// the index process reports them, after checking the answer's shape.
func (c *Client) Search(q []float32, k int) ([]vector.Hit, error) {
	if k < 1 || len(q) == 0 {
		return nil, nil
	}
	if k > MaxK {
		return nil, fmt.Errorf("indexclient: k %d over %d", k, MaxK)
	}
	frame := make([]byte, 8+4*len(q))
	binary.LittleEndian.PutUint32(frame[0:], uint32(k))
	binary.LittleEndian.PutUint32(frame[4:], uint32(len(q)))
	for i, v := range q {
		binary.LittleEndian.PutUint32(frame[8+4*i:], math.Float32bits(v))
	}
	conn, pooled, err := c.get()
	if err != nil {
		return nil, err
	}
	// One deadline for the whole search: a second try on a fresh
	// connection gets what is left of it, not a new full wait.
	end := time.Now().Add(c.timeout)
	hits, err := c.ask(conn, frame, k, end)
	if err != nil && pooled && !errors.Is(err, ErrAnswer) {
		// An idle connection may have been closed by the other side;
		// one fresh connection is tried before giving up.
		conn.Close()
		if conn, err = c.dial(); err != nil {
			return nil, err
		}
		hits, err = c.ask(conn, frame, k, end)
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	c.put(conn)
	return hits, nil
}

func (c *Client) ask(conn net.Conn, frame []byte, k int, end time.Time) ([]vector.Hit, error) {
	if err := conn.SetDeadline(end); err != nil {
		return nil, err
	}
	if _, err := conn.Write(frame); err != nil {
		return nil, err
	}
	var head [8]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return nil, err
	}
	status := binary.LittleEndian.Uint32(head[0:])
	// Compared as unsigned before the conversion, so a huge count cannot
	// turn negative where int is 32 bits.
	count := uint64(binary.LittleEndian.Uint32(head[4:]))
	if status != 0 || c.rows < 0 || count > uint64(k) || count > uint64(c.rows) {
		return nil, ErrAnswer
	}
	n := int(count)
	body := make([]byte, 12*n)
	if _, err := io.ReadFull(conn, body); err != nil {
		return nil, err
	}
	hits := make([]vector.Hit, n)
	for i := range hits {
		row := binary.LittleEndian.Uint32(body[12*i:])
		score := math.Float64frombits(binary.LittleEndian.Uint64(body[12*i+4:]))
		if int64(row) >= int64(c.rows) || math.IsNaN(score) || math.IsInf(score, 0) {
			return nil, ErrAnswer
		}
		hits[i] = vector.Hit{Doc: int(row), Score: score}
		// Best first, ties on the lower row. Strict order also rules
		// out a row named twice.
		if i > 0 {
			p := hits[i-1]
			if score > p.Score || (score == p.Score && hits[i].Doc <= p.Doc) {
				return nil, ErrAnswer
			}
		}
	}
	return hits, nil
}
