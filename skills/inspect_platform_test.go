package skills_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/knowledge"
	"github.com/forwardnetworks/fwdctl/result"
)

const planted = "PLANTED-SECRET-VALUE-7731"

func TestPlatformCredentialsListNamesAndIdsAndNeverASecret(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/networks/n1/cli-credentials":  fwdtest.Const(200, []any{map[string]any{"id": "c1", "name": "ops", "username": "admin", "password": planted, "privilegedModePasswordId": planted}}),
		"GET /api/networks/n1/http-credentials": fwdtest.Const(200, []any{map[string]any{"id": "h1", "name": "api", "username": "u", "password": planted}}),
		"GET /api/networks/n1/snmpCredentials":  fwdtest.Const(200, []any{map[string]any{"id": "s1", "name": "poll", "communityString": planted, "privacyPassword": planted}}),
	}
	r, srv := mustRun(t, "inspect-platform", routes, `{"network_id":"n1","area":"credentials"}`)
	b := jsonOf(r)
	if strings.Contains(b, planted) {
		t.Fatalf("a secret leaked: %s", b)
	}
	if r.Status != result.OK || !strings.Contains(r.Finding, "3 CLI, SNMP and HTTP credentials") || !strings.Contains(b, `"credential_type":"SNMP"`) || !strings.Contains(b, `"name":"ops"`) || !strings.Contains(b, "redacted") {
		t.Fatalf("%s %s", r.Finding, b)
	}
	if writes(srv) != 0 {
		t.Errorf("a read must not write")
	}
	for _, c := range srv.Calls() {
		if strings.Contains(fmtAny(c.Body), planted) {
			t.Errorf("secret in a request")
		}
	}
}

func TestPlatformRefusesTheWrongScopeAndNamesTheAreas(t *testing.T) {
	routes := map[string]fwdtest.Handler{}
	for _, in := range []string{`{"area":"credentials"}`, `{"area":"webhooks","network_id":"n1"}`, `{"area":"nope"}`, `{}`} {
		if _, _, err := runSkill(t, "inspect-platform", routes, in); err == nil {
			t.Errorf("%s must be refused", in)
		}
	}
	if _, _, err := runSkill(t, "inspect-platform", routes, `{"area":"nope"}`); err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Errorf("the refusal lists the areas: %v", err)
	}
}

func TestPlatformEmptyIsUnknownAndAForbiddenReadIsExplained(t *testing.T) {
	r, _ := mustRun(t, "inspect-platform", map[string]fwdtest.Handler{"GET /api/custom-banners": fwdtest.Const(200, []any{})}, `{"area":"banners"}`)
	if r.Status != result.Unknown {
		t.Errorf("an empty list is unknown: %s", r.Status)
	}
	r, _ = mustRun(t, "inspect-platform", map[string]fwdtest.Handler{"GET /api/custom-banners": fwdtest.Const(403, map[string]any{"message": "Missing permission: OrgOperation.VIEW_SETTINGS"})}, `{"area":"banners"}`)
	if r.Status != result.Unknown || !strings.Contains(strings.Join(r.Limits, " ")+r.Finding, "inspect-access") {
		t.Errorf("a 403 says what is missing: %s %v", r.Status, r.Limits)
	}
}

func fmtAny(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestPlatformDashboardsAndScorecardsSayTheyAreUnpublished(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/networks/n1/dashboards": fwdtest.Const(200, []any{map[string]any{"id": "d1", "name": "Overview"}}),
		"GET /api/networks/n1/scorecards": fwdtest.Const(200, []any{map[string]any{"name": "Hygiene", "id": "sc1"}}),
		"GET /api/networks/n1/snapshots":  fwdtest.Snapshots(fwdtest.Snap("s1", "PROCESSED", "COLLECTION", "2026-09-01T00:00:00.000Z")),
	}
	for _, area := range []string{"dashboards", "scorecards"} {
		r, _ := mustRun(t, "inspect-platform", routes, `{"area":"`+area+`","network_id":"n1"}`)
		if r.Status != result.OK || !strings.Contains(strings.Join(r.Limits, " "), "unpublished") {
			t.Errorf("%s: %s %v", area, r.Status, r.Limits)
		}
	}
}

