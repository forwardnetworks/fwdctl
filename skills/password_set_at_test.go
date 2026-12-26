package skills_test

import (
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/result"
)

// fwd.app sends passwordSetAt in GET /api/users/current as an epoch number, not a string. Every skill that reads the login must still
// decode it: inspect-access view me (which failed in the field with "cannot unmarshal number into ... passwordSetAt of type string")
// and inspect-networks view mine.
func numericPasswordSetAtSession() map[string]any {
	return map[string]any{"user": map[string]any{"id": "u-me", "username": "me@example.test", "email": "me@example.test", "enabled": true, "authSource": "LOCAL"},
		"roles": map[string]any{"org": []string{}, "network": map[string]any{}}, "passwordSetAt": 1765584000123}
}

func TestAccessMeDecodesANumericPasswordSetAt(t *testing.T) {
	r, _, err := runSkill(t, "inspect-access", accessRoutes(numericPasswordSetAtSession(), map[string]string{}), `{"view":"me"}`)
	if err != nil || r.Status != result.OK || !strings.Contains(jsonOf(r), "me@example.test") {
		t.Fatalf("a numeric passwordSetAt: %v %s %s", err, r.Status, r.Finding)
	}
}

func TestNetworksMineDecodesANumericPasswordSetAt(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/users/current": fwdtest.Const(200, numericPasswordSetAtSession()),
		"GET /api/networks":      fwdtest.Const(200, []any{map[string]any{"id": "1", "name": "mine", "orgId": "1", "creator": "me@example.test"}}),
	}
	r, _, err := runSkill(t, "inspect-networks", routes, `{"view":"mine"}`)
	if err != nil || r.Status != result.OK || !strings.Contains(jsonOf(r), `"mine"`) {
		t.Fatalf("a numeric passwordSetAt: %v %s %s", err, r.Status, r.Finding)
	}
}
