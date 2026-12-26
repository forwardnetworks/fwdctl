package skills_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/result"
)

// tagRoutes is a network with tag "edge" on r1 and tag "lab" on nobody; a POST changes membership the way Forward does.
func tagRoutes(held bool) (map[string]fwdtest.Handler, *map[string][]string) {
	state := map[string][]string{"edge": {"r1"}, "lab": {}}
	list := func(*http.Request, []byte) (int, any) {
		out := []any{}
		for _, n := range []string{"edge", "lab"} {
			ds := []any{}
			for _, d := range state[n] {
				ds = append(ds, d)
			}
			out = append(out, map[string]any{"name": n, "devices": ds})
		}
		return 200, out
	}
	return map[string]fwdtest.Handler{
		snapsPath:                          fwdtest.Snapshots(), // no processed snapshot: the staging instant
		"GET /api/networks/n1/device-tags": list,
		"POST /api/networks/n1/device-tags": func(r *http.Request, body []byte) (int, any) {
			if !held {
				return 204, nil
			}
			var in struct{ Devices, Tags []string }
			_ = jsonUnmarshal(body, &in)
			for _, t := range in.Tags {
				for _, d := range in.Devices {
					cur := state[t]
					has := false
					for _, x := range cur {
						has = has || x == d
					}
					switch r.URL.Query().Get("action") {
					case "addBatchTo":
						if !has {
							state[t] = append(cur, d)
						}
					case "removeBatchFrom":
						var keep []string
						for _, x := range cur {
							if x != d {
								keep = append(keep, x)
							}
						}
						state[t] = keep
					}
				}
			}
			return 204, nil
		},
	}, &state
}

func TestEditDeviceTagsChangesOnlyThePairsThatDifferAndUndoesExactly(t *testing.T) {
	routes, _ := tagRoutes(true)
	r, srv := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r1","r2"],"tags":["edge"]}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || len(r.Changes) != 1 || !strings.Contains(r.Changes[0].Target, "r2") || strings.Contains(r.Changes[0].Target, "r1") || writes(srv) != 0 {
		t.Fatalf("dry run must list only r2 and write nothing: %s %+v", r.Status, r.Changes)
	}
	if !strings.Contains(r.Changes[0].Undo, `"remove"`) || !strings.Contains(r.Changes[0].Undo, `"r2"`) {
		t.Errorf("undo: %s", r.Changes[0].Undo)
	}
	r, srv = mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r1","r2"],"tags":["edge"],"apply":true}`)
	if r.Status != result.OK || !r.Changes[0].Applied || writes(srv) != 1 {
		t.Fatalf("%s %+v writes=%d", r.Status, r.Changes, writes(srv))
	}
	// already in the requested state: nothing to do
	r, srv = mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r1"],"tags":["edge"],"apply":true}`)
	if len(r.Changes) != 0 || writes(srv) != 0 {
		t.Fatalf("%+v", r.Changes)
	}
}

func TestEditDeviceTagsRefusesAMissingTagAndFailsWhenForwardDoesNotKeepIt(t *testing.T) {
	routes, _ := tagRoutes(true)
	r, srv := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r1"],"tags":["nope"],"apply":true}`)
	if r.Status != result.Failed || writes(srv) != 0 || !strings.Contains(r.Finding, "never creates") {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	routes, _ = tagRoutes(false)
	r, _ = mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"remove","devices":["r1"],"tags":["edge"],"apply":true}`)
	if r.Status != result.Failed {
		t.Fatalf("a removal Forward did not keep must be failed: %s %s", r.Status, r.Finding)
	}
	if _, _, err := runSkill(t, "edit-device-tags", routes, `{"network_id":"n1","action":"toggle","devices":["r1"],"tags":["edge"]}`); err == nil {
		t.Error("an unknown action must be refused")
	}
}

func overrideRoutes(held bool) map[string]fwdtest.Handler {
	present := []any{map[string]any{"port1": "r1:Gi0/1", "port2": "sw1:Gi0/24"}}
	sn := fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")
	return map[string]fwdtest.Handler{
		snapsPath: fwdtest.Snapshots(sn),
		"GET /api/snapshots/s1/topology/overrides": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"present": present, "absent": []any{}}
		},
		"POST /api/snapshots/s1/topology/overrides": func(_ *http.Request, body []byte) (int, any) {
			if held && strings.Contains(string(body), `"presentAdditions"`) {
				present = append(present, map[string]any{"port1": "r2:Gi0/1", "port2": "sw1:Gi0/23"})
			}
			return 204, nil
		},
	}
}

func TestEditLinkOverridesSendsOnlyRealChangesAndGivesTheInverse(t *testing.T) {
	in := `{"network_id":"n1","snapshot_id":"s1","add_present":[{"port1":"sw1:Gi0/24","port2":"r1:Gi0/1"},{"port1":"r2:Gi0/1","port2":"sw1:Gi0/23"}]}`
	r, srv := mustRun(t, "edit-link-overrides", overrideRoutes(true), in)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || len(r.Changes) != 1 || r.Changes[0].After != "1 link edit(s)" || writes(srv) != 0 {
		t.Fatalf("a link already present (in either order) must not count: %s %+v", r.Status, r.Changes)
	}
	if !strings.Contains(r.Changes[0].Undo, "presentRemovals") || !strings.Contains(r.Changes[0].Undo, "r2:Gi0/1") {
		t.Errorf("undo: %s", r.Changes[0].Undo)
	}
	r, srv = mustRun(t, "edit-link-overrides", overrideRoutes(true), strings.TrimSuffix(in, "}")+`,"apply":true}`)
	if r.Status != result.OK || !r.Changes[0].Applied || writes(srv) != 1 {
		t.Fatalf("%s %+v writes=%d", r.Status, r.Changes, writes(srv))
	}
	r, _ = mustRun(t, "edit-link-overrides", overrideRoutes(false), strings.TrimSuffix(in, "}")+`,"apply":true}`)
	if r.Status != result.Failed {
		t.Fatalf("overrides Forward did not keep must be failed: %s", r.Status)
	}
	r, srv = mustRun(t, "edit-link-overrides", overrideRoutes(true), `{"network_id":"n1","snapshot_id":"nope","add_absent":[{"port1":"a","port2":"b"}],"apply":true}`)
	if r.Status != result.Unknown || writes(srv) != 0 {
		t.Fatalf("%s", r.Status)
	}
	if _, _, err := runSkill(t, "edit-link-overrides", overrideRoutes(true), `{"network_id":"n1","snapshot_id":"s1","add_absent":[{"port1":"a","port2":"a"}]}`); err == nil {
		t.Error("a link to itself must be refused")
	}
}

// Results point at the owning playbook when they are not a plain success, and a dry run points at the write protocol.
func TestResultsNamePlaybooksAndTheWriteProtocol(t *testing.T) {
	routes, _ := tagRoutes(true)
	r, _ := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r2"],"tags":["edge"]}`)
	if !slicesContains(r.NextActions, "plan-safe-write") {
		t.Errorf("a dry run must point at plan-safe-write: %v", r.NextActions)
	}
	r, _ = mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r2"],"tags":["nope"]}`)
	if r.Status != result.Failed || !slicesContains(r.NextActions, "plan-device-audit") {
		t.Errorf("a failed result must point at its playbook: %s %v", r.Status, r.NextActions)
	}
}

