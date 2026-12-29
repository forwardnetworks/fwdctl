package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/nqelint"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const editNQEQueryName = "edit-nqe-query"

func init() { Register(editNQEQueryName, editNQEQuery) }

// maxQuerySource and maxChangesSource are THIS SKILL's own bounds on what one call sends, not Forward's limit (which is not known here: Forward refuses a
// source it will not take, with its own error). A real library holds a query with a multi-megabyte embedded data table, so the per-source bound is 8 MiB;
// the total bound keeps this program's own memory (the sources and the result's before and after) in check.
const (
	maxQuerySource   = 8 << 20
	maxChangesSource = 32 << 20
)

type editNQEQueryInput struct {
	Path    string `json:"path"`
	Source  string `json:"source"`
	Message string `json:"message"`
	Delete  bool   `json:"delete"`
	// CreateDirectory creates the enclosing directories that do not exist yet, in the same commit as the query.
	CreateDirectory bool `json:"create_directory"`
	Apply           bool `json:"apply"`
	// Changes replaces path/source/delete: several queries committed together in one commit (modules that import each other). message is the commit title.
	Changes []nqeChange `json:"changes"`
	// BasisCommitID is the library head the edits were made against; the plan and the apply refuse if the head is another commit.
	BasisCommitID string `json:"basis_commit_id"`
	// Typecheck stages the changes as drafts, has Forward type them and every importer, and restores the drafts.
	Typecheck bool `json:"typecheck"`
	// OfflineCheck says which schema the offline check uses: "embedded" (default, this build's), "org" (the organization's live schema,
	// the way `nqe lint --org` does) or "skip" (only with changes and typecheck: Forward's own check is then the gate).
	OfflineCheck string `json:"offline_check"`
	// Features turns NQE feature flags on for the offline check (fwdctl nqe features lists them): fields such as device.securityPolicy exist only behind a flag.
	Features   []string `json:"features"`
	SnapshotID string   `json:"snapshot_id"`
	// AcknowledgeNewErrors lets a multi-query commit go ahead although Forward's typecheck finds new errors, for code written for a newer release than the
	// organization runs. It lists the EXACT new errors expected, each "path: message", as the dry run prints them; the commit proceeds only when Forward's new
	// errors are exactly this list (a different, extra or missing error refuses it). Needs changes and typecheck: true. It never overrides "unauthorized".
	AcknowledgeNewErrors []string `json:"acknowledge_new_errors"`
	// DiscardDraft drops the caller's own uncommitted draft at exactly path (nothing else; nothing committed changes).
	DiscardDraft bool `json:"discard_draft"`
	// NetworkID is not declared any more (the library is organization-wide); Run drops it, so an older caller that still sends it works.
	NetworkID string `json:"network_id"`
}

// missingParents lists the enclosing directories of path (root excluded, parents first) that no committed query lives under. A library directory exists
// only while a committed query is under it, so these do not exist.
func missingParents(path string, known map[string]int) []string {
	var out []string
	for i := 1; i < len(path); i++ {
		if path[i] == '/' {
			if d := path[:i+1]; known[d] == 0 {
				out = append(out, d)
			}
		}
	}
	return out
}

