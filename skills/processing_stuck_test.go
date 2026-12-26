package skills_test

import (
	"strings"
	"testing"
	"time"

	"github.com/forwardnetworks/fwdctl/fwdtest"
)

// stuckRoutes is a snapshot s4 whose REACHABILITY stage started startedMinAgo minutes ago and last reported updatedMinAgo minutes ago,
// with Forward's estimate of estimateMin minutes for the whole run (no estimate route when estimateMin is 0).
func stuckRoutes(startedMinAgo, updatedMinAgo, estimateMin int) map[string]fwdtest.Handler {
	now := time.Now()
	start := now.Add(-time.Duration(startedMinAgo) * time.Minute).UnixMilli()
	upd := now.Add(-time.Duration(updatedMinAgo) * time.Minute).UnixMilli()
	extra := map[string]fwdtest.Handler{
		"GET /api/snapshots/s4/progress": fwdtest.Const(200, map[string]any{"networkId": "n1", "snapshotId": "s4", "done": false, "stages": []any{
			map[string]any{"stage": "CREATION", "operationState": "SUCCEEDED", "startedAt": start, "updatedAt": start + 1000, "numObjects": 12},
			map[string]any{"stage": "REACHABILITY", "operationState": "COMPUTING", "startedAt": start + 2000, "updatedAt": upd, "numObjects": 40},
		}}),
	}
	if estimateMin > 0 {
		extra["GET /api/snapshots/s4/processEstimate"] = fwdtest.Const(200, map[string]any{"stageToDuration": map[string]any{"REACHABILITY": estimateMin * 60000}})
	} else {
		extra["GET /api/snapshots/s4/processEstimate"] = fwdtest.Const(404, map[string]any{"message": "not served"})
	}
	return progressRoutes(extra)
}

func processingOf(t *testing.T, routes map[string]fwdtest.Handler) (map[string]any, string) {
	t.Helper()
	r, _ := mustRun(t, "inspect-snapshots", routes, `{"network_id":"n1","snapshot_id":"s4"}`)
	p, _ := r.Evidence[0].Detail["processing"].(map[string]any)
	if p == nil {
		t.Fatalf("s4 is PROCESSING and must carry processing: %v", r.Evidence[0].Detail)
	}
	return p, strings.Join(r.Limits, "|")
}

func TestProcessingFarPastTheEstimateWithAStageThatStoppedReportingIsLikelyStuck(t *testing.T) {
	p, l := processingOf(t, stuckRoutes(120, 60, 6))
	if p["likely_stuck"] != true {
		t.Errorf("120 minutes against an estimate of 6, the computing stage silent for 60: likely_stuck = %v (%v)", p["likely_stuck"], p)
	}
	if m, _ := p["minutes_since_update"].(int64); m < 59 || m > 61 {
		t.Errorf("minutes_since_update is the computing stage's: %v", p["minutes_since_update"])
	}
	if !strings.Contains(l, "worker") || !strings.Contains(l, "heap") {
		t.Errorf("the limits say Forward gives no worker or heap for a run: %s", l)
	}
	if !strings.Contains(l, "3 times") {
		t.Errorf("the limits state the rule: %s", l)
	}
}

func TestProcessingWithinItsEstimateIsNotStuck(t *testing.T) {
	p, _ := processingOf(t, progressRoutes(nil)) // two minutes in, estimate six
	if p["likely_stuck"] != false {
		t.Errorf("a run inside its estimate is not stuck: %v", p["likely_stuck"])
	}
}

func TestProcessingPastItsEstimateThatStillReportsIsNotStuck(t *testing.T) {
	p, _ := processingOf(t, stuckRoutes(120, 1, 6))
	if p["likely_stuck"] != false {
		t.Errorf("a stage that reported a minute ago is progressing, however long it runs: %v", p["likely_stuck"])
	}
}