func slicesContains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// A synthetic node driven by an NQE query: the dry run previews with Forward's compute and writes nothing; a query Forward cannot use is refused; apply
// attaches it and reads the node back; the undo names the previous query.
func syntheticRoutes(computeErr string, keep bool) map[string]fwdtest.Handler {
	queryID := "Q_old"
	return map[string]fwdtest.Handler{
		"GET /api/networks/n1/l3-vpns/dir": func(*http.Request, []byte) (int, any) {
			return 200, map[string]any{"name": "dir", "connections": []any{}, "queryId": queryID}
		},
		"POST /api/networks/n1/l3-vpns": func(r *http.Request, _ []byte) (int, any) {
			if computeErr != "" {
				return 200, map[string]any{"error": map[string]any{"errorMsg": "wrong row type", "status": computeErr}}
			}
			return 200, map[string]any{"connections": []any{map[string]any{"uplinkPort": map[string]any{"device": "r1", "port": "e1"}}}}
		},
		"PATCH /api/networks/n1/l3-vpns/dir": func(_ *http.Request, body []byte) (int, any) {
			if keep {
				if strings.Contains(string(body), "null") {
					queryID = ""
				} else {
					queryID = "Q_new"
				}
			}
			return 200, map[string]any{"name": "dir", "connections": []any{}, "queryId": queryID}
		},
		"GET /api/synthetic-device-queries": fwdtest.Const(200, map[string]any{"queries": []any{map[string]any{"queryId": "Q_new", "path": "/Team/WAN connections"}}}),
	}
}

func TestEditSyntheticQueryPreviewsRefusesAWrongQueryAndVerifiesTheWrite(t *testing.T) {
	in := `{"network_id":"n1","kind":"l3vpn","name":"dir","query_id":"Q_new"`
	r, srv := mustRun(t, "edit-synthetic-query", syntheticRoutes("", true), in+`}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || len(r.Changes) != 1 || r.Changes[0].Before != "Q_old" || !strings.Contains(r.Finding, "1 connection") || writes(srv) != 1 {
		// the compute is a POST by wire but a preview by meaning: it is the only "write" call in a dry run
		t.Fatalf("%s %s %+v writes=%d", r.Status, r.Finding, r.Changes, writes(srv))
	}
	for _, c := range srv.Calls() {
		if c.Method == "PATCH" {
			t.Fatalf("a dry run must not PATCH: %+v", srv.Calls())
		}
	}
	if !strings.Contains(r.Changes[0].Undo, `"Q_old"`) {
		t.Errorf("undo: %s", r.Changes[0].Undo)
	}
	r, srv = mustRun(t, "edit-synthetic-query", syntheticRoutes("COLUMN_DATATYPE_MISMATCH", true), in+`,"apply":true}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "COLUMN_DATATYPE_MISMATCH") {
		t.Fatalf("a query Forward cannot use must be refused: %s %s", r.Status, r.Finding)
	}
	for _, c := range srv.Calls() {
		if c.Method == "PATCH" {
			t.Fatalf("a refused query must not be attached")
		}
	}
	r, _ = mustRun(t, "edit-synthetic-query", syntheticRoutes("", true), in+`,"apply":true}`)
	if r.Status != result.OK || !r.Changes[0].Applied {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	r, _ = mustRun(t, "edit-synthetic-query", syntheticRoutes("", false), in+`,"apply":true}`)
	if r.Status != result.Failed {
		t.Fatalf("a node that does not hold the new query is failed: %s", r.Status)
	}
	// detach, and the listing mode
	r, _ = mustRun(t, "edit-synthetic-query", syntheticRoutes("", true), `{"network_id":"n1","kind":"l3vpn","name":"dir","detach":true,"apply":true}`)
	if r.Status != result.OK || r.Changes[0].Action != "detach_query" {
		t.Fatalf("detach: %s %+v", r.Status, r.Changes)
	}
	r, srv = mustRun(t, "edit-synthetic-query", syntheticRoutes("", true), `{"network_id":"n1","kind":"l3vpn","name":"dir"}`)
	if r.Status != result.OK || !strings.Contains(r.Finding, "1 saved query") || writes(srv) != 0 {
		t.Fatalf("listing: %s %s", r.Status, r.Finding)
	}
	if _, _, err := runSkill(t, "edit-synthetic-query", syntheticRoutes("", true), `{"network_id":"n1","kind":"l3vpn","name":"dir","query_id":"not-an-id"}`); err == nil {
		t.Error("a query id that is not Q_ or FQ_ must be refused")
	}
}

