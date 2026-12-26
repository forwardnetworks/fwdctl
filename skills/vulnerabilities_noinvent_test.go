package skills_test

import (
	"encoding/json"
	"regexp"
	"sort"
	"testing"
)

// A Forward that lists exactly two CVEs must produce an answer that names exactly those two: no third identifier anywhere in the result,
// and the count is two. (The model-side check, that an agent reading this does not invent a third, is the eval; this pins the skill.)
func TestVulnerabilitiesNamesExactlyTheCVEsForwardListedAndInventsNone(t *testing.T) {
	want := []string{"CVE-2024-0001", "CVE-2024-0002"}
	r, _ := vuln(t, vulnRoutes([]map[string]any{
		cve(want[0], "CRITICAL", map[string]int{"VULNERABLE": 2}, true),
		cve(want[1], "MEDIUM", map[string]int{"VULNERABLE": 1, "NOT_VULNERABLE": 4}, false),
	}), netIn+"}")

	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, id := range regexp.MustCompile(`CVE-\d{4}-\d{4,}`).FindAllString(string(b), -1) {
		seen[id] = true
	}
	var got []string
	for id := range seen {
		got = append(got, id)
	}
	sort.Strings(got)
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("the result names %v, Forward listed %v", got, want)
	}

	cves := 0
	for _, e := range r.Evidence {
		if _, ok := e.Detail["cve"]; ok {
			cves++
		}
	}
	if cves != len(want) {
		t.Errorf("evidence carries %d CVE rows, Forward listed %d", cves, len(want))
	}
}
