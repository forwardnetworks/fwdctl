package fwd

import (
	"time"

	"github.com/forwardnetworks/fwdctl/modelport"
)

// ProgressFunc is model.ProgressFunc: how a long transfer tells its host how far it is. A host sets Session.Progress.
type ProgressFunc = modelport.ProgressFunc

// ProgressInterval is the least time between two progress reports of one meter (the last report at the end is always sent).
var ProgressInterval = 5 * time.Second

// Meter is modelport.Meter.
type Meter = modelport.Meter

// NewMeter starts a meter for a stage; total is the byte total when known, else 0. With no hook set on the session it does nothing.
func (s *Session) NewMeter(stage string, total int64) *Meter {
	var hook ProgressFunc
	if s != nil {
		hook = s.Progress
	}
	return modelport.NewMeter(hook, stage, total, ProgressInterval)
}

// ProgressLine is the one line a host prints for a progress report.
func ProgressLine(stage string, done, total int64, elapsed time.Duration) string {
	return modelport.ProgressLine(stage, done, total, elapsed)
}
