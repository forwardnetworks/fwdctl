package skills_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/skills"
)

const goodQueryB = "foreach d in network.devices select {n: d.name, v: d.platform.vendor}"

// multiLibrary holds /Team/a and /Team/b; staging records drafts, a commit applies them to the next head (c2) and Forward's typecheck says errs.
var failStage = map[string]bool{}

// stageSource reads the source out of an add or edit body.
func stageSource(body []byte) string {
	var b struct {
		SourceCode string `json:"sourceCode"`
	}
	_ = json.Unmarshal(body, &b)
	return b.SourceCode
}

// drafts is the fake library's workspace, reachable from the tests that put a draft there first or read what is left.
var drafts = map[string]string{}

func multiLibrary(head *string, dry map[string]any) (map[string]fwdtest.Handler, map[string]string, *[]string) {
	state := map[string]string{"/Team/a": "foreach d in network.devices select {a: d.name}", "/Team/b": "foreach d in network.devices select {b: d.name}"}
	draft := drafts
	for k := range draft {
		delete(draft, k)
	}
	for k := range failStage {
		delete(failStage, k)
	}
	var log []string
	src := func(r *http.Request, _ []byte) (int, any) {
		return 200, map[string]any{"sourceCode": state[r.URL.Query().Get("path")], "queryId": "Q_x"}
	}
	return map[string]fwdtest.Handler{
		"GET /api/nqe/repos/org/commits/head": func(*http.Request, []byte) (int, any) { return 200, *head },
		"GET /api/nqe/repos/org/commits/head/queries": func(*http.Request, []byte) (int, any) {
			var qs []any
			for p := range state { // committed queries only: a staged draft is not in the head listing
				qs = append(qs, map[string]any{"path": p, "lastCommitId": "c0", "queryId": "Q_" + strings.TrimPrefix(p, "/Team/")})
			}
			return 200, map[string]any{"queries": qs}
		},
		"GET /api/nqe/repos/org/commits/c1/queries": src,
		"GET /api/nqe/repos/org/commits/c2/queries": src,
		"GET /api/users/current/nqe/changes": func(r *http.Request, _ []byte) (int, any) {
			if p := r.URL.Query().Get("path"); p != "" {
				if src, ok := draft[p]; ok {
					return 200, map[string]any{"sourceCode": src}
				}
				return 404, map[string]any{"message": "No draft query at " + p}
			}
			var cs []any
			for p := range draft {
				cs = append(cs, map[string]any{"type": "QUERY_EDIT", "basis": map[string]any{"queryId": "Q_x", "commitId": "c1", "path": p}})
			}
			return 200, map[string]any{"changes": cs}
		},
		"DELETE /api/users/current/nqe/changes": func(r *http.Request, _ []byte) (int, any) {
			delete(draft, r.URL.Query().Get("path"))
			log = append(log, "discard "+r.URL.Query().Get("path"))
			return 204, nil
		},
		// Forward's rules: addQuery refuses a path that is in HEAD (409), editQuery needs one that is and a basis, bulkDiscard drops drafts at the paths.
		"POST /api/users/current/nqe/changes": func(r *http.Request, body []byte) (int, any) {
			path := r.URL.Query().Get("path")
			_, exists := state[path]
			switch r.URL.Query().Get("action") {
			case "addQuery":
				if exists {
					return 409, map[string]any{"message": "Attempted to add a query at " + path + ", but that path already exists in HEAD.", "reason": "ADD_QUERY_ALREADY_EXISTS"}
				}
				draft[path] = stageSource(body)
				log = append(log, "add "+path)
			case "editQuery":
				if !exists {
					return 409, map[string]any{"message": "no such query in HEAD", "reason": "PATH_MISSING_IN_HEAD"}
				}
				if !strings.Contains(string(body), `"commitId":"c0"}`) {
					return 400, map[string]any{"message": "'basis' is required: " + string(body)}
				}
				if failStage[path] {
					return 500, map[string]any{"message": "boom"}
				}
				draft[path] = stageSource(body)
				log = append(log, "edit "+path)
			case "addDir":
				log = append(log, "adddir "+path)
			case "bulkDiscard":
				for p := range draft {
					if strings.Contains(string(body), `"`+p+`"`) {
						delete(draft, p)
					}
				}
				log = append(log, "bulkDiscard "+string(body))
			default:
				return 400, map[string]any{"message": "unexpected action " + r.URL.Query().Get("action")}
			}
			return 200, map[string]any{}
		},
		"POST /api/nqe/repos/org/commits": func(r *http.Request, body []byte) (int, any) {
			if r.URL.Query().Get("dryRun") == "true" {
				log = append(log, "dryrun")
				return 200, dry
			}
			// Forward commits the paths the request names, not every draft in the workspace
			var req struct {
				Paths []string `json:"paths"`
			}
			_ = json.Unmarshal(body, &req)
			if len(req.Paths) == 0 {
				return 400, map[string]any{"message": "a commit names the paths to commit"}
			}
			named := map[string]bool{}
			for _, p := range req.Paths {
				named[p] = true
			}
			for p, s := range draft {
				if named[p] {
					state[p] = s
				}
			}
			*head = "c2"
			log = append(log, "commit")
			return 200, map[string]any{}
		},
	}, state, &log
}

