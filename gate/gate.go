// Package gate decides which source classes an audience may see.
package gate

import "github.com/Conuco-Tech/conucos-coa/record"

// Audience is who the answer is for. The list is fixed.
type Audience string

const (
	Internal Audience = "internal"
	Partner  Audience = "partner"
	Public   Audience = "public"
)

// Valid reports whether a is one of the three audiences.
func Valid(a Audience) bool { return a == Internal || a == Partner || a == Public }

// Allowed reports whether an item of class c may be returned to audience a.
// Anything not listed is refused, including unknown audiences and classes.
func Allowed(c record.SourceClass, a Audience) bool {
	switch a {
	case Internal:
		return c == record.Open || c == record.Internal || c == record.Unknown
	case Partner:
		return c == record.Open || c == record.Internal
	case Public:
		return c == record.Open
	}
	return false
}

// width orders audiences by how much they may see.
func width(a Audience) int {
	switch a {
	case Public:
		return 1
	case Partner:
		return 2
	case Internal:
		return 3
	}
	return 0
}

// Within reports whether audience a sees no more than ceiling. A service
// uses it to refuse a caller that asks for a wider audience than the
// operator allowed for that listener. Unknown values are never within.
func Within(a, ceiling Audience) bool {
	return width(a) > 0 && width(ceiling) > 0 && width(a) <= width(ceiling)
}
