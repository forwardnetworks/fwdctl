package skills

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const (
	maxQueueBuckets = 48
	// subtasks read to find the ones that went wrong: Forward lists running, failed, timed-out and cancelled subtasks before succeeded ones
	problemSubTasks  = 10000
	maxEndStateShown = 50
)

// queueProfile buckets Forward's collector task series over the run (the same bucket width as the in-flight profile): the most devices queued, running and holding slots in each
// bucket, so a stretch with nothing running can be told from one where work waited for a slot. gap, when given as offsets in seconds, is summarised on its own. nil when the series is empty.
func queueProfile(p *domain.SnapshotTaskProgress, origin time.Time, bucketSeconds int64, gap [2]int64) map[string]any {
	n := len(p.Timestamps)
	if n == 0 || len(p.Queued) != n || len(p.Running) != n {
		return nil
	}
	at := func(s []int, i int) int {
		if i < len(s) {
			return s[i]
		}
		return 0
	}
	type agg struct{ q, r, c int }
	buckets := map[int64]*agg{}
	var peakQ, peakR, gq, gr, gc int
	haveGap := gap[1] > gap[0]
	for i, ts := range p.Timestamps {
		off := int64(ts.Sub(origin).Seconds())
		if off < 0 {
			off = 0
		}
		b := buckets[off/bucketSeconds]
		if b == nil {
			b = &agg{}
			buckets[off/bucketSeconds] = b
		}
		q, r, c := p.Queued[i], p.Running[i], at(p.Concurrency, i)
		b.q, b.r, b.c = max(b.q, q), max(b.r, r), max(b.c, c)
		peakQ, peakR = max(peakQ, q), max(peakR, r)
		if haveGap && off >= gap[0] && off < gap[1] {
			gq, gr, gc = max(gq, q), max(gr, r), max(gc, c)
		}
	}
	keys := make([]int64, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	rows := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		b := buckets[k]
		rows = append(rows, map[string]any{"offset_seconds": k * bucketSeconds, "max_queued": b.q, "max_running": b.r, "max_slots_held": b.c})
	}
	out := map[string]any{"samples": n, "bucket_seconds": bucketSeconds, "peak_queued": peakQ, "peak_running": peakR, "concurrency_limit": p.ConcurrencyLimits.Global, "queue_buckets": rows}
	if haveGap {
		out["during_the_longest_idle_gap"] = map[string]any{"from_seconds": gap[0], "to_seconds": gap[1], "max_queued": gq, "max_running": gr, "max_slots_held": gc}
	}
	return out
}

// taskEndStates reads the subtasks of a collector task that did not simply succeed (Forward lists running, failed, timed-out and cancelled ones first) and counts them by state,
// with the devices that timed out or were cancelled and how long each ran.
func taskEndStates(ctx context.Context, s session.Session, taskID string) (map[string]any, error) {
	if !strings.HasPrefix(taskID, "P") {
		taskID = "P" + taskID
	}
	t, _, err := s.API().CollectorTasks.GetWithSubTasks(ctx, taskID, problemSubTasks)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	var bad []map[string]any
	for _, st := range t.SubTasks {
		counts[st.Status]++
		if st.Status != domain.CollectorTaskTimedOut && st.Status != domain.CollectorTaskCanceled && st.Status != domain.CollectorTaskFailed {
			continue
		}
		row := map[string]any{"device": st.Description, "status": st.Status}
		if !st.StartedAt.IsZero() && !st.FinishedAt.IsZero() {
			row["ran_seconds"] = st.FinishedAt.Sub(st.StartedAt).Seconds()
		}
		if st.Note != "" {
			row["note"] = st.Note
		}
		bad = append(bad, row)
	}
	sort.SliceStable(bad, func(i, j int) bool {
		if bad[i]["status"] != bad[j]["status"] {
			return bad[i]["status"].(string) < bad[j]["status"].(string)
		}
		a, _ := bad[i]["ran_seconds"].(float64)
		b, _ := bad[j]["ran_seconds"].(float64)
		return a > b
	})
	out := map[string]any{"subtasks_read": len(t.SubTasks), "by_status": counts, "task_progress": t.Progress, "timed_out": counts[domain.CollectorTaskTimedOut]}
	bad, badTotal := result.CapRow(bad, maxEndStateShown)
	if badTotal > len(bad) {
		out["more_not_shown"] = badTotal - len(bad)
	}
	out["failed_timed_out_or_cancelled"] = bad
	if len(t.SubTasks) >= problemSubTasks {
		out["cap_reached"] = fmt.Sprintf("the %d-subtask cap was reached, so a timed-out or cancelled device may be missing", problemSubTasks)
	}
	return out, nil
}