const multiIn = `{"network_id":"x","changes":[{"path":"/Team/a","source":"` + goodQuery + `"},{"path":"/Team/b","source":"` + goodQueryB + `"}],"message":"update both"`

func TestEditNQEQueriesDryRunWithoutTypecheckWritesNothingAndSaysDependentsWereNotChecked(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	r, srv := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || len(r.Changes) != 2 || writes(srv) != 0 || len(*log) != 0 {
		t.Fatalf("%s %s changes=%d writes=%d %v", r.Status, r.Finding, len(r.Changes), writes(srv), *log)
	}
	if !strings.Contains(strings.Join(r.Limits, " "), "NOT typechecked") {
		t.Errorf("limits: %v", r.Limits)
	}
}

func TestEditNQEQueriesTypecheckReportsImporterErrorsAndRestoresTheDrafts(t *testing.T) {
	head := "c1"
	dry := map[string]any{"newErrors": map[string]any{"/Team/importer": []any{map[string]any{"severity": "ERROR", "message": "no such field"}}}}
	routes, state, log := multiLibrary(&head, dry)
	dryRunSequence(routes, log, map[string]any{"newErrors": map[string]any{}}, dry) // the baseline at head is clean, so the importer error is new
	r, _ := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true,"apply":true}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "error(s)") || !strings.Contains(r.Finding, "1 new error") || head != "c1" {
		t.Fatalf("%s %s head=%s", r.Status, r.Finding, head)
	}
	// both paths were staged, typed, and the committed sources restored as drafts; nothing committed
	got := strings.Join(*log, ",")
	if !strings.Contains(got, "dryrun") || strings.Contains(got, "commit") || state["/Team/a"] != "foreach d in network.devices select {a: d.name}" {
		t.Errorf("log %s state %v", got, state)
	}
}

func TestEditNQEQueriesApplyCommitsAllPathsOnceAndReturnsBothCommitIDs(t *testing.T) {
	head := "c1"
	routes, state, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	r, _ := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"basis_commit_id":"c1","apply":true}`)
	d := r.Evidence[0].Detail
	if r.Status != result.OK || d["previous_commit_id"] != "c1" || d["commit_id"] != "c2" || d["held"] != true || state["/Team/b"] != goodQueryB {
		t.Fatalf("%s %s %v", r.Status, r.Finding, d)
	}
	if nh, ok := d["not_held"].([]string); !ok || nh == nil || len(nh) != 0 {
		t.Errorf("on success not_held is an empty list, not null: %#v", d["not_held"])
	}
	commits := 0
	for _, l := range *log {
		if l == "commit" {
			commits++
		}
	}
	if commits != 1 {
		t.Errorf("all paths in one commit, got %d", commits)
	}
}

func TestEditNQEQueriesRefusesWhenTheHeadMovedPastTheBasis(t *testing.T) {
	head := "c2"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	r, _ := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"basis_commit_id":"c1","apply":true}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "someone committed since") || len(*log) != 0 {
		t.Fatalf("%s %s %v", r.Status, r.Finding, *log)
	}
}

func TestEditNQEQueriesTypecheckEditsExistingPathsAndLeavesNoDraftBehind(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	r, _ := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true}`)
	got := strings.Join(*log, ",")
	if r.Status != result.OK || !strings.Contains(got, "edit /Team/a") || strings.Contains(got, "add ") || len(drafts) != 0 {
		t.Fatalf("%s %s log=%s drafts=%v", r.Status, r.Finding, got, drafts)
	}
}

