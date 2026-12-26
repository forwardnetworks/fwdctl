package skills_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/nqelint"
	"github.com/forwardnetworks/fwdctl/nqeschema"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/skills"
)

// A NAT query that reads the deprecated headerMatches.ipv4Dst (Forward 26.11 replaced it with ipv4DstSet; the UI warns about it on save).
const deprecatedNATQuery = `foreach d in network.devices foreach e in d.natEntries select {name: e.name, dst: e.headerMatches.ipv4Dst}`

func needsCorpora(t *testing.T) {
	t.Helper()
	if !nqelint.CorporaPresent() {
		t.Skip("this build carries no NQE data model")
	}
}

// deprecationLimit is the limits line that names a deprecated field and its replacement, or "".
func deprecationLimit(r result.Result, field, replacement string) string {
	for _, l := range r.Limits {
		if strings.Contains(l, "deprecated") && strings.Contains(l, field) && strings.Contains(l, replacement) {
			return l
		}
	}
	return ""
}

// G24: a query that uses a deprecated field passed the offline check, and edit-nqe-query saved it without a word; the UI then warned.
// The dry run, which is where a person decides, and the apply both name each deprecation with Forward's replacement. The save is not refused.
func TestEditNQEQueryNamesDeprecatedFieldsInTheDryRunAndTheApply(t *testing.T) {
	needsCorpora(t)
	src, _ := json.Marshal(deprecatedNATQuery)
	r, srv := mustRun(t, "edit-nqe-query", libraryRoutes("", true), `{"path":"/Team/q","source":`+string(src)+`}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || writes(srv) != 0 {
		t.Fatalf("a deprecation is a warning, not a refusal: %s %s writes=%d", r.Status, r.Mode, writes(srv))
	}
	if deprecationLimit(r, "ipv4Dst", "ipv4DstSet") == "" {
		t.Errorf("the dry run must name the deprecated field and its replacement: %q", r.Limits)
	}
	r, _ = mustRun(t, "edit-nqe-query", libraryRoutes("", true), `{"path":"/Team/q","source":`+string(src)+`,"apply":true}`)
	if r.Status != result.OK || r.Mode != result.ModeApplied {
		t.Fatalf("the apply saves it: %s %s", r.Status, r.Mode)
	}
	if deprecationLimit(r, "ipv4Dst", "ipv4DstSet") == "" {
		t.Errorf("the apply must name the deprecated field and its replacement: %q", r.Limits)
	}
}

func TestEditNQEQueryCleanQueryHasNoDeprecationLine(t *testing.T) {
	needsCorpora(t)
	r, _ := mustRun(t, "edit-nqe-query", libraryRoutes("", true), `{"path":"/Team/q","source":"`+goodQuery+`"}`)
	for _, l := range r.Limits {
		if strings.Contains(l, "deprecated") {
			t.Errorf("a query with no deprecated construct must not get a deprecation line: %q", l)
		}
	}
}

var deprecatedDst = regexp.MustCompile(`headerMatches\.ipv4Dst([^S]|$)`)

// G24: `fwdctl context nqe "nat destination"` handed an author examples that read headerMatches.ipv4Dst, with nothing to say it is deprecated.
// The examples are Forward's own and are not edited here; each returned example that uses a deprecated construct says so, with the replacement.
func TestContextNQEExamplesSayWhichDeprecatedFieldsTheyUse(t *testing.T) {
	needsCorpora(t)
	out, err := skills.Context(context.Background(), "nqe", "nat destination", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out["examples"])
	var exs []map[string]any
	if err := json.Unmarshal(b, &exs); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, e := range exs {
		q, _ := e["query"].(string)
		if !deprecatedDst.MatchString(q) {
			continue
		}
		seen++
		notes, _ := json.Marshal(e["deprecations"])
		if !strings.Contains(string(notes), "ipv4Dst") || !strings.Contains(string(notes), "ipv4DstSet") {
			t.Errorf("an example reading headerMatches.ipv4Dst must say it is deprecated and name ipv4DstSet: %s", notes)
		}
	}
	if seen == 0 {
		t.Fatal("no returned example reads headerMatches.ipv4Dst: the corpus or the search changed, so this test proves nothing; pick another question")
	}
}

// Our own NQE (every ```nqe block in a skill's SKILL.md or reference notes) teaches no deprecated construct: an author copies it.
func TestSkillNQEBlocksUseNoDeprecatedConstruct(t *testing.T) {
	needsCorpora(t)
	files, _ := filepath.Glob("*/SKILL.md")
	refs, _ := filepath.Glob("*/reference/*.md")
	files = append(files, refs...)
	blocks := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, blk := range fencedNQE(string(b)) {
			blocks++
			// the linter's own deprecation predicate, through its exported notes, so this test cannot drift from it
			for _, n := range nqelint.DeprecationNotes(nqelint.Lint(blk)) {
				t.Errorf("%s, nqe block %d: %s", f, i+1, n)
			}
		}
	}
	if blocks == 0 {
		t.Fatal("no ```nqe block found: the glob or the fence changed")
	}
}

// The IpAddressSet section of reference/gotchas.md shows the forms that work on a Set field: each of its blocks lints with no error.
func TestIpAddressSetSectionExamplesLintClean(t *testing.T) {
	if !nqeschema.Available() {
		t.Skip("this build carries no schema")
	}
	needsCorpora(t)
	b, err := os.ReadFile("author-nqe-query/reference/gotchas.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	i := strings.Index(text, "## An IpAddressSet is not a list")
	if i < 0 {
		t.Fatal("the IpAddressSet section is missing")
	}
	sec := text[i+1:]
	if j := strings.Index(sec, "\n## "); j >= 0 {
		sec = sec[:j]
	}
	blks := fencedNQE(sec)
	if len(blks) == 0 {
		t.Fatal("the IpAddressSet section has no ```nqe block")
	}
	for n, blk := range blks {
		for _, d := range nqelint.Lint(blk) {
			if d.Severity == "error" || strings.Contains(d.Message, "is deprecated") {
				t.Errorf("block %d: line %d: %s\n%s", n+1, d.Line, d.Message, blk)
			}
		}
	}
}

func fencedNQE(md string) []string {
	var out []string
	for _, part := range strings.Split(md, "```nqe\n")[1:] {
		if j := strings.Index(part, "```"); j >= 0 {
			out = append(out, part[:j])
		}
	}
	return out
}
