package gitread

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestEachRecord checks the listing reader on a plain program's output:
// records in order, an overlong one passed over, a last one without its
// end refused, and a failing program reported.
func TestEachRecord(t *testing.T) {
	long := strings.Repeat("x", maxTreeRecord*2+7)
	var got []string
	longs := 0
	err := eachRecord(exec.Command("printf", `a\0\0bb\0`+long+`\0ccc\0`), func(rec []byte, l bool) error {
		if l {
			longs++
			if rec != nil {
				t.Fatalf("overlong record carried %d bytes", len(rec))
			}
			return nil
		}
		got = append(got, string(rec))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "a,bb,ccc" || longs != 1 {
		t.Fatalf("got %q, %d overlong", got, longs)
	}
	// A record of exactly the buffer size less the end mark is not overlong.
	fits := strings.Repeat("y", maxTreeRecord-1)
	n := 0
	if err := eachRecord(exec.Command("printf", fits+`\0`), func(rec []byte, l bool) error {
		if l || string(rec) != fits {
			t.Fatalf("long=%v len=%d", l, len(rec))
		}
		n++
		return nil
	}); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	// Output that stops inside an entry is refused, short or overlong.
	for _, cut := range []string{`a\0bb`, `a\0` + long} {
		if err := eachRecord(exec.Command("printf", cut), func([]byte, bool) error { return nil }); err == nil {
			t.Fatalf("a listing cut short was accepted (%d bytes)", len(cut))
		}
	}
	if err := eachRecord(exec.Command("false"), func([]byte, bool) error { return nil }); err == nil {
		t.Fatal("a failing program was accepted")
	}
}

// TestEachRecordStopsTheProgram checks that an error from the caller
// ends a program that would otherwise write forever.
func TestEachRecordStopsTheProgram(t *testing.T) {
	stop := errors.New("enough")
	n := 0
	err := eachRecord(exec.Command("sh", "-c", `while :; do printf 'a\0'; done`), func([]byte, bool) error {
		if n++; n == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || n != 3 {
		t.Fatalf("err=%v after %d records", err, n)
	}
}

// TestEachRecordDoesNotWaitForAChild checks the wait limit: the program
// ends at once and leaves a child holding its output open for a minute.
// The read must end with an error soon after the limit, not when the
// child ends.
func TestEachRecordDoesNotWaitForAChild(t *testing.T) {
	old := treeWaitDelay
	treeWaitDelay = 300 * time.Millisecond
	defer func() { treeWaitDelay = old }()
	begin := time.Now()
	err := eachRecord(exec.Command("sh", "-c", `printf 'a\0'; sleep 60 &`), func([]byte, bool) error { return nil })
	if err == nil {
		t.Fatal("output left open by a child was accepted")
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("want the wait limit's error, got %v", err)
	}
	if d := time.Since(begin); d > 10*time.Second {
		t.Fatalf("waited %s for the child", d)
	}
}