func TestEditNQEQueriesAFailedStagingDiscardsWhatWasStaged(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	failStage["/Team/b"] = true
	_, _, err := runSkill(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true}`)
	if err == nil || !strings.Contains(err.Error(), "discarded") || len(drafts) != 0 || strings.Contains(strings.Join(*log, ","), "commit") {
		t.Fatalf("err=%v drafts=%v log=%v", err, drafts, *log)
	}
}

func TestEditNQEQueriesRefusesToStageOverADraftThatIsNotItsOwn(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	drafts["/Team/a"] = "someone's work in the editor"
	r, srv := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "already have uncommitted changes") || writes(srv) != 0 || len(*log) != 0 || drafts["/Team/a"] == "" {
		t.Fatalf("%s %s writes=%d drafts=%v", r.Status, r.Finding, writes(srv), drafts)
	}
}

func TestEditNQEQueriesTypecheckOfANewPathDiscardsItsDraftToo(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	r, _ := mustRun(t, "edit-nqe-query", routes, `{"changes":[{"path":"/Team/new","source":"`+goodQuery+`"}],"typecheck":true,"message":"x"}`)
	got := strings.Join(*log, ",")
	if r.Status != result.OK || !strings.Contains(got, "add /Team/new") || !strings.Contains(got, "bulkDiscard") || len(drafts) != 0 {
		t.Fatalf("%s %s log=%s drafts=%v", r.Status, r.Finding, got, drafts)
	}
}

func TestFindNQEDescribesALibraryCommitFromTheHeadListingAndHistory(t *testing.T) {
	head := "c1"
	routes, _, _ := multiLibrary(&head, map[string]any{})
	routes["GET /api/nqe/queries/Q_a/history"] = fwdtest.Const(200, map[string]any{"commits": []any{
		map[string]any{"path": "/Team/a", "id": "c0", "author": "Pat Example", "authorEmail": "pat@example.test", "committedAt": "2026-09-30T10:00:00Z", "title": "tidy a"}}})
	r, _ := mustRun(t, "find-nqe-query", routes, `{"network_id":"n1","commit_id":"c0"}`)
	d := r.Evidence[0].Detail
	if r.Status != result.OK || d["queries_last_changed_here"] != 2 || d["author"] != "Pat Example" || d["title"] != "tidy a" {
		t.Fatalf("%s %s %v", r.Status, r.Finding, d)
	}
	r, _ = mustRun(t, "find-nqe-query", routes, `{"network_id":"n1","commit_id":"c9"}`)
	if r.Status != result.Unknown {
		t.Fatalf("a commit no query last changed in is unknown, not empty-ok: %s", r.Status)
	}
}

func TestEditNQEQueryDiscardsOneOfYourOwnDraftsAndNothingElse(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{})
	drafts["/Team/a"] = "work in progress A"
	drafts["/Team/b"] = "work in progress B"
	in := `{"path":"/Team/a","discard_draft":true`
	r, srv := mustRun(t, "edit-nqe-query", routes, in+`}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || writes(srv) != 0 || r.Changes[0].Before.(map[string]any)["source"] != "work in progress A" || len(drafts) != 2 {
		t.Fatalf("dry run: %s %s writes=%d drafts=%v", r.Status, r.Finding, writes(srv), drafts)
	}
	r, _ = mustRun(t, "edit-nqe-query", routes, in+`,"apply":true}`)
	if r.Status != result.OK || !r.Changes[0].Applied || len(drafts) != 1 || drafts["/Team/b"] == "" || strings.Contains(strings.Join(*log, ","), "bulkDiscard") {
		t.Fatalf("apply: %s %s drafts=%v log=%v", r.Status, r.Finding, drafts, *log)
	}
	// nothing there: a no-op; combined with a source: refused
	r, _ = mustRun(t, "edit-nqe-query", routes, in+`,"apply":true}`)
	if r.Status != result.OK || !strings.Contains(r.Finding, "nothing to discard") {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	if _, _, err := runSkill(t, "edit-nqe-query", routes, `{"path":"/Team/a","discard_draft":true,"source":"x"}`); err == nil {
		t.Errorf("discard_draft takes only path")
	}
}

const newTreeIn = `{"changes":[{"path":"/New/Sub/c","source":"` + goodQuery + `"},{"path":"/New/d","source":"` + goodQueryB + `"},{"path":"/Team/a","source":"` + goodQueryB + `"}],"message":"load"`

func TestEditNQEQueriesNewQueriesNeedTheirDirectoriesAndCreateDirectoryMakesThemInOrder(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	// without the flag: refused before anything is written, naming the missing directories
	r, srv := mustRun(t, "edit-nqe-query", routes, newTreeIn+`}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "/New/") || !strings.Contains(r.Finding, "nothing was changed") || writes(srv) != 0 || len(*log) != 0 {
		t.Fatalf("%s %s writes=%d %v", r.Status, r.Finding, writes(srv), *log)
	}
	// with it, the dry run plans the directories too and still writes nothing
	r, srv = mustRun(t, "edit-nqe-query", routes, newTreeIn+`,"create_directory":true}`)
	dirs := 0
	for _, c := range r.Changes {
		if c.Action == "create_directory" {
			dirs++
		}
	}
	if r.Status != result.OK || dirs != 2 || writes(srv) != 0 {
		t.Fatalf("dry run: %s %s dirs=%d writes=%d", r.Status, r.Finding, dirs, writes(srv))
	}
	// applying: parents first (/New/ before /New/Sub/), directories before the queries, ONE commit
	r, _ = mustRun(t, "edit-nqe-query", routes, newTreeIn+`,"create_directory":true,"apply":true}`)
	if r.Status != result.OK {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	order := strings.Join(*log, ",")
	i1, i2, iq := strings.Index(order, "adddir /New/,"), strings.Index(order, "adddir /New/Sub/"), strings.Index(order, "add /New/Sub/c")
	if i1 < 0 || i2 < i1 || iq < i2 || strings.Count(order, "commit") != 1 {
		t.Errorf("want /New/ then /New/Sub/ then the queries, one commit: %s", order)
	}
}

func TestEditNQEQueriesACreateDirectoryRunThatFailsWhileStagingLeavesNothingBehind(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	failStage["/Team/a"] = true // the edit of an existing query fails after the directories were staged
	_, _, err := runSkill(t, "edit-nqe-query", routes, newTreeIn+`,"create_directory":true,"apply":true}`)
	if err == nil {
		t.Fatal("a failed staging is an error")
	}
	order := strings.Join(*log, ",")
	if strings.Contains(order, "commit") || !strings.Contains(order, "bulkDiscard") {
		t.Errorf("nothing may be committed and the drafts must be discarded: %s", order)
	}
	sub, top := strings.Index(order, `bulkDiscard {"paths":["/New/Sub/"]`), strings.Index(order, `bulkDiscard {"paths":["/New/"]`)
	if sub < 0 || top < 0 || sub > top {
		t.Errorf("both directory drafts must be discarded again: %s", order)
	}
}

const newerFieldIn = `{"changes":[{"path":"/Team/a","source":"foreach d in network.devices select {x: d.liveOnlyField}"}],"message":"newer schema"`

func TestEditNQEQueriesOfflineCheckOrgUsesTheLiveSchemaAndSaysSo(t *testing.T) {
	needsNQETools(t)
	head := "c1"
	routes, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	routes["GET /api/nqe/schema"] = func(*http.Request, []byte) (int, any) { return 200, []byte(fakeLiveSchema) }
	// default: the embedded schema lacks the field, so the save is refused
	r, _ := mustRun(t, "edit-nqe-query", routes, newerFieldIn+`}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "offline check") {
		t.Fatalf("embedded: %s %s", r.Status, r.Finding)
	}
	// org: the organization's schema has it, and the result says which schema was used
	r, _ = mustRun(t, "edit-nqe-query", routes, newerFieldIn+`,"offline_check":"org"}`)
	if r.Status != result.OK || !strings.Contains(strings.Join(r.Limits, " "), "organization's live schema") {
		t.Fatalf("org: %s %s %v", r.Status, r.Finding, r.Limits)
	}
	// and the embedded schema is back afterwards
	if r, _ = mustRun(t, "edit-nqe-query", routes, newerFieldIn+`}`); r.Status != result.Failed {
		t.Errorf("the organization's schema leaked past the call: %s", r.Status)
	}
}