// editNQEQuery saves a query to the organization's NQE library (or removes one) and commits it, so it can be run by path or id. It
// refuses source that does not pass the offline check, reads what is there first so the dry run and the undo are exact, and reads the
// library back after writing to prove the commit holds what was sent.
func editNQEQuery(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in editNQEQueryInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	switch {
	case in.OfflineCheck == "", in.OfflineCheck == "embedded", in.OfflineCheck == "org", in.OfflineCheck == "skip", strings.HasPrefix(in.OfflineCheck, "features:") && len(in.OfflineCheck) > len("features:"):
	default:
		return result.Result{}, fmt.Errorf("%w: offline_check is embedded, org, skip or features:FLAG[,FLAG] (fwdctl nqe features lists the flags)", ErrInvalidInput)
	}
	if in.OfflineCheck == "skip" && !(len(in.Changes) > 0 && in.Typecheck) {
		return result.Result{}, fmt.Errorf("%w: offline_check skip needs changes with typecheck: true, so that Forward's own check is the gate (an unchecked save is never offered)", ErrInvalidInput)
	}
	if len(in.AcknowledgeNewErrors) > 0 && !(len(in.Changes) > 0 && in.Typecheck) {
		return result.Result{}, fmt.Errorf("%w: acknowledge_new_errors needs changes with typecheck: true (it acknowledges the errors Forward's typecheck finds); a single-query save has no typecheck to acknowledge", ErrInvalidInput)
	}
	if len(in.AcknowledgeNewErrors) > 200 {
		return result.Result{}, fmt.Errorf("%w: acknowledge_new_errors lists at most 200 errors", ErrInvalidInput)
	}
	if len(in.Changes) > 0 {
		return editNQEQueries(ctx, s, in)
	}
	if in.BasisCommitID != "" || in.Typecheck || in.SnapshotID != "" {
		return result.Result{}, fmt.Errorf("%w: basis_commit_id, typecheck and snapshot_id belong to changes (a multi-query commit)", ErrInvalidInput)
	}
	in.Path = strings.TrimSpace(in.Path)
	if in.Path == "" || !strings.HasPrefix(in.Path, "/") || strings.Contains(in.Path, "..") || len(in.Path) > 300 || strings.HasSuffix(in.Path, "/") {
		return result.Result{}, fmt.Errorf("%w: path is required and is the query's path in the library, starting with / (for example /Team/BGP neighbors down); a query at the root is /Name", ErrInvalidInput)
	}
	if in.DiscardDraft {
		if in.Delete || in.CreateDirectory || in.Source != "" {
			return result.Result{}, fmt.Errorf("%w: discard_draft takes only path (and apply)", ErrInvalidInput)
		}
		return discardNQEDraft(ctx, s, in)
	}
	if in.Delete && in.CreateDirectory {
		return result.Result{}, fmt.Errorf("%w: create_directory applies to saving a query", ErrInvalidInput)
	}
	if in.Delete && in.Source != "" {
		return result.Result{}, fmt.Errorf("%w: delete takes no source", ErrInvalidInput)
	}
	if !in.Delete && strings.TrimSpace(in.Source) == "" {
		return result.Result{}, fmt.Errorf("%w: source is required (or set delete to remove the query)", ErrInvalidInput)
	}
	if len(in.Source) > maxQuerySource {
		return result.Result{}, fmt.Errorf("%w: source is %d bytes; this skill sends at most %d (its own bound, not Forward's: Forward refuses a source it will not take with its own error)", ErrInvalidInput, len(in.Source), maxQuerySource)
	}
	cx := result.Context{Scope: "account", State: "current"}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	next := []string{"validate-nqe-query", "find-nqe-query"}
	schemaNote, deprecated := "", ""
	if !in.Delete {
		var errs []map[string]any
		diags, schemaUsed, lerr := lintWithSchema(ctx, s, in.OfflineCheck, in.Source)
		if lerr != nil {
			return result.Result{}, lerr
		}
		for _, d := range diags {
			if d.Severity == "error" {
				e := map[string]any{"line": d.Line, "column": d.Column, "message": d.Message}
				if d.Hint != "" {
					e["hint"] = d.Hint
				}
				errs = append(errs, e)
			}
		}
		// a deprecated construct still saves and runs, and Forward's UI warns about it after the save (G24): say so before the save, where it is decided
		if notes := nqelint.DeprecationNotes(diags); len(notes) > 0 {
			deprecated = fmt.Sprintf("the query uses %d deprecated construct(s) that Forward's UI warns about: %s. It still saves and runs; replace them (fwdctl nqe lint shows each with its position and fix)",
				len(notes), strings.Join(notes, "; "))
		}
		if !nqelint.Available() {
			schemaNote = "the offline check was NOT done: this build does not have the NQE authoring tools (an official release build does)"
		} else if schemaUsed != "embedded" {
			schemaNote = "offline check used the " + schemaUsed + " schema"
		}
		if len(errs) > 0 {
			return result.Build(editNQEQueryName, result.Failed, fmt.Sprintf("The query does not pass the offline check (%d error(s)); it was not saved", len(errs)),
				result.Deterministic, cx, result.Options{Mode: mode, NextActions: []string{"author-nqe-query"},
					Evidence: []result.Evidence{result.NewEvidence(result.EvState, "nqelint", nil, map[string]any{"path": in.Path, "errors": errs}, "")},
					Limits: []string{"nothing was changed; fix the errors (fwdctl nqe lint shows them with positions) and run again",
						"if an error is `Record does not have field` for a field Forward accepts (a data file or custom collection under network.extensions, device.services behind its flag, virtual*, or device.securityPolicy, which exists only where the security-rules org property NQE_SECURITY_RULES_PANOS or NQE_SECURITY_RULES_FORTIOS is on: on by default from 26.12, experimental and off by default through 26.11), the default offline schema lacks it: the embedded schema is the product data model of this fwdctl release (security rules included from 26.10), and anything an organization adds, or a newer or older build, only its own live schema has. Run again with offline_check: org (this organization's own schema) or offline_check: features:<FLAG> (fwdctl nqe features lists the NQE feature flags)"}})
		}
	}
	prior, err := s.OrgQuery(ctx, in.Path)
	if err != nil {
		return result.Result{}, fmt.Errorf("reading the library failed, nothing was changed: %w", err)
	}
	priorSrc := ""
	if prior != nil {
		priorSrc = prior.Source
	}
	var newDirs []string
	if !in.Delete && prior == nil {
		known, err := s.OrgDirectoriesWithQueries(ctx)
		if err != nil {
			return result.Result{}, fmt.Errorf("reading the library failed, nothing was changed: %w", err)
		}
		newDirs = missingParents(in.Path, known)
		if len(newDirs) > 0 && !in.CreateDirectory {
			return result.Build(editNQEQueryName, result.Failed, fmt.Sprintf("The enclosing directory %s does not exist, so saving %s would be refused (409)", newDirs[len(newDirs)-1], in.Path), result.Deterministic, cx, result.Options{Mode: mode, NextActions: []string{"find-nqe-query"},
				Evidence: []result.Evidence{result.NewEvidence(result.EvState, "orgQuery", nil, map[string]any{"path": in.Path, "missing_directories": newDirs}, "")},
				Limits: []string{"the library holds no query under " + strings.Join(newDirs, ", ") + "; a library directory exists only while a committed query is in it, and a query must sit in an existing one (the root / always exists; Forward-owned roots such as /Security and /L3 and the organization's own folders do)",
					"to create the missing director" + map[bool]string{true: "ies", false: "y"}[len(newDirs) > 1] + " with the query run again with create_directory: true; to save at the root use /" + in.Path[strings.LastIndex(in.Path, "/")+1:] + "; nothing was changed"}})
		}
	}
	ev := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"path": in.Path, "existed": prior != nil, "mode": mode}
		if len(newDirs) > 0 {
			d["creates_directories"] = newDirs
		}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, "orgQuery", nil, d, "")}
	}
	switch {
	case in.Delete && prior == nil:
		return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("The library has no query at %s; nothing to delete", in.Path), result.Deterministic, cx,
			result.Options{Mode: mode, Evidence: ev(nil), NextActions: next})
	case !in.Delete && prior != nil && strings.TrimSpace(prior.Source) == strings.TrimSpace(in.Source):
		return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("The query at %s already has that source; nothing to change", in.Path), result.Deterministic, cx,
			result.Options{Mode: mode, Evidence: ev(nil), NextActions: next})
	}
	action, undo := "save_query", ""
	switch {
	case in.Delete:
		action = "delete_query"
		undo = fmt.Sprintf("run edit-nqe-query again with path %q and the prior source (it is in this change's before) and apply=true", in.Path)
	case prior == nil:
		undo = fmt.Sprintf("run edit-nqe-query with path %q, delete=true and apply=true", in.Path)
	default:
		undo = fmt.Sprintf("run edit-nqe-query again with path %q and the prior source (this change's before) and apply=true", in.Path)
	}
	ch := result.Change{Action: action, Target: "library query " + in.Path, Before: priorSrc, After: in.Source, Reversible: true, Undo: undo}
	changes := []result.Change{ch}
	if len(newDirs) > 0 {
		// undo order: the query first, then each directory deepest first
		ch.Undo += "; the directories this change created go with the query (a library directory exists only while a committed query is in it)"
		changes = []result.Change{ch}
		for _, d := range newDirs {
			changes = append(changes, result.Change{Action: "create_directory", Target: "library directory " + d, Before: "", After: d, Reversible: true,
				Undo: "undone with the query: the directory is removed when its last query is deleted"})
		}
	}
	title := strings.TrimSpace(in.Message)
	if title == "" {
		title = map[bool]string{true: "Remove ", false: "Save "}[in.Delete] + in.Path
	}
	what := map[bool]string{true: "delete", false: map[bool]string{true: "replace", false: "add"}[prior != nil]}[in.Delete]
	if !in.Apply {
		return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("Dry run: would %s the library query at %s and commit it. Nothing was changed; run again with apply=true to make it", what, in.Path),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: changes, Evidence: ev(nil), NextActions: next,
				Limits: withNote(withNote([]string{"the commit is visible to everyone in the organization; the offline check proves the query parses and type-checks, not that it returns what you want (validate-nqe-query runs it)"}, schemaNote), deprecated)})
	}
	if in.Delete {
		err = s.DeleteOrgQuery(ctx, in.Path, title, "")
	} else if len(newDirs) > 0 {
		err = s.SaveOrgQueryInNewDirectories(ctx, newDirs, in.Path, in.Source, title, "")
	} else {
		err = s.SaveOrgQuery(ctx, in.Path, in.Source, title, "")
	}
	if err != nil {
		return result.Result{}, fmt.Errorf("the %s failed: %w", what, err)
	}
	for i := range changes {
		changes[i].Applied = true
	}
	ch.Applied = true
	now, err := s.OrgQuery(ctx, in.Path)
	if err != nil {
		return result.Result{}, fmt.Errorf("the library accepted the commit but reading it back failed, so it is not proven: %w", err)
	}
	held := (in.Delete && now == nil) || (!in.Delete && now != nil && strings.TrimSpace(now.Source) == strings.TrimSpace(in.Source))
	if !held {
		return result.Build(editNQEQueryName, result.Failed, fmt.Sprintf("The commit was accepted but the library at %s does not hold the requested state", in.Path), result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: changes, Evidence: ev(map[string]any{"held": false}),
				Limits: []string{"read the library to see what it holds; the change may need undoing"}})
	}
	queryID := ""
	if now != nil {
		queryID = now.QueryID
	}
	r, err := result.Build(editNQEQueryName, result.OK, fmt.Sprintf("Committed: %s the library query at %s", what, in.Path), result.Deterministic, cx,
		result.Options{Mode: result.ModeApplied, Changes: changes, Evidence: ev(map[string]any{"held": true, "query_id": queryID}), NextActions: next, Limits: withNote(nil, deprecated)})
	if err == nil && !in.Delete && queryID != "" {
		// the saved query is named, for its UI link
		r.Names = append(r.Names, model.UIRef{Kind: "nqe_query", IDs: map[string]string{"Q": queryID}})
	}
	return r, err
}