// WAN circuits: exactly two connections, read before and after, undo is the prior circuit; the optional backdate lists what it would invalidate
// and is only sent on apply, after the circuit change.
func wanRoutes(held bool) map[string]fwdtest.Handler {
	circuit := map[string]any{"name": "wan-01", "connection1": map[string]any{"device": "r1", "port": "Gi0/1", "vlan": 100}, "connection2": map[string]any{"device": "r2", "port": "Gi0/1", "vlan": 200}}
	snap := func(id, at string) map[string]any {
		x := fwdtest.Snap(id, "PROCESSED", "COLLECTION", at)
		return x
	}
	return map[string]fwdtest.Handler{
		snapsPath: fwdtest.Snapshots(snap("s1", "2026-09-01T00:00:00.000Z"), snap("s2", "2026-09-02T00:00:00.000Z"), snap("s3", "2026-09-03T00:00:00.000Z")),
		"GET /api/networks/n1/wan-circuits/wan-01": func(*http.Request, []byte) (int, any) {
			if circuit == nil {
				return 404, map[string]any{}
			}
			return 200, circuit
		},
		"PUT /api/networks/n1/wan-circuits/wan-01": func(_ *http.Request, body []byte) (int, any) {
			if held {
				var c map[string]any
				_ = jsonUnmarshal2(body, &c)
				circuit = c
			}
			return 204, nil
		},
		"DELETE /api/networks/n1/wan-circuits/wan-01": func(*http.Request, []byte) (int, any) {
			if held {
				circuit = nil
			}
			return 204, nil
		},
		"POST /api/networks/n1/wan-circuits": fwdtest.Const(204, nil),
	}
}

