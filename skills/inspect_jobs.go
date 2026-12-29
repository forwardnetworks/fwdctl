package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const inspectJobsName = "inspect-jobs"

func init() { Register(inspectJobsName, inspectJobs) }

type inspectJobsInput struct {
	// State selects which list to read: "active" (default) or "completed".
	State string `json:"state"`
	// NetworkID narrows to one network; omit for every network the login can see jobs for.
	NetworkID string `json:"network_id"`
	// OlderThanMinutes flags (does not filter out) active rows as likely stuck: either running that long (Forward's
	// own orchestration layer has already given up even though the worker may still be computing), or -- a row at
	// running=0 -- queued that long with no worker ever dispatched to it (longest_running_time_seconds cannot see
	// this case, since it only measures time actually running). 20 matches Forward's own NQE_JOB_TIMEOUT_MINUTES
	// default. 0 is a valid threshold (flag everything), not "unset".
	OlderThanMinutes *int   `json:"older_than_minutes"`
	Match            string `json:"match"`
	Limit            int    `json:"limit"`
	Offset           int    `json:"offset"`
}

// inspectJobs lists Forward's own top-level backend jobs (NQE executions, snapshot processing, device-processing
// batches and similar) -- the same admin surface Forward's GUI (System Overview > Jobs) and Forward support use to
// see what is running or finished, and to find the one job to cancel instead of restarting a worker. Requires
// ADMINISTER_SYSTEM, which an organization administrator already has.
func inspectJobs(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in inspectJobsInput
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
	}
	cx := result.Context{Scope: "account", State: "current", NetworkID: strings.TrimSpace(in.NetworkID)}
	if strings.TrimSpace(in.NetworkID) != "" {
		if _, err := strconv.ParseInt(strings.TrimSpace(in.NetworkID), 10, 64); err != nil {
			return result.Result{}, fmt.Errorf("%w: network_id %q is not a number", ErrInvalidInput, in.NetworkID)
		}
	}
	state := strings.ToLower(strings.TrimSpace(in.State))
	if state == "" {
		state = "active"
	}
	thresholdMinutes := 20
	if in.OlderThanMinutes != nil {
		thresholdMinutes = *in.OlderThanMinutes
	}
	thresholdSeconds := thresholdMinutes * 60

	switch state {
	case "active":
		jobs, _, err := s.API().Jobs.ListActive(ctx)
		if err != nil {
			return jobsReadFailed("Active jobs could not be read", "GET /api/jobs/active", cx, err)
		}
		rows, stuck := activeJobRows(jobs, in.NetworkID, in.Match, thresholdSeconds)
		return buildJobsResult(inspectJobsName, cx, "active", rows, stuck, len(jobs), in.Limit, in.Offset, thresholdSeconds)
	case "completed":
		jobs, _, err := s.API().Jobs.ListCompleted(ctx)
		if err != nil {
			return jobsReadFailed("Completed jobs could not be read", "GET /api/jobs/completed", cx, err)
		}
		rows := completedJobRows(jobs, in.NetworkID, in.Match)
		return buildJobsResult(inspectJobsName, cx, "completed", rows, 0, len(jobs), in.Limit, in.Offset, 0)
	case "scheduler":
		return schedulerView(ctx, s, cx, in.Match, in.Limit, in.Offset)
	default:
		return result.Result{}, fmt.Errorf("%w: state must be \"active\", \"completed\" or \"scheduler\", got %q", ErrInvalidInput, in.State)
	}
}

