package skills_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/knowledge"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/skills"
)

// orgPropRoutes serves a small configuration (a lower-case key per property) and records PUT/DELETE on /api/config/{property}.
func orgPropRoutes(effective, configured map[string]any, written map[string]string) map[string]fwdtest.Handler {
	routes := cfgRoutes(effective, configured, configured, configured, map[string]any{"advanced_reachability_analysis": "ON_DEMAND", "disable_flow_computation": false, "client_package": "2.0", "zz_new_property": 5})
	for _, p := range []string{"advanced_reachability_analysis", "disable_flow_computation", "zz_new_property", "client_package"} {
		p := p
		routes["PUT /api/config/"+p] = func(r *http.Request, _ []byte) (int, any) {
			v := r.URL.Query().Get("value") // the value travels as a query parameter
			written[p] = v
			effective[p] = v
			if v == "true" {
				effective[p] = true
			}
			return 200, effective
		}
		routes["DELETE /api/config/"+p] = func(*http.Request, []byte) (int, any) {
			written[p] = "DELETE"
			delete(effective, p)
			return 204, nil
		}
	}
	return routes
}

func TestOrgPropertyTableClassifiesEveryPropertyOrSaysUnclassified(t *testing.T) {
	names := knowledge.OrgPropertyNames()
	if len(names) < 100 {
		t.Skip("this build carries no property table")
	}
	ok := map[string]bool{"safe": true, "caution": true, "dangerous": true, "unclassified": true}
	unclassified := 0
	for _, n := range names {
		p, _ := knowledge.OrgPropertyInfo(n)
		if !ok[p.Risk] || strings.TrimSpace(p.Reason) == "" {
			t.Errorf("%s has risk %q and reason %q: every property is classified or reported unclassified, with a reason", n, p.Risk, p.Reason)
		}
		if p.Risk == "unclassified" {
			unclassified++
		}
		if p.Risk == "dangerous" && strings.TrimSpace(p.Consequence) == "" {
			t.Errorf("%s is dangerous but says nothing about what breaks", n)
		}
	}
	t.Logf("%d properties, %d unclassified (treated as caution)", len(names), unclassified)
}

func TestListOrgPropertiesShowsRiskAndAnUnknownPropertyIsNeverSafe(t *testing.T) {
	effective := map[string]any{"advanced_reachability_analysis": "ON_DEMAND", "disable_flow_computation": false, "zz_new_property": 5}
	r, _ := mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, map[string]string{}), `{}`)
	rows := r.Evidence[0].Detail["properties"].([]map[string]any)
	by := map[string]map[string]any{}
	for _, x := range rows {
		by[x["property"].(string)] = x
	}
	if r.Status != result.OK || by["DISABLE_FLOW_COMPUTATION"]["risk"] != "dangerous" && knowledge.OrgPropertyNames() != nil {
		t.Fatalf("%s %v", r.Status, by["DISABLE_FLOW_COMPUTATION"])
	}
	if by["ZZ_NEW_PROPERTY"]["risk"] != "unclassified" {
		t.Errorf("a property newer than the table must be unclassified, never safe: %v", by["ZZ_NEW_PROPERTY"])
	}
}

func TestSetOrgPropertyDryRunShowsBeforeAfterUndoAndWritesNothing(t *testing.T) {
	if len(knowledge.OrgPropertyNames()) == 0 {
		t.Skip("this build carries no property table")
	}
	effective, written := map[string]any{"advanced_reachability_analysis": "ON_DEMAND"}, map[string]string{}
	r, srv := mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"ADVANCED_REACHABILITY_ANALYSIS","value":"ASYNC"}`)
	if r.Status != result.OK || r.Mode != result.ModeDryRun || writes(srv) != 0 || len(r.Changes) != 1 {
		t.Fatalf("%s %s writes=%d", r.Status, r.Finding, writes(srv))
	}
	if !strings.Contains(r.Changes[0].Undo, "clear the organization override") || !strings.Contains(strings.Join(r.Limits, " "), "ORGANIZATION-wide") || !strings.Contains(strings.Join(r.Limits, " "), "processed after the change") {
		t.Errorf("undo %q limits %v", r.Changes[0].Undo, r.Limits)
	}
	// a value Forward does not accept is refused with the accepted ones named
	r, srv = mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"ADVANCED_REACHABILITY_ANALYSIS","value":"SOMETIMES"}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "ASYNC") || writes(srv) != 0 {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
}

func TestDangerousOrgPropertyNeedsConfirmAndThenAppliesAndReadsBack(t *testing.T) {
	if len(knowledge.OrgPropertyNames()) == 0 {
		t.Skip("this build carries no property table")
	}
	effective, written := map[string]any{"disable_flow_computation": false}, map[string]string{}
	r, srv := mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"DISABLE_FLOW_COMPUTATION","value":"true","apply":true}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "confirm") || writes(srv) != 0 || len(written) != 0 {
		t.Fatalf("a dangerous property is not applied without confirm: %s %s", r.Status, r.Finding)
	}
	r, _ = mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"DISABLE_FLOW_COMPUTATION","value":"true","apply":true,"confirm":"disable_flow_computation"}`)
	if r.Status != result.OK || !r.Changes[0].Applied || written["disable_flow_computation"] == "" {
		t.Fatalf("%s %s %v", r.Status, r.Finding, written)
	}
}

