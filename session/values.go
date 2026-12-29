package session

import (
	"fmt"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

// FileDiff is one device's changed files between two snapshots.
type FileDiff struct {
	Device          string
	HasConfigChange *bool
	Files           []ports.DiffFile
}

// NQEOutcome is what a run returned.
type NQEOutcome struct {
	Items             []ports.NQERecord
	Total             int64
	Truncated         bool
	PredictedSnapshot bool
}

// NQEDiff is a committed query's row differences between two snapshots.
type NQEDiff struct {
	Rows  []ports.NQEDiffEntry
	Total int32
}

// ChangeContent is what a change set stages, per device: the head commit (the committed version) and the caller's uncommitted draft. The change-set list never carries the per-device changes, so
// this is the only way to see them. A change set with no commit has an empty committed map; a missing draft an empty draft map. Each read that failed is in its own error and the other still stands.
type ChangeContent struct {
	Committed, Draft       map[string]ports.DeviceChanges
	CommittedErr, DraftErr error
}

// PredictionRun is a started prediction: the predicted snapshot's id (known as soon as Forward accepts the run), its last seen state, and the processed snapshot when the wait finished.
type PredictionRun struct {
	ID    string
	State string
	Done  *ports.Snapshot
	// FirstFailed says the wait first read FAILED and a re-read found the snapshot PROCESSED.
	FirstFailed bool
}

// Processing is where a snapshot's processing stands, read from Forward's progress and processing-time estimate: the stage computing now, how long
// processing has run, and Forward's own estimate of the total. A field is nil when Forward gave no answer for it; Err says a call failed. It is what
// `fwdctl wait snapshot` prints on each poll and what verify-change shows for a prediction that has not finished.
type Processing struct {
	Stage           string // the stage computing now (CREATION, TEXT_SEARCH_INDEX, REACHABILITY, ADVANCED_REACHABILITY); empty when none is
	StageState      string
	Objects         *int64 // objects the current stage has reported
	ElapsedSeconds  *int64 // since the earliest stage started (a reprocess keeps the snapshot's original createdAt, so this is not since createdAt)
	EstimateSeconds *int64 // the sum of Forward's per-stage durations from earlier runs of this network: an estimate, not a promise
	Done            bool
	NoStageStarted  bool // no stage has a start time yet
	Err             error
}

func dur(sec int64) string { return (time.Duration(sec) * time.Second).String() }

// OverEstimate says processing has run longer than Forward's estimate. A stuck prediction looks like this: the stage stays COMPUTING while elapsed passes the estimate.
func (p Processing) OverEstimate() bool {
	return p.ElapsedSeconds != nil && p.EstimateSeconds != nil && *p.ElapsedSeconds > *p.EstimateSeconds
}

// Line is the one-line form: "stage CREATION COMPUTING, 4500 objects, elapsed 6m45s, estimate 3m36s (3m9s past the estimate)".
func (p Processing) Line() string {
	switch {
	case p.Err != nil && Status(p.Err) == 409:
		return "progress not available yet (Forward answers 409 while a snapshot is starting to process)"
	case p.Err != nil:
		return "processing progress could not be read (" + p.Err.Error() + ")"
	case p.NoStageStarted:
		return "no stage has started yet in Forward's stage list (a prediction can be PROCESSING, in protocol modeling, before it shows a stage)"
	}
	var parts []string
	if p.Stage != "" {
		parts = append(parts, "stage "+p.Stage+" "+p.StageState)
	} else if p.Done {
		parts = append(parts, "all stages finished")
	} else {
		parts = append(parts, "no stage computing right now")
	}
	if p.Objects != nil {
		parts = append(parts, fmt.Sprintf("%d objects", *p.Objects))
	}
	if p.ElapsedSeconds != nil {
		parts = append(parts, "elapsed "+dur(*p.ElapsedSeconds))
	}
	if p.EstimateSeconds != nil {
		parts = append(parts, "estimate "+dur(*p.EstimateSeconds))
	}
	line := strings.Join(parts, ", ")
	if p.OverEstimate() {
		line += fmt.Sprintf(" (%s past the estimate)", dur(*p.ElapsedSeconds-*p.EstimateSeconds))
	}
	return line
}
