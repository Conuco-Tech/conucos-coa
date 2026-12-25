//go:build unix

package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Conuco-Tech/conucos-coa/tuned"
)

// With the variable set the test binary is the program itself, so its
// real flags are what the test below sees.
func TestMain(m *testing.M) {
	if os.Getenv("COA_TEST_RUN_MAIN") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// start runs the program with args it must refuse, and returns its log.
func start(t *testing.T, args ...string) string {
	t.Helper()
	c := exec.Command(os.Args[0], args...)
	c.Env = append(os.Environ(), "COA_TEST_RUN_MAIN=1")
	out, err := c.CombinedOutput()
	if err == nil {
		t.Fatalf("%v: the program did not stop: %s", args, out)
	}
	if !strings.Contains(string(out), "give exactly one of") {
		t.Fatalf("%v: stopped for another reason: %s", args, out)
	}
	return string(out)
}

// Every setting of the set is a flag of this program and takes its value.
func TestTunedSetFitsThisProgram(t *testing.T) {
	set := tuned.Service()
	if out := start(t, "-tuned"); !strings.Contains(out, "-tuned sets "+tuned.List(set)+"; named on the command line: none") {
		t.Fatal(out)
	}
	if out := start(t, "-tuned", "-keyword-share=0.5"); !strings.Contains(out, "-tuned sets "+tuned.List(set[1:])+"; named on the command line: -keyword-share=0.5") {
		t.Fatal(out)
	}
	if out := start(t); strings.Contains(out, "tuned") {
		t.Fatalf("without the flag: %s", out)
	}
}