// addQueue adds what Forward recorded about queued and running subtasks over the run, and the end state of the devices with no recorded collection (timed out, cancelled, failed), to
// stats. A failure to read either is a limit, not an error: the per-device metrics stand on their own.
func addQueue(ctx context.Context, s session.Session, in collectionInput, cx result.Context, m *domain.SnapshotCollectionMetrics, prof, stats map[string]any, limits *[]string) {
	snapID := modelport.SnapshotID(cx)
	origin, ok := runOrigin(m)
	if !ok {
		return
	}
	var gap [2]int64
	if gaps, ok := prof["idle_gaps"].([]map[string]any); ok {
		gap = [2]int64{gaps[0]["from_seconds"].(int64), gaps[0]["to_seconds"].(int64)}
	}
	if p, _, err := s.API().CollectorTasks.SnapshotProgress(ctx, snapID); err != nil {
		*limits = append(*limits, "Forward's collector task series (queued and running devices over time) could not be read: "+err.Error())
	} else if p == nil {
		*limits = append(*limits, "Forward returned no collector task series for this snapshot")
	} else if qp := queueProfile(p, time.UnixMilli(origin), prof["bucket_seconds"].(int64), gap); qp == nil {
		*limits = append(*limits, "Forward holds no collector task series for this snapshot (an empty series, not proof nothing was queued)")
	} else {
		stats["queue"] = qp
		*limits = append(*limits, "queue is Forward's own series of devices queued, running and holding concurrency slots, sampled at Forward's intervals and bucketed here by the highest value in each bucket; running at the concurrency limit means the limit was the ceiling, running far below it with devices queued means something other than the global limit held work back (a jump server or vCenter cap, or a dispatch delay), and nothing queued and nothing running is an idle collector")
	}
	_, hasND := stats["no_recorded_duration"].(map[string]any)
	if !hasND && gap[1] <= gap[0] {
		return
	}
	snaps, err := s.Snapshots(ctx, in.NetworkID)
	if err != nil {
		return
	}
	for _, sn := range snaps {
		if string(sn.ID) != snapID || sn.CollectionTaskID == "" {
			continue
		}
		if gap[1] > gap[0] {
			stats["running_in_the_gap"] = runningAt(ctx, s, string(sn.CollectionTaskID), time.UnixMilli(origin).Add(time.Duration(gap[0]+(gap[1]-gap[0])/2)*time.Second), time.UnixMilli(origin), limits)
		}
		if !hasND && gap[1] <= gap[0] {
			continue
		}
		es, err := taskEndStates(ctx, s, string(sn.CollectionTaskID))
		if err != nil {
			*limits = append(*limits, "the collector task's subtasks could not be read, so the devices with no recorded collection are not classified as timed out or cancelled: "+err.Error())
			return
		}
		stats["subtasks_not_succeeded"] = es
		*limits = append(*limits, "subtasks_not_succeeded counts the collector task's subtasks that did not simply succeed (Forward lists running, failed, timed-out and cancelled ones first, up to a cap): TIMED_OUT and CANCELED are Forward's own status, and a timed-out device's ran_seconds should match the per-device collection timeout; subtasks waiting in the queue are never listed")
	}
}

// runningAt lists the collector subtasks in progress at an instant (started by then, not finished before it): what Forward was working on, by its own description, when the device
// view shows nothing collecting. A subtask is usually one device but can be a batch of interdependent devices or a controller; its description says which.
func runningAt(ctx context.Context, s session.Session, taskID string, at, origin time.Time, limits *[]string) any {
	if !strings.HasPrefix(taskID, "P") {
		taskID = "P" + taskID
	}
	subs, _, err := s.API().CollectorTasks.SubTasksAt(ctx, taskID, at)
	if err != nil {
		*limits = append(*limits, "the collector subtasks running in the gap could not be read: "+err.Error())
		return nil
	}
	rows := []map[string]any{}
	for i, st := range subs {
		if i == maxEndStateShown {
			break
		}
		row := map[string]any{"description": st.Description, "status": st.Status, "operation": nilIfEmpty(st.Operation), "note": nilIfEmpty(st.Note), "started_offset_seconds": int64(st.StartedAt.Sub(origin).Seconds())}
		if !st.FinishedAt.IsZero() {
			row["finished_offset_seconds"] = int64(st.FinishedAt.Sub(origin).Seconds())
		}
		rows = append(rows, row)
	}
	*limits = append(*limits, "running_in_the_gap is every collector subtask in progress at the middle of the longest idle gap (first 50, oldest start first), by Forward's own description: usually one device, but a controller or a family of interdependent devices (for example a Viptela vSmart with its edges, an ACI fabric, an F5 or ASA family) is collected as ONE subtask whose devices start inside it, so the devices' start times can trail the subtask's")
	timedOut := 0
	for _, st := range subs {
		if st.Status == domain.CollectorTaskTimedOut {
			timedOut++
		}
	}
	return map[string]any{"at_offset_seconds": int64(at.Sub(origin).Seconds()), "subtasks_in_progress": len(subs), "timed_out": timedOut, "subtasks": rows}
}
