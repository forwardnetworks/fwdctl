package skills_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwd"
	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/skills"
)

// runWithUI runs a skill on a session whose UI base is known and whose route table has only the network row (an explicit table: the shipped
// one has an nqe_query row), so links and the no-route limit for a named query can appear.
func runWithUI(t *testing.T, name string, routes map[string]fwdtest.Handler, input string) result.Result {
	t.Helper()
	sess, _ := fwdtest.NewWith(t, routes, func(c *fwd.Config) {
		c.UIBase = "https://fwd.app"
		c.UIRoutes = model.UIRoutes{{Kind: "network", Template: "<base>/?/search?networkId=<N>"}}
	})
	r, err := skills.Run(context.Background(), name, sess, json.RawMessage(input))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return r
}

func saysNoNQERoute(r result.Result) bool {
	for _, l := range r.Limits {
		if strings.Contains(l, "no Forward UI route is confirmed for nqe_query") {
			return true
		}
	}
	return false
}

// A saved query that was not run (no processed snapshot) is not named: the result is about the snapshot, not the query.
func TestValidateBySavedIDNamesTheQueryOnlyWhenItRan(t *testing.T) {
	in := `{"network_id":"n1","query_id":"Q_1"}`
	notReady := fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSING", "COLLECTION", "2026-09-01T00:00:00.000Z"))
	r := runWithUI(t, "validate-nqe-query", map[string]fwdtest.Handler{snapsPath: notReady}, in)
	if r.Status != result.Unknown {
		t.Fatalf("not ready: status %s", r.Status)
	}
	if saysNoNQERoute(r) {
		t.Errorf("a query that was not run is named: %v", r.Limits)
	}
	// the same input on a ready snapshot names it, so the check above can fail
	rows := []map[string]any{{"Name": "r0"}}
	r = runWithUI(t, "validate-nqe-query", map[string]fwdtest.Handler{snapsPath: ready("s1"), nqePath: fwdtest.Const(200, map[string]any{"items": rows, "totalNumItems": 1})}, in)
	if !saysNoNQERoute(r) {
		t.Errorf("a query that ran is not named: %s %v", r.Status, r.Limits)
	}
}

// A snapshot id alone links through a route that needs only the snapshot.
func TestASnapshotWithoutANetworkLinksThroughARouteThatNeedsOnlyIt(t *testing.T) {
	snap := "s9"
	ui := model.UI{Base: "https://fwd.app", Routes: model.UIRoutes{{Kind: "snapshot", Template: "<base>/?/snap?snapshotId=<S>"}}}
	r := skills.FillLinks(result.Result{Status: result.OK, Context: result.Context{SnapshotID: &snap}}, ui)
	if len(r.Links) != 1 || r.Links[0].URL != "https://fwd.app/?/snap?snapshotId=s9" {
		t.Fatalf("links = %+v", r.Links)
	}
}

// An error result links nothing: the ids it carries may be the ones that were wrong.
func TestAnErrorResultCarriesNoLinks(t *testing.T) {
	r := skills.FillLinks(result.Result{Status: result.Error, Context: result.Context{NetworkID: "n1"},
		Names: []model.UIRef{{Kind: "nqe_query", IDs: map[string]string{"Q": "Q1"}}}}, model.UI{Base: "https://fwd.app"})
	if len(r.Links) != 0 || len(r.Limits) != 0 {
		t.Fatalf("links %+v limits %v", r.Links, r.Limits)
	}
	// the same result with status ok links the network, so the check above can fail
	r = skills.FillLinks(result.Result{Status: result.OK, Context: result.Context{NetworkID: "n1"}}, model.UI{Base: "https://fwd.app"})
	if len(r.Links) != 1 {
		t.Fatalf("ok result: links %+v", r.Links)
	}
}

// inspect-bgp-neighbors' advertised view keeps a predicted snapshot's state, so the links never put a predicted snapshot where a collected one goes.
func TestBGPAdvertisedKeepsAPredictedSnapshotsState(t *testing.T) {
	in := `{"network_id":"n1","snapshot_id":"s1","device":"wan1","peer":"203.0.113.1","advertised":{}}`
	rows := fwdtest.Const(200, map[string]any{"items": []map[string]any{{"peer": "203.0.113.1", "afi": "IPV4_UNICAST", "vrf": "default", "prefix": "192.0.2.0/24"}}, "totalNumItems": 1})
	for _, tc := range []struct{ trigger, state string }{{"PREDICT", "predicted"}, {"COLLECTION", "current"}} {
		snaps := fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", tc.trigger, "2026-09-01T00:00:00.000Z"))
		sess, _ := fwdtest.NewWith(t, map[string]fwdtest.Handler{snapsPath: snaps, nqePath: rows}, func(c *fwd.Config) { c.UIBase = "https://fwd.app" })
		r, err := skills.Run(context.Background(), "inspect-bgp-neighbors", sess, json.RawMessage(in))
		if err != nil {
			t.Fatalf("%s: %v", tc.trigger, err)
		}
		if r.Status != result.OK || r.Context.State != tc.state {
			t.Errorf("%s snapshot: status %s, state %q, want ok and %q (%s)", tc.trigger, r.Status, r.Context.State, tc.state, r.Finding)
		}
		for _, l := range r.Links {
			if tc.state == "predicted" && strings.Contains(l.URL, "snapshotId=s1") {
				t.Errorf("a link carries the predicted snapshot: %+v", l)
			}
		}
	}
}