func TestOrgPropertyRefusesWhatForwardOnlySupportMayChangeAndWhatDoesNotExist(t *testing.T) {
	if len(knowledge.OrgPropertyNames()) == 0 {
		t.Skip("this build carries no property table")
	}
	effective, written := map[string]any{"client_package": "2.0"}, map[string]string{}
	r, srv := mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"CLIENT_PACKAGE","value":"3.0"}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "Forward support") || writes(srv) != 0 {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
	if !strings.Contains(r.Finding, "--support-token-file") || !strings.Contains(r.Finding, "org_id") {
		t.Errorf("the refusal should say how to use the support route: %s", r.Finding)
	}
	r, _ = mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"NOT_A_PROPERTY","value":"1"}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "defines no organization property") {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
}

func TestUnclassifiedOrgPropertyNeedsConfirmToo(t *testing.T) {
	effective, written := map[string]any{"zz_new_property": 5}, map[string]string{}
	r, _ := mustRun(t, "edit-org-property", orgPropRoutes(effective, map[string]any{}, written), `{"property":"ZZ_NEW_PROPERTY","value":"6","apply":true}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "unclassified") || len(written) != 0 {
		t.Fatalf("%s %s", r.Status, r.Finding)
	}
}

// With org_id the property is read and written on THAT organization through the support routes (/api/orgs/{id}/config), never the login's own and never global-config. The dry run names the target (id and name),
// apply needs confirm = "<property> <org_id>", and a login without support authority is refused with the reason.
func TestEditOrgPropertyOnAnotherOrganization(t *testing.T) {
	if len(knowledge.OrgPropertyNames()) == 0 {
		t.Skip("the property table is not in this build")
	}
	var puts []string
	ospf := false
	routes := map[string]fwdtest.Handler{
		"GET /api/version":    fwdtest.Const(200, map[string]any{"version": "26.9.4", "release": "26.9.4-02", "build": "b"}),
		"GET /api/admin/orgs": fwdtest.Const(200, []any{map[string]any{"id": "1707", "name": "Example Org"}, map[string]any{"id": "1", "name": "Forward Networks"}}),
		"GET /api/orgs/1707/config": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("filter") == "CONFIGURED" {
				return 200, map[string]any{}
			}
			return 200, map[string]any{"predict_model_ospf": ospf}
		},
		"GET /api/global-config": fwdtest.Const(200, map[string]any{"predict_model_ospf": false}),
		"PUT /api/orgs/1707/config/predict_model_ospf": func(r *http.Request, _ []byte) (int, any) {
			puts = append(puts, r.URL.Query().Get("value"))
			ospf = true
			return 200, map[string]any{"predict_model_ospf": true}
		},
		"GET /api/config": func(*http.Request, []byte) (int, any) {
			t.Errorf("the login's own organization must not be read")
			return 200, map[string]any{}
		},
	}
	in := func(extra string) string {
		return `{"org_id":"1707","property":"predict_model_ospf","value":"true"` + extra + `}`
	}
	// a read with org_id reads the target organization's value, never the login's own (GET /api/config fails the test)
	r, _ := mustRun(t, "edit-org-property", routes, `{"org_id":"1707","property":"predict_model_ospf"}`)
	if r.Status != result.OK || len(puts) != 0 || r.Mode == result.ModeApplied || r.Evidence[0].Detail["value"] != "false" || !strings.Contains(r.Finding+jsonOf(r), "1707") {
		t.Fatalf("a read with org_id reads that organization: %s %q %v puts=%v", r.Status, r.Finding, r.Evidence[0].Detail, puts)
	}
	ospf = true
	if r, _ = mustRun(t, "edit-org-property", routes, `{"org_id":"1707","property":"predict_model_ospf"}`); r.Evidence[0].Detail["value"] != "true" {
		t.Fatalf("the read follows the target organization's value: %v", r.Evidence[0].Detail)
	}
	ospf = false
	r, _ = mustRun(t, "edit-org-property", routes, in(""))
	b := jsonOf(r)
	if r.Mode != result.ModeDryRun || len(puts) != 0 || !strings.Contains(b, "1707") || !strings.Contains(b, "Example Org") || !strings.Contains(b, "PREDICT_MODEL_OSPF") {
		t.Fatalf("dry run: %s %v %s", r.Mode, puts, b)
	}
	r, _ = mustRun(t, "edit-org-property", routes, in(`,"apply":true`))
	if r.Status == result.OK || len(puts) != 0 {
		t.Fatalf("apply without confirm must refuse: %s %v", r.Status, puts)
	}
	r, _ = mustRun(t, "edit-org-property", routes, in(`,"apply":true,"confirm":"predict_model_ospf 1707"`))
	if r.Status != result.OK || len(puts) != 1 || puts[0] != "true" || !strings.Contains(r.Finding, "Example Org") {
		t.Fatalf("apply: %s %v %s", r.Status, puts, r.Finding)
	}
	if !strings.Contains(strings.Join(r.Limits, " "), "main login") {
		t.Errorf("the result says which login made the change: %v", r.Limits)
	}
	// an organization the login cannot administer
	routes["GET /api/orgs/1707/config"] = fwdtest.Const(403, map[string]any{"message": "no"})
	r, _ = mustRun(t, "edit-org-property", routes, in(""))
	if r.Status != result.Unknown || !strings.Contains(strings.Join(r.Limits, " "), "support") {
		t.Errorf("403: %s %v", r.Status, r.Limits)
	}
}

// A property only Forward support may change (admin NONE in Forward) must still be settable on another organization with org_id: that route is the support route (another organization's
// configuration is readable only with support authority), and the refusal is for a login that has no org_id. THREAT_EXPOSURE and EDGE_ASSETS_IN_SOURCES are ON_PREMISES in Forward 26.11.0-10;
// CLIENT_PACKAGE stands for a NONE property here.
func TestEditOrgPropertyWithOrgIDIsNotRefusedAsSupportOnly(t *testing.T) {
	if p, ok := knowledge.OrgPropertyInfo("CLIENT_PACKAGE"); !ok || p.Admin != "NONE" {
		t.Skip("the property table is not in this build, or CLIENT_PACKAGE is no longer a support-only property")
	}
	var puts []string
	applied := false
	routes := map[string]fwdtest.Handler{
		"GET /api/version":    fwdtest.Const(200, map[string]any{"version": "26.11.0", "release": "26.11.0-14", "build": "b"}),
		"GET /api/admin/orgs": fwdtest.Const(200, []any{map[string]any{"id": "1991", "name": "Example Lab"}}),
		"GET /api/orgs/1991/config": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("filter") == "CONFIGURED" {
				return 200, map[string]any{}
			}
			if applied {
				return 200, map[string]any{"client_package": "3.0"}
			}
			return 200, map[string]any{"client_package": "2.0"}
		},
		"GET /api/global-config": fwdtest.Const(200, map[string]any{"client_package": "2.0"}),
		"PUT /api/orgs/1991/config/client_package": func(r *http.Request, _ []byte) (int, any) {
			puts = append(puts, r.URL.Query().Get("value"))
			applied = true
			return 200, map[string]any{"client_package": "3.0"}
		},
	}
	r, _ := mustRun(t, "edit-org-property", routes, `{"org_id":"1991","property":"CLIENT_PACKAGE","value":"3.0"}`)
	if strings.Contains(r.Finding, "Refused") || r.Mode != result.ModeDryRun || len(puts) != 0 {
		t.Fatalf("a support-only property on another organization is planned, not refused: %s %s %s", r.Status, r.Mode, r.Finding)
	}
	r, _ = mustRun(t, "edit-org-property", routes, `{"org_id":"1991","property":"CLIENT_PACKAGE","value":"3.0","apply":true,"confirm":"client_package 1991"}`)
	if r.Status != result.OK || len(puts) != 1 || puts[0] != "3.0" {
		t.Fatalf("apply reaches Forward and reads back: %s %s %v", r.Status, r.Finding, puts)
	}
}

// Without org_id the write is the main login's own organization's, whatever support login is configured, so a support-only property is still refused: a support login alone does not make
// a change to the login's own organization a support one.
func TestSupportOnlyPropertyWithASupportLoginButNoOrgIDIsStillRefused(t *testing.T) {
	if p, ok := knowledge.OrgPropertyInfo("CLIENT_PACKAGE"); !ok || p.Admin != "NONE" {
		t.Skip("the property table is not in this build, or CLIENT_PACKAGE is no longer a support-only property")
	}
	routes := orgPropRoutes(map[string]any{"client_package": "2.0"}, map[string]any{}, map[string]string{})
	sess, srv := fwdtest.New(t, routes)
	support, _ := fwdtest.New(t, routes)
	sess.Support = support
	r, err := skills.Run(context.Background(), "edit-org-property", sess, json.RawMessage(`{"property":"CLIENT_PACKAGE","value":"3.0","apply":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != result.Failed || !strings.Contains(r.Finding, "Refused") || writes(srv) != 0 {
		t.Fatalf("a support login without org_id must not unlock a NONE property: %s %s writes=%d", r.Status, r.Finding, writes(srv))
	}
}

// A run that names a property and gives no value, clear or apply reads that one property: its whole value, its default, whether the organization overrides it,
// its risk and who may change it. It writes nothing, is not refused for a property only Forward support may change (a read is not a change), and a name Forward
// does not define fails as before. The list's clipped value says "run the property to see all of it", so this run must exist.
func TestOrgPropertyNamedWithNoValueIsARead(t *testing.T) {
	long := strings.Repeat("10.0.0.0/8,", 30)
	effective, configured, written := map[string]any{"advanced_reachability_analysis": "ASYNC", "client_package": "2.0", "zz_new_property": long}, map[string]any{"advanced_reachability_analysis": "ASYNC"}, map[string]string{}
	r, srv := mustRun(t, "edit-org-property", orgPropRoutes(effective, configured, written), `{"property":"advanced_reachability_analysis"}`)
	if r.Status != result.OK || writes(srv) != 0 || len(written) != 0 || len(r.Changes) != 0 || r.Mode == result.ModeApplied {
		t.Fatalf("a named property with no value is a read: %s %q mode=%s changes=%d writes=%d", r.Status, r.Finding, r.Mode, len(r.Changes), writes(srv))
	}
	d := r.Evidence[0].Detail
	if d["property"] != "ADVANCED_REACHABILITY_ANALYSIS" || d["value"] != "ASYNC" || d["overridden"] != true || d["default"] != "ON_DEMAND" || d["who_can_change"] == nil || d["risk"] == nil {
		t.Errorf("the read gives value, default, overridden, risk and who can change it: %v", d)
	}
	if !strings.Contains(r.Finding, "ASYNC") || !strings.Contains(r.Finding, "ON_DEMAND") {
		t.Errorf("the finding says the value and the default: %q", r.Finding)
	}
	// the whole value, not the list's clipped one
	r, _ = mustRun(t, "edit-org-property", orgPropRoutes(effective, configured, written), `{"property":"ZZ_NEW_PROPERTY"}`)
	if r.Status != result.OK || r.Evidence[0].Detail["value"] != long {
		t.Errorf("a read shows the whole value: %s %v", r.Status, r.Evidence[0].Detail["value"])
	}
	// reading a support-only property is not refused
	r, srv = mustRun(t, "edit-org-property", orgPropRoutes(effective, configured, written), `{"property":"CLIENT_PACKAGE"}`)
	if r.Status != result.OK || writes(srv) != 0 || r.Evidence[0].Detail["value"] != "2.0" {
		t.Errorf("a read of a support-only property is a read, not a refusal: %s %q", r.Status, r.Finding)
	}
	if len(knowledge.OrgPropertyNames()) > 0 && !strings.Contains(r.Evidence[0].Detail["who_can_change"].(string), "Forward support") {
		t.Errorf("it says who can change it: %v", r.Evidence[0].Detail["who_can_change"])
	}
	// a name Forward does not define
	r, srv = mustRun(t, "edit-org-property", orgPropRoutes(effective, configured, written), `{"property":"NOT_A_PROPERTY"}`)
	if r.Status != result.Failed || !strings.Contains(r.Finding, "defines no organization property") || writes(srv) != 0 {
		t.Errorf("%s %q", r.Status, r.Finding)
	}
	// apply with nothing to write is still an input error, never a read that looks applied
	for _, in := range []string{`{"property":"ADVANCED_REACHABILITY_ANALYSIS","apply":true}`, `{"property":"ADVANCED_REACHABILITY_ANALYSIS","confirm":"ADVANCED_REACHABILITY_ANALYSIS"}`} {
		if _, _, err := runSkill(t, "edit-org-property", orgPropRoutes(effective, configured, written), in); !errors.Is(err, skills.ErrInvalidInput) {
			t.Errorf("%s: want an input error, got %v", in, err)
		}
	}
	if len(written) != 0 {
		t.Errorf("nothing is written: %v", written)
	}
}