func TestPlatformScorecardTrendsSummariseTheWindowAndSkipUnscoredPoints(t *testing.T) {
	routes := map[string]fwdtest.Handler{"GET /api/networks/n1/scorecards": func(r *http.Request, _ []byte) (int, any) {
		if r.URL.Query().Get("view") == "trends" {
			return 200, map[string]any{"-1": []any{
				map[string]any{"snapshotId": "s1", "instant": 1788000000000, "score": 0.5},
				map[string]any{"snapshotId": "s2", "instant": 1788100000000},
				map[string]any{"snapshotId": "s3", "instant": 1788200000000, "score": 0.7},
			}}
		}
		return 200, []any{map[string]any{"id": "-1", "name": "Forward Scorecard"}}
	}}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"scorecard_trends","network_id":"n1"}`)
	row := r.Evidence[0].Detail["rows"].([]map[string]any)[0]
	if r.Status != result.OK || row["points"] != 3 || row["scored_points"] != 2 || row["name"] != "Forward Scorecard" || row["min"] != 0.5 || row["max"] != 0.7 {
		t.Fatalf("%s %v", r.Status, row)
	}
}

func TestPlatformOrgPropertiesSaysWhereEachValueComesFrom(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/version": fwdtest.Const(200, map[string]any{"build": "1.0.0-test", "release": "26.10", "version": "1.0"}),
		"GET /api/orgs/o1/config": func(r *http.Request, _ []byte) (int, any) {
			switch r.URL.Query().Get("filter") {
			case "CONFIGURED":
				return 200, map[string]any{"predict_alpha": true}
			}
			return 200, map[string]any{"predict_alpha": true, "predict_beta": 7, "predict_model_ext_adv": true, "predict_model_config": "x"}
		},
		"GET /api/global-config": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("filter") == "CONFIGURED" {
				return 200, map[string]any{"predict_beta": 7}
			}
			return 200, map[string]any{"predict_alpha": false, "predict_beta": 7, "predict_model_ext_adv": true, "predict_model_config": "x"}
		},
	}
	r, srv := mustRun(t, "inspect-platform", routes, `{"area":"org_properties","org_id":"o1","name":"predict_"}`)
	b := jsonOf(r)
	for _, want := range []string{`"source":"org"`, `"source":"global_override"`, `"source":"compiled_default"`, `"build":"1.0.0-test"`, "PREDICT_MODEL_EXT_ADV is true without an organization setting", "reprocessed"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
	if r.Status != result.OK || writes(srv) != 0 {
		t.Fatalf("%s writes=%d", r.Status, writes(srv))
	}
}

func TestPlatformOrgPropertiesTellsWhatLoginIsNeededOn403(t *testing.T) {
	r, _ := mustRun(t, "inspect-platform", map[string]fwdtest.Handler{
		"GET /api/version":        fwdtest.Const(200, map[string]any{"build": "1.0.0-test", "release": "26.10", "version": "1.0"}),
		"GET /api/orgs/o1/config": fwdtest.Const(403, map[string]any{"message": "Forward support authority required"}),
		"GET /api/global-config":  fwdtest.Const(403, map[string]any{"message": "Forward support authority required"}),
	}, `{"area":"org_properties","org_id":"o1"}`)
	lim := strings.Join(r.Limits, " | ")
	if r.Status != result.Unknown || !strings.Contains(lim, "support authority") || !strings.Contains(lim, "platform administrator") {
		t.Errorf("a 403 for support authority says which login is needed and who can run it: %s / %s", r.Status, lim)
	}
}

// The banners area reads every banner the UI can show: the org's custom banners, the operator's system announcement (SaaS only; on-prem has none and that is not a failure), and the org-wide critical
// states with the license-derived ones, the scheduled maintenance window, and any state this build does not know by name.
func TestPlatformBannersIncludeTheSystemAnnouncementAndCriticalStates(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/custom-banners":       fwdtest.Const(200, map[string]any{"banners": []any{map[string]any{"id": "b1", "enabled": true, "message": "freeze", "backgroundColor": "RED", "networkIds": []any{"1"}}}}),
		"GET /api/system-announcement":  fwdtest.Const(200, map[string]any{"announcement": map[string]any{"message": "Upgrade Saturday", "linkUrl": "https://example.test/n", "createdAt": "2026-10-01T00:00:00Z"}}),
		"GET /api/critical-states":      fwdtest.Const(200, map[string]any{"COLLECTOR_OUTDATED": true, "LICENSE_CCH_EXHAUSTED": false, "MAINTENANCE_WINDOW": map[string]any{"start": 1792000000000, "end": 1792003600000}, "LICENSE_WILL_EXPIRE": true}),
		"GET /api/licenses?view=status": fwdtest.Const(200, map[string]any{"licenseTier": "ENTERPRISE", "licenseStatus": "EXPIRED"}),
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"banners"}`)
	all := fmtAny(r)
	for _, want := range []string{"freeze", "Upgrade Saturday", "COLLECTOR_OUTDATED", "LICENSE_EXPIRED", "LICENSE_WILL_EXPIRE", "maintenance_window"} {
		if !strings.Contains(all, want) {
			t.Errorf("the banners area lacks %q: %s", want, all)
		}
	}
	if r.Status != result.OK {
		t.Errorf("status %s %s", r.Status, r.Finding)
	}
}

