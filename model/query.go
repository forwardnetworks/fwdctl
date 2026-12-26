package model

import (
	"errors"
	"strings"
)

// ErrSnapshotNotReady means no rows were returned because the snapshot is not usable. It is NOT zero
// rows and must never be reported as a pass.
var ErrSnapshotNotReady = errors.New("snapshot is not ready; no results were returned")

// NQERun is one NQE query.
type NQERun struct {
	Query, QueryID string
	// CommitID pins a saved query (QueryID) to a commit of the library; empty is the head.
	CommitID   string
	Parameters map[string]any
	SnapshotID string
	Limit      int
	Offset     int
}

// QueryDiagnostic is one compile/type error Forward reported, with its 0-based position.
type QueryDiagnostic struct {
	Message string `json:"message"`
	Line    *int32 `json:"line"`
	Column  *int32 `json:"column"`
	// SourceLine is the query's own text on the diagnostic's line, and Hint what Forward's short message leaves out; both are added by AnnotateDiagnostics.
	SourceLine string `json:"source_line,omitempty"`
	Hint       string `json:"hint,omitempty"`
}

// AnnotateDiagnostics adds to each diagnostic the line of src it points at, and, for the messages that say too little, what they mean. Forward's "Invalid module path" names
// neither the path nor the reason; the line shows the import it stopped at. Line and Column are Forward's, which count from 0 (the query's first line is 0).
func AnnotateDiagnostics(src string, diags []QueryDiagnostic) []QueryDiagnostic {
	lines := strings.Split(src, "\n")
	for i := range diags {
		d := &diags[i]
		if d.Line != nil {
			for _, idx := range []int{int(*d.Line), int(*d.Line) - 1} { // Forward counts from 0; tolerate 1-based
				if idx >= 0 && idx < len(lines) && strings.TrimSpace(lines[idx]) != "" {
					d.SourceLine = strings.TrimSpace(lines[idx])
					break
				}
			}
		}
		if strings.HasPrefix(d.Message, "missing 'as'") && (strings.Contains(d.SourceLine, "group ") || strings.HasPrefix(strings.TrimSpace(d.SourceLine), "group")) {
			d.Hint = "NQE's group clause names both the group and the key: `group <expr> as <name> by <key> as <keyName>`, for example `group i as g by i.name as k`; then g is the list of items and k the key"
		}
		if strings.HasPrefix(d.Message, "Invalid module path") {
			d.Hint = "Forward found no module at the path in source_line (it does not say whether the path is misspelled or the module is out of reach of this query). Check the path against the library (fwdctl nqe export writes the exact paths), and that the running login can read that module; `fwdctl nqe bundle` resolves the same import locally."
		}
	}
	return diags
}

// NQEMeta is what a run knew about itself beyond its rows: the execution Forward gave it (async runs), its outcome and timing, and, for a run that failed,
// the HTTP status and the diagnostics Forward returned, so a caller can tell a transport or capacity failure (HTTP 503) from an outcome of the query itself.
type NQEMeta struct {
	Mode            string `json:"mode"` // sync | async
	ExecutionKey    string `json:"execution_key,omitempty"`
	Status          string `json:"status,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
	CompletionType  string `json:"completion_type,omitempty"`
	MillisExecuting *int64 `json:"millis_executing,omitempty"`
	RowsProduced    *int64 `json:"rows_produced,omitempty"`
	// LikelyCached says the wall time was far below the execution time Forward recorded: the result was served from its cache, so the timing is not a cold measurement.
	LikelyCached bool `json:"likely_cached,omitempty"`
	// QueuedMillis is measured by this client: the time from submitting the execution to the first status that was no longer waiting (EXECUTING or done). It covers Forward's queue and analysis wait,
	// to the granularity of the poll (about a second); the wall time minus MillisExecuting minus this is transfer and polling.
	QueuedMillis *int64 `json:"queued_millis,omitempty"`
	// EstimatedTotalBytes is, for one page of a larger result, the size the whole result would be as text (extrapolated from the page), so a job can choose to page before paying for the full run.
	EstimatedTotalBytes *int64 `json:"estimated_total_bytes,omitempty"`
	// Note is advice about this run, for example that a failure came from Forward's cache.
	Note string `json:"note,omitempty"`
	// Attempts is how many times the run was tried when --retry-transient allowed more than one; TransportClean is false when a retry was needed (a Forward restart or a gateway failure).
	Attempts       int               `json:"attempts,omitempty"`
	TransportClean *bool             `json:"transport_clean,omitempty"`
	HTTPStatus     int               `json:"http_status,omitempty"`
	Diagnostics    []QueryDiagnostic `json:"diagnostics"`
	Error          string            `json:"error,omitempty"`
}
