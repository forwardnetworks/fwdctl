package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `nqe features` lists every NQE feature flag Forward has, with its org property, default, kind and whether it is on for the check in effect; --features turns flags on for the
// offline checker the way an organization with those org properties would have them.
func TestNQEFeaturesListsEachFlagWithItsOrgPropertyDefaultAndKind(t *testing.T) {
	needsNQETools(t)
	code, out, errOut := call(t, []string{"nqe", "features"}, "", nil)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var got struct {
		Features []struct {
			Name        string `json:"name"`
			OrgProperty string `json:"org_property"`
			Default     bool   `json:"default"`
			Kind        string `json:"kind"`
			Enabled     bool   `json:"enabled"`
		} `json:"features"`
		Note string `json:"note"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	by := map[string]bool{}
	for _, f := range got.Features {
		by[f.Name] = f.Enabled
		if f.OrgProperty == "" || f.Kind == "" {
			t.Errorf("incomplete: %+v", f)
		}
	}
	if len(got.Features) != 15 || !by["security-rules-panos"] || by["lldp-chassis-id"] || by["l3-transit-network"] || !by["cis-benchmarks"] || !by["trim-builtin"] {
		t.Errorf("features = %v", by)
	}
	if !strings.Contains(got.Note, "NQE_ORDERED_LIST") {
		t.Errorf("the note should say ordered lists are retired: %q", got.Note)
	}
	_, out, _ = call(t, []string{"nqe", "features", "--features", "l2-bridge-network,lldp-chassis-id"}, "", nil)
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	on := map[string]bool{}
	for _, f := range got.Features {
		on[f.Name] = f.Enabled
	}
	if !on["l2-bridge-network"] || !on["lldp-chassis-id"] || on["l2-switch-network"] || !on["security-rules-panos"] {
		t.Errorf("with --features: %v", on)
	}
}

func TestNQELintFeaturesFlagMakesAGatedFieldValidAndEnvDoesToo(t *testing.T) {
	needsNQETools(t)
	const q = "foreach device in network.devices foreach h in device.hosts select {o: h.os}" // additional-host-info, off by default
	code, out, _ := call(t, []string{"nqe", "lint", "-"}, q, nil)
	if code != 1 || !strings.Contains(out, "NQE_ADDITIONAL_HOST_INFO") || !strings.Contains(out, "--features additional-host-info") {
		t.Errorf("by default the field is behind a flag and the diagnostic says which: %d %s", code, out)
	}
	if code, out, _ = call(t, []string{"nqe", "lint", "--features", "additional-host-info", "-"}, q, nil); code != 0 || !strings.Contains(out, `"valid": true`) {
		t.Errorf("--features turns it on: %d %s", code, out)
	}
	t.Setenv("FORWARD_NQE_FEATURES", "NQE_ADDITIONAL_HOST_INFO")
	if code, out, _ = call(t, []string{"nqe", "lint", "-"}, q, nil); code != 0 {
		t.Errorf("FORWARD_NQE_FEATURES (an org property name) turns it on: %d %s", code, out)
	}
	t.Setenv("FORWARD_NQE_FEATURES", "")
	if code, out, errOut := call(t, []string{"nqe", "lint", "--features", "no-such", "-"}, q, nil); code == 0 || !strings.Contains(out+errOut, "security-rules-panos") {
		t.Errorf("an unknown feature is refused with the list: %d %s %s", code, out, errOut)
	}
}

// context schema shows Forward's FULL model (an author can find securityPolicy) unless features are asked for, and then it shows what an organization with those flags sees.
func TestContextSchemaIsTheFullModelUnlessFeaturesAreGiven(t *testing.T) {
	needsDataModel(t)
	_, out, _ := call(t, []string{"context", "schema", "securityPolicy"}, "", nil)
	if !strings.Contains(out, "network.devices.securityPolicy") {
		t.Errorf("the full model has securityPolicy: %s", out[:min(len(out), 300)])
	}
	_, out, _ = call(t, []string{"context", "schema", "securityPolicy", "--features", "none"}, "", nil)
	if strings.Contains(out, "network.devices.securityPolicy.scopes") {
		t.Errorf("with every feature off the security policy is not in the model: %s", out[:min(len(out), 300)])
	}
}

// fwdctl's own experimental lint rules are listed beside Forward's feature flags and turned on with --experimental (or FORWARD_NQE_EXPERIMENTAL); a rule only warns.
func TestNQELintExperimentalFlagTurnsOnAPerfRuleAndFeaturesListsTheRules(t *testing.T) {
	needsNQETools(t)
	const q = "foreach device in network.devices\nforeach command in device.outputs.commands\nselect {n: length(regexMatches(command.response, re`x (?<y>\\S+)`))}"
	code, out, _ := call(t, []string{"nqe", "lint", "-"}, q, nil)
	if code != 0 || strings.Contains(out, "experimental-perf-command-response") {
		t.Errorf("off by default: %d %s", code, out)
	}
	code, out, _ = call(t, []string{"nqe", "lint", "--experimental", "perf-command-response", "-"}, q, nil)
	if code != 0 || !strings.Contains(out, "experimental-perf-command-response") || !strings.Contains(out, `"valid": true`) {
		t.Errorf("--experimental warns and the query stays valid: %d %s", code, out)
	}
	t.Setenv("FORWARD_NQE_EXPERIMENTAL", "all")
	if _, out, _ = call(t, []string{"nqe", "lint", "-"}, q, nil); !strings.Contains(out, "experimental-perf-command-response") {
		t.Errorf("FORWARD_NQE_EXPERIMENTAL: %s", out)
	}
	t.Setenv("FORWARD_NQE_EXPERIMENTAL", "")
	_, out, _ = call(t, []string{"nqe", "features"}, "", nil)
	var got struct {
		Rules []struct {
			Name, Evidence string
			Enabled        bool
		} `json:"experimental_rules"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Rules) == 0 || got.Rules[0].Name != "perf-command-response" || got.Rules[0].Evidence == "" || got.Rules[0].Enabled {
		t.Errorf("features lists the experimental rules: %v %s", err, out)
	}
	if code, out, errOut := call(t, []string{"nqe", "lint", "--experimental", "bogus", "-"}, q, nil); code == 0 || !strings.Contains(out+errOut, "perf-command-response") {
		t.Errorf("an unknown rule is refused with the list: %d %s %s", code, out, errOut)
	}
}