func TestEditNQEQueriesOfflineCheckSkipNeedsTypecheckAndSaysItWasSkipped(t *testing.T) {
	head := "c1"
	routes, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	if _, _, err := runSkill(t, "edit-nqe-query", routes, newerFieldIn+`,"offline_check":"skip"}`); err == nil {
		t.Error("skip without typecheck must be refused: it would leave nothing to check the query")
	}
	r, _ := mustRun(t, "edit-nqe-query", routes, newerFieldIn+`,"offline_check":"skip","typecheck":true}`)
	if r.Status != result.OK || !strings.Contains(strings.Join(r.Limits, " "), "skipped") {
		t.Fatalf("skip: %s %s %v", r.Status, r.Finding, r.Limits)
	}
}

// dryRunSequence makes the commit dry-run answer with a different set of errors on each call: the first is the baseline (the same queries at head), the second is the change.
func dryRunSequence(routes map[string]fwdtest.Handler, log *[]string, answers ...map[string]any) *int {
	n := 0
	inner := routes["POST /api/nqe/repos/org/commits"]
	routes["POST /api/nqe/repos/org/commits"] = func(r *http.Request, b []byte) (int, any) {
		if r.URL.Query().Get("dryRun") == "true" {
			a := answers[min(n, len(answers)-1)]
			if log != nil {
				*log = append(*log, "dryrun")
			}
			n++
			return 200, a
		}
		return inner(r, b)
	}
	return &n
}