func TestPlatformBannersOnPremHasNoAnnouncementAndThatIsNotAFailure(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/custom-banners":      fwdtest.Const(200, map[string]any{"banners": []any{}}),
		"GET /api/system-announcement": fwdtest.Const(404, map[string]any{"message": "No endpoint GET /api/system-announcement."}),
		"GET /api/critical-states":     fwdtest.Const(200, map[string]any{"LOW_STORAGE": true, "NO_STORAGE": false}),
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"banners"}`)
	all := fmtAny(r)
	if r.Status != result.OK || !strings.Contains(all, "LOW_STORAGE") || !strings.Contains(strings.Join(r.Limits, " "), "no system announcement") {
		t.Errorf("%s %s %v", r.Status, r.Finding, r.Limits)
	}
}

// A property row says what the release's source default is and who may change it, so "ospf is off" comes with "the release default is false, and on SaaS only Forward support can turn it on". A property the release does not define says so.
func TestPlatformOrgPropertiesCarryTheReleaseDefaultAndWhoCanChangeIt(t *testing.T) {
	if len(knowledge.OrgPropertyNames()) == 0 {
		t.Skip("the property table is not in this build")
	}
	routes := map[string]fwdtest.Handler{
		"GET /api/version": fwdtest.Const(200, map[string]any{"build": "1.0.0-test", "release": "26.9.4-02", "version": "26.9"}),
		"GET /api/orgs/o1/config": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("filter") == "CONFIGURED" {
				return 200, map[string]any{}
			}
			return 200, map[string]any{"predict_model_ospf": false}
		},
		"GET /api/global-config": fwdtest.Const(200, map[string]any{"predict_model_ospf": false}),
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"org_properties","org_id":"o1","name":"predict_model_ospf"}`)
	b := jsonOf(r)
	if strings.Contains(b, `"master"`) || strings.Contains(b, "release_defaults") {
		t.Errorf("only the build's own release default is shown, never the unreleased master default: %s", b)
	}
	for _, want := range []string{`"release_default":"false"`, `"default_release":"26.9"`, "on-premises", "Forward support"} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
}

