package skills_test

import (
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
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

// Issue #116: a message that repeats a secret without its keyword, or the error of a failed validate or stage call, must not carry it either.
func TestSecretRepeatedWithoutItsKeywordIsMasked(t *testing.T) {
	in := strings.Replace(dcIn, "ip address 9.9.9.9 255.255.255.255", "username admin password Sup3rS3cret", 1)
	bad := map[string]any{"commandErrors": []any{map[string]any{"lineNumber": 2, "errorType": "INVALID", "errorMsg": "unrecognized input Sup3rS3cret"}}}
	r, _ := mustRun(t, "edit-change-set", dcRoutes(bad), in+`,"apply":true}`)
	if out := jsonOf(r); strings.Contains(out, "Sup3rS3cret") || !strings.Contains(out, "unrecognized input") {
		t.Errorf("parser message: %s", out)
	}
	for _, route := range []string{"POST " + csRoot + "/cs7/devices/r1/commands", "PUT " + csRoot + "/cs7/draft/devices/r1/commands"} {
		routes := dcRoutes(map[string]any{"commandErrors": []any{}})
		routes[route] = fwdtest.Const(400, map[string]any{"message": "bad input near Sup3rS3cret"})
		r, _ := mustRun(t, "edit-change-set", routes, in+`,"apply":true}`)
		if out := jsonOf(r); strings.Contains(out, "Sup3rS3cret") || !strings.Contains(out, "bad input near") {
			t.Errorf("%s: %s", route, out)
		}
	}
}

// Review of #130: a secret twice with one character between, and a secret that starts another, are masked in full.
func TestAdjacentAndPrefixSecretsAreMasked(t *testing.T) {
	in := strings.Replace(dcIn, "ip address 9.9.9.9 255.255.255.255", `username a password Alpha\nusername b password Alpha-Beta99`, 1)
	for _, msg := range []string{"tokens Alpha Alpha rejected", "tokens Alpha,Alpha rejected", "bad input Alpha-Beta99"} {
		bad := map[string]any{"commandErrors": []any{map[string]any{"lineNumber": 2, "errorType": "INVALID", "errorMsg": msg}}}
		r, _ := mustRun(t, "edit-change-set", dcRoutes(bad), in+`,"apply":true}`)
		if out := jsonOf(r); strings.Contains(out, "Alpha") || strings.Contains(out, "Beta99") {
			t.Errorf("%q: %s", msg, out)
		}
	}
}