func dirEv(d map[string]any) []result.Evidence {
	return []result.Evidence{result.NewEvidence(result.EvState, "orgQuery", nil, d, "")}
}

// discardNQEDraft drops the login's own uncommitted draft at one exact path, which is how a stray draft left in the NQE editor is removed. It never touches what is committed
// and never discards more than that one path. The draft's source is recorded in before so the discard can be undone by saving it again.
func discardNQEDraft(ctx context.Context, s session.Session, in editNQEQueryInput) (result.Result, error) {
	cx := result.Context{Scope: "account", State: "current"}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	d, err := s.DraftAt(ctx, in.Path)
	if err != nil {
		return result.Result{}, err
	}
	if d == nil {
		return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("You have no uncommitted draft at %s; nothing to discard", in.Path), result.Deterministic, cx,
			result.Options{Mode: mode, Limits: []string{"the NQE workspace of this login was read (ListDrafts); a path with no draft is left as it is"},
				Evidence: []result.Evidence{result.NewEvidence(result.EvState, "nqeDrafts", nil, map[string]any{"path": in.Path, "draft": nil}, "")}})
	}
	before := map[string]any{"draft": d.Type, "path": in.Path}
	if d.Source != "" {
		before["source"] = d.Source
	}
	ch := result.Change{Action: "discard_draft", Target: "uncommitted " + strings.ToLower(strings.TrimPrefix(d.Type, "QUERY_")) + " at " + in.Path, Before: before, Reversible: d.Source != "",
		Undo: "save the source in before again with edit-nqe-query (path and source)"}
	if d.Source == "" {
		ch.Undo = "none: Forward returned no source for the draft, so it cannot be restored"
	}
	limits := []string{"only your own uncommitted draft at exactly this path is dropped; what is committed in the library is not touched, and no other path is discarded",
		"the draft may be someone else's work if the login is shared (a team login): check before applying"}
	ev := []result.Evidence{result.NewEvidence(result.EvState, "nqeDrafts", nil, map[string]any{"path": in.Path, "draft": d.Type}, "")}
	if !in.Apply {
		return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("Dry run: would discard your uncommitted %s at %s. Nothing was changed; run again with apply=true", strings.ToLower(strings.TrimPrefix(d.Type, "QUERY_")), in.Path),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Limits: limits, Evidence: ev})
	}
	if err := s.DiscardOrgDraft(ctx, in.Path); err != nil {
		return result.Result{}, fmt.Errorf("the discard failed, nothing is known to have changed: %w", err)
	}
	ch.Applied = true
	if left, rerr := s.DraftAt(ctx, in.Path); rerr != nil {
		return result.Result{}, fmt.Errorf("the discard was sent but reading your drafts back failed, so it is not proven: %w", rerr)
	} else if left != nil {
		return result.Build(editNQEQueryName, result.Failed, fmt.Sprintf("Forward accepted the discard but a draft is still listed at %s", in.Path), result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, Evidence: ev})
	}
	return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("Discarded your uncommitted %s at %s (read back: gone)", strings.ToLower(strings.TrimPrefix(d.Type, "QUERY_")), in.Path),
		result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, Evidence: ev})
}

