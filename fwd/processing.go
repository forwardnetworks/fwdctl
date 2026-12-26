package fwd

import (
	"context"
	"fmt"
	"time"

	"github.com/forwardnetworks/fwdctl/session"
)

// ProcessingClock is the clock for elapsed time (a test replaces it).
var ProcessingClock = time.Now

// Processing reads a snapshot's processing progress. It never fails: a call that errors is in Err and the fields it would have filled stay nil.
func (s *Session) Processing(ctx context.Context, snapshotID string) Processing {
	var p Processing
	prog, err := s.SnapshotProgress(ctx, snapshotID)
	if err != nil || prog == nil {
		if err == nil {
			err = fmt.Errorf("no answer")
		}
		p.Err = err
		return p
	}
	p.Done = prog.Done
	var earliest time.Time
	for _, st := range prog.Stages {
		if t, ok := st.StartedAt(); ok && (earliest.IsZero() || t.Before(earliest)) {
			earliest = t
		}
		if st.OperationState == "COMPUTING" && p.Stage == "" {
			p.Stage, p.StageState, p.Objects = st.Stage, st.OperationState, st.NumObjects
		}
	}
	if earliest.IsZero() {
		p.NoStageStarted = true
	} else {
		e := max(int64(ProcessingClock().Sub(earliest).Seconds()), 0)
		p.ElapsedSeconds = &e
	}
	if est, err := s.SnapshotProcessEstimate(ctx, snapshotID); err == nil && est != nil && len(est.StageToDurationMillis) > 0 {
		var total int64
		for _, ms := range est.StageToDurationMillis {
			total += ms
		}
		total /= 1000
		p.EstimateSeconds = &total
	}
	return p
}

// Processing is session.Processing.
type Processing = session.Processing
