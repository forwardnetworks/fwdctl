package skills

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The always-loaded cost of the skill set. A harness that lists skills (Claude Code, Codex, an embedding platform) puts every skill's
// name and description in the model's context on every turn, before any work. Measured at v0.5.24 that was 19,842 characters (about 4,960 tokens
// at 4 characters a token) for 56 skills, and Claude Code gives the listing about 1% of the context window, dropping the descriptions of
// the least-used skills past it. These tests keep the set from growing back.
//
// THE RULE: a skill's description is what it does and "Use when ...", in as few characters as it takes. If a description needs more than
// its cap, the skill is doing two jobs: make it a view (kind or view input) of a sibling or split the detail into SKILL.md or reference/.
// Do not raise a cap. Raise alwaysLoadedBudget only when a new skill is justified by "Adding a skill" in docs/internal.md, and say what
// was added in the comment next to the number.
const (
	maxDescription     = 190   // characters, every skill
	maxPlaybookDesc    = 140   // characters, plan-* playbooks
	alwaysLoadedBudget = 11147 // v0.5.94 measured 11,147 for 61 skills after +inspect-jobs and +edit-jobs (a wedged Forward backend job is a different object, with its own cancel/undo semantics, from every other write skill: it is Forward's own job tracker, not a network or snapshot object); v0.5.75 measured 10,804 for 59 skills after the DOGFOOD-TEMP removal (plan-report-skill-gap gone, 126 characters back); +edit-platform (organization admin settings: banners, webhooks, trusted certificates and later integrations, backups and SAML; an org-level object with its own undo and confirm, not a per-network edit); +edit-source (device logins, jump servers and proxies: secrets-bearing writes with a file-based secret path, a different object and undo from edit-endpoint-profile and edit-workspace; the DOGFOOD removal gives back about 120); +edit-network (network, location, cluster and tag-definition structure: a different object and undo from edit-device-tags, which only puts tags on devices; edit-workspace is a temporary network); v0.5.73 measured 10,418 for 57 skills after edit-snapshot absorbed edit-snapshot-note and edit-snapshot-reprocess; +inspect-platform (one read for everything an administrator sets up, secrets removed; it replaces ten unserved areas, not a view of any existing skill: inspect-collection view config is per network and partial); v0.5.66 measured 10,440 for 57 skills after plan-health-check was folded into plan-incident-triage; +edit-alias (a named group of hosts, devices, interfaces or headers that checks refer to by name: a different object, with its own per-snapshot effect and undo, from every other write skill; its fields do not fit edit-checks within the input ceiling); +edit-data-connector (a per-network HTTP source, a different object and undo from every other write skill, including edit-data-file); +edit-data-file (uploading and attaching a dataset is a different object and undo from every other write skill: upload has none at all); +inspect-access and edit-access (access is a different object, with its own refusal explanation, from every other skill); +edit-org-property (an org-wide setting is a different object and undo from every other write skill);  +edit-workspace (a temporary network to try a collection change off production; a different object and undo from edit-collection and edit-endpoint-profile);  +edit-endpoint-profile (the only way to try an extra OID on one endpoint, a new object with its own undo, not a view of edit-collection);  sum of len(name)+len(description) over all skills; v0.5.26 measured 10,218 for 56 skills, v0.5.27 9,064 for 50 (merged views)
)

func descriptionCap(name string) int {
	switch {
	case strings.HasPrefix(name, "plan-"):
		return maxPlaybookDesc
	}
	return maxDescription
}

func TestEveryDescriptionIsWithinItsCap(t *testing.T) {
	for _, name := range Names() {
		m, err := Describe(name)
		if err != nil {
			t.Fatal(err)
		}
		if c := descriptionCap(name); len(m.Description) > c {
			t.Errorf("%s: description is %d characters, cap %d (over by %d). Say less; put detail in SKILL.md, not the description", name, len(m.Description), c, len(m.Description)-c)
		}
	}
}

func TestAlwaysLoadedBudget(t *testing.T) {
	total := 0
	for _, name := range Names() {
		m, _ := Describe(name)
		total += len(m.Name) + len(m.Description)
	}
	if total > alwaysLoadedBudget {
		t.Errorf("always-loaded listing is %d characters (about %d tokens) for %d skills; the budget is %d. A new skill must justify its cost (docs/internal.md, \"Adding a skill\"); raising the budget is a deliberate edit of alwaysLoadedBudget",
			total, total/4, len(Names()), alwaysLoadedBudget)
	}
	t.Logf("always-loaded: %d characters (about %d tokens), %d skills, budget %d", total, total/4, len(Names()), alwaysLoadedBudget)
}

// ---- Adding a skill: the mechanical part of the gate (docs/internal.md) ----

// maxReadInputs is how many inputs a new read skill may take. A skill that needs more is two skills in one schema, or a view skill whose
// views should each name their own inputs. The skills below pre-date the rule; each may not grow past the number listed, and none may pass maxInputsEver.
const (
	maxReadInputs  = 8
	maxWriteInputs = 14 // write skills stay at the old ceiling
	maxInputsEver  = 16 // investigate-reachability takes return_path and explain (14) and through and leaving for its search form (16, Craig decided 2026-11-15); verify-change takes commit_id, object_kind, os and protocol for its Predict views (14); inspect-bgp-neighbors takes the routing-app option as one nested object (13); edit-checks takes incident and confirm for its ServiceNow incident actions (13); investigate-reachability takes 16 and find-nqe-query and inspect-edge 13 (each raise is recorded on its own wideReadSkills line); every other skill stays at 12 or fewer
)