func TestEditWanCircuitReadsBeforeWritesVerifiesAndBackdatesOnlyWhenAsked(t *testing.T) {
	in := `{"network_id":"n1","name":"wan-01","connection1":{"device":"r1","port":"Gi0/1","vlan":150},"connection2":{"device":"r2","port":"Gi0/1","vlan":200}`
	r, srv := mustRun(t, "edit-wan-circuit", wanRoutes(true), in+`}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || len(r.Changes) != 1 || !strings.Contains(fmt.Sprint(r.Changes[0].Before), `"vlan":100`) || !strings.Contains(fmt.Sprint(r.Changes[0].After), `"vlan":150`) || writes(srv) != 0 {
		t.Fatalf("%s %s %+v writes=%d", r.Status, r.Finding, r.Changes, writes(srv))
	}
	r, srv = mustRun(t, "edit-wan-circuit", wanRoutes(true), in+`,"apply":true}`)
	if r.Status != result.OK || !r.Changes[0].Applied || writes(srv) != 1 {
		t.Fatalf("a plain apply writes the circuit once and never backdates: %s %s writes=%d", r.Status, r.Finding, writes(srv))
	}
	// backdate: the dry run names the snapshots from s2 onward and sends nothing; apply sends the circuit change then the backdate
	r, srv = mustRun(t, "edit-wan-circuit", wanRoutes(true), in+`,"backdate_snapshot_id":"s2"}`)
	if r.Status != result.OK || !strings.Contains(r.Finding, "invalidating 2 snapshot") || writes(srv) != 0 {
		t.Fatalf("dry run with backdate: %s %s", r.Status, r.Finding)
	}
	r, srv = mustRun(t, "edit-wan-circuit", wanRoutes(true), in+`,"backdate_snapshot_id":"s2","apply":true}`)
	if r.Status != result.OK || !strings.Contains(r.Finding, "backdated to snapshot s2") || writes(srv) != 2 {
		t.Fatalf("apply with backdate: %s %s writes=%d", r.Status, r.Finding, writes(srv))
	}
	if r, _ := mustRun(t, "edit-wan-circuit", wanRoutes(true), in+`,"backdate_snapshot_id":"nope"}`); r.Status != result.Unknown {
		t.Fatalf("an unknown snapshot to backdate to is unknown: %s", r.Status)
	}
	if r, _ := mustRun(t, "edit-wan-circuit", wanRoutes(false), in+`,"apply":true}`); r.Status != result.Failed {
		t.Fatalf("a circuit Forward did not keep is failed: %s", r.Status)
	}
	r, _ = mustRun(t, "edit-wan-circuit", wanRoutes(true), `{"network_id":"n1","name":"wan-01","delete":true,"apply":true}`)
	if r.Status != result.OK || r.Changes[0].Action != "delete_wan_circuit" {
		t.Fatalf("delete: %s %+v", r.Status, r.Changes)
	}
	for _, bad := range []string{`{"network_id":"n1","name":"w","connection1":{"device":"r1","port":"p"}}`, `{"network_id":"n1","name":"w","delete":true,"connection1":{"device":"r1","port":"p"}}`, `{"network_id":"n1","name":"w","connection1":{"device":"r1","port":"p","vlan":0},"connection2":{"device":"r2","port":"p"}}`} {
		if _, _, err := runSkill(t, "edit-wan-circuit", wanRoutes(true), bad); err == nil {
			t.Errorf("must refuse: %s", bad)
		}
	}
}

func jsonUnmarshal2(b []byte, v any) error { return json.Unmarshal(b, v) }

// A node driven by a long query: the summary says what it is made of, and one node can be read in full and paged in a stable order.
func TestExternalNodeViewSummarisesAndPagesTheQueryConnections(t *testing.T) {
	conns := []any{}
	for i := 0; i < 60; i++ {
		vrf := []string{"BLUE", "ASU", "HHSC"}[i%3]
		dev := []string{"NXWAN-01", "NXWAN-02"}[i%2]
		conns = append(conns, map[string]any{"uplinkPort": map[string]any{"device": dev, "port": "po1000"}, "gatewayPort": map[string]any{"device": dev, "port": "po1000." + fmt.Sprint(700+i)}, "vlan": 700 + i, "vrf": vrf, "subnetAutoDiscovery": "BGP_ROUTES", "source": "NQE"})
	}
	routes := map[string]fwdtest.Handler{
		snapsPath:                                 fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")),
		"GET /api/networks/n1/l3-vpns/dir":        fwdtest.Const(200, map[string]any{"name": "dir", "connections": []any{}, "queryId": "Q_gone", "queryResult": map[string]any{"connections": conns}}),
		"GET /api/nqe/repos/org/commits/head":     fwdtest.Const(200, "c1"),
		"GET /api/nqe/queries/Q_gone/source-code": fwdtest.Const(404, map[string]any{}),
	}
	r, _ := mustRun(t, "inspect-topology", routes, `{"network_id":"n1","kind":"external","device":"dir","limit":10,"offset":20}`)
	if r.Status != result.OK {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	b, _ := json.Marshal(r.Evidence)
	text := string(b)
	for _, want := range []string{`"connection_count":60`, `"distinct_uplinks":2`, `"distinct_vrfs":3`, `"returned":10`, `"offset":20`, `"gateway"`, `"subnet_discovery":"BGP_ROUTES"`, `"in_library":false`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in %s", want, text[:min(len(text), 600)])
		}
	}
	limitText := strings.Join(r.Limits, " ")
	if !strings.Contains(limitText, "NOT in the organization's committed library") {
		t.Errorf("must say the query is not in the library: %s", limitText)
	}
	if r, _ := mustRun(t, "inspect-topology", routes, `{"network_id":"n1","kind":"external","device":"nope"}`); r.Status != result.Unknown {
		t.Errorf("an unknown node is unknown: %s", r.Status)
	}
}

// Forward answers {} when it has no internet-connection suggestions; that is "none", not an error, and the edge reader must still work.
func TestExternalReaderTreatsAnEmptySuggestionsAnswerAsNone(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		snapsPath:                            fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")),
		"GET /api/networks/n1/internet-node": fwdtest.Const(200, map[string]any{"name": "internet", "connections": []any{}}),
		"GET /api/networks/n1/internet-node/connection-suggestions": fwdtest.Const(200, map[string]any{}),
	}
	r, _ := mustRun(t, "inspect-topology", routes, `{"network_id":"n1","kind":"external"}`)
	for _, l := range r.Limits {
		if strings.Contains(l, "suggested internet connections could not be read") {
			t.Fatalf("an empty {} must not be reported as unreadable: %v", r.Limits)
		}
	}
}

func inetRoutes(held bool, initial []any) map[string]fwdtest.Handler {
	excl := initial
	node := func() map[string]any {
		return map[string]any{"name": "internet", "connections": []any{map[string]any{"uplinkPort": map[string]any{"device": "r1", "port": "Gi0/0"}, "subnetAutoDiscovery": "IP_ROUTES"}}, "subnetsToExclude": excl}
	}
	return map[string]fwdtest.Handler{
		snapsPath:                            fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")),
		"GET /api/networks/n1/internet-node": func(*http.Request, []byte) (int, any) { return 200, node() },
		"PATCH /api/networks/n1/internet-node": func(_ *http.Request, body []byte) (int, any) {
			var b map[string]any
			_ = jsonUnmarshal2(body, &b)
			if held {
				excl, _ = b["subnetsToExclude"].([]any)
			}
			return 200, node()
		},
	}
}

func TestEditInternetExclusionsShowsTheWholeListWritesItOnceAndVerifies(t *testing.T) {
	cur := []any{"45.0.0.0/24"}
	r, srv := mustRun(t, "edit-internet-exclusions", inetRoutes(true, cur), `{"network_id":"n1","add":["44.1.0.0/16","44.2.0.0/16"]}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || writes(srv) != 0 || !strings.Contains(fmt.Sprint(r.Changes[0].Before), "45.0.0.0/24") ||
		!strings.Contains(fmt.Sprint(r.Changes[0].After), "45.0.0.0/24") || !strings.Contains(fmt.Sprint(r.Changes[0].After), "44.2.0.0/16") {
		t.Fatalf("dry run keeps the existing entry and sends nothing: %s %s %+v writes=%d", r.Status, r.Finding, r.Changes, writes(srv))
	}
	r, srv = mustRun(t, "edit-internet-exclusions", inetRoutes(true, cur), `{"network_id":"n1","add":["44.1.0.0/16"],"apply":true}`)
	if r.Status != result.OK || !r.Changes[0].Applied || writes(srv) != 1 {
		t.Fatalf("apply: %s %s writes=%d", r.Status, r.Finding, writes(srv))
	}
	for _, c := range srv.Calls() {
		if c.Method == "PATCH" && fmt.Sprint(c.Body["subnetsToExclude"]) != "[44.1.0.0/16 45.0.0.0/24]" {
			t.Errorf("the write must carry the WHOLE list, got %v", c.Body)
		}
		if c.Method == "PATCH" && len(c.Body) != 1 {
			t.Errorf("only subnetsToExclude may be sent: %v", c.Body)
		}
	}
	if r, _ := mustRun(t, "edit-internet-exclusions", inetRoutes(false, cur), `{"network_id":"n1","add":["44.1.0.0/16"],"apply":true}`); r.Status != result.Failed {
		t.Fatalf("a list Forward did not keep is failed: %s", r.Status)
	}
	if r, srv := mustRun(t, "edit-internet-exclusions", inetRoutes(true, cur), `{"network_id":"n1","add":["45.0.0.0/24"],"apply":true}`); r.Status != result.OK || writes(srv) != 0 {
		t.Fatalf("already excluded is a no-op: %s writes=%d", r.Status, writes(srv))
	}
	r, _ = mustRun(t, "edit-internet-exclusions", inetRoutes(true, cur), `{"network_id":"n1","set":[]}`)
	if r.Status != result.OK || !strings.Contains(strings.Join(r.Limits, " "), "CLEARS the whole list") {
		t.Fatalf("clearing is stated: %v", r.Limits)
	}
	for _, bad := range []string{`"add":["10.0.0.0/8"]`, `"add":["198.18.0.1/16"]`, `"add":["nonsense"]`, `"add":["8.8.8.0/24"],"set":[]`, `"apply":true`} {
		if _, _, err := runSkill(t, "edit-internet-exclusions", inetRoutes(true, cur), `{"network_id":"n1",`+bad+`}`); err == nil {
			t.Errorf("%s must be refused before anything is sent", bad)
		}
	}
}

