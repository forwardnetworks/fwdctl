// Package modelport is the port through which an adapter names the values of package model: the layering rule is that an adapter
// does not import the domain directly, so fwd imports this package, which re-exports each name. It also names result.Context
// and holds the two functions that build and read it from a snapshot.
package modelport

import (
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
)

type AreaCount = model.AreaCount
type CheckState = model.CheckState
type ACLRule = model.ACLRule
type CollectorTask = model.CollectorTask
type OrgConfig = model.OrgConfig
type DraftConflict = model.DraftConflict
type PathQuery = model.PathQuery
type Hop = model.Hop
type HopACL = model.HopACL
type Path = model.Path
type PathResult = model.PathResult
type BulkOptions = model.BulkOptions
type NQERun = model.NQERun
type QueryDiagnostic = model.QueryDiagnostic
type Secret = model.Secret
type CVE = model.CVE
type UI = model.UI
type UIRoutes = model.UIRoutes
type NQEMeta = model.NQEMeta
type CVEDevice = model.CVEDevice
type ACLDeviceChange = model.ACLDeviceChange
type ACLRuleChange = model.ACLRuleChange
type Regression = model.Regression
type Connectivity = model.Connectivity
type CVEDetail = model.CVEDetail
type CVEDetectionLogic = model.CVEDetectionLogic
type OrgQuery = model.OrgQuery
type OrgCommitInfo = model.OrgCommitInfo
type OrgDraft = model.OrgDraft
type Metrics = model.Metrics
type Exception = model.Exception
type MissingDevice = model.MissingDevice
type SNMPState = model.SNMPState
type LogScan = model.LogScan
type BulkCell = model.BulkCell
type ProgressFunc = model.ProgressFunc
type Meter = model.Meter
type Operation = model.Operation

// ResultContext is result.Context, named here for an adapter, which may not import the domain.
type ResultContext = result.Context

var ErrGuardRefused = model.ErrGuardRefused
var ErrSnapshotNotReady = model.ErrSnapshotNotReady

// IsBad is model.IsBad.
func IsBad(status string) bool { return model.IsBad(status) }

// FailureCategory is model.FailureCategory.
func FailureCategory(t string) string { return model.FailureCategory(t) }

// InProgress is model.InProgress.
func InProgress(state string) bool { return model.InProgress(state) }

// ProcessFailed is model.ProcessFailed.
func ProcessFailed(state string) bool { return model.ProcessFailed(state) }

// IDKind is model.IDKind.
func IDKind(key string) string { return model.IDKind(key) }

// ParseProtocol is model.ParseProtocol.
func ParseProtocol(p string) (*int, error) { return model.ParseProtocol(p) }

// Classify is model.Classify.
func Classify(p Path) string { return model.Classify(p) }

// Verdict is model.Verdict.
func Verdict(paths []Path, timedOut bool) string { return model.Verdict(paths, timedOut) }

// AnnotateDiagnostics is model.AnnotateDiagnostics.
func AnnotateDiagnostics(src string, diags []QueryDiagnostic) []QueryDiagnostic {
	return model.AnnotateDiagnostics(src, diags)
}

// SecretFromString is model.SecretFromString.
func SecretFromString(v string) Secret { return model.SecretFromString(v) }

// SecretKey is model.SecretKey.
func SecretKey(name string) bool { return model.SecretKey(name) }

// RedactSecrets is model.RedactSecrets.
func RedactSecrets(v any) int { return model.RedactSecrets(v) }

// Generic is model.Generic.
func Generic(v any) (any, error) { return model.Generic(v) }

// SeverityRank is model.SeverityRank.
func SeverityRank(s string) int { return model.SeverityRank(s) }

// Exposed is model.Exposed.
func Exposed(result string) bool { return model.Exposed(result) }

// Potential is model.Potential.
func Potential(result string) bool { return model.Potential(result) }

// NewMeter is model.NewMeter.
func NewMeter(hook ProgressFunc, stage string, total int64, every time.Duration) *Meter {
	return model.NewMeter(hook, stage, total, every)
}

func processedAt(s ports.Snapshot) string {
	if s.ProcessedAt != "" {
		return s.ProcessedAt
	}
	return s.CreatedAt
}

// SnapshotContext builds the `context` block every result carries.
func SnapshotContext(networkID string, s *ports.Snapshot) ResultContext {
	c := ResultContext{NetworkID: networkID, State: "current"}
	if s == nil {
		return c
	}
	id := string(s.ID)
	c.SnapshotID = &id
	if t := processedAt(*s); t != "" {
		c.SnapshotTime = &t
	}
	if s.Predicted() {
		c.State = "predicted"
	}
	return c
}

// SnapshotID is the context's snapshot id, or "".
func SnapshotID(c ResultContext) string {
	if c.SnapshotID == nil {
		return ""
	}
	return *c.SnapshotID
}

// ProgressLine is model.ProgressLine.
func ProgressLine(stage string, done, total int64, elapsed time.Duration) string {
	return model.ProgressLine(stage, done, total, elapsed)
}
