package search

import "testing"

// Pairs from the examples in Porter's paper and from the published sample
// vocabulary of the algorithm.
func TestStem(t *testing.T) {
	for in, want := range map[string]string{
		"caresses": "caress", "ponies": "poni", "ties": "ti", "caress": "caress", "cats": "cat",
		"feed": "feed", "agreed": "agre", "plastered": "plaster", "bled": "bled",
		"motoring": "motor", "sing": "sing", "conflated": "conflat", "troubled": "troubl",
		"sized": "size", "hopping": "hop", "tanned": "tan", "falling": "fall",
		"hissing": "hiss", "fizzed": "fizz", "failing": "fail", "filing": "file",
		"happy": "happi", "sky": "sky", "relational": "relat", "conditional": "condit",
		"rational": "ration", "valenci": "valenc", "digitizer": "digit",
		"conformabli": "conform", "radicalli": "radic", "differentli": "differ",
		"vileli": "vile", "analogousli": "analog", "vietnamization": "vietnam",
		"predication": "predic", "operator": "oper", "feudalism": "feudal",
		"decisiveness": "decis", "hopefulness": "hope", "callousness": "callous",
		"formaliti": "formal", "sensitiviti": "sensit", "sensibiliti": "sensibl",
		"triplicate": "triplic", "formative": "form", "formalize": "formal",
		"electriciti": "electr", "electrical": "electr", "hopeful": "hope",
		"goodness": "good", "revival": "reviv", "allowance": "allow",
		"inference": "infer", "airliner": "airlin", "gyroscopic": "gyroscop",
		"adjustable": "adjust", "defensible": "defens", "irritant": "irrit",
		"replacement": "replac", "adjustment": "adjust", "dependent": "depend",
		"adoption": "adopt", "homologou": "homolog", "communism": "commun",
		"activate": "activ", "angulariti": "angular", "homologous": "homolog",
		"effective": "effect", "bowdlerize": "bowdler", "probate": "probat",
		"rate": "rate", "cease": "ceas", "controll": "control", "roll": "roll",
		"generalizations": "gener", "oscillators": "oscil", "running": "run",
		"rules": "rule", "searching": "search", "queries": "queri", "indexes": "index",
		"is": "is", "as": "as", "c-183": "c-183", "ab12": "ab12", "niño": "niño", "": "",
	} {
		if got := Stem(in); got != want {
			t.Errorf("Stem(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStemIdempotentShape(t *testing.T) {
	// Stem never grows a word by more than one byte and never panics on
	// short or odd input.
	for _, w := range []string{"a", "aa", "aaa", "eee", "yyy", "sss", "ing", "ed", "ion", "eed", "ies", "sses", "ational", "e", "ll", "ely"} {
		if got := Stem(w); len(got) > len(w)+1 {
			t.Errorf("Stem(%q) = %q", w, got)
		}
	}
}

func TestStemmedIndex(t *testing.T) {
	titles := []string{"Routing", "Backups"}
	texts := []string{"The router routes requests.", "Back up every night."}
	if hits := Build(titles, texts).Search("route"); len(hits) != 0 {
		t.Fatalf("plain index matched a stem: %v", hits)
	}
	hits := BuildWith(titles, texts, Options{Stem: true}).Search("routed")
	if len(hits) != 1 || hits[0].Doc != 0 {
		t.Fatalf("stemmed index: %v", hits)
	}
}

// A long run of "y" must not cost work that grows with the square of its
// length: words past MaxStem are left as they are.
func TestStemLeavesVeryLongWordsAlone(t *testing.T) {
	long := ""
	for len(long) < 200000 {
		long += "y"
	}
	if Stem(long) != long {
		t.Fatal("a very long word was changed")
	}
	at := ""
	for len(at) < MaxStem {
		at += "y"
	}
	_ = Stem(at) // the longest word that is worked on: must return
}
