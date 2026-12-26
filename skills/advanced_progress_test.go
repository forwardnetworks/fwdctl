package skills_test

import (
	"strings"
	"testing"
	"time"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/result"
)

// A non-admin cannot read jobs, so how far advanced reachability has got must be readable from the snapshot itself: when the
// stage started, how long it has run, when it last reported, how many objects it has, and how that compares with the time limit.
func arRunningRoutes(config fwdtest.Handler) map[string]fwdtest.Handler {
	now := time.Now()
	start := now.Add(-200*time.Minute - 30*time.Second).UnixMilli()
	upd := now.Add(-5*time.Minute - 30*time.Second).UnixMilli()
	sn := fwdtest.Snap("s5", "PROCESSED", "COLLECTION", "2026-09-05T00:00:00.000Z")
	sn["advancedReachabilityState"] = "PROCESSING"
	sn["totalDevices"] = 900
	return map[string]fwdtest.Handler{
		snapsPath:                          fwdtest.Snapshots(sn),
		"GET /api/snapshots/s5/metrics":    fwdtest.Const(200, map[string]any{}),
		"GET /api/snapshots/s5/exceptions": fwdtest.Const(200, []any{}),
		"GET /api/snapshots/s5/progress": fwdtest.Const(200, map[string]any{"networkId": "n1", "snapshotId": "s5", "done": false, "stages": []any{
			map[string]any{"stage": "REACHABILITY", "operationState": "SUCCEEDED", "startedAt": start - 600000, "updatedAt": start - 1000},
			map[string]any{"stage": "ADVANCED_REACHABILITY", "operationState": "COMPUTING", "startedAt": start, "updatedAt": upd, "numObjects": 400}}}),
		"GET /api/config": config,
	}
}

func TestInspectSnapshotsSaysHowLongAdvancedReachabilityHasRunAgainstTheTimeLimit(t *testing.T) {
	r, _ := mustRun(t, "inspect-snapshots", arRunningRoutes(fwdtest.Const(200, map[string]any{"reachability_timeout_minutes": 120})), `{"network_id":"n1","snapshot_id":"s5"}`)
	a, _ := r.Evidence[0].Detail["advanced_reachability"].(map[string]any)
	if a == nil || a["elapsed_minutes"] != int64(200) || a["minutes_since_update"] != int64(5) || a["objects"] != int64(400) || a["started_at"] == nil {
		t.Fatalf("advanced_reachability = %v", a)
	}
	l := strings.Join(r.Limits, "|")
	for _, want := range []string{"running for 200 minute(s)", "last reported 5 minute(s) ago", "REACHABILITY_TIMEOUT_MINUTES is 120", "longer than", "no percentage or ETA"} {
		if !strings.Contains(l, want) {
			t.Errorf("limits lack %q: %v", want, r.Limits)
		}
	}
}

func TestInspectSnapshotsSaysTheTimeLimitIsUnknownWhenItCannotBeRead(t *testing.T) {
	r, _ := mustRun(t, "inspect-snapshots", arRunningRoutes(fwdtest.Const(403, map[string]any{"message": "forbidden"})), `{"network_id":"n1","snapshot_id":"s5"}`)
	l := strings.Join(r.Limits, "|")
	if !strings.Contains(l, "running for 200 minute(s)") || !strings.Contains(l, "REACHABILITY_TIMEOUT_MINUTES could not be read") || strings.Contains(l, "longer than") {
		t.Errorf("limits: %v", r.Limits)
	}
}

func TestInspectJobsSaysItNeedsASystemAdministratorAndKeepsTheNetwork(t *testing.T) {
	routes := map[string]fwdtest.Handler{"GET /api/jobs/active": fwdtest.Const(403, map[string]any{"message": "Missing permission: SystemOperation.ADMINISTER_SYSTEM"})}
	r, _ := mustRun(t, "inspect-jobs", routes, `{"network_id":"42"}`)
	if r.Status != result.Unknown || r.Context.NetworkID != "42" {
		t.Fatalf("%s context %+v", r.Status, r.Context)
	}
	l := strings.Join(r.Limits, "|")
	if !strings.Contains(l, "system administrator") || !strings.Contains(l, "inspect-snapshots") {
		t.Errorf("limits: %v", r.Limits)
	}
	found := false
	for _, n := range r.NextActions {
		found = found || n == "inspect-snapshots"
	}
	if !found {
		t.Errorf("next_actions %v", r.NextActions)
	}
}

