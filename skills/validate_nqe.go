package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/nqelint"
	"github.com/forwardnetworks/fwdctl/nqeschema"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const validateNQEName = "validate-nqe-query"

func init() { Register(validateNQEName, validateNQEQueryNamed) }

// validateNQEQueryNamed is validate-nqe-query; a saved query that was run by id is named, for its UI link. Inline text names nothing, and
// neither does a result that says the query was not run.
func validateNQEQueryNamed(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var ran bool
	r, err := validateNQEQuery(ctx, s, raw, &ran)
	var in struct {
		QueryID string `json:"query_id"`
	}
	if err == nil && ran && json.Unmarshal(raw, &in) == nil && in.QueryID != "" {
		r.Names = append(r.Names, model.UIRef{Kind: "nqe_query", IDs: map[string]string{"Q": in.QueryID}})
	}
	return r, err
}

type validateNQEInput struct {
	NetworkID string `json:"network_id"`
	Query     string `json:"query"`
	// QueryID and CommitID validate a SAVED library query instead of text: the query runs by id at that commit (empty is the head), and its source is read for the offline checks.
	QueryID    string         `json:"query_id"`
	CommitID   string         `json:"commit_id"`
	SnapshotID string         `json:"snapshot_id"`
	Parameters map[string]any `json:"parameters"`
	SampleRows int            `json:"sample_rows"`
	Offset     int            `json:"offset"`
	// SyntheticKind names a synthetic device kind (internet, intranet, l3vpn, adjacent-network, l2vpn): the query is also checked as the connections of that kind
	// (offline row type, vlan 0), and the rows are the connections Forward would generate. Nothing is saved or attached.
	SyntheticKind string `json:"synthetic_kind"`
}

const maxNQERows = 200

