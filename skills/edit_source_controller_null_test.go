package skills_test

import (
	"strings"
	"testing"
)

// A null in a controller member change is refused, in the dry run and with apply, and nothing is written.
func TestAControllerMemberChangeRefusesANull(t *testing.T) {
	for _, c := range []struct {
		definition string
		named      []string
	}{
		{`{"controller":"ctl","set":{"port":null}}`, []string{"port"}},
		{`{"managed_device":"edge1","set":{"host":"10.0.0.9","note":null,"port":null}}`, []string{"note", "port"}},
		{`{"controller":"ctl","Set":{"port":null}}`, []string{"port"}}, // the decoder ignores case, so the check must too
	} {
		for _, apply := range []string{"false", "true"} {
			w := newCtlAddWorld()
			in := `{"object":"controller_setup","action":"update","network_id":"n1","name":"sdwan","apply":` + apply + `,"definition":` + c.definition + `}`
			_, _, err := runSkill(t, "edit-source", w.routes(), in)
			if err == nil {
				t.Errorf("apply=%s %s: not refused", apply, c.definition)
				continue
			}
			for _, want := range append(c.named, "null", "controllers or managedDevices") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("apply=%s %s: %q does not mention %q", apply, c.definition, err, want)
				}
			}
			if w.patched != nil || len(w.deleted) != 0 {
				t.Errorf("apply=%s %s: something was written", apply, c.definition)
			}
		}
	}
}