func TestAdvancedReachabilityDryRunShowsTheTimeLimitAndTheLastOutcome(t *testing.T) {
	cur := advSnap("UNPROCESSED")
	prev := fwdtest.Snap("s0", "PROCESSED", "COLLECTION", "2026-08-01T00:00:00.000Z")
	prev["advancedReachabilityState"] = "TIMED_OUT"
	routes := map[string]fwdtest.Handler{
		snapsPath:         fwdtest.Snapshots(cur, prev),
		"GET /api/config": fwdtest.Const(200, map[string]any{"reachability_timeout_minutes": 120, "advanced_reachability_analysis": "ON_DEMAND", "disable_flow_computation": false}),
	}
	r, _ := mustRun(t, "edit-advanced-reachability", routes, `{"network_id":"n1","snapshot_id":"s1"}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	l := strings.Join(r.Limits, "|")
	for _, want := range []string{"REACHABILITY_TIMEOUT_MINUTES is 120", "snapshot s0", "TIMED_OUT"} {
		if !strings.Contains(l, want) {
			t.Errorf("limits lack %q: %v", want, r.Limits)
		}
	}
}

// A run that has not ended has no outcome: one still PROCESSING on a newer snapshot must not be said to have "ended", nor hide the last run that did.
func TestAdvancedReachabilityLastOutcomePassesOverARunThatHasNotEnded(t *testing.T) {
	running := fwdtest.Snap("s9", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")
	running["advancedReachabilityState"] = "PROCESSING"
	ended := fwdtest.Snap("s0", "PROCESSED", "COLLECTION", "2026-08-01T00:00:00.000Z")
	ended["advancedReachabilityState"] = "TIMED_OUT"
	limits := func(snaps ...map[string]any) string {
		routes := map[string]fwdtest.Handler{snapsPath: fwdtest.Snapshots(snaps...), "GET /api/config": fwdtest.Const(200, map[string]any{"reachability_timeout_minutes": 120})}
		r, _ := mustRun(t, "edit-advanced-reachability", routes, `{"network_id":"n1","snapshot_id":"s1"}`)
		return strings.Join(r.Limits, "|")
	}
	l := limits(advSnap("UNPROCESSED"), running, ended)
	if !strings.Contains(l, "snapshot s0 ended TIMED_OUT") || strings.Contains(l, "ended PROCESSING") {
		t.Errorf("the last run that ended is s0: %s", l)
	}
	if !strings.Contains(l, "snapshot s9 is still PROCESSING") {
		t.Errorf("the run under way is not mentioned: %s", l)
	}
	l = limits(advSnap("UNPROCESSED"), running)
	if strings.Contains(l, "ended PROCESSING") || !strings.Contains(l, "no earlier outcome") || !strings.Contains(l, "snapshot s9 is still PROCESSING") {
		t.Errorf("only a run under way: %s", l)
	}
}

// Forward 26.12 can report the ADVANCED_REACHABILITY stage COMPUTING with no start time. The stage cannot start before the
// REACHABILITY stage finished, so the time since then bounds how long it has run; Forward's own estimate for the stage is shown too.
func TestInspectSnapshotsBoundsAnAdvancedReachabilityRunThatReportsNoStart(t *testing.T) {
	routes := arRunningRoutes(fwdtest.Const(200, map[string]any{"reachability_timeout_minutes": 120}))
	reachEnd := time.Now().Add(-90*time.Minute - 30*time.Second).UnixMilli()
	routes["GET /api/snapshots/s5/progress"] = fwdtest.Const(200, map[string]any{"done": true, "stages": []any{
		map[string]any{"stage": "REACHABILITY", "operationState": "SUCCEEDED", "startedAt": reachEnd - 600000, "updatedAt": reachEnd},
		map[string]any{"stage": "ADVANCED_REACHABILITY", "operationState": "COMPUTING"}}})
	routes["GET /api/snapshots/s5/processEstimate"] = fwdtest.Const(200, map[string]any{"stageToDuration": map[string]any{"REACHABILITY": 600000, "ADVANCED_REACHABILITY": 3600000}})
	r, _ := mustRun(t, "inspect-snapshots", routes, `{"network_id":"n1","snapshot_id":"s5"}`)
	a, _ := r.Evidence[0].Detail["advanced_reachability"].(map[string]any)
	if a == nil || a["elapsed_minutes_at_most"] != int64(90) || a["estimate_minutes"] != int64(60) || a["elapsed_minutes"] != nil {
		t.Fatalf("advanced_reachability = %v", a)
	}
	l := strings.Join(r.Limits, "|")
	for _, want := range []string{"no start time", "at most 90 minute(s)", "estimate of 60 minute(s)"} {
		if !strings.Contains(l, want) {
			t.Errorf("limits lack %q: %v", want, r.Limits)
		}
	}
}
