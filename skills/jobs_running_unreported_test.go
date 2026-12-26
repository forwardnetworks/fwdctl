package skills_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwd"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/skills"
)

// oneJobSession serves one active job with the given type, running count, longest running time and duration (seconds).
func oneJobSession(t *testing.T, jobType string, running, longestRunning, duration int, onCancel func()) *fwd.Session {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/jobs/active", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `[{"jobType": %q, "orgName": "org", "networkId": 7, "snapshotId": 70, "creationTime": "2026-12-11T00:00:00Z",
			"waitingForOtherJobs": 0, "queued": 0, "running": %d, "longestQueuedTimeInSeconds": 0, "longestRunningTimeInSeconds": %d,
			"durationInSeconds": %d, "totalCount": 1, "cancelLink": "c1"}]`, jobType, running, longestRunning, duration)
	})
	mux.HandleFunc("/api/jobs/c1", func(w http.ResponseWriter, _ *http.Request) {
		if onCancel != nil {
			onCancel()
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s, err := fwd.NewSession(fwd.Config{BaseURL: srv.URL, Username: "u", Password: "p", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func runJobs(t *testing.T, s *fwd.Session, name, in string) result.Result {
	t.Helper()
	r, err := skills.Run(context.Background(), name, s, json.RawMessage(in))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A running job whose longest running time Forward reports as 0 (seen on an advanced reachability job, 26.12.0-01) is judged by its
// duration, so the default threshold matches it once the duration is past it.
func TestEditJobsJudgesARunningJobWithNoReportedRunTimeByItsDuration(t *testing.T) {
	s := oneJobSession(t, "Advanced Reachability", 1, 0, 25*60, func() { t.Fatal("a dry run cancelled") })
	r := runJobs(t, s, "edit-jobs", `{}`)
	if r.Mode != result.ModeDryRun || len(r.Changes) != 1 {
		t.Fatalf("want one planned cancel, got %s %s %d changes: %s", r.Status, r.Mode, len(r.Changes), r.Finding)
	}
	// below the threshold it is not matched, so the duration is a threshold, not a match-all
	s = oneJobSession(t, "Advanced Reachability", 1, 0, 5*60, func() { t.Fatal("cancelled") })
	if r := runJobs(t, s, "edit-jobs", `{}`); len(r.Changes) != 0 {
		t.Fatalf("a 5-minute job matched the 20-minute default: %+v", r.Changes)
	}
	// a reported running time wins over the duration: 10 minutes running (under 20) is not stuck, however long it waited before
	s = oneJobSession(t, "NQE Query Computation", 1, 10*60, 40*60, func() { t.Fatal("cancelled") })
	if r := runJobs(t, s, "edit-jobs", `{}`); len(r.Changes) != 0 {
		t.Fatalf("a job reported running 10 minutes matched: %+v", r.Changes)
	}
}

func TestInspectJobsJudgesARunningJobWithNoReportedRunTimeByItsDuration(t *testing.T) {
	s := oneJobSession(t, "Advanced Reachability", 1, 0, 25*60, nil)
	r := runJobs(t, s, "inspect-jobs", `{}`)
	jobs := r.Evidence[0].Detail["jobs"].([]map[string]any)
	if len(jobs) != 1 || jobs[0]["likely_stuck"] != true {
		t.Fatalf("jobs = %#v, want likely_stuck", jobs)
	}
}

// Cancelling an advanced reachability job leaves the snapshot's advanced reachability CANCELED, a final state: the result says a reprocess
// is needed before it can run again.
func TestEditJobsSaysACancelledAdvancedReachabilityNeedsAReprocess(t *testing.T) {
	s := oneJobSession(t, "Advanced Reachability", 1, 0, 25*60, nil)
	r := runJobs(t, s, "edit-jobs", `{"apply": true}`)
	if r.Mode != result.ModeApplied || !strings.Contains(strings.Join(r.Limits, " "), "reprocess") {
		t.Fatalf("applied cancel of an advanced reachability job: %s %s limits %v", r.Status, r.Mode, r.Limits)
	}
	// the dry run says it too, before anything is cancelled
	s = oneJobSession(t, "Advanced Reachability", 1, 0, 25*60, func() { t.Fatal("a dry run cancelled") })
	if r := runJobs(t, s, "edit-jobs", `{}`); !strings.Contains(strings.Join(r.Limits, " "), "reprocess") {
		t.Fatalf("dry run limits %v", r.Limits)
	}
	// another job type does not get the line
	s = oneJobSession(t, "NQE Query Computation", 1, 25*60, 25*60, nil)
	if r := runJobs(t, s, "edit-jobs", `{"apply": true}`); strings.Contains(strings.Join(r.Limits, " "), "reprocess") {
		t.Fatalf("an NQE job got the reprocess line: %v", r.Limits)
	}
}
