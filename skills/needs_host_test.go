package skills_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwd"
	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/session"
	"github.com/forwardnetworks/fwdctl/skills"
)

// nilHost breaks the port's contract: its Host() returns nil.
type nilHost struct{ *fwd.Session }

func (nilHost) Host() session.Host { return nil }

// A skill that reads the environment on an input that names no file must treat a nil host as no host, not call through it.
func TestANilHostReadsTheEnvironmentAsUnset(t *testing.T) {
	s, _ := fwdtest.New(t, map[string]fwdtest.Handler{
		"GET /api/users/current/tokens": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"tokens": []map[string]any{{"name": "ci", "accessKey": "ak1"}}}
		},
	})
	// The variable names the token, so only the host decides whether the skill sees it.
	t.Setenv("FORWARD_USERNAME", "ak1")
	const mine = "THIS session signs in with this token"
	limits := func(sess session.Session) string {
		r, err := skills.Run(context.Background(), "edit-platform", sess, json.RawMessage(`{"area":"api_tokens","action":"delete","name":"ci"}`))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(r.Limits, "\n")
	}
	if got := limits(s); !strings.Contains(got, mine) {
		t.Fatalf("control: with the operating system's host the limit should be there, got %q", got)
	}
	if got := limits(nilHost{s}); strings.Contains(got, mine) {
		t.Fatalf("a nil host read the environment: %q", got)
	}
}
