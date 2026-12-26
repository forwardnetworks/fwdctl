package fwd

// The values the skills use, moved to package model (named here through modelport, its port). Every name stays exported here, as an alias or a wrapper, so the
// public surface does not move.

import "github.com/forwardnetworks/fwdctl/modelport"

// AreaCount is modelport.AreaCount.
type AreaCount = modelport.AreaCount

// CheckState is modelport.CheckState.
type CheckState = modelport.CheckState

// IsBad is modelport.IsBad.
func IsBad(status string) bool { return modelport.IsBad(status) }

// ACLRule is modelport.ACLRule.
type ACLRule = modelport.ACLRule

// FailureCategory is modelport.FailureCategory.
func FailureCategory(t string) string { return modelport.FailureCategory(t) }

// InProgress is modelport.InProgress.
func InProgress(state string) bool { return modelport.InProgress(state) }

// ProcessFailed is modelport.ProcessFailed.
func ProcessFailed(state string) bool { return modelport.ProcessFailed(state) }

// CollectorTask is modelport.CollectorTask.
type CollectorTask = modelport.CollectorTask

// OrgConfig is modelport.OrgConfig.
type OrgConfig = modelport.OrgConfig

// ErrGuardRefused is modelport.ErrGuardRefused.
var ErrGuardRefused = modelport.ErrGuardRefused

// IDKind is modelport.IDKind.
func IDKind(key string) string { return modelport.IDKind(key) }

// DraftConflict is modelport.DraftConflict.
type DraftConflict = modelport.DraftConflict

// PathQuery is modelport.PathQuery.
type PathQuery = modelport.PathQuery

// Hop is modelport.Hop.
type Hop = modelport.Hop

// Path is modelport.Path.
type Path = modelport.Path

// PathResult is modelport.PathResult.
type PathResult = modelport.PathResult

// ParseProtocol is modelport.ParseProtocol.
func ParseProtocol(p string) (*int, error) { return modelport.ParseProtocol(p) }

// Classify is modelport.Classify.
func Classify(p Path) string { return modelport.Classify(p) }

// Verdict is modelport.Verdict.
func Verdict(paths []Path, timedOut bool) string { return modelport.Verdict(paths, timedOut) }

// BulkOptions is modelport.BulkOptions.
type BulkOptions = modelport.BulkOptions

// ErrSnapshotNotReady is modelport.ErrSnapshotNotReady.
var ErrSnapshotNotReady = modelport.ErrSnapshotNotReady

// NQERun is modelport.NQERun.
type NQERun = modelport.NQERun

// QueryDiagnostic is modelport.QueryDiagnostic.
type QueryDiagnostic = modelport.QueryDiagnostic

// AnnotateDiagnostics is modelport.AnnotateDiagnostics.
func AnnotateDiagnostics(src string, diags []QueryDiagnostic) []QueryDiagnostic {
	return modelport.AnnotateDiagnostics(src, diags)
}

// Secret is modelport.Secret.
type Secret = modelport.Secret

// SecretFromString is modelport.SecretFromString.
func SecretFromString(v string) Secret { return modelport.SecretFromString(v) }

// SecretKey is modelport.SecretKey.
func SecretKey(name string) bool { return modelport.SecretKey(name) }

// RedactSecrets is modelport.RedactSecrets.
func RedactSecrets(v any) int { return modelport.RedactSecrets(v) }

// Generic is modelport.Generic.
func Generic(v any) (any, error) { return modelport.Generic(v) }

// SeverityRank is modelport.SeverityRank.
func SeverityRank(s string) int { return modelport.SeverityRank(s) }

// Exposed is modelport.Exposed.
func Exposed(result string) bool { return modelport.Exposed(result) }

// Potential is modelport.Potential.
func Potential(result string) bool { return modelport.Potential(result) }

// CVE is modelport.CVE.
type CVE = modelport.CVE

// HopACL is modelport.HopACL.
type HopACL = modelport.HopACL

// ACLDeviceChange is modelport.ACLDeviceChange.
type ACLDeviceChange = modelport.ACLDeviceChange

// ACLRuleChange is modelport.ACLRuleChange.
type ACLRuleChange = modelport.ACLRuleChange

// Regression is modelport.Regression.
type Regression = modelport.Regression

// Connectivity is modelport.Connectivity.
type Connectivity = modelport.Connectivity

// CVEDetail is modelport.CVEDetail.
type CVEDetail = modelport.CVEDetail

// CVEDetectionLogic is modelport.CVEDetectionLogic.
type CVEDetectionLogic = modelport.CVEDetectionLogic

// OrgQuery is modelport.OrgQuery.
type OrgQuery = modelport.OrgQuery

// OrgCommitInfo is modelport.OrgCommitInfo.
type OrgCommitInfo = modelport.OrgCommitInfo

// OrgDraft is modelport.OrgDraft.
type OrgDraft = modelport.OrgDraft

// Metrics is modelport.Metrics.
type Metrics = modelport.Metrics

// Exception is modelport.Exception.
type Exception = modelport.Exception

// MissingDevice is modelport.MissingDevice.
type MissingDevice = modelport.MissingDevice

// SNMPState is modelport.SNMPState.
type SNMPState = modelport.SNMPState

// LogScan is modelport.LogScan.
type LogScan = modelport.LogScan

// BulkCell is modelport.BulkCell.
type BulkCell = modelport.BulkCell

// CVEDevice is modelport.CVEDevice.
type CVEDevice = modelport.CVEDevice