// A property that changes how snapshots are computed says so (applies_to_snapshots_processed_after_change), so the reader knows a reprocess is needed for an existing snapshot to show it; the rows already name the build.
func TestPlatformOrgPropertiesSayWhichPropertiesNeedAReprocess(t *testing.T) {
	if len(knowledge.OrgPropertyNames()) == 0 {
		t.Skip("the property table is not in this build")
	}
	routes := map[string]fwdtest.Handler{
		"GET /api/version": fwdtest.Const(200, map[string]any{"build": "1.0.0-test", "release": "26.9.4-02", "version": "26.9"}),
		"GET /api/orgs/o1/config": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("filter") == "CONFIGURED" {
				return 200, map[string]any{}
			}
			return 200, map[string]any{"predict_model_config": false}
		},
		"GET /api/global-config": fwdtest.Const(200, map[string]any{"predict_model_config": false}),
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"org_properties","org_id":"o1","name":"predict_model_config"}`)
	b := jsonOf(r)
	if !strings.Contains(b, `"applies_to_snapshots_processed_after_change":true`) || !strings.Contains(b, `"release":"26.9.4-02"`) {
		t.Errorf("reprocess hint or build: %s", b)
	}
}

// Forward keys a webhook's last test result by the webhook's name (a webhook row has no id), so the result must be attached by name; a miss reads as "never tested".
func TestInspectPlatformWebhooksAttachTheLastTestByName(t *testing.T) {
	r, _ := mustRun(t, "inspect-platform", map[string]fwdtest.Handler{
		"GET /api/webhooks": fwdtest.Const(200, map[string]any{
			"webhooks":    []any{map[string]any{"name": "ops", "url": "https://hook.example.net/in", "enabled": true}},
			"testResults": map[string]any{"ops": map[string]any{"success": true, "statusCode": 200, "testedAt": "2026-10-26T10:00:00Z"}},
		}),
	}, `{"area":"webhooks"}`)
	b := jsonOf(r)
	if !strings.Contains(b, `"last_test":{`) || !strings.Contains(b, `"statusCode":200`) {
		t.Errorf("last_test not attached by name: %s", b)
	}
}

// Another organization's stored licenses (support): each shows whether it is activated and Available, and an Available stacking license of another tier is previewed as refused.
func TestInspectPlatformLicensingForAnOrgPreviewsTheTierRule(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/orgs/o1/licenses": fwdtest.Const(200, map[string]any{"licenses": []any{
			map[string]any{"signedLicenseKey": "KEY", "status": "ACTIVE", "license": map[string]any{"id": "L1", "type": "TIER", "tier": "NS", "replaces": false, "standardDeviceCap": 300, "startsAt": "2026-01-01T00:00:00Z", "expiresAt": "2026-12-31T00:00:00Z"}},
			map[string]any{"status": "ACTIVE", "license": map[string]any{"id": "L2", "type": "TIER", "tier": "NSP", "replaces": false, "standardDeviceCap": 301}},
			map[string]any{"status": "ACTIVE", "license": map[string]any{"id": "L3", "type": "TIER", "tier": "NSP", "replaces": true}},
			map[string]any{"status": "ACTIVE", "invalidated": true, "license": map[string]any{"id": "L4", "type": "TIER", "tier": "NSP", "replaces": true}},
		}}),
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"licensing","org_id":"o1"}`)
	b := jsonOf(r)
	for _, want := range []string{`"id":"L2"`, "License tier mismatch: NS and NSP", "replacing: skips the tier check", `"activated":true`, "activates nothing", `"state":"INVALIDATED"`, `"state":"AVAILABLE"`, `"state":"ACTIVATED"`} {
		if !strings.Contains(b, want) {
			t.Errorf("missing %q: %s", want, b)
		}
	}
	if strings.Contains(b, "KEY") {
		t.Errorf("the signed key was returned: %s", b)
	}
}