// The dry run proves what a candidate query changes (by uplink, VRF, VLAN) and says up front when the node's current query is gone from the library.
func TestEditSyntheticQueryDiffsTheConnectionsAndWarnsWhenTheUndoIsGone(t *testing.T) {
	conn := func(dev, vrf string, vlan int) map[string]any {
		return map[string]any{"uplinkPort": map[string]any{"device": dev, "port": "po1"}, "vlan": vlan, "vrf": vrf, "subnetAutoDiscovery": "BGP_ROUTES"}
	}
	routes := syntheticRoutes("", true)
	routes["GET /api/networks/n1/l3-vpns/dir"] = fwdtest.Const(200, map[string]any{"name": "dir", "connections": []any{}, "queryId": "Q_old",
		"queryResult": map[string]any{"connections": []any{conn("a", "ASU", 1), conn("a", "INET", 2), conn("b", "INET", 2), conn("b", "HHSC", 3)}}})
	routes["POST /api/networks/n1/l3-vpns"] = fwdtest.Const(200, map[string]any{"connections": []any{conn("a", "ASU", 1), conn("b", "HHSC", 3), conn("c", "NEW", 4)}})
	routes["GET /api/nqe/repos/org/commits/head"] = fwdtest.Const(200, "c1")
	routes["GET /api/nqe/queries/Q_old/source-code"] = fwdtest.Const(404, map[string]any{})
	r, _ := mustRun(t, "edit-synthetic-query", routes, `{"network_id":"n1","kind":"l3vpn","name":"dir","query_id":"Q_new"}`)
	b, _ := json.Marshal(r.Evidence)
	text := string(b)
	for _, want := range []string{`"before_count":4`, `"after_count":3`, `"added_count":1`, `"removed_count":2`, `"changed_count":0`, `"undo_possible":false`} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %s in %s", want, text[:min(len(text), 900)])
		}
	}
	if r.Changes[0].Reversible || !strings.Contains(r.Changes[0].Undo, "cannot be undone") || !strings.Contains(strings.Join(r.Limits, " "), "UNDO IS NOT POSSIBLE") {
		t.Errorf("an undo to a query the library lost must be stated before the change: %+v %v", r.Changes[0], r.Limits)
	}
}

func TestEditInternetExclusionsDryRunNamesEveryEntryForwardWouldRefuse(t *testing.T) {
	cur := []any{"45.0.0.0/24"}
	_, _, err := runSkill(t, "edit-internet-exclusions", inetRoutes(true, cur), `{"network_id":"n1","set":["44.1.0.0/16","198.18.0.0/16","198.19.0.0/16","10.1.0.0/16","203.0.113.0/24","192.168.0.0/15"]}`)
	if err == nil {
		t.Fatal("private, benchmarking and documentation blocks must be refused at plan time")
	}
	for _, want := range []string{"4 of 6 entries", "198.18.0.0/16", "198.19.0.0/16", "10.1.0.0/16", "203.0.113.0/24"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal names every bad entry; missing %q in %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "192.168.0.0/15") {
		t.Errorf("a block that mixes reserved and public space is accepted by Forward: %v", err)
	}
}

// The write invalidates the snapshot, so the read-back can answer 409 (UNPROCESSED): the result is unknown ("sent, not proven"), says not to apply again, points to inspect-topology, names the snapshots it can invalidate and says to ask before any reprocess.
func TestEditLinkOverridesReadBack409IsNotProvenAndReprocessNeedsAsking(t *testing.T) {
	routes := overrideRoutes(true)
	posted := false
	inner := routes["GET /api/snapshots/s1/topology/overrides"]
	routes["GET /api/snapshots/s1/topology/overrides"] = func(r *http.Request, b []byte) (int, any) {
		if posted {
			return 409, map[string]any{"message": "Snapshot s1 cannot be used at the moment (currently UNPROCESSED)"}
		}
		return inner(r, b)
	}
	post := routes["POST /api/snapshots/s1/topology/overrides"]
	routes["POST /api/snapshots/s1/topology/overrides"] = func(r *http.Request, b []byte) (int, any) {
		posted = true
		return post(r, b)
	}
	in := `{"network_id":"n1","snapshot_id":"s1","add_present":[{"port1":"r2:Gi0/1","port2":"sw1:Gi0/23"}]`
	d, _ := mustRun(t, "edit-link-overrides", overrideRoutes(true), in+`}`)
	if l := strings.Join(d.Limits, " "); !strings.Contains(l, "ASK the person before any reprocess") || !strings.Contains(l, "s1") {
		t.Errorf("the dry run says to ask before reprocess and names the snapshots: %s", l)
	}
	r, _ := mustRun(t, "edit-link-overrides", routes, in+`,"apply":true}`)
	l := strings.Join(r.Limits, " ")
	if r.Status != result.Unknown || !strings.Contains(r.Finding, "NOT proven") || !strings.Contains(l, "inspect-topology kind link_overrides") || !r.Changes[0].Applied {
		t.Errorf("a 409 read-back is sent-but-unproven, not a failure to retry: %s %s %s", r.Status, r.Finding, l)
	}
}

