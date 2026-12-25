// Package router is the fixed table that picks how a request is answered.
// It is a total function over small enums so it can be modelled in Lean.
package router

// Intent is what the caller wants. The list is fixed.
type Intent string

const (
	Rules    Intent = "rules"
	Fact     Intent = "fact"
	MultiHop Intent = "multi_hop"
	History  Intent = "history"
)

// Route is how the request is answered.
type Route string

const (
	RULES  Route = "RULES"
	SEARCH Route = "SEARCH"
	WALK   Route = "WALK"
)

// Plan is the router's decision.
type Plan struct {
	First         Route
	Fallback      Route // "" means no fallback: answer "not found"
	RulesOnly     bool  // restrict to rules and guardrails
	IncludeMasked bool  // history: superseded and retired items may be returned
	FellBack      bool  // the first route is already a fallback
}

// Valid reports whether i is one of the four intents.
func Valid(i Intent) bool { return i == Rules || i == Fact || i == MultiHop || i == History }

// Decide returns the plan for an intent. An unknown intent is treated as
// Fact, the narrowest plan.
func Decide(i Intent, linksReady bool) Plan {
	switch i {
	case Rules:
		return Plan{First: RULES, Fallback: SEARCH, RulesOnly: true}
	case MultiHop:
		if linksReady {
			return Plan{First: WALK, Fallback: SEARCH}
		}
		return Plan{First: SEARCH, FellBack: true}
	case History:
		return Plan{First: SEARCH, IncludeMasked: true}
	}
	return Plan{First: SEARCH}
}