// `nqe features` marks no feature experimental from 26.12, and its help says the security-rules features were experimental and off through 26.11 and are on by default in 26.12,
// so an author on a 26.11 organization knows device.securityPolicy may be missing there.
func TestNQEFeaturesSaysTheSecurityRulesAreReleasedIn2612(t *testing.T) {
	needsNQETools(t)
	_, out, _ := call(t, []string{"nqe", "features"}, "", nil)
	var got struct {
		Features []struct {
			Name         string `json:"name"`
			Experimental bool   `json:"experimental"`
			Enabled      bool   `json:"enabled"`
		} `json:"features"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range got.Features {
		rules := f.Name == "security-rules-panos" || f.Name == "security-rules-fortios"
		if f.Experimental || (rules && !f.Enabled) {
			t.Errorf("%s experimental=%v enabled=%v", f.Name, f.Experimental, f.Enabled)
		}
		if rules {
			n++
		}
	}
	_, help, _ := call(t, []string{"nqe", "features", "--help"}, "", nil)
	if n != 2 || !strings.Contains(help, "26.12") || !strings.Contains(help, "NQE_SECURITY_RULES_PANOS") || !strings.Contains(help, "through 26.11") {
		t.Errorf("help: %s", help)
	}
}

// A project's .fwdctl.json says which NQE features its organizations have, so lint and the language server need no flag; the nearest file above the working directory wins, and a flag still overrides it.
func TestProjectFileSetsNQEFeatures(t *testing.T) {
	needsNQETools(t)
	const q = "foreach device in network.devices select {p: device.securityPolicy}"
	dir := t.TempDir()
	sub := filepath.Join(dir, "queries", "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".fwdctl.json"), []byte(`{"nqe": {"features": ["security-rules-panos"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FORWARD_NQE_FEATURES", "")
	t.Chdir(sub)
	if code, out, _ := call(t, []string{"nqe", "lint", "-"}, q, nil); code != 0 || !strings.Contains(out, `"valid": true`) {
		t.Errorf("the project file two levels up turns the feature on: %d %s", code, out)
	}
	if code, out, _ := call(t, []string{"nqe", "lint", "--features", "none", "-"}, q, nil); code != 1 {
		t.Errorf("--features overrides the project file: %d %s", code, out)
	}
}