func stagedRoutes(posted *[]string) map[string]fwdtest.Handler {
	present := []any{map[string]any{"port1": "r1:Gi0/1", "port2": "sw1:Gi0/24"}}
	return map[string]fwdtest.Handler{
		snapsPath: fwdtest.Snapshots(
			fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z"),
			fwdtest.Snap("s2", "PROCESSED", "COLLECTION", "2026-09-02T00:00:00.000Z"),
			fwdtest.Snap("s3", "PROCESSED", "COLLECTION", "2026-09-03T00:00:00.000Z")),
		"GET /api/networks/n1/link-overrides": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("view") == "staged" {
				return 200, map[string]any{"presentAdditions": []any{map[string]any{"port1": "r9:Gi0/1", "port2": "sw1:Gi0/9"}}}
			}
			return 200, map[string]any{"present": present, "absent": []any{}}
		},
		"PATCH /api/networks/n1/link-overrides": func(_ *http.Request, b []byte) (int, any) {
			*posted = append(*posted, "PATCH "+string(b))
			present = append(present, map[string]any{"port1": "r2:Gi0/1", "port2": "sw1:Gi0/23"})
			return 204, nil
		},
		"POST /api/networks/n1/link-overrides": func(r *http.Request, _ []byte) (int, any) {
			*posted = append(*posted, "POST "+r.URL.RawQuery)
			return 204, nil
		},
	}
}

// Staged mode edits the network-level overrides without touching any snapshot, and a backdate is a separate, confirmed run that names the snapshots Forward's rule invalidates.
func TestEditLinkOverridesStagedEditsLeaveSnapshotsAloneAndBackdateNeedsConfirm(t *testing.T) {
	var sent []string
	edit := `{"network_id":"n1","staged":true,"add_present":[{"port1":"r2:Gi0/1","port2":"sw1:Gi0/23"}]`
	if r, srv := mustRun(t, "edit-link-overrides", stagedRoutes(&sent), edit+`}`); r.Mode != result.ModeDryRun || writes(srv) != 0 || len(sent) != 0 {
		t.Fatalf("dry run writes nothing: %s %v", r.Finding, sent)
	}
	r, _ := mustRun(t, "edit-link-overrides", stagedRoutes(&sent), edit+`,"apply":true}`)
	if r.Status != result.OK || len(sent) != 1 || !strings.HasPrefix(sent[0], "PATCH") || !strings.Contains(sent[0], "presentAdditions") {
		t.Fatalf("a staged edit PATCHes the network and nothing else: %s %v", r.Finding, sent)
	}
	sent = nil
	bd := `{"network_id":"n1","backdate_to_snapshot_id":"s2"`
	d, _ := mustRun(t, "edit-link-overrides", stagedRoutes(&sent), bd+`}`)
	if b := jsonOf(d); !strings.Contains(b, `"snapshot_id":"s2"`) || !strings.Contains(b, `"snapshot_id":"s3"`) || strings.Contains(b, `"snapshot_id":"s1"`) || !strings.Contains(strings.Join(d.Limits, " "), "per Forward's rule") || len(sent) != 0 {
		t.Errorf("the dry run names s2 and s3 (created at or after s2), not s1, worded as Forward's rule: %s", b)
	}
	if _, _, err := runSkill(t, "edit-link-overrides", stagedRoutes(&sent), bd+`,"apply":true}`); err == nil || len(sent) != 0 {
		t.Errorf("a backdate needs confirm: %v %v", err, sent)
	}
	if _, _, err := runSkill(t, "edit-link-overrides", stagedRoutes(&sent), edit+`,"backdate_to_snapshot_id":"s2"}`); err == nil {
		t.Errorf("edits and a backdate are separate runs")
	}
	mustRun(t, "edit-link-overrides", stagedRoutes(&sent), bd+`,"apply":true,"confirm":"s2"}`)
	if len(sent) != 1 || !strings.Contains(sent[0], "action=backdate") || !strings.Contains(sent[0], "snapshotId=s2") {
		t.Errorf("backdate: %v", sent)
	}
}

// The dry run carries the exact API body (presentAdditions, ...) and the curl that sends it by hand, for both the snapshot-scoped and the staged mode.
func TestEditLinkOverridesDryRunEmitsTheAPIBodyAndCurl(t *testing.T) {
	r, _ := mustRun(t, "edit-link-overrides", overrideRoutes(true), `{"network_id":"n1","snapshot_id":"s1","add_present":[{"port1":"r2:Gi0/1","port2":"sw1:Gi0/23"}]}`)
	b := jsonOf(r)
	for _, want := range []string{`POST /api/snapshots/s1/topology/overrides`, `presentAdditions`, `curl -sS -X POST`, `--data @body.json`} {
		if !strings.Contains(b, want) {
			t.Errorf("snapshot mode misses %q: %s", want, b)
		}
	}
	var sent []string
	r, _ = mustRun(t, "edit-link-overrides", stagedRoutes(&sent), `{"network_id":"n1","staged":true,"add_present":[{"port1":"r2:Gi0/1","port2":"sw1:Gi0/23"}]}`)
	if b := jsonOf(r); !strings.Contains(b, `PATCH /api/networks/n1/link-overrides`) || !strings.Contains(b, `curl -sS -X PATCH`) {
		t.Errorf("staged mode: %s", b)
	}
}