func activeJobRows(jobs []domain.ActiveJobInfo, networkID, match string, thresholdSeconds int) ([]map[string]any, int) {
	var rows []map[string]any
	stuck := 0
	m := strings.ToLower(strings.TrimSpace(match))
	wantNetwork, filterNetwork := parseNetworkID(networkID)
	for _, j := range jobs {
		if filterNetwork && j.NetworkID != wantNetwork {
			continue
		}
		if m != "" && !strings.Contains(strings.ToLower(j.JobType), m) && !strings.Contains(strings.ToLower(j.OrgName), m) {
			continue
		}
		likelyStuck := jobStuck(j, thresholdSeconds)
		if likelyStuck {
			stuck++
		}
		row := map[string]any{
			"job_type": j.JobType, "org_name": j.OrgName, "network_id": j.NetworkID,
			"creation_time": j.CreationTime.Time, "queued": j.Queued, "running": j.Running,
			"longest_queued_time_seconds": j.LongestQueuedTimeSeconds, "longest_running_time_seconds": j.LongestRunningTimeSeconds,
			"duration_seconds": j.DurationSeconds, "total_count": j.TotalCount, "cancel_link": j.CancelLink,
			"likely_stuck": likelyStuck,
		}
		if j.SnapshotID != nil {
			row["snapshot_id"] = *j.SnapshotID
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(a, b int) bool {
		return rows[a]["longest_running_time_seconds"].(int) > rows[b]["longest_running_time_seconds"].(int)
	})
	return rows, stuck
}

func completedJobRows(jobs []domain.CompletedJobInfo, networkID, match string) []map[string]any {
	var rows []map[string]any
	m := strings.ToLower(strings.TrimSpace(match))
	wantNetwork, filterNetwork := parseNetworkID(networkID)
	for _, j := range jobs {
		if filterNetwork && j.NetworkID != wantNetwork {
			continue
		}
		if m != "" && !strings.Contains(strings.ToLower(j.JobType), m) && !strings.Contains(strings.ToLower(j.OrgName), m) {
			continue
		}
		row := map[string]any{
			"job_type": j.JobType, "org_name": j.OrgName, "network_id": j.NetworkID, "state": j.State,
			"earliest_start_time": j.EarliestStartTime.Time, "latest_end_time": j.LatestEndTime.Time,
			"longest_running_time_seconds": j.LongestRunningTimeSeconds, "duration_seconds": j.DurationSeconds, "count": j.Count,
		}
		if j.SnapshotID != nil {
			row["snapshot_id"] = *j.SnapshotID
		}
		rows = append(rows, row)
	}
	return rows
}

func buildJobsResult(skill string, cx result.Context, state string, rows []map[string]any, stuck, total, limit, offset, thresholdSeconds int) (result.Result, error) {
	win, omitted, ok := window(rows, limit, offset, 50, 200, state+" jobs")
	if !ok {
		return result.NewUnknown(skill, fmt.Sprintf("Offset %d is beyond the %d %s jobs", offset, len(rows), state), cx,
			[]string{"offset is past the end of the list"}, result.Options{})
	}
	finding := fmt.Sprintf("%d %s job row(s)", len(rows), state)
	if state == "active" {
		finding = fmt.Sprintf("%d active job row(s), %d likely stuck (running %d+ minutes)", len(rows), stuck, thresholdSeconds/60)
	}
	d := map[string]any{"state": state, "total": len(rows), "jobs": win}
	if state == "active" {
		d["likely_stuck"] = stuck
		d["threshold_minutes"] = thresholdSeconds / 60
	}
	var limits []string
	if state == "active" {
		limits = append(limits, "likely_stuck is a heuristic (longest_running_time_seconds past the threshold; duration_seconds for a job that is queued, or running with no running time reported); it is not Forward's own judgement -- a job can legitimately run long")
	}
	next := []string{"inspect-environment"}
	if state == "active" && stuck > 0 {
		next = append(next, "edit-jobs")
	}
	return result.Build(skill, result.OK, finding, result.Deterministic, cx, result.Options{
		Limits: limits, Omitted: omitted, NextActions: next,
		Evidence: []result.Evidence{result.NewEvidence(result.EvState, "jobs/"+state, nil, d, finding)},
	})
}

// parseNetworkID reports the parsed id and whether a filter was actually requested; an empty or unparsable input
// means "no filter" rather than silently matching network 0.
func parseNetworkID(s string) (id int64, filter bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// jobsReadFailed is the unknown result of a jobs list Forward would not give. The jobs lists need a system administrator
// (SystemOperation.ADMINISTER_SYSTEM), so a 403 says so and points at what a network user can read instead.
func jobsReadFailed(finding, call string, cx result.Context, err error) (result.Result, error) {
	limits := []string{call + " failed: " + err.Error()}
	var next []string
	if ports.IsStatus(err, 403) {
		limits = append(limits, "Forward's jobs lists need a system administrator (SystemOperation.ADMINISTER_SYSTEM); this login is not one, so no job, queue or worker is visible. For how far a snapshot's processing or advanced reachability has got, read inspect-snapshots with snapshot_id: it shows each stage's state, start time, elapsed minutes and last report")
		next = []string{"inspect-snapshots"}
	}
	return result.NewUnknown(inspectJobsName, finding, cx, limits, result.Options{NextActions: next})
}

// jobRunSeconds is how long an active job has been running: Forward's longest_running_time_seconds, or its duration when the job is running
// and Forward reports no running time (an advanced reachability job reads running 1 and longest_running_time_seconds 0 on 26.12).
func jobRunSeconds(j domain.ActiveJobInfo) int {
	if j.Running > 0 && j.LongestRunningTimeSeconds == 0 {
		return j.DurationSeconds
	}
	return j.LongestRunningTimeSeconds
}

// jobStuck says an active job is past the threshold: running that long, or queued that long with no worker ever dispatched to it.
func jobStuck(j domain.ActiveJobInfo, thresholdSeconds int) bool {
	return jobRunSeconds(j) >= thresholdSeconds || (j.Running == 0 && j.DurationSeconds >= thresholdSeconds)
}

// isAdvancedReachabilityJob is an advanced reachability computation, whose cancel leaves the snapshot's state CANCELED, a final state.
func isAdvancedReachabilityJob(j domain.ActiveJobInfo) bool {
	return strings.Contains(strings.ToLower(j.JobType), "reachability") && strings.Contains(strings.ToLower(j.JobType), "advanced")
}
