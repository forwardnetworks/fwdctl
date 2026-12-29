package skills_test

import (
	"context"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwd"
	"github.com/forwardnetworks/fwdctl/skills"
)

// A host that keeps its session in a *fwd.Session variable and has no login passes a nil pointer. Through the port that is not a nil interface,
// and it must answer exactly as no session at all does: the same built-in model and the same note.
func TestContextSchemaWithANilSessionPointerAnswersAsWithNoSession(t *testing.T) {
	needsDataModel(t)
	source := func(out map[string]any, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		s, _ := out["source"].(string)
		return s
	}
	var none *fwd.Session
	got := source(skills.Context(context.Background(), "schema", "vrf", 2, none))
	want := source(skills.Context(context.Background(), "schema", "vrf", 2, nil))
	if got != want || !strings.HasSuffix(want, "license tier (no Forward login)") {
		t.Errorf("nil pointer: %q\nno session:  %q", got, want)
	}
}
