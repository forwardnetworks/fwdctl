package skills_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/result"
)

// The security rules kind is marked experimental only on 26.11 and earlier, or when the release cannot be read; the old kind name answers the same.
func TestInventorySecurityRulesIsExperimentalOnlyBefore2612(t *testing.T) {
	row := map[string]any{"Device": "fw1", "Vendor": "FORTINET", "Scope": "root", "Rulebases": 2, "Rules": 40, "Address objects": 900}
	for _, c := range []struct {
		release      string
		experimental bool
	}{{"26.11.6-01", true}, {"26.9.4-02", true}, {"", true}, {"26.12.0-10", false}, {"27.1.0", false}} {
		for _, kind := range []string{"security_rules", "security_rules_experimental"} {
			routes := map[string]fwdtest.Handler{
				snapsPath: ready("s1"),
				nqePath:   fwdtest.Const(200, map[string]any{"items": []any{row}, "totalNumItems": 1}),
			}
			if c.release != "" {
				routes["GET /api/version"] = fwdtest.Const(200, map[string]any{"version": c.release, "release": c.release, "build": "b"})
			}
			r, _ := mustRun(t, "inspect-inventory", routes, `{"network_id":"n1","kind":"`+kind+`"}`)
			all := r.Finding + " | " + strings.Join(r.Limits, " | ")
			want := `"experimental":false`
			if c.experimental {
				want = `"experimental":true`
			}
			if r.Status != result.OK || !strings.Contains(jsonOf(r), want) || strings.Contains(all, "EXPERIMENTAL") != c.experimental {
				t.Errorf("%q %s: want %s: %s", c.release, kind, want, all)
			}
			if !c.experimental && !strings.Contains(all, "can turn them off") {
				t.Errorf("%q %s: the flags can still be off: %s", c.release, kind, all)
			}
		}
	}
}

// 26.12 has neither scope.zoneObjects nor scope.regions (removed in 26.11): a query naming them is refused, and Forward's reason must reach the caller.
func TestInventorySecurityRulesQueryUsesOnlyFieldsForward2612Has(t *testing.T) {
	row := map[string]any{"Device": "fw1", "Vendor": "FORTINET", "Scope": "root", "Rulebases": 2, "Rules": 40, "Address objects": 900}
	strict := func(_ *http.Request, b []byte) (int, any) {
		if s := string(b); strings.Contains(s, "scope.zoneObjects") || strings.Contains(s, "scope.regions") {
			return 400, map[string]any{"message": "Error encountered while executing the NQE query", "completionType": "FAILED", "errors": []any{map[string]any{"message": "Record does not have field"}}}
		}
		return 200, map[string]any{"items": []any{row}, "totalNumItems": 1}
	}
	r, _ := mustRun(t, "inspect-inventory", map[string]fwdtest.Handler{snapsPath: ready("s1"), nqePath: strict}, `{"network_id":"n1","kind":"security_rules"}`)
	if r.Status != result.OK || !strings.Contains(jsonOf(r), `"current_build_fields":true`) {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
}

func TestInventorySecurityRulesFailureCarriesForwardsReason(t *testing.T) {
	routes := map[string]fwdtest.Handler{snapsPath: ready("s1"), nqePath: fwdtest.Const(400, map[string]any{"message": "Error encountered while executing the NQE query", "completionType": "FAILED", "errors": []any{map[string]any{"message": "Record does not have field xyz"}}})}
	_, _, err := runSkill(t, "inspect-inventory", routes, `{"network_id":"n1","kind":"security_rules"}`)
	if err == nil || !strings.Contains(err.Error(), "Record does not have field xyz") {
		t.Fatalf("%v", err)
	}
}