var wideReadSkills = map[string]int{
	"check-network-compliance": 11,
	"inspect-bgp-neighbors":    13, // routing adds the routing-app option
	"compare-nqe-results":      9,  // after_network_id, key and ignore compare two networks
	"inspect-device-files":     12, // search adds offset to page past 50 matches (a search across files has no single start line to reuse)
	"find-nqe-query":           13, // recursive, intent and source_matches (a recursive listing with an intent filter, and a search of the query sources) plus repository and offset (a library of thousands: only the organization's own queries, and paging past one page; no existing input holds them)
	"validate-nqe-query":       9,  // query_id and commit_id validate a saved library query by id instead of text
	"investigate-reachability": 16, // return_path asks Forward for the return flow in the same search (a Forward parameter, not a view); explain routes adds each hop's forwarding entry, read in one NQE call (an option on the same paths, not a view); through and leaving are the search form's hops and leaving side (Forward's Search-page query; Craig raised the cap to 16 on 2026-11-15); no existing input holds any of them
	// Merged views (v0.5.27): each view names its own inputs in SKILL.md and rejects another view's, so the schema is wide and the call is not.
	"inspect-platform":               10, // area license_usage takes start and end for its per-licence CCH series and use over time (a window, not an area of its own)
	"verify-change":                  14, // view describe and view impact take device; view ai_summary adds summary_kind; views history and config add commit_id
	"inspect-topology":               9,  // kind maps adds map_id (one saved map's coverage)
	"inspect-edge":                   13, // view exits | public_addresses | trace_sources | internet_advertised (its addresses and AS lists are one nested option, advertised, which raised 12 to 13)
	"inspect-inventory":              11, // kind ip_owner adds ips; kind devices adds compare_to_snapshot_id
	"inspect-access":                 12, // view activity adds since, until, method and status
	"investigate-collection-failure": 9,  // view slow adds compare_to_snapshot_id
	"inspect-vulnerabilities":        10, // view devices; threat_exposure_experimental is one nested option (experimental, read only)
	"inspect-collection":             11, // view config reads a network of tens of thousands of devices: collector (a filter), names_only (compact pairs) and device (one device's full record with login ids)
}

func inputCount(m Meta) int {
	var s struct {
		Properties map[string]any `json:"properties"`
	}
	_ = json.Unmarshal(m.InputSchema, &s)
	return len(s.Properties)
}

func TestSkillsDeclareAClusterAndSummary(t *testing.T) {
	valid := map[string]bool{}
	for _, c := range Clusters {
		valid[c.Name] = true
	}
	for _, name := range Names() {
		m, _ := Describe(name)
		if !valid[m.Cluster] {
			t.Errorf("%s: metadata cluster %q is not one of the clusters in skills.Clusters; a new skill declares the cluster it sits in", name, m.Cluster)
		}
		if n := len(strings.Fields(m.Summary)); n == 0 || n > 6 {
			t.Errorf("%s: metadata summary %q must be 1 to 6 words (it stands for the skill in the agents block)", name, m.Summary)
		}
	}
}

func TestInputCountsStayBounded(t *testing.T) {
	for _, name := range Names() {
		m, _ := Describe(name)
		n := inputCount(m)
		if n > maxInputsEver {
			t.Errorf("%s takes %d inputs; no skill takes more than %d. Split it, or move rarely used inputs into a view", name, n, maxInputsEver)
		}
		if m.Class == "write" && n > maxWriteInputs {
			t.Errorf("%s takes %d inputs; a write skill takes at most %d (the 16 ceiling is for investigate-reachability's search form)", name, n, maxWriteInputs)
		}
		if m.Class != "write" {
			limit := maxReadInputs
			if w, ok := wideReadSkills[name]; ok {
				limit = w
			}
			if n > limit {
				t.Errorf("%s takes %d inputs; a read skill takes at most %d (docs/internal.md, \"Adding a skill\")", name, n, limit)
			}
		}
	}
}

// Every skill but the router is the expected answer of at least one routing case that names the skill it is most likely to be confused with.
// A skill with no case against its rival has never been shown to be distinguishable from it.
func TestEverySkillHasARoutingCaseAgainstARival(t *testing.T) {
	b, err := os.ReadFile("../evals/routing.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Expect string `json:"expect"`
		Rival  string `json:"rival"`
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, c := range cases {
		if c.Expect != "" && c.Rival != "" {
			target, _ := Resolve(c.Expect)
			have[target] = true
			if _, ok := Aliases()[c.Rival]; ok {
				t.Errorf("routing case rival %q is an alias; name the surviving skill", c.Rival)
			}
		}
	}
	for _, name := range Names() {
		if name != "plan-investigation" && !have[name] {
			t.Errorf("%s: no evals/routing.json case expects it with a rival; add 1-2 cases against its nearest rival", name)
		}
	}
}

// Offline routing may not get worse. `fwdctl which` ranks the router table of plan-investigation; this is a floor for that table, not the
// model-based eval (cmd/skill-eval --routing). Raise the floor when you improve the table; never lower it to land a change.
func TestOfflineRoutingDoesNotRegress(t *testing.T) {
	n, top1, top4, misses := routingOffline(t)
	const floor1, floor4 = 72, 95 // v0.5.75 measured 73 and 97 of 106 (DOGFOOD-TEMP cases removed; inspect-networks and inspect-platform rows widened); v0.5.57 measured 72 and 94 of 101 (duration questions, and edit-* down-weighted for diagnostic ones); v0.5.25 measured 47 and 61 of 72 cases; v0.5.26 55 and 70 of 75; v0.5.27 59 and 79 of 82; v0.5.28 60 and 81 of 84
	t.Logf("offline routing: %d cases, first %d, top four %d", n, top1, top4)
	if top1 < floor1 || top4 < floor4 {
		t.Errorf("offline routing fell: first %d (floor %d), top four %d (floor %d); missed: %s", top1, floor1, top4, floor4, strings.Join(misses, " | "))
	}
}
