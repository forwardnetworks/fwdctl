package skills_test

import (
	"strings"
	"testing"
)

// A null in a classic device update is refused, for one device and for many, in the dry run and with apply, and nothing is written.
func TestAClassicDeviceUpdateRefusesANull(t *testing.T) {
	for _, c := range []struct {
		body  string
		named []string
	}{
		{`"name":"d000","definition":{"port":null}`, []string{"port"}},
		{`"name":"d000","definition":{"host":"10.0.0.9","note":null,"collectorId":null}`, []string{"collectorId", "note"}},
		{`"definition":{"devices":[{"name":"d000","collectorId":"C1"},{"name":"d001","port":null}]}`, []string{"d001", "port"}},
	} {
		for _, apply := range []string{"false", "true"} {
			w, routes := newBulkWorld(2)
			in := `{"object":"classic_device","action":"update","network_id":"n1","apply":` + apply + `,` + c.body + `}`
			_, srv, err := runSkill(t, "edit-source", routes, in)
			if err == nil {
				t.Errorf("apply=%s %s: not refused", apply, c.body)
				continue
			}
			for _, want := range append(c.named, "null", "clear") {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("apply=%s %s: %q does not mention %q", apply, c.body, err, want)
				}
			}
			if writes(srv) != 0 || len(w.batches) != 0 {
				t.Errorf("apply=%s %s: something was written", apply, c.body)
			}
		}
	}
}
