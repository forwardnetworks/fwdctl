package skills_test

import (
	"strings"
	"testing"
)

// Issue #114: a command line or parser message repeated in a result must not carry the password or key in it.
func TestEchoedCommandLinesAreRedacted(t *testing.T) {
	in := strings.Replace(dcIn, "ip address 9.9.9.9 255.255.255.255", "username admin password Sup3rS3cret", 1)
	if in == dcIn {
		t.Fatal("fixture changed")
	}
	for _, kind := range []string{"INVALID", "UNSUPPORTED"} {
		bad := map[string]any{"commandErrors": []any{map[string]any{"lineNumber": 2, "errorType": kind, "errorMsg": "cannot take password Sup3rS3cret"}}}
		r, _ := mustRun(t, "edit-change-set", dcRoutes(bad), in+`,"apply":true}`)
		if out := jsonOf(r); strings.Contains(out, "Sup3rS3cret") || !strings.Contains(out, "u003credacted") {
			t.Errorf("%s: %s", kind, out)
		}
	}
}
