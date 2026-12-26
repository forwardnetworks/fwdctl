package skills_test

import (
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/result"
)

// Issue #102.

func unsupported(extra ...any) map[string]any {
	line := map[string]any{"lineNumber": 2, "errorType": "UNSUPPORTED", "errorMsg": "Unsupported command.", "applied": false}
	return map[string]any{"commandErrors": append([]any{line}, extra...)}
}

func TestUnsupportedLineKeepsTheChangeSetAndIsUnknown(t *testing.T) {
	r, srv := mustRun(t, "edit-change-set", dcRoutes(unsupported()), dcIn+`,"apply":true}`)
	if r.Status != result.Unknown || r.Mode != result.ModeApplied {
		t.Fatalf("%s %s %s", r.Status, r.Mode, r.Finding)
	}
	if len(calls(srv, "PUT")) != 1 || len(calls(srv, "DELETE")) != 0 {
		t.Fatalf("staged and kept: %+v", srv.Calls())
	}
	all := r.Finding + "|" + strings.Join(r.Limits, "|")
	for _, want := range []string{"ip address 9.9.9.9", "Unsupported command.", "applied=false", "predicted configuration"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q: %s", want, all)
		}
	}
	if strings.Contains(r.Finding, "commands validated") {
		t.Errorf("a kept unsupported line is not validated: %s", r.Finding)
	}
}

func TestUnsupportedDoesNotExcuseAnotherError(t *testing.T) {
	for _, kind := range []string{"INVALID", "INCOMPLETE", ""} {
		bad := unsupported(map[string]any{"lineNumber": 1, "errorType": kind, "errorMsg": "bad"})
		r, srv := mustRun(t, "edit-change-set", dcRoutes(bad), dcIn+`,"apply":true}`)
		if r.Status != result.Failed || len(calls(srv, "DELETE")) != 1 || len(calls(srv, "PUT")) != 0 {
			t.Errorf("%q: %s %+v", kind, r.Status, srv.Calls())
		}
	}
}