// validateNQEQuery sets *ran once Forward has run the query (it answered with rows or with diagnostics).
func validateNQEQuery(ctx context.Context, s session.Session, raw json.RawMessage, ran *bool) (result.Result, error) {
	var in validateNQEInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if (strings.TrimSpace(in.Query) == "") == (in.QueryID == "") {
		return result.Result{}, fmt.Errorf("%w: give exactly one of query (the text) and query_id (a saved library query, with an optional commit_id)", ErrInvalidInput)
	}
	if in.CommitID != "" && in.QueryID == "" {
		return result.Result{}, fmt.Errorf("%w: commit_id goes with query_id", ErrInvalidInput)
	}
	snap, err := resolveSnapshot(ctx, s, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	cx := modelport.SnapshotContext(in.NetworkID, snap)
	if !session.IsReady(snap) {
		return result.NewUnknown(validateNQEName, "No processed snapshot is available to run the query against", cx,
			[]string{"no processed snapshot; the query was not run"},
			result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	sid := session.SnapshotIDPtr(snap)
	sample := in.SampleRows
	if sample <= 0 {
		sample = 5
	}
	// Rows cost tokens (about 130 each), so the cap is modest; page with offset to read a larger result.
	sample = min(sample, maxNQERows)
	// a saved query runs by id; its source is read (best effort) so the offline checks and the diagnostics' source lines work on it too
	var savedNote string
	if in.QueryID != "" {
		src, found, serr := s.OrgQuerySourceByID(ctx, in.CommitID, in.QueryID)
		switch {
		case serr != nil:
			savedNote = "the saved query's source could not be read (" + serr.Error() + "), so the offline checks were skipped"
		case !found:
			savedNote = "Forward lists no source for that query id at that commit, so the offline checks were skipped"
		default:
			in.Query = src
		}
	}
	out, err := s.RunNQE(ctx, in.NetworkID, model.NQERun{Query: queryTextOrEmpty(in), QueryID: in.QueryID, CommitID: in.CommitID, Parameters: in.Parameters,
		SnapshotID: modelport.SnapshotID(cx), Limit: sample, Offset: in.Offset})
	if errors.Is(err, model.ErrSnapshotNotReady) {
		return result.NewUnknown(validateNQEName, "The snapshot became unavailable; the query was not run", cx,
			[]string{err.Error()}, result.Options{})
	}
	diags, msg, compileErr := session.QueryErrors(err)
	*ran = err == nil || compileErr
	if compileErr {
		diags = model.AnnotateDiagnostics(in.Query, diags)
		detail := map[string]any{"message": msg, "diagnostics": diags}
		if offline := nqelint.Lint(in.Query); len(offline) > 0 {
			detail["offline_lint"] = offline // the same query read by our own parser: syntax errors and deprecations, with 1-based positions
		}
		hints := schemaHints(in.Query)
		if len(hints) > 0 {
			detail["schema_hints"] = hints
		}
		reason := msg
		where := ""
		if len(diags) > 0 {
			if diags[0].Message != "" {
				reason = diags[0].Message
			}
			if diags[0].Line != nil && diags[0].Column != nil {
				where = fmt.Sprintf(" at line %d, column %d (0-based)", *diags[0].Line, *diags[0].Column)
			}
		}
		for _, h := range hints {
			if h.Kind == "unknown_enum_value" && len(h.Suggestion) > 0 {
				where += "; " + h.Text + " is not a value, did you mean " + strings.Split(h.Text, ".")[0] + "." + h.Suggestion[0] + "?"
				break
			}
		}
		// a hint (the form of a clause, the module path) is said in the finding, not only buried in the diagnostics: Forward's own, else the offline parser's for a syntax error
		hint := ""
		for _, d := range diags {
			if d.Hint != "" {
				hint = d.Hint
				break
			}
		}
		if hint == "" {
			for _, d := range nqelint.Lint(in.Query) {
				if d.Severity == "error" && d.Hint != "" {
					hint = d.Hint
					break
				}
			}
		}
		if hint != "" {
			where += ". " + hint
		}
		return result.Build(validateNQEName, result.Failed, "The query does not compile: "+reason+where,
			result.Deterministic, cx, result.Options{Evidence: []result.Evidence{
				result.NewEvidence(result.EvNQE, "runNqeQuery", sid, detail, fmt.Sprintf("%d diagnostic(s)", len(diags)))}})
	}
	if err != nil {
		return result.Result{}, err
	}
	var limits []string
	if savedNote != "" {
		limits = append(limits, savedNote)
	}
	if in.QueryID != "" {
		limits = append(limits, "validated the saved query "+in.QueryID+" at commit "+firstNonEmpty(in.CommitID, "head")+": it was run by id, not as text")
	}
	var synth []nqelint.Diagnostic
	if in.SyntheticKind != "" {
		var serr error
		if synth, serr = nqelint.CheckSyntheticRows(in.Query, in.SyntheticKind); serr != nil {
			return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, serr)
		}
		if !nqelint.CorporaPresent() {
			limits = append(limits, "the synthetic-device row check was NOT done: it needs the NQE data model, which this build does not carry (an official release build does); the query was only run")
		} else {
			limits = append(limits, "checked as the connections of a "+in.SyntheticKind+" node: this runs the unsaved source on the snapshot and checks its row type offline; Forward's own compute (which also catches a bad site name or empty subnets with discovery none) needs the query committed to the library")
		}
		for _, d := range synth {
			limits = append(limits, fmt.Sprintf("synthetic-device row problem at line %d: %s", d.Line, d.Message))
		}
	}
	for _, d := range nqelint.Lint(in.Query) {
		if d.Severity == "warning" {
			limits = append(limits, fmt.Sprintf("the query runs, but at line %d, column %d: %s", d.Line, d.Column, d.Message))
		}
	}
	for _, h := range schemaHints(in.Query) {
		if h.Kind == "discouraged_filter" {
			limits = append(limits, "the query runs, but "+h.Message)
		}
	}
	if out.PredictedSnapshot {
		limits = append(limits, "run against a predicted snapshot; some signals are empty there regardless of the network")
	}
	if out.Total == 0 {
		limits = append(limits, "the query returned zero rows; it may be correct and find nothing, or it may filter on the "+
			"wrong thing -- this skill cannot tell which")
		return result.NewUnknown(validateNQEName, "The query runs but returned no rows", cx, limits, result.Options{})
	}
	rows, _ := result.CapRow(out.Items, sample) // the paging omission below reports what this leaves out
	if len(rows) == 0 {
		limits = append(limits, fmt.Sprintf("offset %d is past the end of the %d rows", in.Offset, out.Total))
		return result.NewUnknown(validateNQEName, fmt.Sprintf("Offset %d is beyond the query's %d rows", in.Offset, out.Total), cx, limits, result.Options{})
	}
	var omitted []result.Omission
	if end := int64(in.Offset + len(rows)); in.Offset > 0 || end < out.Total {
		next := ""
		if end < out.Total {
			next = fmt.Sprintf("Page with offset=%d (sample_rows up to %d)", end, maxNQERows)
		}
		omitted = append(omitted, result.Omission{What: "rows", Total: int(out.Total), Shown: len(rows), From: in.Offset, Paged: true, Next: next})
	}
	sizes, sizeLimits := nqeFieldSizes(out.Items, in.Offset)
	limits = append(limits, sizeLimits...)
	status, finding := result.OK, fmt.Sprintf("The query runs and returned %d row(s)", out.Total)
	if int64(len(rows)) < out.Total {
		finding += fmt.Sprintf(" (%d shown from offset %d; page with offset, at most %d a call)", len(rows), in.Offset, maxNQERows)
	}
	if len(synth) > 0 {
		status, finding = result.Failed, fmt.Sprintf("The query runs and returned %d row(s), but they are not valid %s connections: %s", out.Total, in.SyntheticKind, synth[0].Message)
	}
	return result.Build(validateNQEName, status, finding,
		result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted, NextActions: []string{"check-network-compliance"},
			Evidence: []result.Evidence{result.NewEvidence(result.EvNQE, "runNqeQuery", sid,
				map[string]any{"rows": out.Total, "offset": in.Offset, "sample": session.Records(rows), "field_sizes": sizes}, fmt.Sprintf("%d row(s)", out.Total))}})
}

// schemaHints runs the static schema check. A schema that cannot load is not the query's problem, so it
// yields no hints rather than an error.
func schemaHints(query string) []nqeschema.Finding {
	m, err := nqeschema.Load()
	if err != nil {
		return nil
	}
	return m.Check(query)
}

// nqeFieldLimit is Forward's cap on one record field ("Record field 'X' max size exceeded: Max size is 1,000,000").
const nqeFieldLimit = 1000000

type nqeFieldSize struct {
	Field     string `json:"field"`
	MaxBytes  int    `json:"max_bytes"`
	Row       int    `json:"row"`
	Headroom  int    `json:"headroom_bytes"`
	PctOfCap  int    `json:"percent_of_limit"`
	RowsSized int    `json:"rows_sized"`
}

// nqeFieldSizes measures each record field over the rows the run returned: the largest encoded size per field, the row it was in (0-based, in the whole result) and the room left under
// Forward's 1,000,000-byte field limit. It sees only the returned rows, and the encoding is the JSON Forward sent, not necessarily Forward's own size measure, so it is an estimate; a field over
// 50% of the limit is flagged. Only the five largest fields are listed.
func nqeFieldSizes(items []domain.NQERecord, offset int) ([]nqeFieldSize, []string) {
	best := map[string]*nqeFieldSize{}
	for i, it := range items {
		for k, v := range it {
			f := best[k]
			if f == nil {
				f = &nqeFieldSize{Field: k}
				best[k] = f
			}
			f.RowsSized++
			if len(v) > f.MaxBytes {
				f.MaxBytes, f.Row = len(v), offset+i
			}
		}
	}
	out := make([]nqeFieldSize, 0, len(best))
	for _, f := range best {
		f.Headroom = nqeFieldLimit - f.MaxBytes
		f.PctOfCap = f.MaxBytes * 100 / nqeFieldLimit
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MaxBytes != out[j].MaxBytes {
			return out[i].MaxBytes > out[j].MaxBytes
		}
		return out[i].Field < out[j].Field
	})
	shown, _ := result.CapRow(out, 5)
	var limits []string
	for _, f := range shown {
		if f.PctOfCap >= 50 {
			limits = append(limits, fmt.Sprintf("record field %q reaches %d bytes (%d%% of Forward's 1,000,000-byte limit) in row %d of the returned rows; a larger device or snapshot can push it over and fail the whole query. Bound the list that builds it", f.Field, f.MaxBytes, f.PctOfCap, f.Row))
		}
	}
	if len(shown) > 0 {
		limits = append(limits, "field sizes are measured on the returned rows only, as the JSON Forward sent, so they are an estimate; rows not returned (sample_rows, offset) are not measured")
	}
	return shown, limits
}

// queryTextOrEmpty is the text to send: none for a saved query (it runs by id, and in.Query then holds only its source for the offline checks).
func queryTextOrEmpty(in validateNQEInput) string {
	if in.QueryID != "" {
		return ""
	}
	return in.Query
}
