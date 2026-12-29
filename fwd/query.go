package fwd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/forwardnetworks/fwdctl/session"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

// DefaultNQELimit is the row cap for one NQE run.
const DefaultNQELimit = 200

// RunNQE runs a query against a processed snapshot. It refuses (ErrSnapshotNotReady) to run against an
// unprocessed one, so an unready snapshot can never surface as an empty result, and it maps Forward's own
// not-ready refusal the same way. PredictedSnapshot marks results read from a Predict snapshot, where an
// empty result means nothing.
func (s *Session) RunNQE(ctx context.Context, networkID string, r NQERun) (NQEOutcome, error) {
	if (r.Query == "") == (r.QueryID == "") {
		return NQEOutcome{}, errors.New("pass exactly one of query or queryId")
	}
	snap, err := s.Snapshot(ctx, networkID, r.SnapshotID)
	if err != nil {
		return NQEOutcome{}, err
	}
	if !IsReady(snap) {
		return NQEOutcome{}, fmt.Errorf("snapshot %s is %s: %w", r.SnapshotID, StateOf(snap), ErrSnapshotNotReady)
	}
	limit := r.Limit
	if limit <= 0 {
		limit = DefaultNQELimit
	}
	lim := int32(limit)
	var items []ports.NQERecord
	var total int64
	// The default is asynchronous: how long a query runs, and how much it returns, cannot be known before it runs, and an execution polled to completion holds no connection open (no gateway
	// stream timeout, no HTTP limit), is cached by Forward, and is easier on the server. It costs a few hundred milliseconds of polling on a small query. FORWARD_NQE_MODE=sync keeps the
	// one-request form; "syncfirst" is the older behaviour (synchronous, asynchronous only when the HTTP timeout cuts it off). A Forward that does not serve the execution API is read synchronously.
	mode := strings.ToLower(s.NQEMode)
	runSync := func() ([]ports.NQERecord, int64, error) {
		res, _, err := s.Client.NQE.Run(ctx, networkID, r.SnapshotID, ports.NQEQueryRequest{
			Query: r.Query, QueryID: r.QueryID, CommitID: r.CommitID, Parameters: r.Parameters,
			Options: nqeOptions(&lim, r.Offset),
		})
		if err != nil {
			return nil, 0, err
		}
		return res.Items, res.TotalNumItems, nil
	}
	switch mode {
	case "sync":
		items, total, err = runSync()
	case "syncfirst":
		items, total, err = runSync()
		if err != nil && isClientTimeout(err) {
			// the synchronous request was cut off by the HTTP timeout: run it as an asynchronous execution (served from Forward's cache if the first attempt finished meanwhile)
			items, total, err = s.runNQEPageAsync(ctx, networkID, r, limit)
		}
	default: // "", "auto", "async"
		items, total, err = s.runNQEPageAsync(ctx, networkID, r, limit)
		if err != nil && mode != "async" && errors.Is(err, ports.ErrEndpointNotServed) {
			items, total, err = runSync()
		}
	}
	if err != nil {
		// Forward refuses NQE on a snapshot it cannot read; the SDK classifies every such refusal, on any route.
		// None of them is zero rows.
		if errors.Is(err, ports.ErrSnapshotNotProcessed) || errors.Is(err, ports.ErrSnapshotProcessingFailed) ||
			errors.Is(err, ports.ErrNoSnapshots) {
			return NQEOutcome{}, fmt.Errorf("snapshot %s: %w: %v", r.SnapshotID, ErrSnapshotNotReady, err)
		}
		return NQEOutcome{}, err
	}
	out := NQEOutcome{Items: items, Total: total, PredictedSnapshot: IsPredicted(snap)}
	if out.Total < int64(len(out.Items)) {
		out.Total = int64(len(out.Items))
	}
	out.Truncated = out.Total > int64(len(out.Items))
	s.Annotate(intp(len(out.Items)), out.Truncated)
	return out, nil
}

func nqeOptions(limit *int32, offset int) *ports.NQEOptions {
	o := &ports.NQEOptions{Limit: limit}
	if offset > 0 {
		off := int32(offset)
		o.Offset = &off
	}
	return o
}

// DiffNQE compares a committed (library) query's results across two snapshots. Only committed queries can be
// diffed; Forward has no route to diff ad-hoc query text.
func (s *Session) DiffNQE(ctx context.Context, beforeID, afterID, queryID, commitID string, limit int32) (NQEDiff, error) {
	req := ports.NQEDiffRequest{QueryID: queryID, CommitID: commitID}
	if limit > 0 {
		req.Options = &ports.NQEOptions{Limit: &limit}
	}
	res, _, err := s.Client.NQE.Diff(ctx, beforeID, afterID, req)
	if err != nil {
		return NQEDiff{}, err
	}
	s.Annotate(intp(len(res.Rows)), int32(len(res.Rows)) < res.TotalNumRows)
	return NQEDiff{Rows: res.Rows, Total: res.TotalNumRows}, nil
}

// NQELibrary lists the committed NQE queries, optionally under one directory.
func (s *Session) NQELibrary(ctx context.Context, dir string) ([]ports.NQEQuery, error) {
	qs, _, err := s.Client.NQE.ListQueries(ctx, dir)
	if err == nil {
		s.Annotate(intp(len(qs)), false)
	}
	return qs, err
}

// NQEOutcome is session.NQEOutcome.
type NQEOutcome = session.NQEOutcome

// NQEDiff is session.NQEDiff.
type NQEDiff = session.NQEDiff

// QueryErrors is session.QueryErrors.
func QueryErrors(err error) (diags []QueryDiagnostic, message string, ok bool) {
	return session.QueryErrors(err)
}

// Records is session.Records.
func Records(items []ports.NQERecord) []map[string]any { return session.Records(items) }
