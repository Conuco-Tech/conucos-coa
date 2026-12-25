// Package embed asks a local embedding server for vectors. The server
// speaks the common "/v1/embeddings" JSON call. Text is sent only to a
// loopback address: questions and notes never leave this machine through
// this package, and no key or password is ever sent.
package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Config names the server and how text is prepared for it. The prefixes
// must be the ones the stored vectors were made with, or meaning search
// compares unlike things.
type Config struct {
	URL         string // base address, for example http://127.0.0.1:11450
	Model       string
	QueryPrefix string // put in front of a question
	DocPrefix   string // put in front of a note; "{title}" is replaced by its title
	DocChars    int    // a note's text is cut to this many characters; 0 means DefaultDocChars
	Dim         int    // vector size expected back
	Timeout     time.Duration
}

// Defaults match the embedder the record's vectors are made with.
const (
	DefaultQueryPrefix = "task: search result | query: "
	DefaultDocPrefix   = "title: {title} | text: "
	DefaultDocChars    = 2000
	// MaxBatch is the most texts sent in one call.
	MaxBatch = 32
	// maxAnswer bounds what is read back from the server.
	maxAnswer = 64 << 20
)

// Errors.
var (
	ErrAddress = errors.New("embedding server address must be http on a loopback IP address, with no user name, path or query")
	ErrAnswer  = errors.New("embedding server answer not usable")
)

// Client talks to one server.
type Client struct {
	cfg  Config
	url  string
	http *http.Client
}

// New checks the configuration. The address must be a loopback IP
// address written as numbers (127.0.0.1 or [::1]), so that no name lookup
// can point it somewhere else.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Port() == "" {
		return nil, ErrAddress
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() || ip.Zone() != "" {
		return nil, ErrAddress
	}
	if cfg.Model == "" || cfg.Dim < 1 || cfg.Dim > 65536 {
		return nil, errors.New("embedding model name and vector size are needed")
	}
	if cfg.DocChars == 0 {
		cfg.DocChars = DefaultDocChars
	}
	if cfg.DocChars < 1 {
		return nil, errors.New("note text limit must be positive")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Client{cfg: cfg, url: "http://" + u.Host + "/v1/embeddings", http: &http.Client{
		Timeout: cfg.Timeout,
		// A redirect could send the text to another host. None is followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4, IdleConnTimeout: 60 * time.Second},
	}}, nil
}

// Model returns the model name, for keys and logs.
func (c *Client) Model() string { return c.cfg.Model }

// Dim returns the vector size.
func (c *Client) Dim() int { return c.cfg.Dim }

// QueryText is the exact text sent for a question.
func (c *Client) QueryText(q string) string { return c.cfg.QueryPrefix + q }

// DocText is the exact text sent for a note: the prefix with the title
// put in, then the note's text cut to the character limit.
func (c *Client) DocText(title, text string) string {
	n := 0
	for i := range text {
		if n == c.cfg.DocChars {
			text = text[:i]
			break
		}
		n++
	}
	return strings.ReplaceAll(c.cfg.DocPrefix, "{title}", title) + text
}

// Embed returns one unit-length vector per text, in order. Any fault
// (server down, wrong count, wrong size, a value that is not a number)
// is an error and no vectors are returned.
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 || len(texts) > MaxBatch {
		return nil, fmt.Errorf("between 1 and %d texts per call", MaxBatch)
	}
	body, err := json.Marshal(map[string]any{"model": c.cfg.Model, "input": texts})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embedding server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", ErrAnswer, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, fmt.Errorf("embedding server: %w", err)
	}
	if len(raw) > maxAnswer {
		return nil, fmt.Errorf("%w: too large", ErrAnswer)
	}
	var ans struct {
		Data []struct {
			Index     *int      `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &ans); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAnswer, err)
	}
	if len(ans.Data) != len(texts) {
		return nil, fmt.Errorf("%w: %d vectors for %d texts", ErrAnswer, len(ans.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for pos, d := range ans.Data {
		i := pos
		if d.Index != nil {
			i = *d.Index
		}
		if i < 0 || i >= len(texts) || out[i] != nil {
			return nil, fmt.Errorf("%w: vector positions", ErrAnswer)
		}
		if len(d.Embedding) != c.cfg.Dim {
			return nil, fmt.Errorf("%w: vector of size %d, want %d", ErrAnswer, len(d.Embedding), c.cfg.Dim)
		}
		var sum float64
		for _, v := range d.Embedding {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("%w: a value is not a number", ErrAnswer)
			}
			sum += v * v
		}
		if sum == 0 || math.IsInf(sum, 0) {
			return nil, fmt.Errorf("%w: a vector has no length", ErrAnswer)
		}
		norm := math.Sqrt(sum)
		vec := make([]float32, c.cfg.Dim)
		for j, v := range d.Embedding {
			vec[j] = float32(v / norm)
		}
		out[i] = vec
	}
	return out, nil
}

// Query embeds one question.
func (c *Client) Query(ctx context.Context, q string) ([]float32, error) {
	v, err := c.Embed(ctx, []string{c.QueryText(q)})
	if err != nil {
		return nil, err
	}
	return v[0], nil
}