// orgLintMu serialises checks against the organization's schema: the checker's schema is process-wide, so it is set, used and reset
// under one lock. Other offline checks in the same process run outside it and could see the organization's schema for that moment.
var orgLintMu sync.Mutex

// lintWithSchema runs the offline check with the schema the caller asked for and says which one it used. skip returns no diagnostics.
func lintWithSchema(ctx context.Context, s session.Session, mode, src string) ([]nqelint.Diagnostic, string, error) {
	switch mode {
	case "skip":
		return nil, "skipped", nil
	case "org":
		raw, err := s.NQESchema(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("offline_check org: could not read the organization's schema (use embedded or skip): %w", err)
		}
		orgLintMu.Lock()
		defer orgLintMu.Unlock()
		if _, _, err := nqelint.UseOrgSchema(raw); err != nil {
			return nil, "", fmt.Errorf("offline_check org: could not use the organization's schema: %w", err)
		}
		defer nqelint.ResetOrgSchema()
		return nqelint.Lint(src), "organization's", nil
	}
	if flags, ok := strings.CutPrefix(mode, "features:"); ok {
		features := strings.Split(flags, ",")
		orgLintMu.Lock()
		defer orgLintMu.Unlock()
		if err := nqelint.SetFeatures(features); err != nil {
			return nil, "", fmt.Errorf("%w: features: %v", ErrInvalidInput, err)
		}
		defer nqelint.ResetFeatures()
		return nqelint.Lint(src), "embedded with features " + strings.Join(features, ","), nil
	}
	return nqelint.Lint(src), "embedded", nil
}

// withNote appends a limit when note is not empty.
func withNote(limits []string, note string) []string {
	if note == "" {
		return limits
	}
	return append(limits, note)
}
