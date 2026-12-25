package gate

import (
	"testing"

	"github.com/Conuco-Tech/conucos-coa/record"
)

func TestGate(t *testing.T) {
	classes := []record.SourceClass{record.Open, record.Internal, record.Unknown, "", "junk"}
	for _, c := range classes {
		if Allowed(c, Public) && c != record.Open {
			t.Fatalf("class %q reached public", c)
		}
		if Allowed(c, Public) && !Allowed(c, Partner) || Allowed(c, Partner) && !Allowed(c, Internal) {
			t.Fatalf("class %q: widening the audience removed access", c)
		}
		if Allowed(c, "everyone") || Allowed(c, "") {
			t.Fatalf("class %q allowed for an unknown audience", c)
		}
	}
	if Allowed("junk", Internal) || Allowed("", Partner) {
		t.Fatal("unlisted class allowed")
	}
}

func TestWithin(t *testing.T) {
	all := []Audience{Public, Partner, Internal}
	for i, a := range all {
		for j, c := range all {
			if Within(a, c) != (i <= j) {
				t.Errorf("Within(%s,%s) wrong", a, c)
			}
			// Anything allowed to a narrower audience is allowed to a wider one.
			if i <= j {
				for _, cl := range []record.SourceClass{record.Open, record.Internal, record.Unknown} {
					if Allowed(cl, a) && !Allowed(cl, c) {
						t.Errorf("class %s: %s sees more than %s", cl, a, c)
					}
				}
			}
		}
		if Within(a, "root") || Within("root", a) || Within("", a) {
			t.Errorf("unknown audience accepted beside %s", a)
		}
	}
}