// Area org_properties with view overrides reads ONE property across every organization the login can see (one read), and a row now says
// whether the value differs from the built-in default when Forward's layers could be read.
func TestPlatformOrgPropertyOverridesAcrossOrganizations(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/global-config/COPY_CREDENTIALS": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("view") != "overrides" {
				return 400, map[string]any{"message": "want view=overrides"}
			}
			return 200, map[string]any{"o2": "ENABLED", "o1": "DISABLED"}
		},
	}
	r, srv := mustRun(t, "inspect-platform", routes, `{"area":"org_properties","view":"overrides","name":"copy_credentials"}`)
	b := jsonOf(r)
	if r.Status != result.OK || writes(srv) != 0 || !strings.Contains(b, `"org_id":"o1"`) || !strings.Contains(b, `"org_value":"ENABLED"`) || !strings.Contains(strings.Join(r.Limits, " "), "not listed has no override") {
		t.Fatalf("overrides across organizations: %s %s", r.Status, b)
	}
	for _, in := range []string{`{"area":"org_properties","view":"overrides"}`, `{"area":"org_properties","view":"overrides","name":"x","org_id":"o1"}`, `{"area":"credentials","view":"overrides","name":"x"}`} {
		if _, _, err := runSkill(t, "inspect-platform", routes, in); err == nil {
			t.Errorf("%s must be refused", in)
		}
	}
}