// Forward refuses a device that is not a collection source (a virtual context such as a PAN-OS vsys takes its tags from the physical device). One such device must not fail the batch or turn
// the answer into an invalid result: the rest is applied and each refusal is reported with Forward's reason.
func tagRefusingRoutes(bad ...string) (map[string]fwdtest.Handler, *map[string][]string) {
	state := map[string][]string{"lab": {}}
	return map[string]fwdtest.Handler{
		"GET /api/networks/n1/device-tags": func(*http.Request, []byte) (int, any) {
			ds := []any{}
			for _, d := range state["lab"] {
				ds = append(ds, d)
			}
			return 200, []any{map[string]any{"name": "lab", "devices": ds}}
		},
		"POST /api/networks/n1/device-tags": func(_ *http.Request, body []byte) (int, any) {
			var in struct{ Devices, Tags []string }
			_ = jsonUnmarshal(body, &in)
			for _, d := range in.Devices {
				for _, b := range bad {
					if d == b {
						return 400, map[string]any{"message": "Unregistered device " + d}
					}
				}
			}
			state["lab"] = append(state["lab"], in.Devices...)
			return 204, nil
		},
	}, &state
}

func TestEditDeviceTagsAppliesTheRestAndReportsEachRefusedDevice(t *testing.T) {
	routes, state := tagRefusingRoutes("fw_vsys3")
	routes["GET /api/networks/n1/snapshots"] = fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z"))
	routes["POST /api/nqe"] = func(_ *http.Request, body []byte) (int, any) {
		if !strings.Contains(string(body), "physicalName") {
			return 400, map[string]any{"message": "unexpected query"}
		}
		return 200, map[string]any{"items": []any{map[string]any{"name": "fw_vsys3", "physical": "FW"}, map[string]any{"name": "fw", "physical": "fw"}}, "totalNumItems": 2}
	}
	r, _ := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["r1","fw_vsys3","r2"],"tags":["lab"],"apply":true}`)
	if r.Status != result.Failed || len(r.Changes) != 1 || !r.Changes[0].Applied || strings.Contains(r.Changes[0].Target, "fw_vsys3") {
		t.Fatalf("one refused device: the others are applied and listed, the refused one is not: %s %s %+v", r.Status, r.Finding, r.Changes)
	}
	if got := strings.Join((*state)["lab"], ","); got != "r1,r2" {
		t.Errorf("the other devices must be tagged: %s", got)
	}
	ev := jsonOf(r)
	if r.Evidence[0].Detail["changes"] == nil || strings.Contains(fmt.Sprint(r.Evidence[0].Detail["changes"]), "fw_vsys3") || !strings.Contains(fmt.Sprint(r.Evidence[0].Detail["planned"]), "fw_vsys3") {
		t.Errorf("evidence changes lists what Forward accepted, planned what was asked: %v", r.Evidence[0].Detail)
	}
	if !strings.Contains(ev, `"parent_device":"fw"`) || !strings.Contains(strings.Join(r.Limits, " "), "takes effect from snapshot s1") {
		t.Errorf("a refused virtual device names its physical device, and the limits name the snapshot the change starts from: %s | %v", ev, r.Limits)
	}
	if !strings.Contains(ev, `"device":"fw_vsys3"`) || !strings.Contains(ev, "Unregistered device") || !strings.Contains(r.Finding, "1 refused") {
		t.Errorf("the refusal is named with Forward's reason: %s | %s", r.Finding, ev)
	}
}

// the first (and only) call refused: this once produced an applied result that listed an unmade change, which the validator rejected and hid Forward's reason
func TestEditDeviceTagsAllRefusedIsAValidFailedResultWithTheReason(t *testing.T) {
	routes, _ := tagRefusingRoutes("fw_vsys3")
	if routes[snapsPath] == nil {
		routes[snapsPath] = fwdtest.Snapshots()
	}
	r, _ := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["fw_vsys3"],"tags":["lab"],"apply":true}`)
	if r.Status != result.Failed || len(r.Changes) != 0 || !strings.Contains(jsonOf(r), "Unregistered device") {
		t.Fatalf("%s %s %+v", r.Status, r.Finding, r.Changes)
	}
}

