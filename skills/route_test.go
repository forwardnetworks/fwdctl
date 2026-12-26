package skills

import "testing"

// Route is the offline first guess: each of these questions must put the expected skill first or second. (The routing eval, which uses a
// model, is the real measure; this keeps the table and the matcher from drifting apart.)
func TestRouteFindsTheRightSkillOrPlaybook(t *testing.T) {
	for q, want := range map[string]string{
		"Why can't A reach B on tcp/443?":                             "plan-troubleshoot-connectivity",
		"Which CVEs affect our devices?":                              "inspect-vulnerabilities",
		"Is the network healthy?":                                     "plan-incident-triage",
		"What changed since last week?":                               "plan-what-changed",
		"Are the PCI and corporate zones isolated?":                   "plan-security-posture",
		"Do we comply with the logging policy? I need audit evidence": "plan-compliance-audit",
		"Tag these devices as edge":                                   "edit-device-tags",
		"How many devices per vendor?":                                "inspect-inventory",
		"Is it safe to make this ACL change?":                         "plan-change-review",
		"Tell me about device atl-ce01":                               "plan-device-audit",
	} {
		got, err := Route(q, 3)
		if err != nil || len(got) == 0 {
			t.Errorf("%q: %v %v", q, got, err)
			continue
		}
		ok := false
		for i, s := range got {
			ok = ok || (i < 2 && s.Skill == want)
		}
		if !ok {
			t.Errorf("%q: want %s in the top two, got %+v", q, want, got)
		}
	}
	if got, _ := Route("What is the capital of France?", 3); len(got) != 0 {
		t.Errorf("an unrelated question must match nothing: %+v", got)
	}
}

// Two rows of one skill can tie. The answer must not depend on the order the words are added up in: the same question gets the same
// suggestions every time.
func TestRouteIsTheSameEveryTime(t *testing.T) {
	const q = "Which controller-managed setups already exist across all networks and workspaces?"
	first, err := Route(q, 4)
	if err != nil || len(first) == 0 {
		t.Fatalf("%v %v", first, err)
	}
	for i := range 300 {
		got, err := Route(q, 4)
		if err != nil {
			t.Fatal(err)
		}
		for j := range first {
			if got[j] != first[j] {
				t.Fatalf("run %d, suggestion %d: %+v, first %+v", i, j, got[j], first[j])
			}
		}
	}
}