func TestProcessingWithNoEstimateIsUnknownNotFine(t *testing.T) {
	p, l := processingOf(t, stuckRoutes(120, 60, 0))
	v, present := p["likely_stuck"]
	if !present || v != nil {
		t.Errorf("with no estimate, likely_stuck is null (unknown), present and never false: %v", p)
	}
	if !strings.Contains(l, "likely_stuck") || !strings.Contains(strings.ToLower(l), "unknown") {
		t.Errorf("the limits say why likely_stuck is unknown: %s", l)
	}
}

// stagesRoutes is s4 with the given stage rows and an estimate of six minutes in total.
func stagesRoutes(stages ...any) map[string]fwdtest.Handler {
	return progressRoutes(map[string]fwdtest.Handler{
		"GET /api/snapshots/s4/progress":        fwdtest.Const(200, map[string]any{"networkId": "n1", "snapshotId": "s4", "done": false, "stages": stages}),
		"GET /api/snapshots/s4/processEstimate": fwdtest.Const(200, map[string]any{"stageToDuration": map[string]any{"REACHABILITY": 6 * 60000}}),
	})
}

func stage(name, state string, startedMinAgo, updatedMinAgo int) map[string]any {
	now := time.Now()
	m := map[string]any{"stage": name, "operationState": state, "numObjects": 5}
	if startedMinAgo >= 0 {
		m["startedAt"] = now.Add(-time.Duration(startedMinAgo) * time.Minute).UnixMilli()
	}
	if updatedMinAgo >= 0 {
		m["updatedAt"] = now.Add(-time.Duration(updatedMinAgo) * time.Minute).UnixMilli()
	}
	return m
}

// The two limits of the rule, each tested on both sides: 3 times the six-minute estimate is 18 minutes, and the silence limit is 30.
func TestProcessingTheThreeTimesLimitSeparatesStuckFromSlow(t *testing.T) {
	for _, c := range []struct {
		runMin int
		want   any
	}{{15, false}, {21, true}} {
		p, _ := processingOf(t, stuckRoutes(c.runMin, 90, 6))
		if p["likely_stuck"] != c.want {
			t.Errorf("a run %d minutes in against 3 x 6 = 18, its stage silent for 90: likely_stuck = %v, want %v", c.runMin, p["likely_stuck"], c.want)
		}
	}
}

func TestProcessingTheThirtyMinuteSilenceLimitSeparatesStuckFromQuiet(t *testing.T) {
	for _, c := range []struct {
		silentMin int
		want      any
	}{{28, false}, {32, true}} {
		p, _ := processingOf(t, stuckRoutes(120, c.silentMin, 6))
		if p["likely_stuck"] != c.want {
			t.Errorf("a run far past its estimate, its stage silent for %d minutes: likely_stuck = %v, want %v", c.silentMin, p["likely_stuck"], c.want)
		}
	}
}

func TestProcessingWithNoStageComputingIsUnknown(t *testing.T) {
	p, l := processingOf(t, stagesRoutes(stage("CREATION", "SUCCEEDED", 120, 119)))
	if v, present := p["likely_stuck"]; !present || v != nil {
		t.Errorf("no stage is computing: likely_stuck must be null and present: %v", p)
	}
	if !strings.Contains(l, "no stage is computing") {
		t.Errorf("the limits say why: %s", l)
	}
}

func TestProcessingAStageThatNeverReportedAnUpdateTimeIsUnknown(t *testing.T) {
	p, l := processingOf(t, stagesRoutes(stage("CREATION", "SUCCEEDED", 120, 119), stage("REACHABILITY", "COMPUTING", 118, -1)))
	if v, present := p["likely_stuck"]; !present || v != nil {
		t.Errorf("a computing stage with no update time: likely_stuck must be null: %v", p)
	}
	if !strings.Contains(l, "never reported") {
		t.Errorf("the limits say why: %s", l)
	}
}

func TestProcessingWithNoEstimateButARecentlyReportingStageIsNotStuck(t *testing.T) {
	p, _ := processingOf(t, stuckRoutes(120, 1, 0))
	if p["likely_stuck"] != false {
		t.Errorf("a stage that reported a minute ago is not stuck even without an estimate: %v", p["likely_stuck"])
	}
}