func importerErrs(msgs ...string) map[string]any {
	var ds []any
	for _, m := range msgs {
		ds = append(ds, map[string]any{"severity": "ERROR", "message": m})
	}
	return map[string]any{"newErrors": map[string]any{"/Team/importer": ds}}
}

// typecheck compares the change with the same queries at head: errors that were already there (an importer broken by an earlier commit) are reported as existing_errors and do not stop the commit; only errors the change adds are new_errors.
func TestEditNQEQueriesTypecheckSeparatesExistingErrorsFromNewOnes(t *testing.T) {
	head := "c1"
	routes, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	calls := dryRunSequence(routes, nil, importerErrs("Record does not have field sourceZones"), importerErrs("Record does not have field sourceZones"))
	r, _ := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true}`)
	b := jsonOf(r)
	if r.Status != result.OK || *calls != 2 || !strings.Contains(b, `"existing_error_count":1`) || !strings.Contains(b, `"new_error_count":0`) || !strings.Contains(strings.Join(r.Limits, " "), "existed at head") {
		t.Fatalf("existing only: %s %s %v", r.Status, b, r.Limits)
	}
	head = "c1"
	routes2, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	dryRunSequence(routes2, nil, importerErrs("Record does not have field sourceZones"), importerErrs("Record does not have field sourceZones", "Unknown name foo"))
	r, _ = mustRun(t, "edit-nqe-query", routes2, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true,"apply":true}`)
	b = jsonOf(r)
	if r.Status != result.Failed || head != "c1" || !strings.Contains(b, `"new_error_count":1`) || !strings.Contains(b, "Unknown name foo") || !strings.Contains(b, `"existing_error_count":1`) || !strings.Contains(r.Finding, "1 new") {
		t.Fatalf("a new error stops the commit: %s %s %s", r.Status, r.Finding, b)
	}
}

// acknowledge_new_errors: code written for a release the organization has not upgraded to has typecheck errors that are expected. The commit goes
// ahead only when Forward's new errors are EXACTLY the acknowledged list; the dry run prints the list to copy; every other gate still holds.
func ackFixture(t *testing.T, errsMsgs ...string) (map[string]fwdtest.Handler, *string, *[]string) {
	t.Helper()
	head := "c1"
	var es []any
	for _, m := range errsMsgs {
		es = append(es, map[string]any{"severity": "ERROR", "message": m})
	}
	dry := map[string]any{"newErrors": map[string]any{"/Team/importer": es}}
	routes, _, log := multiLibrary(&head, dry)
	dryRunSequence(routes, log, map[string]any{"newErrors": map[string]any{}}, dry)
	return routes, &head, log
}

