package fwd

import (
	"context"
	"errors"

	"github.com/forwardnetworks/fwdctl/session"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/modelport"
)

const stateProcessed = "PROCESSED"

// LatestProcessed is the newest PROCESSED snapshot that is not a prediction (a prediction is not a state the
// network was ever in). nil means "nothing to read", NOT "empty network".
func (s *Session) LatestProcessed(ctx context.Context, networkID string) (*ports.Snapshot, error) {
	snap, _, err := s.Client.Snapshots.LatestProcessed(ctx, networkID)
	if errors.Is(err, ports.ErrNoSnapshots) {
		s.Annotate(intp(0), false)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Annotate(intp(1), false)
	return snap, nil
}

// Snapshot finds one snapshot by id, or nil when the network holds no such snapshot.
func (s *Session) Snapshot(ctx context.Context, networkID, snapshotID string) (*ports.Snapshot, error) {
	list, _, err := s.Client.Snapshots.List(ctx, networkID, withPredicted())
	if err != nil {
		return nil, err
	}
	s.Annotate(intp(len(list)), false)
	for i := range list {
		if string(list[i].ID) == snapshotID {
			return &list[i], nil
		}
	}
	return nil, nil
}

// SetSnapshotNote replaces a snapshot's note and returns the snapshot as Forward now holds it.
func (s *Session) SetSnapshotNote(ctx context.Context, snapshotID, note string) (*ports.Snapshot, error) {
	sn, _, err := s.Client.Snapshots.SetNote(ctx, snapshotID, note)
	return sn, err
}

// ReprocessSnapshot recomputes a snapshot's derived data from what was collected, and returns the state change Forward reports.
func (s *Session) ReprocessSnapshot(ctx context.Context, snapshotID string) (*ports.SnapshotStateTransition, error) {
	tr, _, err := s.Client.Snapshots.Reprocess(ctx, snapshotID)
	return tr, err
}

// SnapshotProgress reads how far a snapshot's processing has got (GET /api/snapshots/{id}/progress): one entry per stage with its state and, once started, when.
func (s *Session) SnapshotProgress(ctx context.Context, snapshotID string) (*ports.SnapshotProgress, error) {
	p, _, err := s.Client.Snapshots.Progress(ctx, snapshotID)
	return p, err
}

// SnapshotProcessEstimate reads Forward's per-stage processing-time estimate for a snapshot (GET /api/snapshots/{id}/processEstimate; a preview endpoint).
func (s *Session) SnapshotProcessEstimate(ctx context.Context, snapshotID string) (*ports.SnapshotProcessEstimate, error) {
	e, _, err := s.Client.Snapshots.ProcessEstimate(ctx, snapshotID)
	return e, err
}

// ComputeAdvancedReachability asks Forward to compute advanced reachability (the flow analysis internet exposure is read from) for a processed snapshot: POST
// /api/snapshots/{id}?action=computeAdvancedReachability. Forward answers as soon as it accepts and runs the work asynchronously.
func (s *Session) ComputeAdvancedReachability(ctx context.Context, snapshotID string) error {
	_, err := s.Client.Snapshots.ComputeAdvancedReachability(ctx, snapshotID)
	return err
}

// IsReady is session.IsReady.
func IsReady(s *ports.Snapshot) bool { return session.IsReady(s) }

// IsPredicted is session.IsPredicted.
func IsPredicted(s *ports.Snapshot) bool { return session.IsPredicted(s) }

// StateOf is session.StateOf.
func StateOf(s *ports.Snapshot) string { return session.StateOf(s) }

// SnapshotIDPtr is session.SnapshotIDPtr.
func SnapshotIDPtr(s *ports.Snapshot) *string { return session.SnapshotIDPtr(s) }

// Context is modelport.SnapshotContext.
func Context(networkID string, s *ports.Snapshot) modelport.ResultContext {
	return modelport.SnapshotContext(networkID, s)
}

// SnapshotID is modelport.SnapshotID.
func SnapshotID(c modelport.ResultContext) string { return modelport.SnapshotID(c) }