func TestEditDeviceTagsParentDeviceMatchesByNameCaseByAliasAndKeepsTheRawValue(t *testing.T) {
	rows := []any{
		map[string]any{"name": "vs1", "physical": "corefw.example"}, // a name two devices are known by: ambiguous
		map[string]any{"name": "vs2", "physical": "ghost"},          // names no device
		map[string]any{"name": "ap1", "physical": "ap1"},            // an access point: its own name, no parent
		map[string]any{"name": "vs3", "physical": "core-fw"},        // the same name in another case
		map[string]any{"name": "vs4", "physical": "uniq.example"},   // an alias of exactly one device
		map[string]any{"name": "box", "physical": "box", "hostNames": []any{"corefw.example"}},
		map[string]any{"name": "Core-FW", "physical": "Core-FW", "hostNames": []any{"corefw.example"}},
		map[string]any{"name": "edge", "physical": "edge", "otherNames": []any{"uniq.example"}},
		// a firewall and its virtual systems all carry the firewall's host name; the virtual systems' physical name is that host name
		map[string]any{"name": "fw1", "physical": "fw1", "hostNames": []any{"fw-host"}},
		map[string]any{"name": "fw1_vsys1", "physical": "fw-host", "hostNames": []any{"fw-host"}, "otherNames": []any{"fw-host"}},
		map[string]any{"name": "fw1_vsys2", "physical": "fw-host", "hostNames": []any{"fw-host"}},
		// two physical devices share a host name and a virtual system names it: still ambiguous
		map[string]any{"name": "twinA", "physical": "twinA", "hostNames": []any{"twin-host"}},
		map[string]any{"name": "twinB", "physical": "twinB", "hostNames": []any{"twin-host"}},
		map[string]any{"name": "twin_vsys", "physical": "twin-host", "hostNames": []any{"twin-host"}},
	}
	routes, _ := tagRefusingRoutes("vs1", "vs2", "ap1", "vs3", "vs4", "fw1_vsys1", "twin_vsys")
	routes["GET /api/networks/n1/snapshots"] = fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z"))
	routes["POST /api/nqe"] = func(*http.Request, []byte) (int, any) {
		return 200, map[string]any{"items": rows, "totalNumItems": len(rows)}
	}
	r, _ := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"add","devices":["vs1","vs2","ap1","vs3","vs4","fw1_vsys1","twin_vsys"],"tags":["lab"],"apply":true}`)
	var raw []map[string]string
	for _, e := range r.Evidence {
		b, _ := json.Marshal(e.Detail["refused"])
		_ = json.Unmarshal(b, &raw)
	}
	got := map[string][2]string{}
	for _, m := range raw {
		got[m["device"]] = [2]string{m["parent_device"], m["physical_name"]}
	}
	want := map[string][2]string{"vs1": {"", "corefw.example"}, "vs2": {"", "ghost"}, "ap1": {"", ""}, "vs3": {"Core-FW", "core-fw"}, "vs4": {"edge", "uniq.example"}, "fw1_vsys1": {"fw1", "fw-host"}, "twin_vsys": {"", "twin-host"}}
	for d, w := range want {
		if got[d] != w {
			t.Errorf("%s: parent and raw physical name %v, want %v", d, got[d], w)
		}
	}
}

// Tags written at a processed snapshot show in NQE on that snapshot at once; written at the staging instant they show only after the next collection. The default is the newest processed snapshot.
// The fake keeps membership per instant (the snapshot id, or "" for staging), so a read or write at the wrong instant is seen.
func TestEditDeviceTagsWritesAtTheNewestProcessedSnapshotUnlessToldOtherwise(t *testing.T) {
	var gets, posts []string
	held := map[string][]string{}
	instant := func(r *http.Request) string { return r.URL.Query().Get("snapshotId") }
	routes := map[string]fwdtest.Handler{
		"GET /api/networks/n1/snapshots": fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")),
		"GET /api/networks/n1/device-tags": func(r *http.Request, _ []byte) (int, any) {
			gets = append(gets, r.URL.RawQuery)
			ds := []any{}
			for _, d := range held[instant(r)] {
				ds = append(ds, d)
			}
			return 200, []any{map[string]any{"name": "lab", "devices": ds}}
		},
		"POST /api/networks/n1/device-tags": func(r *http.Request, b []byte) (int, any) {
			posts = append(posts, r.URL.RawQuery)
			var in struct{ Devices []string }
			_ = jsonUnmarshal(b, &in)
			k := instant(r)
			if strings.Contains(r.URL.RawQuery, "removeBatchFrom") {
				var keep []string
				for _, d := range held[k] {
					if !slices.Contains(in.Devices, d) {
						keep = append(keep, d)
					}
				}
				held[k] = keep
			} else {
				held[k] = append(held[k], in.Devices...)
			}
			return 204, nil
		},
	}
	run := func(action, extra string) result.Result {
		r, _ := mustRun(t, "edit-device-tags", routes, `{"network_id":"n1","action":"`+action+`","devices":["r1"],"tags":["lab"],"apply":true`+extra+`}`)
		return r
	}
	r := run("add", "")
	if r.Status != result.OK || len(posts) != 1 || !strings.Contains(posts[0], "snapshotId=s1") || !strings.Contains(posts[0], "addBatchTo") {
		t.Fatalf("default: written at the newest processed snapshot: %s %s %v", r.Status, r.Finding, posts)
	}
	if len(gets) == 0 || !strings.Contains(gets[0], "snapshotId=s1") || !strings.Contains(gets[0], "with=devices") {
		t.Errorf("membership is read at the same snapshot: %v", gets)
	}
	if !strings.Contains(strings.Join(r.Limits, " "), "takes effect from snapshot s1") {
		t.Errorf("limits: %v", r.Limits)
	}
	posts = nil
	r = run("remove", "")
	if r.Status != result.OK || len(posts) != 1 || !strings.Contains(posts[0], "snapshotId=s1") || !strings.Contains(posts[0], "removeBatchFrom") || len(held["s1"]) != 0 {
		t.Fatalf("a removal is written at the snapshot too: %s %s %v %v", r.Status, r.Finding, posts, held)
	}
	held, gets, posts = map[string][]string{}, nil, nil
	r = run("add", `,"snapshot_id":"staging"`)
	if r.Status != result.OK || len(posts) != 1 || strings.Contains(posts[0], "snapshotId") || !strings.Contains(strings.Join(r.Limits, " "), "snapshot_id is staging") {
		t.Fatalf("staging: no snapshot on the request: %s %v %v", r.Status, posts, r.Limits)
	}
	held, gets, posts = map[string][]string{}, nil, nil
	r = run("add", `,"snapshot_id":"s1"`)
	if r.Status != result.OK || len(posts) != 1 || !strings.Contains(posts[0], "snapshotId=s1") {
		t.Fatalf("an explicit snapshot: %s %v", r.Status, posts)
	}
}
