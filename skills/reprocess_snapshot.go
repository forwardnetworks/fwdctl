package skills

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const reprocessSnapshotName = editSnapshotName

type reprocessSnapshotInput struct {
	NetworkID  string `json:"network_id"`
	SnapshotID string `json:"snapshot_id"`
	Apply      bool   `json:"apply"`
}

// reprocessSnapshot recomputes the derived model of one snapshot from the data it holds. It is for a snapshot whose processing
// failed, that was processed before a Forward upgrade or setting changed, or that is UNPROCESSED (never processed, or invalidated
// by a backdate: edit-synthetic-query, edit-link-overrides, edit-wan-circuit and the rest leave the snapshots they invalidate in
// this state, and Forward does not start processing them by itself -- confirmed live, 2026-10-02: Forward's own API accepts and
// starts processing a plain UNPROCESSED snapshot the same as a FAILED one). It collects nothing and changes no device. It never
// invalidates without reprocessing, and refuses only a snapshot that is still actively being worked on.
func reprocessSnapshot(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in reprocessSnapshotInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if in.NetworkID == "" || in.SnapshotID == "" {
		return result.Result{}, fmt.Errorf("%w: network_id and snapshot_id are required", ErrInvalidInput)
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	sn, err := s.Snapshot(ctx, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	if sn == nil {
		return result.NewUnknown(reprocessSnapshotName, fmt.Sprintf("The network holds no snapshot %s", in.SnapshotID), cx,
			[]string{"no such snapshot in this network (ids are matched exactly); nothing was changed"}, result.Options{NextActions: []string{"inspect-snapshots"}})
	}
	cx = modelport.SnapshotContext(in.NetworkID, sn)
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	ev := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"snapshot_id": in.SnapshotID, "state_before": sn.State, "mode": mode}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, "reprocessSnapshot", cx.SnapshotID, d, "")}
	}
	next := []string{"inspect-snapshots", "investigate-collection-failure"}
	if activelyBusy(sn.State) {
		return result.Build(reprocessSnapshotName, result.Failed, fmt.Sprintf("Snapshot %s is %s, which means it is already being worked on; it is not reprocessed while it is in that state", in.SnapshotID, sn.State),
			result.Deterministic, cx, result.Options{Mode: mode, Evidence: ev(nil), NextActions: next,
				Limits: []string{"nothing was changed; wait for the snapshot to finish, then run this again if it still needs it"}})
	}
	ch := result.Change{Action: "reprocess", Target: "snapshot " + in.SnapshotID, Before: sn.State, After: "PROCESSED (after reprocessing)", Reversible: false,
		Undo: "none: reprocessing recomputes the derived data from the same collected data, so running it again gives the same result; nothing collected is lost"}
	limits := []string{"the snapshot's derived data (paths, checks, NQE answers) is unavailable while it reprocesses; this skill does not wait for it to finish: follow it with `fwdctl wait snapshot --network N --snapshot S --follow` (stage, objects and elapsed time against Forward's estimate; the first seconds show no stage, because Forward reports none until one starts) or read inspect-snapshots"}
	if !in.Apply {
		return result.Build(reprocessSnapshotName, result.OK, fmt.Sprintf("Dry run: would reprocess snapshot %s (now %s). Nothing was changed; run again with apply=true to start it", in.SnapshotID, sn.State),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Evidence: ev(nil), Limits: limits, NextActions: next})
	}
	tr, err := s.ReprocessSnapshot(ctx, in.SnapshotID)
	if err != nil {
		return result.Result{}, fmt.Errorf("starting the reprocess failed, nothing is known to have changed: %w", err)
	}
	ch.Applied = true
	after := ""
	if tr != nil {
		after = tr.State
		ch.After = tr.State
	}
	if now, nerr := s.Snapshot(ctx, in.NetworkID, in.SnapshotID); nerr == nil && now != nil && now.State == "PROCESSED" {
		limits = append(limits, "Forward still reports PROCESSED for this snapshot right after the start (its own answer said "+after+"): the state can lag a few seconds, so re-read it (inspect-snapshots) before trusting a wait or a PROCESSED reading")
	}
	finding := fmt.Sprintf("Started reprocessing snapshot %s (%s -> %s)", in.SnapshotID, sn.State, after)
	if after == sn.State {
		// Forward accepted the request but its state had not moved when it answered (seen live: UNPROCESSED for about a minute, then PROCESSING): not a no-op.
		finding = fmt.Sprintf("Reprocessing of snapshot %s was accepted; its state still reads %s, and Forward's state can lag the start", in.SnapshotID, sn.State)
		limits = append(limits, fmt.Sprintf("the state did not change yet, which is not yet a failure: seen live, an UNPROCESSED snapshot kept that state for about a minute before PROCESSING (a snapshot still FAILED after a wait did fail). Read it by id, not from the network-wide list (which holds only the newest snapshots): inspect-snapshots with snapshot_id %s, or `fwdctl wait snapshot --network %s --snapshot %s --follow`", in.SnapshotID, in.NetworkID, in.SnapshotID))
	}
	return result.Build(reprocessSnapshotName, result.OK, finding,
		result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"state_after": after}), Limits: limits, NextActions: next})
}
