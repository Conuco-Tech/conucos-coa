// Package tuned holds one named set of values for the settings of the
// memory service and its front, so that an operator can ask for the set
// that was measured with one flag in place of naming each.
//
// The set changes defaults only: a setting named on the command line
// keeps the value it was given there.
package tuned

import (
	"flag"
	"fmt"
)

// Setting is one flag and the value the set gives it.
type Setting struct{ Flag, Value string }

// Service is the set for memoryd.
func Service() []Setting {
	return []Setting{
		{"keyword-share", "0.1"},
		{"walk-inbound", "true"},
		{"walk-linked-first", "true"},
		{"walk-lead", "2"},
		{"walk-by-question", "true"},
		{"exact-id", "true"},
		{"linked-cut-by-meaning", "true"},
	}
}

// Front is the set for memorymcp. The cut and the two budgets travel with
// each request, so the front sends them, not the service.
func Front() []Setting {
	return []Setting{
		{"cut", "0.95"},
		{"linked-cut", "0.8"},
		{"fact-budget", "2000"},
		{"linked-budget", "2000"},
	}
}

// Apply gives each setting its value in fs, except those named on the
// command line. Call it after fs was parsed. It returns the settings it
// changed and those it left because they were named, both in the order of
// set. A setting fs does not know is an error, and then nothing has been
// changed.
func Apply(fs *flag.FlagSet, set []Setting) (applied, kept []Setting, err error) {
	for _, s := range set {
		if fs.Lookup(s.Flag) == nil {
			return nil, nil, fmt.Errorf("tuned: no setting named -%s", s.Flag)
		}
	}
	named := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { named[f.Name] = true })
	for _, s := range set {
		if named[s.Flag] {
			kept = append(kept, Setting{s.Flag, fs.Lookup(s.Flag).Value.String()})
			continue
		}
		if err := fs.Set(s.Flag, s.Value); err != nil {
			return applied, kept, fmt.Errorf("tuned: -%s %s: %w", s.Flag, s.Value, err)
		}
		applied = append(applied, s)
	}
	return applied, kept, nil
}

// List writes settings as they would stand on a command line.
func List(set []Setting) string {
	if len(set) == 0 {
		return "none"
	}
	out := ""
	for i, s := range set {
		if i > 0 {
			out += " "
		}
		out += "-" + s.Flag + "=" + s.Value
	}
	return out
}