// Area sase_setups lists the setups with their latest test results and the connectors ZPA reported that no setup lists yet.
func TestPlatformSaseSetupsListSetupsAndNewlyDiscoveredConnectors(t *testing.T) {
	routes := map[string]fwdtest.Handler{
		"GET /api/networks/n1/sase-setups": func(r *http.Request, _ []byte) (int, any) {
			if r.URL.Query().Get("view") == "newlyDiscovered" {
				return 200, map[string]any{"discoveredAppConnectors": []any{map[string]any{"setupName": "zpa1", "connectorId": "c9", "name": "ac-9", "host": "192.0.2.9"}}}
			}
			return 200, []any{map[string]any{"type": "ZSCALER", "name": "zpa1", "baseUrl": "https://zpa.example.test", "appConnectorSetups": []any{},
				"testResult": map[string]any{"savedAt": "2026-11-04T00:00:00Z", "discoveredConnectors": []any{map[string]any{"connectorId": "c9", "name": "ac-9", "host": "192.0.2.9"}}}}}
		},
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"sase_setups","network_id":"n1"}`)
	b := jsonOf(r)
	if r.Status != result.OK || !strings.Contains(b, `"row":"setup"`) || !strings.Contains(b, `"row":"newly_discovered"`) || !strings.Contains(b, "ac-9") {
		t.Fatalf("sase setups: %s %s", r.Status, b)
	}
}

// NQE decorators: the read lists them and checks each user decorator's columns against its saved query; a create whose join column is
// missing from the query's rows is refused before anything is sent, a right one is a dry run, and Forward's own can only be enabled.
func TestDecoratorsReadCheckAndWrite(t *testing.T) {
	needsNQETools(t)
	put := ""
	src := "foreach d in network.devices select {deviceName: d.name, os: d.platform.os}"
	routes := map[string]fwdtest.Handler{
		"GET /api/nqe/repos/org/commits/head":  fwdtest.Const(200, "c1"),
		"GET /api/nqe/queries/Q_1/source-code": fwdtest.Const(200, map[string]any{"sourceCode": src, "queryId": "Q_1"}),
		"GET /api/decorators": fwdtest.Const(200, []any{
			map[string]any{"name": "fwd-cves", "type": "DEVICE", "queryId": "Q_9", "metadataColNames": []any{}, "deviceColName": "device", "enabled": false, "systemManaged": true},
			map[string]any{"name": "dev-os", "type": "DEVICE", "queryId": "Q_1", "metadataColNames": []any{"os"}, "deviceColName": "deviceName", "enabled": true},
			map[string]any{"name": "dev-bad", "type": "DEVICE", "queryId": "Q_1", "metadataColNames": []any{}, "deviceColName": "device", "enabled": true}}),
		"PATCH /api/decorators/new-os": func(_ *http.Request, b []byte) (int, any) {
			put = string(b)
			return 200, map[string]any{"name": "new-os"}
		},
	}
	r, _ := mustRun(t, "inspect-platform", routes, `{"area":"decorators"}`)
	b := jsonOf(r)
	if r.Status != result.OK || !strings.Contains(b, `"column_check":"ok"`) || !strings.Contains(b, "INVALID_DECORATOR expected") || !strings.Contains(b, "Forward's own decorator") {
		t.Fatalf("decorators read: %s", b)
	}
	if _, _, err := runSkill(t, "edit-platform", routes, `{"area":"decorators","action":"create","name":"new-os","definition":{"type":"DEVICE","queryId":"Q_1","deviceColName":"device"}}`); err == nil || !strings.Contains(err.Error(), "INVALID_DECORATOR") {
		t.Errorf("a create whose join column is not in the rows must be refused: %v", err)
	}
	if r, _ := mustRun(t, "edit-platform", routes, `{"area":"decorators","action":"create","name":"new-os","definition":{"type":"DEVICE","queryId":"Q_1","deviceColName":"deviceName","metadataColNames":["os"]}}`); r.Mode != result.ModeDryRun || put != "" {
		t.Errorf("a right create is a dry run that sends nothing: %s %q", r.Mode, put)
	}
	if _, _, err := runSkill(t, "edit-platform", routes, `{"area":"decorators","action":"update","name":"fwd-cves","definition":{"description":"x"}}`); err == nil {
		t.Errorf("Forward's own decorators cannot be edited")
	}
}

// Delete removes a user decorator only with its name as confirm, says it is not reversible and keeps the definition as the before; Forward's
// own decorators are refused (they can only be disabled).
func TestDecoratorDeleteNeedsConfirmAndRefusesForwardsOwn(t *testing.T) {
	deleted := 0
	list := func(*http.Request, []byte) (int, any) {
		ds := []any{map[string]any{"name": "fwd-cves", "type": "DEVICE", "queryId": "Q_9", "metadataColNames": []any{}, "deviceColName": "device", "enabled": false, "systemManaged": true}}
		if deleted == 0 {
			ds = append(ds, map[string]any{"name": "dev-os", "type": "DEVICE", "queryId": "Q_1", "metadataColNames": []any{"os"}, "deviceColName": "deviceName", "enabled": true})
		}
		return 200, ds
	}
	routes := map[string]fwdtest.Handler{
		"GET /api/decorators":           list,
		"DELETE /api/decorators/dev-os": func(*http.Request, []byte) (int, any) { deleted++; return 204, nil },
	}
	r, srv := mustRun(t, "edit-platform", routes, `{"area":"decorators","action":"delete","name":"dev-os"}`)
	if writes(srv) != 0 || r.Mode != result.ModeDryRun || r.Changes[0].Reversible || !strings.Contains(r.Finding, `confirm="dev-os"`) || !strings.Contains(jsonOf(r), "Q_1") {
		t.Fatalf("dry run: %s %+v", r.Finding, r.Changes)
	}
	if _, _, err := runSkill(t, "edit-platform", routes, `{"area":"decorators","action":"delete","name":"dev-os","apply":true}`); err == nil || deleted != 0 {
		t.Fatalf("apply without confirm was accepted (deleted %d)", deleted)
	}
	r, _ = mustRun(t, "edit-platform", routes, `{"area":"decorators","action":"delete","name":"dev-os","apply":true,"confirm":"dev-os"}`)
	if deleted != 1 || r.Status != result.OK {
		t.Fatalf("apply with confirm: deleted %d, %s %s", deleted, r.Status, r.Finding)
	}
	if _, _, err := runSkill(t, "edit-platform", routes, `{"area":"decorators","action":"delete","name":"fwd-cves","confirm":"fwd-cves","apply":true}`); err == nil || !strings.Contains(err.Error(), "only disabled") {
		t.Errorf("Forward's own decorator must be refused: %v", err)
	}
}
