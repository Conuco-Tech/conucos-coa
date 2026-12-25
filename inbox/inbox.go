//go:build unix

// Package inbox takes in what a caller asks the memory to remember. A
// remembered note is not part of the record: it is written as one file to
// an inbox folder, where the owner of the record reviews it and merges or
// drops it. The service never changes the record itself, and nothing in
// the inbox is searched.
package inbox

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits on one note and on the inbox.
const (
	MaxTitle      = 200
	MaxText       = 8000
	MaxSource     = 500 // source id or source URL
	MaxCaller     = 100
	MaxQuote      = 400 // bytes; also at most MaxQuoteWords words
	MaxPoints     = 10
	MaxPoint      = 300
	MaxArea       = 60
	MaxFamily     = 32
	MaxQuoteWords = 25
	MaxPending    = 2000 // notes waiting in one inbox
	maxMarks      = 3    // combining marks in a row
)

var (
	// ErrNote means a field is missing, too long or holds a control or
	// invisible character, or the kind or class is not one a caller may hand in.
	// Check wraps it with the name of the field.
	ErrNote = errors.New("inbox: note refused")
	// ErrFull means the inbox holds MaxPending notes.
	ErrFull = errors.New("inbox: full")
	// ErrFolder means the inbox folder is not a folder owned by the
	// service user with mode 0700. Notes can be of the internal class, so
	// nobody else may read them, and nobody else may add or swap files.
	ErrFolder = errors.New("inbox: the folder must be owned by the service user with mode 0700")
)

// Schema names the file format. A reader should refuse a schema it does
// not know.
const Schema = "memory-inbox/1"

// Note is what a caller hands in. Every note needs a source: knowledge
// without a citation is not taken.
type Note struct {
	Caller    string   `json:"caller"`
	Family    string   `json:"family,omitempty"` // model family that wrote the note; empty means "unknown"
	Kind      string   `json:"kind"`             // "knowledge" or "lesson"; rules and guardrails are not taken this way
	Class     string   `json:"class,omitempty"`  // "open", "internal" or "unknown"; empty means "unknown"
	Area      string   `json:"area,omitempty"`   // optional subject area, lower case letters, digits and dashes
	Title     string   `json:"title"`
	Text      string   `json:"text"`
	Points    []string `json:"points,omitempty"`     // optional short points beside the text
	Quote     string   `json:"quote,omitempty"`      // optional exact quote from the source, at most 25 words
	SourceID  string   `json:"source_id,omitempty"`  // id of the source in the catalog, when the caller knows it
	SourceURL string   `json:"source_url,omitempty"` // otherwise its http or https address; one of the two is required
}

// Stored is the file content: the note, its id and when it came in.
type Stored struct {
	Schema     string `json:"schema"`
	ID         string `json:"id"`
	ReceivedAt string `json:"received_at"` // UTC, RFC 3339
	TextSHA256 string `json:"text_sha256"` // of the text field alone
	Note
}

// familyOK takes any short label for the maker or family of the model
// that wrote a note: the service names no maker and requires none.
func familyOK(s string) bool {
	if s == "" || len(s) > MaxFamily {
		return false
	}
	for i, r := range s {
		letter := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !letter && (i == 0 || (r != '-' && r != '.' && r != '_')) {
			return false
		}
	}
	return true
}

