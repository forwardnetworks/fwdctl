package skills

import (
	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const maxQueryChanges = 25

// typecheckBatchHint is the batch size above which a typecheck is said to be slow (a live run of 25 took over 10 minutes).
const typecheckBatchHint = 10

type nqeChange struct {
	Path   string `json:"path"`
	Source string `json:"source"`
}

// editNQEQueries changes several library queries in ONE commit (modules that import each other change together). The dry run lints every changed
// source offline and compares it with what is committed; with typecheck it also stages the changes as drafts and has Forward type every changed query
// and every query that imports one, then restores the drafts. Apply refuses if the library head moved since basis_commit_id (or since the plan was read),
// commits all paths together, reads each back, and returns the previous and the new commit id.
func editNQEQueries(ctx context.Context, s session.Session, in editNQEQueryInput) (result.Result, error) {
	cx := result.Context{Scope: "account", State: "current"}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	if in.Path != "" || in.Source != "" || in.Delete {
		return result.Result{}, fmt.Errorf("%w: changes replaces path, source and delete; give one or the other (create_directory does go with changes)", ErrInvalidInput)
	}
	if len(in.Changes) > maxQueryChanges {
		return result.Result{}, fmt.Errorf("%w: at most %d changed queries per commit. For more, send them in several calls, in order: each commit moves the library head, so give the next call basis_commit_id = the commit_id the previous result returned (queries that import one another go in the same call)", ErrInvalidInput, maxQueryChanges)
	}
	seen := map[string]bool{}
	total := 0
	for i := range in.Changes {
		c := &in.Changes[i]
		c.Path = strings.TrimSpace(c.Path)
		if c.Path == "" || !strings.HasPrefix(c.Path, "/") || strings.Contains(c.Path, "..") || strings.HasSuffix(c.Path, "/") || len(c.Path) > 300 {
			return result.Result{}, fmt.Errorf("%w: every change needs a path in the library starting with / (for example /Team/Module)", ErrInvalidInput)
		}
		if strings.TrimSpace(c.Source) == "" {
			return result.Result{}, fmt.Errorf("%w: every change needs a non-empty source (this skill does not delete)", ErrInvalidInput)
		}
		if len(c.Source) > maxQuerySource {
			return result.Result{}, fmt.Errorf("%w: the source of %s is %d bytes; this skill sends at most %d per query (its own bound, not Forward's: Forward refuses a source it will not take with its own error)", ErrInvalidInput, c.Path, len(c.Source), maxQuerySource)
		}
		total += len(c.Source)
		if total > maxChangesSource {
			return result.Result{}, fmt.Errorf("%w: the sources together are over %d bytes; commit fewer or smaller queries per call (this skill's own bound)", ErrInvalidInput, maxChangesSource)
		}
		if seen[c.Path] {
			return result.Result{}, fmt.Errorf("%w: %s appears twice", ErrInvalidInput, c.Path)
		}
		seen[c.Path] = true
	}
	fail := func(msg string, detail map[string]any, limits ...string) (result.Result, error) {
		return result.Build(editNQEQueryName, result.Failed, msg, result.Deterministic, cx, result.Options{Mode: mode, Limits: append(limits, "nothing was committed"),
			Evidence: []result.Evidence{result.NewEvidence(result.EvState, "orgQueries", nil, detail, "")}})
	}

	// offline check of every source
	lintErrs := map[string][]map[string]any{}
	schemaUsed := "embedded"
	for _, c := range in.Changes {
		diags, used, lerr := lintWithSchema(ctx, s, in.OfflineCheck, c.Source)
		if lerr != nil {
			return result.Result{}, lerr
		}
		schemaUsed = used
		for _, d := range diags {
			if d.Severity == "error" {
				lintErrs[c.Path] = append(lintErrs[c.Path], map[string]any{"line": d.Line, "column": d.Column, "message": d.Message})
			}
		}
	}
	if len(lintErrs) > 0 {
		return fail(fmt.Sprintf("%d of %d query source(s) fail the offline check; nothing was changed", len(lintErrs), len(in.Changes)), map[string]any{"offline_errors": lintErrs},
			"offline check schema: "+schemaUsed+" (offline_check: org uses the organization's live schema, skip with typecheck: true lets Forward's own check decide)",
			"fwdctl nqe lint shows the errors with positions. The offline check is gradual: it can miss shapes Forward rejects (for example a pattern capture's type), so typecheck: true asks Forward")
	}

	head, err := s.NQEHead(ctx)
	if err != nil {
		return result.Result{}, fmt.Errorf("reading the library head failed, nothing was changed: %w", err)
	}
	if in.BasisCommitID != "" && in.BasisCommitID != head {
		return fail(fmt.Sprintf("The library head is %s, not the basis %s you gave: someone committed since; nothing was changed", head, in.BasisCommitID),
			map[string]any{"head_commit_id": head, "basis_commit_id": in.BasisCommitID}, "re-read the queries at the new head (find-nqe-query), re-apply your edits on them, and run again")
	}
	basis := head

	type prev struct {
		src    string
		exists bool
	}
	prior := map[string]prev{}
	var changes []result.Change
	var unchanged, paths []string
	for _, c := range in.Changes {
		q, err := s.OrgQueryAt(ctx, c.Path, basis)
		if err != nil {
			return result.Result{}, fmt.Errorf("reading %s failed, nothing was changed: %w", c.Path, err)
		}
		p := prev{}
		if q != nil {
			p = prev{q.Source, true}
		}
		prior[c.Path] = p
		if p.exists && strings.TrimSpace(p.src) == strings.TrimSpace(c.Source) {
			unchanged = append(unchanged, c.Path)
			continue
		}
		action, undo := "edit_query", fmt.Sprintf("commit %s again with the prior source (this change's before)", c.Path)
		if !p.exists {
			action, undo = "add_query", fmt.Sprintf("delete %s with edit-nqe-query delete=true", c.Path)
		}
		changes = append(changes, result.Change{Action: action, Target: "library query " + c.Path, Before: p.src, After: c.Source, Reversible: true, Undo: undo})
		paths = append(paths, c.Path)
	}
	// a NEW query needs its enclosing directories to exist; create_directory makes the missing ones in the same commit
	// only the paths that change are staged (an unchanged query is not committed): staging an unchanged one would overwrite the caller's own draft at it, and the
	// cleanup, which discards only the changed paths, would leave the staged copy behind
	changedSet := map[string]bool{}
	for _, pth := range paths {
		changedSet[pth] = true
	}
	var newDirs []string
	{
		wanted := map[string]bool{}
		var known map[string]int
		for _, c := range in.Changes {
			if prior[c.Path].exists {
				continue
			}
			if known == nil {
				var kerr error
				if known, kerr = s.OrgDirectoriesWithQueries(ctx); kerr != nil {
					return result.Result{}, fmt.Errorf("reading the library failed, nothing was changed: %w", kerr)
				}
			}
			for _, d := range missingParents(c.Path, known) {
				wanted[d] = true
			}
		}
		for d := range wanted {
			newDirs = append(newDirs, d)
		}
		sort.Slice(newDirs, func(i, j int) bool { // parents first: a parent path is a prefix of (so shorter than) its child
			if len(newDirs[i]) != len(newDirs[j]) {
				return len(newDirs[i]) < len(newDirs[j])
			}
			return newDirs[i] < newDirs[j]
		})
	}
	if len(newDirs) > 0 && !in.CreateDirectory {
		return fail(fmt.Sprintf("%d enclosing director%s do not exist (%s), so saving the new queries would be refused (409); nothing was changed", len(newDirs), map[bool]string{true: "y does", false: "ies"}[len(newDirs) == 1], strings.Join(newDirs, ", ")),
			map[string]any{"head_commit_id": head, "missing_directories": newDirs},
			"a library directory exists only while a committed query is in it; run again with create_directory: true to create the missing ones in the same commit")
	}
	for _, d := range newDirs {
		changes = append(changes, result.Change{Action: "create_directory", Target: "library directory " + d, Before: "", After: d, Reversible: true,
			Undo: "undone with the queries: the directory is removed when its last query is deleted"})
	}
	discardAll := func() error {
		return errors.Join(s.DiscardOrgDrafts(ctx, paths), s.DiscardOrgDirectories(ctx, newDirs))
	}
	evd := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"head_commit_id": head, "paths": paths, "unchanged": unchanged, "mode": mode}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, "orgQueries", nil, d, "")}
	}
	if len(paths) == 0 {
		return result.Build(editNQEQueryName, result.OK, "Every query already has the given source; nothing to commit", result.Deterministic, cx, result.Options{Mode: mode, Evidence: evd(nil)})
	}

	limits := []string{}
	switch schemaUsed {
	case "skipped":
		limits = append(limits, "the offline check was skipped (offline_check: skip): Forward's own typecheck is the only gate; read its result below")
	case "organization's":
		limits = append(limits, "the offline check used the organization's live schema (offline_check: org)")
	}
	limits = append(limits, "the commit is visible to everyone in the organization and is ONE commit for all paths; Forward has no optimistic-concurrency check, so this skill compares the head to the basis before it commits (a commit landing in between is not caught)")
	if in.Typecheck && len(paths) > typecheckBatchHint {
		limits = append(limits, fmt.Sprintf("typecheck stages the %d changed queries as drafts and has Forward type every query that imports them, which can take many minutes: one live run of 25 queries with typecheck ran past 10 minutes (the cause was not isolated: Forward's typecheck of the importers and this skill's own reads of the library both take part). Each request to Forward times out at FORWARD_TIMEOUT (default 120 s) and this call prints no progress. For large sets work in batches of about %d, each with typecheck and each on the new head (basis_commit_id = the previous result's commit_id)", len(paths), typecheckBatchHint))
	}
	var tc map[string]any
	acknowledged := 0 // new typecheck errors the caller acknowledged by exact text; 0 when none
	if in.Typecheck {
		if conflicts, derr := s.DraftConflicts(ctx, paths); derr != nil {
			return result.Result{}, fmt.Errorf("reading your uncommitted NQE changes failed, so nothing was staged: %w", derr)
		} else if mine := draftPaths(conflicts); len(mine) > 0 {
			return fail(fmt.Sprintf("you already have uncommitted changes in the NQE editor at %s; commit or discard them there first, because staging and cleaning up would overwrite or drop them. Nothing was changed", strings.Join(mine, ", ")),
				map[string]any{"head_commit_id": head, "drafts_at": mine, "draft_conflicts": conflicts})
		}
		// Baseline: the same queries at head, staged as they are, so errors that already exist (an importer broken by an earlier commit, a field a release removed) can be told from the ones this change adds.
		var base map[string][]map[string]any
		baselineRan := false
		var exist []string
		for _, pth := range paths {
			if prior[pth].exists {
				exist = append(exist, pth)
			}
		}
		if len(exist) > 0 {
			ok := true
			for _, pth := range exist {
				src := prior[pth].src
				src += "\n" // an identical draft can be dropped as no change; a trailing newline is the same query to NQE
				if err := s.StageOrgQuery(ctx, pth, src); err != nil {
					ok = false
					limits = append(limits, "the baseline (the same queries at head) could not be staged ("+err.Error()+"), so errors that already existed are not told apart from new ones")
					break
				}
			}
			if ok {
				bdr, berr := s.NQECommitDryRun(ctx, exist, in.SnapshotID)
				if berr != nil {
					limits = append(limits, "the baseline typecheck failed ("+berr.Error()+"), so errors that already existed are not told apart from new ones")
				} else {
					base, baselineRan = diagMap(bdr.NewErrors), true
				}
			}
			if rerr := s.DiscardOrgDrafts(ctx, exist); rerr != nil {
				limits = append(limits, "the baseline drafts could not be discarded ("+rerr.Error()+"): check the NQE editor for uncommitted changes of yours")
			}
		}
		discard := discardAll
		if err := s.AddOrgDirectories(ctx, newDirs); err != nil {
			return result.Result{}, fmt.Errorf("staging the missing directories failed, nothing is left in your workspace: %w", err)
		}
		for _, c := range in.Changes {
			if !changedSet[c.Path] {
				continue
			}
			if err := s.StageOrgQuery(ctx, c.Path, c.Source); err != nil {
				derr := discard()
				msg := fmt.Sprintf("staging %s failed: %v", c.Path, err)
				if derr != nil {
					msg += "; discarding the drafts failed too, check the NQE editor for uncommitted changes of yours: " + derr.Error()
				} else {
					msg += "; the drafts staged so far were discarded, nothing is left in your workspace"
				}
				return result.Result{}, errors.New(msg)
			}
		}
		dr, derr := s.NQECommitDryRun(ctx, paths, in.SnapshotID)
		if rerr := discard(); rerr != nil {
			limits = append(limits, "the staged drafts could not be discarded ("+rerr.Error()+"): check the NQE editor for uncommitted changes of yours at these paths")
		}
		if derr != nil {
			return result.Result{}, fmt.Errorf("Forward's typecheck failed: %w", derr)
		}
		after := diagMap(dr.NewErrors)
		errs, existing, fixed := after, map[string][]map[string]any{}, 0
		if baselineRan {
			errs, existing, fixed = splitErrors(base, after)
		}
		n, ne := countDiags(errs), countDiags(existing)
		tc = map[string]any{"new_errors": errs, "new_error_count": n, "existing_errors": existing, "existing_error_count": ne, "fixed_error_count": fixed, "baseline": baselineRan,
			"uses_count": len(dr.Uses), "unauthorized": append(append([]string{}, dr.UnauthorizedQueryChanges...), dr.UnauthorizedAccessSettingChanges...)}
		if baselineRan && ne > 0 {
			limits = append(limits, fmt.Sprintf("%d error(s) in the changed queries or their importers also existed at head (same query, same message): they are listed as existing_errors and do not stop the commit; only errors the change adds do", ne))
		}
		if !baselineRan && len(prior) > 0 {
			limits = append(limits, "no baseline ran, so new_errors holds every error Forward found, including any that already existed at head")
		}
		limits = append(limits, "typecheck staged your changes as drafts in your workspace, asked Forward, and discarded them; Forward's own new_errors holds every error in the changed queries and their importers with no comparison against head, so this skill stages the same queries at head first and reports what the change adds as new_errors and the rest as existing_errors; uses_count counts the checks and dashboards that consume them")
		if len(dr.UnauthorizedQueryChanges)+len(dr.UnauthorizedAccessSettingChanges) > 0 {
			return fail("Forward says this login may not commit some of these changes; nothing was changed", map[string]any{"typecheck": tc, "head_commit_id": head})
		}
		newList := canonicalNewErrors(errs)
		tc["new_errors_to_acknowledge"] = newList
		if len(in.AcknowledgeNewErrors) > 0 {
			missing, unexpected := multisetDiff(in.AcknowledgeNewErrors, newList)
			if len(missing) > 0 || len(unexpected) > 0 {
				return fail(fmt.Sprintf("acknowledge_new_errors does not match Forward's new errors (%d acknowledged you expected that Forward did not find; %d Forward found that you did not acknowledge). Nothing was committed", len(missing), len(unexpected)),
					map[string]any{"typecheck": tc, "head_commit_id": head, "paths": paths, "acknowledged_not_found": missing, "found_not_acknowledged": unexpected}, limits...)
			}
			acknowledged = len(newList)
			verb := "committing"
			if !in.Apply {
				verb = "would commit"
			}
			edited := map[string]bool{}
			for _, pth := range paths {
				edited[pth] = true
			}
			var others []string
			for pth := range errs {
				if !edited[pth] {
					others = append(others, pth)
				}
			}
			sort.Strings(others)
			limits = append(limits, fmt.Sprintf("%s despite %d new typecheck error(s) the caller acknowledged by exact text (acknowledge_new_errors): for code written for a release the organization has not upgraded to, those errors are expected until it does. A different error, an extra one or a missing one refuses the commit", verb, acknowledged))
			if len(others) > 0 {
				limits = append(limits, fmt.Sprintf("the acknowledged errors include queries you did NOT edit (%s), which import the changed ones: they will fail on this organization until it upgrades, and %d check(s) or dashboard(s) use the changed queries and their importers (uses_count)", strings.Join(others, ", "), len(dr.Uses)))
			}
			if !baselineRan && len(prior) > 0 {
				limits = append(limits, "no baseline ran, so the acknowledged list includes errors that already existed at head, not only what this change adds")
			}
		} else if n > 0 {
			return fail(fmt.Sprintf("Forward's typecheck finds %d new error(s) across %d quer(ies), in the changed queries and the queries that import them%s. Nothing was committed. Only if the person confirms these are fields of a newer release the organization has not upgraded to (not typos), pass acknowledge_new_errors with exactly the list in typecheck.new_errors_to_acknowledge", n, len(errs), map[bool]string{true: "; " + fmt.Sprint(ne) + " more existed at head and are listed apart as existing_errors", false: ""}[ne > 0]),
				map[string]any{"typecheck": tc, "head_commit_id": head, "paths": paths}, limits...)
		}
	} else {
		limits = append(limits, "dependents were NOT typechecked: Forward types only staged changes, so set typecheck: true (it stages drafts, asks Forward, restores them) to see errors in the queries that import these")
	}
	title := strings.TrimSpace(in.Message)
	if title == "" {
		title = fmt.Sprintf("Update %d queries", len(paths))
	}
	if !in.Apply {
		dryNote := ""
		if acknowledged > 0 {
			dryNote = fmt.Sprintf(", with %d acknowledged new typecheck error(s) (listed in typecheck.new_errors_to_acknowledge)", acknowledged)
		}
		return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("Dry run: would commit %d quer(ies) in one commit on head %s%s. Nothing was committed; run again with apply=true to commit", len(paths), head, dryNote),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: changes, Limits: limits, Evidence: evd(map[string]any{"typecheck": tc, "basis_commit_id": basis, "typechecked": in.Typecheck, "acknowledged_new_errors": acknowledged}),
				NextActions: []string{"validate-nqe-query", "find-nqe-query"}})
	}

	// apply: re-check the head, stage all, commit once, read back
	if h2, err := s.NQEHead(ctx); err != nil || h2 != basis {
		return fail(fmt.Sprintf("The library head moved from %s while planning (now %s); nothing was committed", basis, h2), map[string]any{"head_commit_id": h2, "basis_commit_id": basis})
	}
	if conflicts, derr := s.DraftConflicts(ctx, paths); derr != nil {
		return result.Result{}, fmt.Errorf("reading your uncommitted NQE changes failed, so nothing was staged: %w", derr)
	} else if mine := draftPaths(conflicts); len(mine) > 0 {
		return fail(fmt.Sprintf("you already have uncommitted changes in the NQE editor at %s; commit or discard them there first. Nothing was committed", strings.Join(mine, ", ")),
			map[string]any{"head_commit_id": head, "drafts_at": mine, "draft_conflicts": conflicts})
	}
	if err := s.AddOrgDirectories(ctx, newDirs); err != nil {
		return result.Result{}, fmt.Errorf("staging the missing directories failed, nothing was committed: %w", err)
	}
	for _, c := range in.Changes {
		if !changedSet[c.Path] {
			continue
		}
		if err := s.StageOrgQuery(ctx, c.Path, c.Source); err != nil {
			msg := fmt.Sprintf("staging %s failed, nothing was committed", c.Path)
			if derr := discardAll(); derr != nil {
				msg += "; the drafts staged so far could not be discarded, check the NQE editor: " + derr.Error()
			} else {
				msg += "; the drafts staged so far were discarded"
			}
			return result.Result{}, fmt.Errorf("%s: %w", msg, err)
		}
	}
	newHead, err := s.CommitOrgPaths(ctx, paths, title, "")
	if err != nil {
		msg := "the commit failed, nothing was committed"
		if derr := discardAll(); derr != nil {
			msg += "; the staged drafts could not be discarded, check the NQE editor: " + derr.Error()
		} else {
			msg += "; the staged drafts were discarded"
		}
		return result.Result{}, fmt.Errorf("%s: %w", msg, err)
	}
	for i := range changes {
		changes[i].Applied = true
	}
	held := true
	bad := []string{} // an empty list, not null, when everything is held
	for _, c := range in.Changes {
		if q, err := s.OrgQueryAt(ctx, c.Path, newHead); err != nil || q == nil || strings.TrimSpace(q.Source) != strings.TrimSpace(c.Source) {
			held = false
			bad = append(bad, c.Path)
		}
	}
	sort.Strings(bad)
	ev := evd(map[string]any{"previous_commit_id": basis, "commit_id": newHead, "held": held, "typecheck": tc, "acknowledged_new_errors": acknowledged, "not_held": bad})
	if !held {
		return result.Build(editNQEQueryName, result.Failed, fmt.Sprintf("Committed %s but the library does not hold the requested source at: %s", newHead, strings.Join(bad, ", ")), result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: changes, Limits: limits, Evidence: ev})
	}
	committedNote := ""
	if acknowledged > 0 {
		committedNote = fmt.Sprintf(", with %d acknowledged new typecheck error(s)", acknowledged)
	}
	return result.Build(editNQEQueryName, result.OK, fmt.Sprintf("Committed %d quer(ies) as one commit %s (previous head %s)%s", len(paths), newHead, basis, committedNote), result.Deterministic, cx,
		result.Options{Mode: result.ModeApplied, Changes: changes, Limits: limits, Evidence: ev, NextActions: []string{"validate-nqe-query", "find-nqe-query"}})
}

