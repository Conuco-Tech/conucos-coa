package tuned

import (
	"flag"
	"io"
	"reflect"
	"testing"
)

func flags(args ...string) (*flag.FlagSet, *float64, *int, *bool) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	share := fs.Float64("keyword-share", 0.3, "")
	lead := fs.Int("walk-lead", 0, "")
	in := fs.Bool("walk-inbound", false, "")
	if err := fs.Parse(args); err != nil {
		panic(err)
	}
	return fs, share, lead, in
}

var set = []Setting{{"keyword-share", "0.1"}, {"walk-lead", "2"}, {"walk-inbound", "true"}}

func TestApplySetsWhatWasNotNamed(t *testing.T) {
	fs, share, lead, in := flags()
	applied, kept, err := Apply(fs, set)
	if err != nil || *share != 0.1 || *lead != 2 || !*in {
		t.Fatalf("%v %v %v %v", err, *share, *lead, *in)
	}
	if !reflect.DeepEqual(applied, set) || kept != nil {
		t.Fatalf("applied %v kept %v", applied, kept)
	}
}

// A setting named on the command line wins, also when it was named with
// the value it has by default.
func TestApplyKeepsWhatWasNamed(t *testing.T) {
	fs, share, lead, in := flags("-keyword-share", "0.3", "-walk-inbound=false")
	applied, kept, err := Apply(fs, set)
	if err != nil || *share != 0.3 || *lead != 2 || *in {
		t.Fatalf("%v %v %v %v", err, *share, *lead, *in)
	}
	if want := []Setting{{"walk-lead", "2"}}; !reflect.DeepEqual(applied, want) {
		t.Fatalf("applied %v", applied)
	}
	if want := []Setting{{"keyword-share", "0.3"}, {"walk-inbound", "false"}}; !reflect.DeepEqual(kept, want) {
		t.Fatalf("kept %v", kept)
	}
}

func TestApplyUnknownSettingChangesNothing(t *testing.T) {
	fs, share, lead, _ := flags()
	if _, _, err := Apply(fs, []Setting{{"keyword-share", "0.1"}, {"no-such", "1"}}); err == nil {
		t.Fatal("no error")
	}
	if *share != 0.3 || *lead != 0 {
		t.Fatalf("changed: %v %v", *share, *lead)
	}
}

func TestApplyBadValue(t *testing.T) {
	fs, _, _, _ := flags()
	if _, _, err := Apply(fs, []Setting{{"walk-lead", "two"}}); err == nil {
		t.Fatal("no error")
	}
}

func TestList(t *testing.T) {
	if got := List(set[:2]); got != "-keyword-share=0.1 -walk-lead=2" {
		t.Fatal(got)
	}
	if List(nil) != "none" {
		t.Fatal(List(nil))
	}
}