func areaOK(s string) bool {
	if len(s) > MaxArea {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// blank holds characters that count as visible letters or symbols but
// draw as empty space, and the replacement character, which marks text
// that was already broken before it arrived.
var blank = map[rune]bool{0x115F: true, 0x1160: true, 0x3164: true, 0xFFA0: true, 0x2800: true, 0x034F: true, 0xFFFD: true}

// notPublic lists address ranges that are not on the open internet and
// that the standard library's checks do not cover: shared carrier space
// (which a tailnet also uses), protocol and test ranges, reserved space,
// and the IPv6 forms that carry an IPv4 address inside them.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

// inside lists name endings that point into a private network or this
// machine: local-only endings, and the public services that turn an
// address written inside a name into that address. The list of such
// services cannot be complete; names are never looked up here.
var inside = []string{".localhost", ".local", ".localdomain", ".internal", ".lan", ".home", ".corp", ".home.arpa", ".in-addr.arpa", ".ip6.arpa",
	".nip.io", ".sslip.io", ".xip.io", ".localtest.me", ".lvh.me", ".vcap.me", ".lacolhost.com"}

// sourceOK reports whether s is a web address a citation can point to:
// http or https, a real host, no user name or password, and not this
// machine or a private network address.
func sourceOK(s string) bool {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" {
		return false
	}
	// A port, when written, is a plain number from 1 to 65535: no empty
	// port after the colon and no leading zero, which some readers take
	// as another number base.
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 || p[0] == '0' || p[0] == '+' {
			return false
		}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || len(host) > 253 || host == "localhost" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Zone() != "" || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return false
		}
		for _, p := range notPublic {
			if p.Contains(ip) {
				return false
			}
		}
		return true
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
	}
	for _, end := range inside {
		if strings.HasSuffix(host, end) || host == end[1:] {
			return false
		}
	}
	// A name, then: it needs a dot, and its last label must start with a
	// letter. That refuses the other spellings of an address that a
	// browser accepts (one number, hex or octal parts, short forms such
	// as 127.1), which would otherwise slip past the address check above.
	dot := strings.LastIndexByte(host, '.')
	if dot <= 0 || dot == len(host)-1 {
		return false
	}
	first, _ := utf8.DecodeRuneInString(host[dot+1:])
	return unicode.IsLetter(first)
}

func clean(s string, max int, lines bool) bool {
	if s == "" || len(s) > max || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	marks := 0
	for _, r := range s {
		if r == '\n' && lines {
			marks = 0
			continue
		}
		// A note must read to its reviewer as its bytes say. Only
		// visible characters and the plain space are taken: no control
		// or format characters (zero-width space, right-to-left
		// override), no line or paragraph separators, no other kinds of
		// space, nothing unassigned or private-use, none of the letters
		// that draw as a blank, no variation selectors, and no more
		// than maxMarks combining marks in a row.
		if !unicode.IsPrint(r) || blank[r] || unicode.Is(unicode.Variation_Selector, r) {
			return false
		}
		if unicode.In(r, unicode.Mn, unicode.Me) {
			if marks++; marks > maxMarks {
				return false
			}
		} else {
			marks = 0
		}
	}
	return true
}

// refuse is ErrNote with the name of the field that failed. It names the
// field only, never what the field held.
func refuse(field string) error { return fmt.Errorf("%w: %s", ErrNote, field) }

// Check normalises a note and reports whether it may be taken. A refusal
// wraps ErrNote and names the first field that failed.
func Check(n *Note) error {
	if n.Class == "" {
		n.Class = "unknown"
	}
	if n.Family == "" {
		n.Family = "unknown"
	}
	if !familyOK(n.Family) {
		return refuse("family")
	}
	if !areaOK(n.Area) {
		return refuse("area")
	}
	if n.Kind != "knowledge" && n.Kind != "lesson" {
		return refuse("kind (knowledge or lesson)")
	}
	if n.Class != "open" && n.Class != "internal" && n.Class != "unknown" {
		return refuse("class (open, internal or unknown)")
	}
	if !clean(n.Caller, MaxCaller, false) {
		return refuse("caller")
	}
	if !clean(n.Title, MaxTitle, false) {
		return refuse("title")
	}
	if !clean(n.Text, MaxText, true) {
		return refuse("text")
	}
	// One of source id and source address is required; both may be given.
	if n.SourceID == "" && n.SourceURL == "" {
		return refuse("source_id or source_url (one is required)")
	}
	if n.SourceID != "" && !clean(n.SourceID, MaxSource, false) {
		return refuse("source_id")
	}
	if n.SourceURL != "" && (!clean(n.SourceURL, MaxSource, false) || strings.ContainsRune(n.SourceURL, ' ') || !sourceOK(n.SourceURL)) {
		return refuse("source_url")
	}
	if n.Quote != "" && (!clean(n.Quote, MaxQuote, false) || len(strings.Fields(n.Quote)) > MaxQuoteWords) {
		return refuse("quote")
	}
	if len(n.Points) > MaxPoints {
		return refuse("points (too many)")
	}
	for _, p := range n.Points {
		if !clean(p, MaxPoint, false) {
			return refuse("points")
		}
	}
	return nil
}

