package session

import (
	"context"
	"testing"
)

// Reads that use POST are not writes; any other request that is not a GET is, unless it is listed.
func TestCanChange(t *testing.T) {
	for _, c := range []struct {
		method, path, op string
		want             bool
	}{
		{"GET", "/api/networks", "", false},
		{"POST", "/api/nqe", "", false},                         // sync NQE run
		{"POST", "/api/networks/n1/nqe-executions", "", false},  // async NQE start (the default mode)
		{"POST", "/api/nqe-diffs/s1/s2", "", false},             // NQE diff
		{"POST", "/api/licenses", "Licensing.Decode", false},    // decode only previews
		{"POST", "/api/licenses", "Licensing.Apply", true},      // the same path applies a key
		{"POST", "/api/nqe/repos/org/commits", "", true},        // a commit is a write
		{"POST", "/api/networks/n1/nqe-executions/x", "", true}, // not the start: unlisted counts as a write
		{"DELETE", "/api/networks/n1", "", true},
		{"PATCH", "/api/networks/n1", "", true},
		{"POST", "/api/something-new", "", true},
		{"DELETE", "/api/nqe-diffs/s1/s2", "", true},
		{"PUT", "/api/networks/n1/nqe-executions", "", true},
		{"POST", "/api/nqe/", "", true},
		{"POST", "/api/nqex", "", true},
		{"POST", "/api/nqe-diffs/s1", "", true},
		{"POST", "/api/nqe-diffs/s1/s2/x", "", true},
	} {
		if got := CanChange(c.method, c.path, c.op); got != c.want {
			t.Errorf("%s %s %q: CanChange = %v, want %v", c.method, c.path, c.op, got, c.want)
		}
	}
}

// A request a guard refused before sending is not an unknown outcome; the same request that was really sent and got no answer is.
func TestGuardRefusalIsNotAnUnknownOutcome(t *testing.T) {
	ctx, run := WithRun(context.Background())
	NoteNotSent(ctx, "DELETE", "/api/networks/n1")
	NoteRequest(ctx, "DELETE", "/api/networks/n1", "", 0)
	if may, _ := run.MayHaveChanged(); may {
		t.Fatalf("a request that was not sent was counted: %v", run.Sent())
	}
	NoteRequest(ctx, "DELETE", "/api/networks/n1", "", 0)
	if may, _ := run.MayHaveChanged(); !may {
		t.Fatalf("a request that was sent and got no answer must count")
	}
}

// A refused read leaves no count behind that could hide a later write on the same method and path.
func TestRefusedReadLeavesNoCount(t *testing.T) {
	ctx, run := WithRun(context.Background())
	NoteNotSent(ctx, "GET", "/api/networks")
	NoteNotSent(ctx, "POST", "/api/nqe")
	NoteRequest(ctx, "POST", "/api/nqe", "", 0)
	NoteRequest(ctx, "GET", "/api/networks", "", 0)
	if len(run.Sent()) != 0 {
		t.Fatalf("reads are never recorded: %v", run.Sent())
	}
	if len(run.refused) != 0 {
		t.Fatalf("a refused read left a count: %v", run.refused)
	}
}
