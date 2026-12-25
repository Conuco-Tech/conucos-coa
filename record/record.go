// Package record defines the item the memory layer serves and loads items
// from a JSON Lines export of the record. The layer never writes the record.
package record

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Conuco-Tech/conucos-coa/decay"
)

// SourceClass says where an item's content may be shown.
type SourceClass string

const (
	Open     SourceClass = "open"     // commercial-OK licence
	Internal SourceClass = "internal" // internal-only source, own words, cited
	Unknown  SourceClass = "unknown"
)

// Link is one typed, accepted link to another item.
type Link struct {
	Rel string `json:"rel"`
	To  string `json:"to"`
}

// Item is one memory item as exported from the record.
type Item struct {
	ID          string      `json:"id"`
	Kind        string      `json:"kind"`   // rule | guardrail | lesson | knowledge | session | chunk
	Status      string      `json:"status"` // active | superseded | retired
	Class       SourceClass `json:"class"`
	Title       string      `json:"title"`
	Text        string      `json:"text"`
	Source      string      `json:"source"` // citation
	CreatedDay  int64       `json:"created_day"`
	VerifiedDay int64       `json:"verified_day"`
	UsedDay     int64       `json:"used_day"`
	Links       []Link      `json:"links,omitempty"`
	// Parent is set on every item that is only a part of its note, and
	// names the note: on each piece of a note that was split (the first
	// piece keeps the note's own id, so its Parent is its own id), and on
	// a note whose text was cut at the size limit. Empty means the item
	// holds the whole text of its note.
	Parent string `json:"parent,omitempty"`
}

// Note returns the id of the note the item belongs to: Parent for a part
// of a note, its own id otherwise.
func (it Item) Note() string {
	if it.Parent != "" {
		return it.Parent
	}
	return it.ID
}

var kinds = map[string]decay.Kind{
	"rule": decay.Rule, "guardrail": decay.Guardrail, "lesson": decay.Lesson,
	"knowledge": decay.Knowledge, "session": decay.Session, "chunk": decay.Chunk,
}

// Decay returns the part of the item that decay scoring needs. Unknown kind
// or status strings map to values decay treats strictly (unknown kind,
// retired), so a malformed item can never look fresh or active.
func (it Item) Decay() decay.Item {
	k, ok := kinds[it.Kind]
	if !ok {
		k = decay.Kind(-1)
	}
	st := decay.Retired
	switch it.Status {
	case "active":
		st = decay.Active
	case "superseded":
		st = decay.Superseded
	}
	return decay.Item{Kind: k, Status: st, CreatedDay: it.CreatedDay, VerifiedDay: it.VerifiedDay, UsedDay: it.UsedDay}
}

// IsRule reports whether the item is a standing rule or guardrail.
func (it Item) IsRule() bool { return it.Kind == "rule" || it.Kind == "guardrail" }

// MaxLine is the largest accepted line in an export, in bytes.
const MaxLine = 4 << 20

// MaxItems and MaxBytes bound one loaded record: the number of items and
// the bytes of all lines together. A larger file is refused whole.
const (
	MaxItems = 5_000_000
	MaxBytes = 4 << 30
)

// Load reads items from JSON Lines. It fails on the first bad line, a
// missing id or a duplicate id: a partial load must never be served.
func Load(r io.Reader) ([]Item, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), MaxLine)
	var out []Item
	seen := map[string]bool{}
	n := 0
	var total int64
	for sc.Scan() {
		n++
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		if total += int64(len(line)); total > MaxBytes {
			return nil, fmt.Errorf("line %d: the record is larger than %d bytes", n, int64(MaxBytes))
		}
		if len(out) == MaxItems {
			return nil, fmt.Errorf("line %d: more than %d items", n, MaxItems)
		}
		var it Item
		if err := json.Unmarshal(line, &it); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if it.ID == "" {
			return nil, fmt.Errorf("line %d: missing id", n)
		}
		if seen[it.ID] {
			return nil, fmt.Errorf("line %d: duplicate id %q", n, it.ID)
		}
		seen[it.ID] = true
		if it.Class != Open && it.Class != Internal {
			it.Class = Unknown
		}
		out = append(out, it)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("after line %d: %w", n, err)
	}
	return out, nil
}