// ID is the note's content address: the same kind, class, title, text,
// points, quote and source always give the same id, whoever hands the
// note in and whatever area or family it names. Class is part of it so
// that the same note handed in under a stricter class is kept as its own
// file and the stricter label is never dropped.
func ID(n Note) string {
	h := sha256.New()
	parts := []string{n.Kind, n.Class, n.Title, n.Text, n.Quote, n.SourceID, n.SourceURL, fmt.Sprint(len(n.Points))}
	for _, s := range append(parts, n.Points...) {
		fmt.Fprintf(h, "%d:", len(s))
		h.Write([]byte(s))
	}
	return "mem-" + hex.EncodeToString(h.Sum(nil))[:24]
}

// Put writes the note into the inbox folder dir as <id>.json and returns
// its id. A note that is already waiting is not written again: created is
// false and the first copy, with its first caller, stays. The file appears
// under its final name only when complete, so a reader that takes only
// names ending in .json never sees half a file. The reader may move a
// handled file into a subfolder; a note moved away can be handed in again.
func Put(dir string, n Note, now time.Time) (id string, created bool, err error) {
	if err := Check(&n); err != nil {
		return "", false, err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() || int(st.Uid) != os.Geteuid() || fi.Mode().Perm()&0o077 != 0 {
		return "", false, ErrFolder
	}
	id = ID(n)
	final := filepath.Join(dir, id+".json")
	// One Put at a time in this process, so the count below holds when
	// the file is written. (One service owns an inbox; its socket lock
	// keeps a second service out.)
	putMu.Lock()
	defer putMu.Unlock()
	if _, err := os.Lstat(final); err == nil {
		return id, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	names, err := os.ReadDir(dir)
	if err != nil {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	pending := 0
	for _, e := range names {
		if strings.HasSuffix(e.Name(), ".json") {
			pending++
		}
	}
	if pending >= MaxPending {
		return "", false, ErrFull
	}
	sum := sha256.Sum256([]byte(n.Text))
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // ends the body with a line end
	enc.SetEscapeHTML(false)     // keep <, > and & as written: smaller files, same JSON
	enc.SetIndent("", " ")
	if err := enc.Encode(Stored{Schema: Schema, ID: id, ReceivedAt: now.UTC().Format(time.RFC3339),
		TextSHA256: hex.EncodeToString(sum[:]), Note: n}); err != nil {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	body := buf.Bytes()
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	defer os.Remove(tmp.Name()) // removes the temp name; the final name, a second link, stays
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	// Link, not rename: a link fails if the name exists, so two callers
	// handing in the same note at once cannot overwrite each other.
	if err := os.Link(tmp.Name(), final); err != nil {
		if errors.Is(err, os.ErrExist) {
			return id, false, nil
		}
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	// Make the new name last through a power loss before saying yes.
	d, err := os.Open(dir)
	if err != nil {
		return "", false, fmt.Errorf("inbox: %w", err)
	}
	serr := d.Sync()
	if cerr := d.Close(); serr == nil {
		serr = cerr
	}
	if serr != nil {
		return "", false, fmt.Errorf("inbox: %w", serr)
	}
	return id, true, nil
}

var putMu sync.Mutex
