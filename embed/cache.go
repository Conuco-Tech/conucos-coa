package embed

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
)

// Key names one prepared text for one model. Text that has not changed
// keeps its key, so its vector is reused and only new or changed text is
// sent to the server.
type Key [sha256.Size]byte

// KeyOf returns the key of a prepared text (as DocText returns it).
func (c *Client) KeyOf(prepared string) Key {
	h := sha256.New()
	h.Write([]byte(c.cfg.Model))
	h.Write([]byte{0})
	h.Write([]byte(prepared))
	var k Key
	h.Sum(k[:0])
	return k
}

const cacheMagic = "COAEMB1\n"

// maxCache bounds a cache file read into memory.
const maxCache = 4 << 30

// ErrCache marks a cache file that is not usable. The caller starts with
// an empty cache; nothing is lost but time.
var ErrCache = errors.New("vector cache not usable")

// LoadCache reads a cache file written by SaveCache for vectors of size
// dim. A file that is not there is an empty cache.
func LoadCache(path string, dim int) (map[Key][]float32, error) {
	out := map[Key][]float32{}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return out, err
	}
	rec := int64(sha256.Size + 4*dim)
	body := fi.Size() - int64(len(cacheMagic)) - 4
	if dim < 1 || fi.Size() > maxCache || body < 0 || body%rec != 0 {
		return out, ErrCache
	}
	rd := bufio.NewReaderSize(f, 1<<20)
	head := make([]byte, len(cacheMagic)+4)
	if _, err := io.ReadFull(rd, head); err != nil || string(head[:len(cacheMagic)]) != cacheMagic || binary.LittleEndian.Uint32(head[len(cacheMagic):]) != uint32(dim) {
		return out, ErrCache
	}
	buf := make([]byte, rec)
	for n := body / rec; n > 0; n-- {
		if _, err := io.ReadFull(rd, buf); err != nil {
			return map[Key][]float32{}, ErrCache
		}
		var k Key
		copy(k[:], buf)
		v := make([]float32, dim)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[sha256.Size+4*i:]))
			if v[i] != v[i] || v[i] > 2 || v[i] < -2 { // unit vectors: anything else is damage
				return map[Key][]float32{}, ErrCache
			}
		}
		out[k] = v
	}
	return out, nil
}

// WriteCache writes the given entries to w in the cache format.
func WriteCache(w io.Writer, dim int, keys []Key, vecs [][]float32) error {
	if len(keys) != len(vecs) {
		return errors.New("keys and vectors differ in count")
	}
	head := make([]byte, len(cacheMagic)+4)
	copy(head, cacheMagic)
	binary.LittleEndian.PutUint32(head[len(cacheMagic):], uint32(dim))
	if _, err := w.Write(head); err != nil {
		return err
	}
	buf := make([]byte, sha256.Size+4*dim)
	for i, k := range keys {
		if len(vecs[i]) != dim {
			return errors.New("a vector has the wrong size")
		}
		copy(buf, k[:])
		for j, v := range vecs[i] {
			binary.LittleEndian.PutUint32(buf[sha256.Size+4*j:], math.Float32bits(v))
		}
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
	return nil
}

// WriteVectors writes vectors as little-endian float32 rows, the form the
// service loads.
func WriteVectors(w io.Writer, vecs [][]float32) error {
	buf := make([]byte, 0, 4096)
	for _, v := range vecs {
		buf = buf[:0]
		for _, x := range v {
			buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(x))
		}
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
	return nil
}

// Doc is one note to embed.
type Doc struct{ Title, Text string }

// Docs returns one vector per doc, in order, taking vectors from cache
// where the prepared text is known and asking the server for the rest in
// batches. New vectors are added to cache. It also returns the key of each
// doc and how many were sent to the server. On any fault nothing is
// returned: a record with some vectors missing must never be published.
func (c *Client) Docs(ctx context.Context, docs []Doc, cache map[Key][]float32) (vecs [][]float32, keys []Key, sent int, err error) {
	vecs = make([][]float32, len(docs))
	keys = make([]Key, len(docs))
	var need []int
	var texts []string
	first := map[Key]int{} // the same text twice in one export is sent once
	for i, d := range docs {
		t := c.DocText(d.Title, d.Text)
		keys[i] = c.KeyOf(t)
		if v, ok := cache[keys[i]]; ok && len(v) == c.cfg.Dim {
			vecs[i] = v
			continue
		}
		if _, dup := first[keys[i]]; dup {
			continue
		}
		first[keys[i]] = i
		need = append(need, i)
		texts = append(texts, t)
	}
	for at := 0; at < len(need); at += MaxBatch {
		end := min(at+MaxBatch, len(need))
		got, e := c.Embed(ctx, texts[at:end])
		if e != nil {
			return nil, nil, 0, e
		}
		for j, v := range got {
			i := need[at+j]
			vecs[i] = v
			cache[keys[i]] = v
		}
		sent += len(got)
	}
	for i := range vecs {
		if vecs[i] == nil {
			vecs[i] = cache[keys[i]]
		}
		if len(vecs[i]) != c.cfg.Dim {
			return nil, nil, 0, errors.New("a vector is missing after embedding")
		}
	}
	return vecs, keys, sent, nil
}