func TestEditNQEQueriesAcknowledgedNewErrorsCommitOnlyOnAnExactMatch(t *testing.T) {
	in := func(ack string) string {
		return strings.Replace(multiIn, `"network_id":"x",`, "", 1) + `,"typecheck":true,"offline_check":"skip","apply":true,"acknowledge_new_errors":` + ack + `}`
	}
	// an apply with no acknowledgement refuses and prints the exact text to acknowledge
	routes, head, _ := ackFixture(t, "no such field negated", "no such field schedules")
	r, _ := mustRun(t, "edit-nqe-query", routes, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true,"offline_check":"skip","apply":true}`)
	if r.Status != result.Failed || *head != "c1" || !strings.Contains(r.Finding, "acknowledge_new_errors") || !strings.Contains(jsonOf(r), "/Team/importer: no such field negated") {
		t.Fatalf("without an acknowledgement it refuses and says what to acknowledge: %s %s", r.Status, r.Finding)
	}
	// the exact list (any order) commits, and says so
	routes, head, log := ackFixture(t, "no such field negated", "no such field schedules")
	r, _ = mustRun(t, "edit-nqe-query", routes, in(`["/Team/importer: no such field schedules","/Team/importer: no such field negated"]`))
	if r.Status != result.OK || *head == "c1" || !strings.Contains(r.Finding, "with 2 acknowledged new typecheck error(s)") || !strings.Contains(strings.Join(*log, ","), "commit") {
		t.Fatalf("the exact list commits: %s %s head=%s", r.Status, r.Finding, *head)
	}
	// a missing, an extra and an unrelated acknowledgement each refuse, and nothing is committed
	for name, ack := range map[string]string{
		"extra expected":   `["/Team/importer: no such field negated","/Team/importer: no such field schedules","/Team/importer: another"]`,
		"one not listed":   `["/Team/importer: no such field negated"]`,
		"different error":  `["/Team/importer: no such field negated","/Team/importer: something else"]`,
		"wrong path":       `["/Team/other: no such field negated","/Team/other: no such field schedules"]`,
		"duplicate counts": `["/Team/importer: no such field negated","/Team/importer: no such field negated"]`,
	} {
		routes, head, _ := ackFixture(t, "no such field negated", "no such field schedules")
		r, _ := mustRun(t, "edit-nqe-query", routes, in(ack))
		if r.Status != result.Failed || *head != "c1" || !strings.Contains(r.Finding, "does not match") {
			t.Errorf("%s: must refuse and commit nothing: %s %s head=%s", name, r.Status, r.Finding, *head)
		}
	}
	// a stale acknowledgement when Forward finds no new error refuses too (it must not mask a later, different error)
	routes, head, _ = ackFixture(t)
	r, _ = mustRun(t, "edit-nqe-query", routes, in(`["/Team/importer: no such field negated"]`))
	if r.Status != result.Failed || *head != "c1" {
		t.Errorf("a stale acknowledgement refuses: %s %s", r.Status, r.Finding)
	}
}

func TestEditNQEQueriesAcknowledgementNeedsTypecheckAndChangesAndNeverOverridesUnauthorized(t *testing.T) {
	routes, _, _ := ackFixture(t, "e")
	for _, bad := range []string{
		`{"path":"/Team/a","source":"` + goodQuery + `","acknowledge_new_errors":["x"]}`,
		strings.Replace(multiIn, `"network_id":"x",`, "", 1) + `,"acknowledge_new_errors":["x"]}`, // no typecheck
	} {
		_, srv, err := runSkill(t, "edit-nqe-query", routes, bad)
		if !errors.Is(err, skills.ErrInvalidInput) || len(srv.Calls()) != 0 {
			t.Errorf("%s: refused before any call (%v, %d calls)", bad, err, len(srv.Calls()))
		}
	}
	// Forward says this login may not commit: no acknowledgement overrides that
	head := "c1"
	dry := map[string]any{"newErrors": map[string]any{"/Team/importer": []any{map[string]any{"severity": "ERROR", "message": "e"}}}, "unauthorizedQueryChanges": []any{"/Team/a"}}
	r2, _, log := multiLibrary(&head, dry)
	dryRunSequence(r2, log, map[string]any{"newErrors": map[string]any{}}, dry)
	r, _ := mustRun(t, "edit-nqe-query", r2, strings.Replace(multiIn, `"network_id":"x",`, "", 1)+`,"typecheck":true,"offline_check":"skip","apply":true,"acknowledge_new_errors":["/Team/importer: e"]}`)
	if r.Status != result.Failed || head != "c1" || !strings.Contains(r.Finding, "may not commit") {
		t.Errorf("an unauthorized change is never overridden: %s %s head=%s", r.Status, r.Finding, head)
	}
}

// A dry run with a matching acknowledgement says in its finding and evidence that errors would be committed (the person approving reads the dry
// run); a mismatch refuses on a dry run too; an acknowledgement of an error on a query that was not edited is named; whitespace around an entry is ignored.
func TestEditNQEQueriesAcknowledgementIsVisibleOnTheDryRun(t *testing.T) {
	dryIn := func(ack string) string {
		return strings.Replace(multiIn, `"network_id":"x",`, "", 1) + `,"typecheck":true,"offline_check":"skip","acknowledge_new_errors":` + ack + `}`
	}
	routes, head, log := ackFixture(t, "no such field negated")
	r, _ := mustRun(t, "edit-nqe-query", routes, dryIn(`["  /Team/importer: no such field negated  "]`))
	j := jsonOf(r)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || *head != "c1" || strings.Contains(strings.Join(*log, ","), "commit,") ||
		!strings.Contains(r.Finding, "with 1 acknowledged new typecheck error(s)") || !strings.Contains(j, `"acknowledged_new_errors":1`) {
		t.Fatalf("the dry run says errors would be committed: %s %s", r.Status, r.Finding)
	}
	lim := strings.Join(r.Limits, " ")
	if !strings.Contains(lim, "would commit despite 1 new typecheck error") || !strings.Contains(lim, "queries you did NOT edit (/Team/importer)") {
		t.Errorf("the limits say would-commit and name the importer: %v", r.Limits)
	}
	routes, head, _ = ackFixture(t, "no such field negated")
	r, _ = mustRun(t, "edit-nqe-query", routes, dryIn(`["/Team/importer: some other error"]`))
	if r.Status != result.Failed || *head != "c1" || !strings.Contains(r.Finding, "does not match") {
		t.Errorf("a mismatch refuses on a dry run too: %s %s", r.Status, r.Finding)
	}
}

// A real library holds a query with a multi-megabyte embedded data table: a 3 MB source is accepted (Forward decides its own limit), a source over this
// skill's 8 MiB bound or sources over 32 MiB together are refused with the bound called this skill's own, and 26 queries are refused saying how to chain.
func TestEditNQEQueriesSourceSizeBoundsAndChaining(t *testing.T) {
	head := "c1"
	big := func(n int) string {
		return "foreach d in network.devices select {a: d.name, csv: \\\"" + strings.Repeat("x", n) + "\\\"}"
	}
	routes, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	in := func(changes string) string { return `{"changes":` + changes + `,"message":"m"}` }
	r, _ := mustRun(t, "edit-nqe-query", routes, in(`[{"path":"/Team/a","source":"`+big(3<<20)+`"}]`))
	if r.Status != result.OK || r.Mode != result.ModeDryRun {
		t.Fatalf("a 3 MB source is accepted: %s %s", r.Status, r.Finding)
	}
	for name, c := range map[string]struct{ changes, want string }{
		"one over the bound": {`[{"path":"/Team/a","source":"` + big(8<<20) + `"}]`, "its own bound, not Forward's"},
		"together over":      {`[{"path":"/Team/a","source":"` + big(7<<20) + `"},{"path":"/Team/b","source":"` + big(7<<20) + `"},{"path":"/Team/c","source":"` + big(7<<20) + `"},{"path":"/Team/d","source":"` + big(7<<20) + `"},{"path":"/Team/e","source":"` + big(7<<20) + `"}]`, "sources together are over"},
	} {
		if _, _, err := runSkill(t, "edit-nqe-query", routes, in(c.changes)); !errors.Is(err, skills.ErrInvalidInput) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want %q: %v", name, c.want, err)
		}
	}
	// the single-query form (path + source) has the same bound and the same wording
	_, _, err := runSkill(t, "edit-nqe-query", routes, `{"path":"/Team/q","source":"`+big(8<<20)+`"}`)
	if !errors.Is(err, skills.ErrInvalidInput) || !strings.Contains(err.Error(), "its own bound, not Forward's") {
		t.Errorf("a single source over the bound is refused as this skill's own: %v", err)
	}
	if r, _ := mustRun(t, "edit-nqe-query", routes, `{"path":"/Team/q","source":"`+big(3<<20)+`"}`); r.Status != result.OK {
		t.Errorf("a 3 MB single source is accepted: %s %s", r.Status, r.Finding)
	}
	var many []string
	for i := 0; i < 26; i++ {
		many = append(many, fmt.Sprintf(`{"path":"/Team/q%02d","source":"%s"}`, i, goodQuery))
	}
	_, _, err = runSkill(t, "edit-nqe-query", routes, in("["+strings.Join(many, ",")+"]"))
	if !errors.Is(err, skills.ErrInvalidInput) || !strings.Contains(err.Error(), "basis_commit_id = the commit_id the previous result returned") {
		t.Errorf("26 queries: refused with how to chain: %v", err)
	}
}

// A large typecheck batch says it can take many minutes and what to do; a small one does not.
func TestEditNQEQueriesLargeTypecheckSaysItIsSlow(t *testing.T) {
	head := "c1"
	routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	dryRunSequence(routes, log, map[string]any{"newErrors": map[string]any{}})
	mk := func(n int) string {
		var cs []string
		for i := 0; i < n; i++ {
			cs = append(cs, fmt.Sprintf(`{"path":"/Team/q%02d","source":"%s"}`, i, goodQuery))
		}
		return `{"changes":[` + strings.Join(cs, ",") + `],"typecheck":true,"message":"m"}`
	}
	r, _ := mustRun(t, "edit-nqe-query", routes, mk(12))
	if !strings.Contains(strings.Join(r.Limits, " "), "can take many minutes") {
		t.Errorf("12 queries with typecheck says it is slow: %v", r.Limits)
	}
	r, _ = mustRun(t, "edit-nqe-query", routes, mk(3))
	if strings.Contains(strings.Join(r.Limits, " "), "can take many minutes") {
		t.Errorf("3 queries does not: %v", r.Limits)
	}
}

// Existing uncommitted drafts at several of the paths are ALL named in one refusal (on a dry run with typecheck and on an apply), so the caller does not
// retry once per path; nothing is staged or committed.
func TestEditNQEQueriesNamesEveryConflictingDraftInOneRefusal(t *testing.T) {
	for name, extra := range map[string]string{"apply": `,"apply":true`, "dry run with typecheck": `,"typecheck":true`} {
		head := "c1"
		routes, _, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
		drafts["/Team/a"], drafts["/Team/b"] = "draft a", "draft b" // two drafts already in the workspace (the fake's workspace, not the committed library)
		in := `{"changes":[{"path":"/Team/a","source":"` + goodQuery + `"},{"path":"/Team/b","source":"` + goodQueryB + `"},{"path":"/Team/new","source":"` + goodQuery + `"}],"message":"m"` + extra + `}`
		r, _ := mustRun(t, "edit-nqe-query", routes, in)
		if r.Status != result.Failed || !strings.Contains(r.Finding, "/Team/a") || !strings.Contains(r.Finding, "/Team/b") || strings.Contains(r.Finding, "/Team/new") || head != "c1" || strings.Contains(strings.Join(*log, ","), "commit") {
			t.Errorf("%s: one refusal names both drafts and commits nothing: %s %s head=%s", name, r.Status, r.Finding, head)
		}
	}
}

// A query in `changes` whose source equals the head's is "unchanged" and is not committed. The caller's own uncommitted draft at such a path must
// never be overwritten or deleted: staging touches only the paths that change.
func TestEditNQEQueriesNeverTouchesADraftAtAnUnchangedPath(t *testing.T) {
	for name, extra := range map[string]string{"apply": `,"apply":true`, "typecheck": `,"typecheck":true`} {
		head := "c1"
		routes, state, log := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
		dryRunSequence(routes, log, map[string]any{"newErrors": map[string]any{}})
		drafts["/Team/a"] = "my uncommitted draft" // the caller's draft at /Team/a, which the call below leaves unchanged
		in := `{"changes":[{"path":"/Team/a","source":"` + state["/Team/a"] + `"},{"path":"/Team/b","source":"` + goodQueryB + `"}],"message":"m"` + extra + `}`
		r, _ := mustRun(t, "edit-nqe-query", routes, in)
		if r.Status != result.OK { // it must actually reach staging, or this test passes vacuously
			t.Fatalf("%s: the call itself succeeds: %s %s", name, r.Status, r.Finding)
		}
		if drafts["/Team/a"] != "my uncommitted draft" {
			t.Errorf("%s: the draft at the unchanged path /Team/a was overwritten or removed: %q (log %v)", name, drafts["/Team/a"], *log)
		}
	}
}

// The refusal carries the conflicting drafts as a structured list (path and draft type), because a path can contain a comma and a sentence is not safely
// parseable: each path comes back whole, in order, on a dry run with typecheck and on an apply.
func TestEditNQEQueriesDraftConflictsAreAStructuredList(t *testing.T) {
	for name, extra := range map[string]string{"apply": `,"apply":true`, "typecheck": `,"typecheck":true`} {
		head := "c1"
		routes, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
		drafts["/Team/a"], drafts["/Team/new, with comma"] = "d1", "d2"
		in := `{"changes":[{"path":"/Team/a","source":"` + goodQuery + `"},{"path":"/Team/b","source":"` + goodQueryB + `"},{"path":"/Team/new, with comma","source":"` + goodQuery + `"}],"message":"m"` + extra + `}`
		r, _ := mustRun(t, "edit-nqe-query", routes, in)
		j := jsonOf(r)
		for _, want := range []string{`"path":"/Team/a"`, `"path":"/Team/new, with comma"`, `"draft_type":"QUERY_EDIT"`} {
			if !strings.Contains(j, want) {
				t.Errorf("%s: draft_conflicts holds %s: %s", name, want, j)
			}
		}
		if strings.Contains(j, `"path":"/Team/b"`) {
			t.Errorf("%s: a path with no draft is not a conflict: %s", name, j)
		}
	}
}

// When the commit succeeds but the library does not hold what was sent, the failure names the paths in the finding AND as a structured list
// (not_held), because a path can contain a comma.
func TestEditNQEQueriesNotHeldPathsAreAStructuredList(t *testing.T) {
	head := "c1"
	routes, _, _ := multiLibrary(&head, map[string]any{"newErrors": map[string]any{}})
	routes["POST /api/nqe/repos/org/commits"] = func(r *http.Request, _ []byte) (int, any) { // succeeds, but applies nothing
		if r.URL.Query().Get("dryRun") == "true" {
			return 200, map[string]any{"newErrors": map[string]any{}}
		}
		head = "c2"
		return 200, map[string]any{}
	}
	in := `{"changes":[{"path":"/Team/new, with comma","source":"` + goodQuery + `"},{"path":"/Team/b","source":"` + goodQueryB + `"}],"message":"m","apply":true}`
	r, _ := mustRun(t, "edit-nqe-query", routes, in)
	j := jsonOf(r)
	if r.Status != result.Failed || !strings.Contains(j, `"not_held":["/Team/b","/Team/new, with comma"]`) {
		t.Errorf("the paths the library does not hold are a structured, sorted list: %s %s", r.Status, j)
	}
}
