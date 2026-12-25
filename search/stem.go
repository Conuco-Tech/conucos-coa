package search

// Stem reduces an English word to its stem with the Porter algorithm
// (M. F. Porter, "An algorithm for suffix stripping", Program 14(3), 1980).
// The word must already be lower case. Words shorter than three bytes, and
// words with any byte outside a-z, are returned unchanged, so ids, numbers
// and non-English words keep their exact form. So are words longer than
// MaxStem bytes: no English word is that long, and the work on a long run
// of "y" grows with the square of its length.
func Stem(word string) string {
	if len(word) < 3 || len(word) > MaxStem {
		return word
	}
	for i := 0; i < len(word); i++ {
		if word[i] < 'a' || word[i] > 'z' {
			return word
		}
	}
	s := stemmer{b: []byte(word)}
	s.step1a()
	s.step1b()
	s.step1c()
	s.step2()
	s.step3()
	s.step4()
	s.step5()
	return string(s.b)
}

// MaxStem is the longest word Stem works on.
const MaxStem = 64

type stemmer struct{ b []byte }

// cons says whether b[i] is a consonant. A "y" is a consonant at the start
// of the word and after a vowel.
func (s *stemmer) cons(i int) bool {
	switch s.b[i] {
	case 'a', 'e', 'i', 'o', 'u':
		return false
	case 'y':
		return i == 0 || !s.cons(i-1)
	}
	return true
}

// measure counts the vowel-consonant sequences in b[:n], Porter's m.
func (s *stemmer) measure(n int) int {
	m, i := 0, 0
	for i < n && s.cons(i) {
		i++
	}
	for i < n {
		for i < n && !s.cons(i) {
			i++
		}
		if i >= n {
			break
		}
		m++
		for i < n && s.cons(i) {
			i++
		}
	}
	return m
}

// vowelIn says whether b[:n] holds a vowel.
func (s *stemmer) vowelIn(n int) bool {
	for i := 0; i < n; i++ {
		if !s.cons(i) {
			return true
		}
	}
	return false
}

// doubleCons says whether b[:n] ends in a doubled consonant.
func (s *stemmer) doubleCons(n int) bool {
	return n >= 2 && s.b[n-1] == s.b[n-2] && s.cons(n-1)
}

// cvc says whether b[:n] ends consonant, vowel, consonant, where the last
// consonant is not w, x or y. Porter's *o.
func (s *stemmer) cvc(n int) bool {
	if n < 3 || !s.cons(n-1) || s.cons(n-2) || !s.cons(n-3) {
		return false
	}
	switch s.b[n-1] {
	case 'w', 'x', 'y':
		return false
	}
	return true
}

func (s *stemmer) ends(suffix string) bool {
	n := len(s.b) - len(suffix)
	return n >= 0 && string(s.b[n:]) == suffix
}

// swap replaces the final suffix (already known to be present) with to.
func (s *stemmer) swap(suffix, to string) {
	s.b = append(s.b[:len(s.b)-len(suffix)], to...)
}

func (s *stemmer) step1a() {
	switch {
	case s.ends("sses"):
		s.swap("sses", "ss")
	case s.ends("ies"):
		s.swap("ies", "i")
	case s.ends("ss"):
	case s.ends("s"):
		s.swap("s", "")
	}
}

func (s *stemmer) step1b() {
	if s.ends("eed") {
		if s.measure(len(s.b)-3) > 0 {
			s.swap("eed", "ee")
		}
		return
	}
	var suffix string
	switch {
	case s.ends("ed"):
		suffix = "ed"
	case s.ends("ing"):
		suffix = "ing"
	default:
		return
	}
	stem := len(s.b) - len(suffix)
	if !s.vowelIn(stem) {
		return
	}
	s.b = s.b[:stem]
	switch {
	case s.ends("at"), s.ends("bl"), s.ends("iz"):
		s.b = append(s.b, 'e')
	case s.doubleCons(len(s.b)):
		switch s.b[len(s.b)-1] {
		case 'l', 's', 'z':
		default:
			s.b = s.b[:len(s.b)-1]
		}
	case s.measure(len(s.b)) == 1 && s.cvc(len(s.b)):
		s.b = append(s.b, 'e')
	}
}

func (s *stemmer) step1c() {
	if s.ends("y") && s.vowelIn(len(s.b)-1) {
		s.b[len(s.b)-1] = 'i'
	}
}

type rule struct{ from, to string }

// apply runs the first rule whose suffix matches. The rule fires only when
// the stem before the suffix has a measure above min; a matching suffix
// ends the search either way, as in the paper.
func (s *stemmer) apply(rules []rule, min int) {
	for _, r := range rules {
		if s.ends(r.from) {
			if s.measure(len(s.b)-len(r.from)) > min {
				s.swap(r.from, r.to)
			}
			return
		}
	}
}

var step2Rules = []rule{
	{"ational", "ate"}, {"tional", "tion"}, {"enci", "ence"}, {"anci", "ance"},
	{"izer", "ize"}, {"abli", "able"}, {"alli", "al"}, {"entli", "ent"},
	{"eli", "e"}, {"ousli", "ous"}, {"ization", "ize"}, {"ation", "ate"},
	{"ator", "ate"}, {"alism", "al"}, {"iveness", "ive"}, {"fulness", "ful"},
	{"ousness", "ous"}, {"aliti", "al"}, {"iviti", "ive"}, {"biliti", "ble"},
}

var step3Rules = []rule{
	{"icate", "ic"}, {"ative", ""}, {"alize", "al"}, {"iciti", "ic"},
	{"ical", "ic"}, {"ful", ""}, {"ness", ""},
}

var step4Rules = []rule{
	{"al", ""}, {"ance", ""}, {"ence", ""}, {"er", ""}, {"ic", ""},
	{"able", ""}, {"ible", ""}, {"ant", ""}, {"ement", ""}, {"ment", ""},
	{"ent", ""}, {"ion", ""}, {"ou", ""}, {"ism", ""}, {"ate", ""},
	{"iti", ""}, {"ous", ""}, {"ive", ""}, {"ize", ""},
}

func (s *stemmer) step2() { s.apply(step2Rules, 0) }
func (s *stemmer) step3() { s.apply(step3Rules, 0) }

func (s *stemmer) step4() {
	for _, r := range step4Rules {
		if !s.ends(r.from) {
			continue
		}
		stem := len(s.b) - len(r.from)
		if r.from == "ion" && (stem == 0 || (s.b[stem-1] != 's' && s.b[stem-1] != 't')) {
			return
		}
		if s.measure(stem) > 1 {
			s.b = s.b[:stem]
		}
		return
	}
}

func (s *stemmer) step5() {
	if n := len(s.b); s.ends("e") {
		m := s.measure(n - 1)
		if m > 1 || (m == 1 && !s.cvc(n-1)) {
			s.b = s.b[:n-1]
		}
	}
	if n := len(s.b); s.measure(n) > 1 && s.doubleCons(n) && s.b[n-1] == 'l' {
		s.b = s.b[:n-1]
	}
}