// MaxQueryChanges is how many queries one commit may carry; `fwdctl nqe pack` refuses a larger tree with this number.
const MaxQueryChanges = maxQueryChanges

// diagMap turns Forward's errors per path into plain maps.
func diagMap(in map[string][]domain.NQEDiagnostic) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for pth, ds := range in {
		for _, d := range ds {
			out[pth] = append(out[pth], map[string]any{"severity": d.Severity, "message": d.Message})
		}
	}
	return out
}

func countDiags(m map[string][]map[string]any) int {
	n := 0
	for _, ds := range m {
		n += len(ds)
	}
	return n
}

// splitErrors compares the errors after the change with the baseline at head, by path and message (a message that appears as many times in the baseline is existing, the rest are new): it returns the new errors, the existing ones, and how many baseline errors the change no longer has.
func splitErrors(base, after map[string][]map[string]any) (newErrs, existing map[string][]map[string]any, fixed int) {
	newErrs, existing = map[string][]map[string]any{}, map[string][]map[string]any{}
	left := map[string]map[string]int{}
	for pth, ds := range base {
		left[pth] = map[string]int{}
		for _, d := range ds {
			left[pth][fmt.Sprint(d["severity"], "|", d["message"])]++
		}
	}
	for pth, ds := range after {
		for _, d := range ds {
			k := fmt.Sprint(d["severity"], "|", d["message"])
			if left[pth][k] > 0 {
				left[pth][k]--
				existing[pth] = append(existing[pth], d)
			} else {
				newErrs[pth] = append(newErrs[pth], d)
			}
		}
	}
	for _, m := range left {
		for _, c := range m {
			fixed += c
		}
	}
	return
}

// canonicalNewErrors lists the new errors as "path: message", sorted: the text acknowledge_new_errors must repeat exactly.
func canonicalNewErrors(errs map[string][]map[string]any) []string {
	out := []string{}
	for pth, ds := range errs {
		for _, d := range ds {
			out = append(out, pth+": "+strings.TrimSpace(fmt.Sprint(d["message"])))
		}
	}
	sort.Strings(out)
	return out
}

// multisetDiff compares what the caller expects with what Forward found, counting duplicates: missing is expected but not found, unexpected is found but not expected.
func multisetDiff(expected, found []string) (missing, unexpected []string) {
	left := map[string]int{}
	for _, f := range found {
		left[f]++
	}
	for _, e := range expected {
		e = strings.TrimSpace(e)
		if left[e] > 0 {
			left[e]--
		} else {
			missing = append(missing, e)
		}
	}
	for _, f := range found {
		if left[f] > 0 {
			left[f]--
			unexpected = append(unexpected, f)
		}
	}
	sort.Strings(missing)
	sort.Strings(unexpected)
	return missing, unexpected
}

// draftPaths is the paths of a list of draft conflicts, in order.
func draftPaths(cs []model.DraftConflict) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return out
}
