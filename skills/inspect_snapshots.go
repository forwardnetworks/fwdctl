package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const inspectSnapshotsName = "inspect-snapshots"

func init() { Register(inspectSnapshotsName, inspectSnapshots) }

type inspectSnapshotsInput struct {
	NetworkID  string `json:"network_id"`
	SnapshotID string `json:"snapshot_id"`
	Kind       string `json:"kind"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
	// Retention reads the network's snapshot thinning policy and what the next cleanup would delete, instead of listing snapshots.
	Retention bool `json:"retention"`
}

// inspectSnapshots is how a caller picks the right before and after: which snapshots exist, which is the newest one worth
// reading, which are predictions, and how complete one is.
func inspectSnapshots(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in inspectSnapshotsInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	if in.NetworkID == "" {
		if in.SnapshotID != "" || in.Kind != "" || in.Limit != 0 || in.Offset != 0 || in.Retention {
			return result.Result{}, fmt.Errorf("%w: without network_id this skill answers one question, which snapshots are in progress anywhere; snapshot_id, kind, limit and offset need a network_id", ErrInvalidInput)
		}
		return busyAcrossOrg(ctx, s, result.Context{Scope: "account", State: "current"})
	}
	if in.Retention {
		if in.SnapshotID != "" || in.Kind != "" || in.Offset != 0 {
			return result.Result{}, fmt.Errorf("%w: retention reads the network's policy; snapshot_id, kind and offset do not apply (limit caps the snapshots listed)", ErrInvalidInput)
		}
		return snapshotRetention(ctx, s, in, cx)
	}
	all, err := s.Snapshots(ctx, in.NetworkID)
	if err != nil {
		return result.Result{}, err
	}
	// a prediction still being processed is listed only under its change set, not with the network's snapshots: add those
	var predictNote string
	unlisted := map[string]bool{} // predictions found only under their change set, not in the network's snapshot list (which NQE and the other reads use)
	{
		listed := map[string]bool{}
		for _, sn := range all {
			listed[string(sn.ID)] = true
		}
		const maxSets = 40
		extra, read, total, perr := s.UnlistedPredictions(ctx, in.NetworkID, listed, maxSets)
		switch {
		case perr != nil && (ports.IsStatus(perr, 404) || ports.IsStatus(perr, 403)):
			// no Predict here, or this login cannot read change sets: nothing to add and nothing worth saying
		case perr != nil:
			predictNote = "predictions still being processed are not in Forward's network snapshot list, and the change sets could not be read to find them (" + perr.Error() + ")"
		case read < total:
			predictNote = fmt.Sprintf("predictions still being processed are listed only under their change set: the first %d of %d change sets were read for them", read, total)
		}
		for _, p := range extra {
			unlisted[string(p.ID)] = true
		}
		all = append(all, extra...)
	}
	if len(all) == 0 {
		return result.NewUnknown(inspectSnapshotsName, "The network has no snapshots", cx,
			[]string{"no snapshots: nothing has been collected or uploaded, or the network id is wrong"}, result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	if in.SnapshotID != "" {
		return snapshotDetail(ctx, s, in, all, unlisted, cx)
	}
	// newest processed collected snapshot (what the other skills read by default), and newest of any kind
	sort.SliceStable(all, func(i, j int) bool { return snapCreated(all[i]) > snapCreated(all[j]) })
	latestReadable := ""
	for _, sn := range all {
		if sn.State == "PROCESSED" && !sn.Predicted() && !sn.IsDraft {
			latestReadable = string(sn.ID)
			break
		}
	}
	rows := make([]map[string]any, 0, len(all))
	predicted := 0
	for _, sn := range all {
		if sn.Predicted() {
			predicted++
		}
		rows = append(rows, snapshotRow(sn, latestReadable))
	}
	win, omitted, ok := window(rows, in.Limit, in.Offset, 10, 100, "snapshots")
	if !ok {
		return result.NewUnknown(inspectSnapshotsName, fmt.Sprintf("Offset %d is beyond the %d snapshots", in.Offset, len(rows)), cx,
			[]string{fmt.Sprintf("offset %d is past the end of the %d snapshots", in.Offset, len(rows))}, result.Options{})
	}
	byID := map[string]map[string]any{}
	for _, r := range win {
		byID[str(r["id"])] = r
	}
	var limits []string
	shownProcessing := 0
	for _, sn := range all {
		row := byID[string(sn.ID)]
		if finalState(sn.State) || row == nil {
			continue
		}
		if shownProcessing == maxProcessingReads {
			limits = append(limits, fmt.Sprintf("processing progress is read for the first %d snapshots that are not in a final state; read the others with snapshot_id", maxProcessingReads))
			break
		}
		shownProcessing++
		p, more := processingDetail(ctx, s, sn)
		row["processing"] = p
		for _, l := range more {
			limits = append(limits, "snapshot "+string(sn.ID)+": "+l)
		}
	}
	limits = append(limits, advancedLimits(ctx, s, win, byID, all)...)
	if predictNote != "" {
		limits = append(limits, predictNote)
	}
	for _, row := range win {
		if row["state"] == "UNPROCESSED" {
			limits = append(limits, staleAfterUpgradeLimit)
			break
		}
	}
	limits = append(limits, "which Forward build processed a snapshot is not exposed by Forward's snapshot API (its snapshot schema carries times, state, trigger, parent, favourite, note and predict info, and no build or version; read from Forward's source by the SDK session): 'processed by version' cannot be answered from here")
	finding := fmt.Sprintf("%d snapshots (%d predicted); the newest processed collected one is %s", len(all), predicted, orNone(latestReadable))
	if latestReadable == "" {
		limits = append(limits, "no snapshot is processed and collected, so the other skills have nothing to read by default")
	}
	detail := map[string]any{"total": len(all), "predicted": predicted, "latest_readable": latestReadable, "offset": in.Offset, "snapshots": win}
	return result.Build(inspectSnapshotsName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted,
		NextActions: []string{"verify-change", "verify-change", "compare-device-config", "investigate-collection-failure"},
		Evidence:    []result.Evidence{result.NewEvidence(result.EvCollection, "listSnapshots", nil, detail, finding)}})
}

func snapshotDetail(ctx context.Context, s session.Session, in inspectSnapshotsInput, all []domain.Snapshot, unlisted map[string]bool, cx result.Context) (result.Result, error) {
	var sn *domain.Snapshot
	for i := range all {
		if string(all[i].ID) == in.SnapshotID {
			sn = &all[i]
		}
	}
	if sn == nil { // the list above reads the first change sets only: search every change set for this one id
		if p, cs, err := s.FindPredictedSnapshot(ctx, in.NetworkID, in.SnapshotID, ""); err == nil && p != nil {
			p.ChangeSetID = domain.Identifier(cs)
			sn, unlisted[in.SnapshotID] = p, true
		}
	}
	if sn == nil {
		return result.NewUnknown(inspectSnapshotsName, fmt.Sprintf("The network holds no snapshot %s", in.SnapshotID), cx,
			[]string{"no such snapshot in this network (ids are matched exactly); list the snapshots first"}, result.Options{})
	}
	sid := string(sn.ID)
	cx = modelport.SnapshotContext(in.NetworkID, sn)
	detail := snapshotRow(*sn, "")
	var limits []string
	if sn.State != "PROCESSED" {
		limits = append(limits, "the snapshot is "+sn.State+", not PROCESSED, so its metrics are not final")
	}
	if sn.State == "UNPROCESSED" {
		limits = append(limits, staleAfterUpgradeLimit)
	}
	switch {
	case !finalState(sn.State):
		limits = append(limits, "the snapshot is still being processed; to wait for it: "+snapshotWaitHint(in.NetworkID, sid, false))
	case sn.State == "PROCESSED" && advancedState(*sn) == domain.AdvancedReachabilityProcessing:
		limits = append(limits, "advanced reachability is still computing; to wait for it: "+snapshotWaitHint(in.NetworkID, sid, true))
	}
	if unlisted[sid] {
		detail["listed_with_network_snapshots"] = false
		if sn.State == "PROCESSED" {
			limits = append(limits, "this prediction is PROCESSED by its change set's record, but the network's snapshot list does not hold it, so NQE and the other reads cannot use it (they say the snapshot is not ready); if a later read still does not list it, recreate the prediction (verify-change)")
		} else {
			limits = append(limits, "this prediction is listed only under its change set until Forward lists it with the network's snapshots; NQE cannot read it before then")
		}
	}
	if !finalState(sn.State) || sn.State == "FAILED" { // a FAILED snapshot has no stored reason string: the failed stage is the closest answer
		p, more := processingDetail(ctx, s, *sn)
		detail["processing"] = p
		limits = append(limits, more...)
		if sn.State == "FAILED" {
			if when, ok := failedAtCreation(p); ok {
				limits = append(limits, "this snapshot failed AT the creation stage"+when+": Forward stores no reason and its exceptions route refuses a snapshot whose creation stage did not complete (400 \"failed to process successfully\"), so NO reason is available from the API, with or without DEBUG_SNAPSHOTS; the application logs are the only source: search them for snapshot "+sid+" around the creation start time")
			}
			limits = append(limits, "Forward stores no failure reason for a snapshot (a predicted one carries only its base, change set, commit and name): processing shows the stage that failed; the exception text above appears only with the DEBUG_SNAPSHOTS permission and a snapshot whose creation stage completed, so a snapshot that failed earlier shows none")
		}
	}
	if a, ok := detail["advanced_reachability"].(map[string]any); ok {
		limits = append(limits, readAdvancedStage(ctx, s, sid, a)...)
		limits = append(limits, advancedMeaning(advancedState(*sn)))
	}
	m, merr := s.SnapshotMetrics(ctx, sid)
	if merr != nil {
		limits = append(limits, "collection metrics were not readable: "+merr.Error())
	} else {
		detail["metrics"] = m
	}
	ex, readable, xerr := s.SnapshotExceptions(ctx, sid)
	switch {
	case xerr != nil && strings.Contains(xerr.Error(), "failed to process successfully"):
		limits = append(limits, "exceptions cannot be read for this snapshot: Forward refuses them (400) until the creation stage has completed, and this snapshot failed before that; this is Forward's answer, not a missing permission, and their absence is not health")
	case xerr != nil:
		limits = append(limits, "exceptions could not be read, so their absence is not health: "+xerr.Error())
	case !readable:
		limits = append(limits, "exceptions were not read: this login lacks the DEBUG_SNAPSHOTS permission, so their absence is not health")
	default:
		detail["exception_count"] = len(ex)
		// the kinds that exist, most frequent first: type, occurrences, some devices and the head of the stack trace
		sort.SliceStable(ex, func(i, j int) bool { return ex[i].Occurrences > ex[j].Occurrences })
		var rows []map[string]any
		for i, e := range ex {
			if i == 10 {
				limits = append(limits, fmt.Sprintf("%d kinds of exception; the 10 most frequent are listed", len(ex)))
				break
			}
			devs, devsTotal := result.CapRow(e.Devices, 10)
			rows = append(rows, map[string]any{"type": e.Type, "occurrences": e.Occurrences, "devices": devs, "devices_total": devsTotal, "message": firstLine(e.StackTrace)})
		}
		if len(rows) > 0 {
			detail["exceptions"] = rows
		}
	}
	finding := fmt.Sprintf("Snapshot %s is %s (%s)", sid, sn.State, kindOf(*sn))
	status, conf := result.OK, result.Deterministic
	if unlisted[sid] { // the headline must not read as a usable snapshot: NQE and the other reads use the network's list
		finding = fmt.Sprintf("Snapshot %s is %s by its change set's record (%s) but not in the network's snapshot list, so it cannot be read yet", sid, sn.State, kindOf(*sn))
		if sn.State == "PROCESSED" {
			status, conf = result.Unknown, result.NoBasis // reached by the record, unusable by the reads: unknown is never a pass
		}
	}
	return result.Build(inspectSnapshotsName, status, finding, conf, cx, result.Options{Limits: limits,
		NextActions: []string{"investigate-collection-failure", "inspect-inventory"},
		Evidence:    []result.Evidence{result.NewEvidence(result.EvCollection, "getSnapshot", session.SnapshotIDPtr(sn), detail, finding)}})
}

func snapshotRow(sn domain.Snapshot, latestReadable string) map[string]any {
	row := map[string]any{"id": string(sn.ID), "state": sn.State, "kind": kindOf(sn)}
	row["advanced_reachability"] = map[string]any{"state": advancedState(sn)}
	// at is when the data was collected (createdAt); a reprocess changes processedAt but never createdAt, so a week-old snapshot reprocessed today is still a week old
	if t := snapCreated(sn); t != "" {
		row["at"] = t
	}
	if sn.ProcessedAt != "" && sn.ProcessedAt != sn.CreatedAt {
		row["processed_at"] = sn.ProcessedAt
	}
	if sn.TotalDevices > 0 {
		row["devices"] = sn.TotalDevices
	}
	if sn.Note != "" {
		row["note"] = oneLineNote(sn.Note)
	}
	if sn.FavoritedAt != "" {
		row["favorite"] = true
	}
	if sn.ParentSnapshotID != "" {
		row["parent_snapshot_id"] = string(sn.ParentSnapshotID)
	}
	if sn.ChangeSetID != "" {
		row["change_set_id"] = string(sn.ChangeSetID)
	}
	if sn.Message != "" {
		row["message"] = oneLineNote(sn.Message)
	}
	if age, ok := snapAge(sn.CreatedAt); ok {
		row["age_seconds"] = age
	}
	if latestReadable != "" && string(sn.ID) == latestReadable {
		row["latest_readable"] = true
	}
	return row
}

func kindOf(sn domain.Snapshot) string {
	switch {
	case sn.Predicted():
		return "predicted"
	case sn.IsDraft:
		return "draft"
	case sn.ProcessingTrigger != "":
		return "collected (" + sn.ProcessingTrigger + ")"
	}
	return "collected"
}

// snapCreated is when the snapshot's data was collected: createdAt, which a reprocess keeps. Forward orders snapshots, and a backdate reaches "from the snapshot's
// creation instant", by this, so "newest" and "which snapshots a backdate affects" use it, never processedAt.
func snapCreated(sn domain.Snapshot) string {
	if sn.CreatedAt != "" {
		return sn.CreatedAt
	}
	return sn.ProcessedAt
}

// snapTime is the last time the snapshot was processed (createdAt when it never was): what a snapshot that is being worked on right now has been at since.
func snapTime(sn domain.Snapshot) string {
	if sn.ProcessedAt != "" {
		return sn.ProcessedAt
	}
	return sn.CreatedAt
}

// snapAge is the seconds since createdAt. A reprocess keeps the original createdAt, so for a recomputed snapshot this is the age of the snapshot, not of the run.
func snapAge(createdAt string) (int64, bool) {
	t, err := time.Parse(time.RFC3339, createdAt)
	if err != nil {
		return 0, false
	}
	return max(0, int64(time.Since(t).Seconds())), true
}

func finalState(state string) bool {
	switch state {
	case "PROCESSED", "FAILED", "CANCELED", "CANCELLED", "ABORTED":
		return true
	}
	return false
}

// maxProcessingReads bounds the progress reads of one listing (two calls each).
const maxProcessingReads = 5

// snapshotWaitHint names the CLI command that waits for a snapshot (and, with adv, its advanced reachability) to reach a final state. A skill call
// returns at once and cannot wait for hours, so a caller that needs the end state runs this, rather than polling this skill in a loop of its own.
func snapshotWaitHint(networkID, snapshotID string, adv bool) string {
	cmd := "fwdctl wait snapshot --network " + networkID + " --snapshot " + snapshotID
	if adv {
		cmd += " --advanced-reachability"
	}
	return "run `" + cmd + " --follow --timeout 12h` (in the background for a long run: it prints progress and exits on a final state, its last line a JSON object with the state; exit 0 PROCESSED, 1 failed, 2 timeout or unknown) instead of polling this skill in a loop"
}

// nowFunc is the clock for elapsed time (replaced in tests).
var nowFunc = time.Now

const estimateNote = "an estimate from earlier runs of this network, not a promise"

// processingDetail reads Forward's progress for a snapshot that is not in a final state: when processing started (the earliest stage start, because a REPROCESS keeps the snapshot's
// original createdAt), how long it has run, the stage computing now, every stage with its state, and Forward's own estimate of the total. A call that fails or is not served is
// said in the limits, never left out.
func processingDetail(ctx context.Context, s session.Session, sn domain.Snapshot) (map[string]any, []string) {
	out := map[string]any{}
	var limits []string
	prog, err := s.SnapshotProgress(ctx, string(sn.ID))
	if err != nil || prog == nil {
		why := "no answer"
		if err != nil {
			why = err.Error()
		}
		return nil, []string{"processing progress could not be read (GET /api/snapshots/{id}/progress: " + why + "); age_seconds is since createdAt, which a reprocess keeps from the original creation, so it is not the time spent in the current run"}
	}
	var earliest, computingUpdated time.Time
	stages := make([]map[string]any, 0, len(prog.Stages))
	for _, st := range prog.Stages {
		row := map[string]any{"stage": st.Stage, "state": st.OperationState}
		if t, ok := st.StartedAt(); ok {
			row["started_at"] = t.UTC().Format(time.RFC3339)
			if earliest.IsZero() || t.Before(earliest) {
				earliest = t
			}
		}
		if st.NumObjects != nil {
			row["objects"] = *st.NumObjects
		}
		if t, ok := st.UpdatedAt(); ok {
			row["updated_at"] = t.UTC().Format(time.RFC3339)
		}
		if st.OperationState == "COMPUTING" {
			if _, set := out["stage"]; !set {
				out["stage"], out["stage_state"] = st.Stage, st.OperationState
				if t, ok := st.UpdatedAt(); ok {
					computingUpdated = t
				}
			}
		}
		stages = append(stages, row)
	}
	out["stages"], out["done"] = stages, prog.Done
	if _, set := out["stage"]; !set {
		out["stage"], out["stage_state"] = nil, nil
	}
	if earliest.IsZero() {
		out["started_at"], out["elapsed_seconds"] = nil, nil
		limits = append(limits, "no processing stage has started yet, so there is no start time or elapsed time")
	} else {
		out["started_at"] = earliest.UTC().Format(time.RFC3339)
		out["elapsed_seconds"] = max(int64(nowFunc().Sub(earliest).Seconds()), 0)
		limits = append(limits, "elapsed_seconds is since the earliest stage started, not since createdAt (a reprocess keeps its original createdAt)")
	}
	if est, err := s.SnapshotProcessEstimate(ctx, string(sn.ID)); err != nil {
		limits = append(limits, "Forward's processing-time estimate could not be read (GET /api/snapshots/{id}/processEstimate, a preview endpoint this Forward may not serve: "+err.Error()+"), so there is no estimate_total_seconds")
	} else if est != nil && len(est.StageToDurationMillis) > 0 {
		var total int64
		for _, ms := range est.StageToDurationMillis {
			total += ms
		}
		out["estimate_total_seconds"] = total / 1000
		limits = append(limits, "estimate_total_seconds is the sum of Forward's per-stage durations, "+estimateNote)
	} else {
		limits = append(limits, "Forward gave no processing-time estimate for this snapshot")
	}
	limits = append(limits, likelyStuck(out, earliest, computingUpdated)...)
	return out, limits
}

// stuckFactor and stuckSilence are the likely_stuck rule: the run has gone on more than stuckFactor times Forward's estimate, and the stage computing now
// has not reported for stuckSilence. One read cannot see an object count stay flat, so a stage that stopped reporting stands in for it.
const (
	stuckFactor  = 3
	stuckSilence = 30 * time.Minute
)

// likelyStuck sets processing.likely_stuck: true when both parts of the rule hold, false when either clearly does not, and null (unknown, never false)
// when what it needs is missing. Forward exposes no worker, heap or log for a run, so this is a flag to look closer, not a diagnosis.
func likelyStuck(out map[string]any, started, updated time.Time) []string {
	const rule = "likely_stuck is true when the run has gone on more than 3 times Forward's estimate and the stage computing now has not reported for 30 minutes or more; one read cannot see an object count stay flat, so read again: a moving updated_at or objects means it is progressing. Forward gives no API for the worker running it, its heap or its log, so this flag is where a non-admin read ends"
	now := nowFunc()
	if !updated.IsZero() {
		out["minutes_since_update"] = max(int64(now.Sub(updated)/time.Minute), 0)
	}
	est, hasEst := out["estimate_total_seconds"].(int64)
	switch {
	case out["stage"] == nil:
		out["likely_stuck"] = nil
		return []string{"likely_stuck is unknown: no stage is computing now. " + rule}
	case !updated.IsZero() && now.Sub(updated) < stuckSilence:
		out["likely_stuck"] = false
	case !started.IsZero() && hasEst && est > 0 && now.Sub(started) <= time.Duration(stuckFactor*est)*time.Second:
		out["likely_stuck"] = false
	case started.IsZero() || !hasEst || est <= 0:
		out["likely_stuck"] = nil
		return []string{"likely_stuck is unknown: the run has no start time or Forward gave no estimate to compare with. " + rule}
	case updated.IsZero():
		out["likely_stuck"] = nil
		return []string{"likely_stuck is unknown: the stage computing now has never reported an update time. " + rule}
	default:
		out["likely_stuck"] = true
	}
	return []string{rule}
}

// advancedState is the snapshot's advanced reachability state exactly as Forward reports it (the analysis that internet exposure needs). An empty field is said, not
// shown as a state.
func advancedState(sn domain.Snapshot) string {
	if sn.AdvancedReachabilityState == "" {
		return "NOT_REPORTED"
	}
	return sn.AdvancedReachabilityState
}

// advancedMeaning says what a state means for the answers that depend on it. UNPROCESSED is never "still running": Forward reports PROCESSING while it runs.
func advancedMeaning(state string) string {
	const lead = "advanced_reachability.state "
	switch state {
	case domain.AdvancedReachabilityUnprocessed:
		return lead + "UNPROCESSED means advanced reachability was never computed for this snapshot (it is not 'still running': that is PROCESSING), so internet exposure (internet_addressable) is unavailable for it until it is computed; a month-old snapshot that is still UNPROCESSED never ran it. Whether it starts by itself depends on the organization property ADVANCED_REACHABILITY_ANALYSIS (ASYNC starts it after processing; ON_DEMAND, the default, only on request). A reprocess clears it back to UNPROCESSED"
	case domain.AdvancedReachabilityProcessing:
		return lead + "PROCESSING means it is computing now; internet exposure appears once it is PROCESSED"
	case domain.AdvancedReachabilityProcessed:
		return lead + "PROCESSED means it was computed, so internet exposure can be read for this snapshot"
	case domain.AdvancedReachabilityTimedOut:
		return lead + "TIMED_OUT is a final state: a time limit ended it. Forward reports one combined ADVANCED_REACHABILITY stage (the analysis has two parts, a DAG and a DAG merge), so it does not say which part ended it or which timeout property applied (the organization's REACHABILITY_TIMEOUT_MINUTES and FLOWLET_COMPUTATION_TIMEOUT_MINS are the time limits it has); compare the elapsed time with them. It will not run again by itself, and asking again is ignored by Forward until the snapshot is reprocessed"
	case domain.AdvancedReachabilityFailed, domain.AdvancedReachabilityCanceled:
		return lead + state + " is a final state: it will not run again by itself, and asking again is ignored by Forward until the snapshot is reprocessed"
	}
	return lead + state + " is not a state this skill knows; read it as unknown"
}

// readAdvancedStage adds the ADVANCED_REACHABILITY stage of Forward's processing progress (its state, when it started and when it last reported) to the snapshot's
// advanced_reachability item. A failed read is said, never dropped.
func readAdvancedStage(ctx context.Context, s session.Session, sid string, a map[string]any) []string {
	prog, err := s.SnapshotProgress(ctx, sid)
	if err != nil || prog == nil {
		why := "no answer"
		if err != nil {
			why = err.Error()
		}
		return []string{"snapshot " + sid + ": the ADVANCED_REACHABILITY stage could not be read (GET /api/snapshots/{id}/progress: " + why + "), so only the snapshot's own advanced_reachability.state is shown"}
	}
	for _, st := range prog.Stages {
		if st.Stage != "ADVANCED_REACHABILITY" {
			continue
		}
		a["stage_state"] = st.OperationState
		started, hasStart := st.StartedAt()
		if hasStart {
			a["started_at"] = started.UTC().Format(time.RFC3339)
		}
		updated, hasUpd := st.UpdatedAt()
		if hasUpd {
			a["updated_at"] = updated.UTC().Format(time.RFC3339)
		}
		if st.NumObjects != nil {
			a["objects"] = *st.NumObjects
		}
		if a["state"] != domain.AdvancedReachabilityProcessing {
			return nil
		}
		return advancedRunning(ctx, s, sid, st.OperationState, a, started, hasStart, updated, hasUpd, prog.Stages)
	}
	return []string{"snapshot " + sid + ": Forward's progress has no ADVANCED_REACHABILITY stage, so only the snapshot's own advanced_reachability.state is shown"}
}

// advancedRunning says how long a running advanced reachability stage has run, when it last reported, and how that compares with the
// organization's REACHABILITY_TIMEOUT_MINUTES. Forward reports no percentage, ETA or worker for the stage, and its jobs list needs a
// system administrator, so this is all a non-admin can see. A failed read of the limit is said, never taken as no limit.
func advancedRunning(ctx context.Context, s session.Session, sid, opState string, a map[string]any, started time.Time, hasStart bool, updated time.Time, hasUpd bool, stages []domain.SnapshotProgressStage) []string {
	now := time.Now()
	var elapsed int64
	var line string
	if hasStart {
		elapsed = int64(now.Sub(started) / time.Minute)
		a["elapsed_minutes"] = elapsed
		line = fmt.Sprintf("snapshot %s: advanced reachability (%s) has been running for %d minute(s), since %s", sid, opState, elapsed, started.UTC().Format(time.RFC3339))
	} else {
		// The stage cannot start before the REACHABILITY stage finished, so the time since then is an upper bound (on demand it may have started much later).
		var reachEnd time.Time
		for _, st := range stages {
			if st.Stage == "REACHABILITY" {
				if t, ok := st.UpdatedAt(); ok {
					reachEnd = t
				}
			}
		}
		if reachEnd.IsZero() {
			line = "snapshot " + sid + ": advanced reachability is PROCESSING but its stage (" + opState + ") reports no start time and the REACHABILITY stage no end, so how long it has run is UNKNOWN"
		} else {
			elapsed = int64(now.Sub(reachEnd) / time.Minute)
			a["elapsed_minutes_at_most"] = elapsed
			line = fmt.Sprintf("snapshot %s: advanced reachability (%s) reports no start time; it cannot have started before the REACHABILITY stage finished at %s, so it has run at most %d minute(s) (less if it was requested later)", sid, opState, reachEnd.UTC().Format(time.RFC3339), elapsed)
		}
	}
	if est, err := s.SnapshotProcessEstimate(ctx, sid); err == nil && est != nil {
		if ms, ok := est.StageToDurationMillis["ADVANCED_REACHABILITY"]; ok && ms > 0 {
			a["estimate_minutes"] = int64(ms) / 60000
			line += fmt.Sprintf("; Forward's estimate of %d minute(s) for this stage comes from earlier runs of this network", int64(ms)/60000)
		}
	}
	if hasUpd {
		since := int64(now.Sub(updated) / time.Minute)
		a["minutes_since_update"] = since
		line += fmt.Sprintf("; the stage last reported %d minute(s) ago", since)
	}
	if n, ok := a["objects"]; ok {
		line += fmt.Sprintf(" with %v object(s)", n)
	}
	line += ". Forward reports no percentage or ETA for this stage and no worker, and its jobs list needs a system administrator; read this again later: an updated_at or object count that moves means it is progressing"
	eff, err := s.EffectiveOrgConfig(ctx)
	limit := ""
	if err == nil {
		limit = strings.TrimSpace(eff["reachability_timeout_minutes"])
	}
	switch {
	case err != nil:
		line += "; the organization property REACHABILITY_TIMEOUT_MINUTES could not be read (" + err.Error() + "), so how this compares with the time limit is UNKNOWN"
	case limit == "":
		line += "; Forward did not return REACHABILITY_TIMEOUT_MINUTES, so how this compares with the time limit is UNKNOWN"
	default:
		line += "; the organization property REACHABILITY_TIMEOUT_MINUTES is " + limit
		if m, perr := strconv.ParseInt(limit, 10, 64); perr == nil && hasStart && elapsed > m {
			line += fmt.Sprintf(": it has run longer than that (%d > %d). Forward documents the property only by name, so whether it bounds this whole stage is inferred; a run well past it that still reports PROCESSING may be stuck", elapsed, m)
		}
	}
	return []string{line}
}

// advancedLimits reads the stage for the first rows of a listing (one call each) and says what UNPROCESSED means when any listed snapshot has it.
func advancedLimits(ctx context.Context, s session.Session, win []map[string]any, byID map[string]map[string]any, all []domain.Snapshot) []string {
	var limits []string
	state := map[string]string{}
	for _, sn := range all {
		state[string(sn.ID)] = advancedState(sn)
	}
	seen := map[string]bool{}
	unprocessed := false
	for i, r := range win {
		id := str(r["id"])
		if state[id] == domain.AdvancedReachabilityUnprocessed {
			unprocessed = true
		}
		a, ok := byID[id]["advanced_reachability"].(map[string]any)
		if i >= maxProcessingReads || !ok || seen[id] {
			continue
		}
		seen[id] = true
		limits = append(limits, readAdvancedStage(ctx, s, id, a)...)
	}
	if len(win) > maxProcessingReads {
		limits = append(limits, fmt.Sprintf("the ADVANCED_REACHABILITY stage detail is read for the first %d snapshots of a listing; every row carries its advanced_reachability.state, and snapshot_id reads one in full", maxProcessingReads))
	}
	if unprocessed {
		limits = append(limits, advancedMeaning(domain.AdvancedReachabilityUnprocessed))
	}
	return limits
}

// staleAfterUpgradeLimit is said for a snapshot that reads UNPROCESSED. Measured by another session: after a Forward upgrade, snapshots made by the old build read UNPROCESSED with no processing running until they are reprocessed.
const staleAfterUpgradeLimit = "UNPROCESSED with nothing processing it is also what snapshots from an older Forward build look like after a Forward upgrade (measured by another session): reprocess the snapshot with edit-snapshot (dry run first) before reading it"

// failedAtCreation says, from the processing detail (the stages with their states), whether the CREATION stage is the one that FAILED, and returns " (started at T)" when Forward gave the start time.
func failedAtCreation(p any) (string, bool) {
	m, _ := p.(map[string]any)
	stages, _ := m["stages"].([]map[string]any)
	for _, st := range stages {
		if st["stage"] == "CREATION" && st["state"] == "FAILED" {
			if t, ok := st["started_at"].(string); ok && t != "" {
				return " (started at " + t + ")", true
			}
			return "", true
		}
	}
	return "", false
}
