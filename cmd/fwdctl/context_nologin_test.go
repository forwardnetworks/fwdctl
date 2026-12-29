package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwd"
)

// context schema uses a login when there is one and works without: a failed login must reach the skill as no session at all.
func TestContextSchemaWithoutALoginReadsTheBuiltInModel(t *testing.T) {
	needsDataModel(t)
	var out, errb bytes.Buffer
	noLogin := func() (*fwd.Session, error) { return nil, errors.New("FORWARD_URL is required") }
	code := run([]string{"context", "schema", "vrf"}, strings.NewReader(""), &out, &errb, noLogin)
	if code != 0 || !strings.Contains(out.String(), "license tier (no Forward login)") {
		t.Errorf("exit %d\nstdout %.600s\nstderr %.600s", code, out.String(), errb.String())
	}
}

// The commands test the session against nil, so a failed login must give them a nil interface and not a nil *fwd.Session held in one.
func TestAFailedLoginGivesTheCommandsANilInterface(t *testing.T) {
	for name, open := range map[string]func() (*fwd.Session, error){
		"an error":                    func() (*fwd.Session, error) { return nil, errors.New("FORWARD_URL is required") },
		"a nil session with no error": func() (*fwd.Session, error) { return nil, nil },
	} {
		if s, _ := sessions(open)(); s != nil {
			t.Errorf("%s: the commands got a session that is not nil: %#v", name, s)
		}
	}
}
