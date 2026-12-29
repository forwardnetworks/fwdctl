package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const inspectPlatformName = "inspect-platform"

func init() { Register(inspectPlatformName, inspectPlatform) }

type inspectPlatformInput struct {
	NetworkID string `json:"network_id"`
	OrgID     string `json:"org_id"`
	Area      string `json:"area"`
	View      string `json:"view"`
	Name      string `json:"name"`
	Limit     int    `json:"limit"`
	Offset    int    `json:"offset"`
	Command   string `json:"command"`
	Start     string `json:"start"`
	End       string `json:"end"`
}

// platformArea is one thing an administrator sets up or looks after. list reads it; network says whether it belongs to a network (true) or to the organization (false). A secret an
// SDK type carries is removed by name before anything is returned (model.RedactSecrets), so no area can leak one by being added carelessly.
type platformArea struct {
	network bool
	what    string // one line, for the error that lists the areas
	list    func(ctx context.Context, s session.Session, networkID string) (rows []any, limits []string, err error)
}

func rowsOf[T any](items []T, err error) ([]any, error) {
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(items))
	for _, it := range items {
		g, gerr := model.Generic(it)
		if gerr != nil {
			return nil, gerr
		}
		out = append(out, g)
	}
	return out, nil
}

func tag(rows []any, key, value string) []any {
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			m[key] = value
		}
	}
	return rows
}

var platformAreas = map[string]platformArea{
	"controller_setups": {false, "controller-managed setups of every network and workspace the login can see: controllers, hosts, jump servers, logins (ids), last connectivity test", platformControllerSetups},
	"credentials": {true, "CLI, SNMP and HTTP credentials (names and ids; never the secrets)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		var out []any
		var lim []string
		cli, _, e1 := s.API().Credentials.ListCLI(ctx, n)
		r1, err := rowsOf(cli, e1)
		if lim = soft(lim, "CLI credentials", err); err == nil {
			out = append(out, tag(r1, "credential_type", "CLI")...)
		}
		http, _, e2 := s.API().Credentials.ListHTTP(ctx, n)
		r2, err := rowsOf(http, e2)
		if lim = soft(lim, "HTTP credentials", err); err == nil {
			out = append(out, tag(r2, "credential_type", "HTTP")...)
		}
		snmp, _, e3 := s.API().Credentials.ListSNMP(ctx, n)
		r3, err := rowsOf(snmp, e3)
		if lim = soft(lim, "SNMP credentials", err); err == nil {
			out = append(out, tag(r3, "credential_type", "SNMP")...)
		}
		if len(lim) == 3 {
			return nil, nil, fmt.Errorf("%s", strings.Join(lim, "; "))
		}
		return out, append(lim, "secret values (passwords, keys, community strings) are never returned; a credential is named by its id, and the devices that use it are in inspect-collection view config"), nil
	}},
	"jump_servers": {true, "jump servers", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().JumpServers.List(ctx, n)
		r, err := rowsOf(v, err)
		return r, nil, err
	}},
	"proxies": {true, "proxy servers", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().Proxies.List(ctx, n)
		r, err := rowsOf(v, err)
		return r, nil, err
	}},
	"collectors": {false, "collectors and their status", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Collectors.List(ctx)
		r, err := rowsOf(v, err)
		lim := []string{}
		if err == nil {
			lim = append(lim, collectorNetworks(ctx, s, r)...)
		}
		return r, append(lim, "the organization's collection settings (timeouts, retries, concurrency defaults) are in inspect-collection view status and investigate-collection-failure view slow"), err
	}},
	"endpoint_profiles": {false, "endpoint profiles (SNMP, CLI, HTTP), every one, used or not", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Endpoints.ListProfiles(ctx, "")
		r, err := rowsOf(v, err)
		return r, []string{"an HTTP profile's header values and any secret are removed; which endpoints use a profile is in inspect-collection view config"}, err
	}},
	"collection_settings": {false, "the organization's collection settings (timeouts, retries, concurrency, rates)", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Collectors.GetOrganizationSettings(ctx)
		if err != nil {
			return nil, nil, err
		}
		r, err := rowsOf([]*domain.OrgCollectionSettings{v}, nil)
		return r, []string{"a field that is absent is unset and Forward uses its default; view effective lists every setting against its default (organization and each collector) and flags the differences"}, err
	}},
	"schedules": {true, "collection schedules", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().CollectionSchedules.List(ctx, n)
		r, err := rowsOf(v, err)
		return r, []string{"Forward does not return the next run time"}, err
	}},
	"decorators": {false, "NQE decorators: the extra columns Forward shows on device, host, interface and path views (query, join columns, enabled), each user decorator's columns checked against its query offline", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		ds, _, err := s.API().Decorators.List(ctx)
		if err != nil {
			return nil, nil, err
		}
		var out []any
		for i, d := range ds {
			row, _ := model.Generic(d)
			m, _ := row.(map[string]any)
			if m == nil {
				continue
			}
			switch {
			case d.SystemManaged || systemManagedDecorator(d.Name):
				m["column_check"] = "Forward's own decorator: not checked"
			case i >= 40:
				m["column_check"] = "not checked: only the first 40 decorators are checked in one read"
			default:
				cols := decoratorColumns(d.Type, d.DeviceColName, d.InterfaceColName, d.IPAddressColName, d.HostColName, d.MACAddressColName, d.MetadataColNames)
				if problems, note := checkDecoratorQuery(ctx, s, d.Type, d.QueryID, cols); note != "" {
					m["column_check"] = note
				} else if len(problems) > 0 {
					m["column_check"], m["column_problems"] = "INVALID_DECORATOR expected", problems
				} else {
					m["column_check"] = "ok"
				}
			}
			out = append(out, m)
		}
		return out, []string{"saving a decorator never checks its query: Forward reports a bad one only when it decorates, per entity (INVALID_DECORATOR for a device, interface or host decorator whose join or shown column is missing or whose join column has the wrong type; INVALID_QUERY when the query does not compile). column_check reads each user decorator's saved query (head commit) and checks it offline the same way; the type check is gradual, so ok is not a run",
			"a user decorator runs whether or not it is enabled; Forward's own (fwd-...) run only when enabled, and can be enabled or disabled, never edited or deleted (edit-platform area decorators)"}, nil
	}},
	"sase_setups": {true, "Zscaler SASE setups (tenant, App Connectors, SCIM, latest test results, discovered connectors) and the connectors ZPA reported that no setup lists yet", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().SaseSetups.List(ctx, n)
		rows, err := rowsOf(v, err)
		if err != nil {
			return nil, nil, err
		}
		out := tag(rows, "row", "setup")
		lim := []string{"a setup's testResult (and each connector's) is the LATEST test, with its savedAt time; a test only queues a collector task, so a new result appears later (edit-source object sase_setup action test starts one); an error is Forward's enum name", "discoveredConnectors on a setup's test result are the App Connectors ZPA reported in that test (only on a successful test); newly_discovered rows are the ones no setup lists yet"}
		nd, _, nerr := s.API().SaseSetups.NewlyDiscovered(ctx, n)
		nrows, nerr := rowsOf(nd, nerr)
		if lim = soft(lim, "newly discovered connectors", nerr); nerr == nil {
			out = append(out, tag(nrows, "row", "newly_discovered")...)
		}
		return out, lim, nil
	}},
	"cloud_setups": {true, "cloud accounts, controller-managed and Mist setups (no keys)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		var out []any
		var lim []string
		ca, _, e1 := s.API().CloudAccounts.List(ctx, n)
		r1, err := rowsOf(ca, e1)
		if lim = soft(lim, "cloud accounts", err); err == nil {
			out = append(out, tag(r1, "setup_type", "cloud_account")...)
		}
		cm, _, e2 := s.API().ControllerManagedSetups.List(ctx, n)
		r2, err := rowsOf(cm, e2)
		if lim = soft(lim, "controller-managed setups", err); err == nil {
			out = append(out, tag(r2, "setup_type", "controller_managed")...)
		}
		mi, _, e3 := s.API().CloudManagedSetups.ListMist(ctx, n)
		r3, err := rowsOf(mi, e3)
		if lim = soft(lim, "Mist setups", err); err == nil {
			out = append(out, tag(r3, "setup_type", "mist")...)
		}
		if len(lim) == 3 {
			return nil, nil, fmt.Errorf("%s", strings.Join(lim, "; "))
		}
		return out, append(lim, "keys, private keys and passwords are never returned; a region's last connectivity test is in inspect-collection view config"), nil
	}},
	"locations": {true, "locations", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().Locations.List(ctx, n)
		r, err := rowsOf(v, err)
		return r, nil, err
	}},
	"custom_command_groups": {true, "custom command groups (the commands and OIDs a network adds to a device type's collection)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().CustomCommandGroups.List(ctx, n)
		if err != nil {
			return nil, nil, err
		}
		rows := make([]any, 0, len(v))
		for _, g := range v {
			row := map[string]any{"name": g.Name, "type": g.Type, "device_types": g.DeviceConnTypes, "disabled": g.Disabled}
			if len(g.Devices) == 0 {
				row["devices"] = "every device of those types"
			} else {
				row["devices"] = g.Devices
			}
			if g.Type == "SNMP" || len(g.OIDs) > 0 {
				oids := make([]map[string]string, 0, len(g.OIDs))
				for _, o := range g.OIDs {
					oids = append(oids, map[string]string{"name": o.Name, "oid": o.OID})
				}
				row["oids"] = oids
			} else {
				cmds, n := result.CapRow(g.Commands, 100)
				row["commands"], row["commands_total"] = cmds, n
			}
			rows = append(rows, row)
		}
		return rows, []string{
			"a custom command group is a command a network adds to a device type's collection: it is not a Forward built-in, and it is removed or disabled here (edit-source object custom_command_group), not with the org-wide disable_commands",
			"a group's commands are checked against Forward's allowed and banned patterns when it is saved, not against the approved-CLI-commands list (that governs endpoint profiles); a device login that cannot run one fails the connectivity test as CUSTOM_COMMAND_AUTHORIZATION_FAILED",
			"the org-wide disabled-commands setting can also skip a group's command, silently, but only in an interactive CLI session on a device whose software version the collector could read (read from Forward's source by a peer session, not exercised on a live Forward)",
			"built-in commands are not listed here: this reads only what the network added"}, nil
	}},
	"tag_definitions": {true, "device tags defined on the network", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().DeviceTags.List(ctx, n, "")
		r, err := rowsOf(v, err)
		return r, nil, err
	}},
	"access_labels": {false, "device access labels", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().AccessControl.ListDeviceAccessLabels(ctx)
		r, err := rowsOf(v, err)
		return r, nil, err
	}},
	"api_tokens": {false, "this login's API tokens (names and dates; never the secret)", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Users.ListTokens(ctx)
		r, err := rowsOf(v, err)
		return r, []string{"only this login's own tokens; another user's need the organization administrator role"}, err
	}},
	"webhooks": {false, "webhooks and their last test result", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, tests, _, err := s.API().Webhooks.List(ctx)
		r := make([]any, 0, len(v))
		for _, h := range v {
			row := shownWebhook(h)
			if len(tests) > 0 {
				row["last_test"] = nil
				// Forward keys the test results by the webhook's NAME; a webhook row has no id of its own
				if last, ok := tests[h.Name]; ok {
					row["last_test"] = shownWebhookTest(last)
				}
			}
			r = append(r, row)
		}
		return r, []string{webhookAddressLimit, "credentials, templates and the text of a test's error are not shown",
			"a webhook that is configured and enabled can still send nothing: it fires only when a snapshot is created, only for the networks or check directories in its event parameters (an empty network list on SNAPSHOT_READY means all networks), and a deployment-level outbound-connections setting that an org administrator cannot change gates all outbound calls (read from Forward's source; not confirmed live, and not readable through this skill); there is no retry, and the last test result shows only that a test call reached the receiver",
			"an empty list may mean this login cannot see webhooks rather than that none exist: inspect-access shows this login's roles"}, err
	}},
	"integrations": {true, "ServiceNow, Infoblox and Rapid7 integrations (no passwords)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		var out []any
		var lim []string
		ib, _, e1 := s.API().Integrations.ListInfoblox(ctx)
		r1, err := rowsOf(ib, e1)
		if lim = soft(lim, "Infoblox", err); err == nil {
			out = append(out, tag(r1, "integration", "infoblox")...)
		}
		if sn, _, _, e2 := s.API().Integrations.GetServiceNow(ctx); e2 == nil && sn != nil {
			if g, gerr := model.Generic(sn); gerr == nil {
				if m, ok := g.(map[string]any); ok {
					m["integration"] = "servicenow"
					out = append(out, m)
				}
			}
		}
		if n != "" {
			r7, _, e3 := s.API().Integrations.ListRapid7(ctx, n)
			rr, err := rowsOf(r7, e3)
			if lim = soft(lim, "Rapid7", err); err == nil {
				out = append(out, tag(rr, "integration", "rapid7")...)
			}
		}
		if n != "" {
			tn, _, e4 := s.API().Integrations.ListTenableSC(ctx, n)
			tr, err := rowsOf(tn, e4)
			if lim = soft(lim, "Tenable Security Center", err); err == nil {
				out = append(out, tag(tr, "integration", "tenable_sc")...)
			}
		}
		return out, append(lim, "Rapid7 and Tenable Security Center sources belong to a network: give network_id to include them (a Tenable row shows collectionError and lastAttempted); passwords are never returned"), nil
	}},
	"licensing": {false, "licenses of the organization", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Licensing.List(ctx)
		r, err := rowsOf(v, err)
		if err != nil {
			return nil, nil, err
		}
		lim := []string{"the signed license key is never returned; this is your own organization's licenses (another organization's are a Forward support task)"}
		if ts, _, terr := s.API().Licensing.TierAndStatus(ctx); terr == nil && ts != nil {
			if g, gerr := model.Generic(ts); gerr == nil {
				if m, ok := g.(map[string]any); ok {
					m["summary"] = "tier and status"
					r = append([]any{m}, r...)
				}
			}
		}
		return r, lim, nil
	}},
	"backups": {false, "backup settings, storage and the last backup", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		var out []any
		var lim []string
		for _, st := range []domain.StorageType{domain.StorageTypeInternal, domain.StorageTypeS3} {
			b, _, err := s.API().Backups.GetSettings(ctx, st)
			if err != nil {
				lim = append(lim, fmt.Sprintf("%s backup settings could not be read: %v", st, err))
				continue
			}
			if g, gerr := model.Generic(b); gerr == nil {
				out = append(out, map[string]any{"storage": string(st), "settings": g})
			}
		}
		if s3, _, err := s.API().Backups.GetS3Storage(ctx); err == nil && s3 != nil {
			if g, gerr := model.Generic(s3); gerr == nil {
				out = append(out, map[string]any{"storage": "S3", "s3": g})
			}
		}
		if last, _, err := s.API().Backups.Last(ctx, domain.StorageTypeInternal, domain.BackupTriggerScheduled); err == nil && last != nil {
			if g, gerr := model.Generic(last); gerr == nil {
				out = append(out, map[string]any{"last_scheduled_internal": g})
			}
		}
		return out, append(lim, "access and secret keys are never returned"), nil
	}},
	"banners": {false, "banner rows (custom banners, the system announcement on SaaS, the org-wide critical states)", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Banners.List(ctx)
		r, err := rowsOf(v, err)
		if err != nil {
			return nil, nil, err
		}
		var lim []string
		// the other banners are best effort: a failed read is a limit, never the area's failure
		if a, _, aerr := s.API().Banners.Announcement(ctx); errors.Is(aerr, domain.ErrEndpointNotServed) {
			lim = append(lim, "no system announcement: this Forward does not serve them (on-prem has none)")
		} else if aerr != nil {
			lim = append(lim, "the system announcement could not be read: "+aerr.Error())
		} else if a == nil {
			lim = append(lim, "no system announcement is posted")
		} else if g, gerr := model.Generic(a); gerr == nil {
			r = append(r, map[string]any{"system_announcement": g})
		}
		if cs, _, cerr := s.API().Banners.CriticalStates(ctx); cerr != nil {
			lim = append(lim, "the critical states could not be read: "+cerr.Error())
		} else if cs != nil {
			active := append([]string{}, cs.Active()...)
			if ts, _, terr := s.API().Licensing.TierAndStatus(ctx); terr == nil && ts != nil {
				if st := domain.LicenseStatusCriticalState(ts.LicenseStatus); st != "" {
					active = append([]string{st}, active...)
				}
			} else if terr != nil {
				lim = append(lim, "the license status could not be read, so UNLICENSED, LICENSE_EXPIRED and LICENSE_NOT_STARTED_YET (derived from it, not sent by the server) are not shown: "+terr.Error())
			}
			row := map[string]any{"active": active, "reported": cs.Reported}
			if cs.MaintenanceWindow != nil {
				row["maintenance_window"] = map[string]any{"start": cs.MaintenanceWindow.Start, "end": cs.MaintenanceWindow.End}
			}
			if len(cs.Unknown) > 0 {
				names := make([]string, 0, len(cs.Unknown))
				for n := range cs.Unknown {
					names = append(names, n)
				}
				sort.Strings(names)
				row["unmodelled"] = names
				lim = append(lim, "critical states this build does not model by name are listed under unmodelled with their raw values omitted: "+strings.Join(names, ", "))
			}
			r = append(r, map[string]any{"critical_states": row})
		}
		return r, lim, nil
	}},
	"certificates": {false, "trusted certificates", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().TrustedCertificates.List(ctx)
		r, err := rowsOf(v, err)
		return r, []string{"certificate bodies are shortened"}, err
	}},
	"saml": {false, "SAML single sign-on settings (status; no certificates)", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().SAML.GetSettings(ctx)
		if err != nil {
			return nil, nil, err
		}
		if v == nil {
			return []any{}, []string{"no SAML is configured"}, nil
		}
		r, err := rowsOf([]*domain.SAMLSettings{v}, nil)
		return r, []string{"identity-provider certificates and metadata are shortened or hidden"}, err
	}},
	"license_usage":  {false, "licence usage: used against licensed for classic devices, cloud credit hours (per licence) and edge assets, with the tier and its facets", nil},
	"org_properties": {false, "organization properties: effective value and its source (org setting, global override or compiled default), with the appserver build", nil},
	"organizations": {false, "organizations this login can see", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		v, _, err := s.API().Organizations.List(ctx)
		if st := session.Status(err); err != nil && (st == 401 || st == 403) {
			// the listing of organizations is Forward-support only; any signed-in user can read their own
			if cur, _, cerr := s.API().Organizations.Current(ctx); cerr == nil && cur != nil {
				r, rerr := rowsOf([]*domain.Organization{cur}, nil)
				return r, []string{"Forward lists organizations only to a Forward-support login, so this shows only the login's own organization (GET /orgs/current); there is no route that lists several organizations or counts their networks and snapshots for an organization role (list networks with inspect-networks, snapshots with inspect-snapshots)"}, rerr
			}
		}
		r, err := rowsOf(v, err)
		return r, nil, err
	}},
	"dashboards": {true, "custom dashboards of the network (unpublished Forward API)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		v, _, err := s.API().Dashboards.List(ctx, n)
		r, err := rowsOf(v, err)
		return r, []string{"read through an unpublished Forward API: the shape may change; the layout is the raw widget list"}, err
	}},
	"scorecards": {true, "scorecard definitions and the latest processed snapshot's scores (unpublished Forward API)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		lim := []string{"read through an unpublished Forward API; Forward computes scorecards for the organization's license tier"}
		defs, _, e1 := s.API().Scorecards.Definitions(ctx, n)
		out, err := rowsOf(defs, e1)
		if err != nil {
			return nil, lim, err
		}
		out = tag(out, "row", "definition")
		snap, err := resolveSnapshot(ctx, s, n, "")
		if err != nil || snap == nil || !session.IsReady(snap) {
			return out, append(lim, "no processed snapshot, so no scores were read"), nil
		}
		scores, _, e2 := s.API().Scorecards.ForSnapshot(ctx, n, string(snap.ID))
		r2, err := rowsOf(scores, e2)
		if lim = soft(lim, "scores on snapshot "+string(snap.ID), err); err == nil {
			out = append(out, tag(r2, "row", "score")...)
		}
		return out, lim, nil
	}},
	"scorecard_trends": {true, "each scorecard's score over the last 90 days (unpublished Forward API)", func(ctx context.Context, s session.Session, n string) ([]any, []string, error) {
		end := time.Now().UTC()
		trends, _, err := s.API().Scorecards.Trends(ctx, n, end.AddDate(0, 0, -90), end, 60)
		if err != nil {
			return nil, nil, err
		}
		names := map[string]string{}
		if defs, _, derr := s.API().Scorecards.Definitions(ctx, n); derr == nil {
			for _, d := range defs {
				names[string(d.ID)] = d.Name
			}
		}
		ids := make([]string, 0, len(trends))
		for id := range trends {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		var out []any
		for _, id := range ids {
			pts := trends[id]
			row := map[string]any{"scorecard_id": id, "name": names[id], "points": len(pts)}
			var scored []domain.ScorecardPoint
			for _, p := range pts {
				if p.Score != nil {
					scored = append(scored, p)
				}
			}
			row["scored_points"] = len(scored)
			if len(scored) > 0 {
				lo, hi := *scored[0].Score, *scored[0].Score
				for _, p := range scored {
					lo, hi = min(lo, *p.Score), max(hi, *p.Score)
				}
				first, last := scored[0], scored[len(scored)-1]
				row["first"] = map[string]any{"time": first.Time.Format(time.RFC3339), "snapshot_id": string(first.SnapshotID), "score": *first.Score}
				row["latest"] = map[string]any{"time": last.Time.Format(time.RFC3339), "snapshot_id": string(last.SnapshotID), "score": *last.Score}
				row["min"], row["max"], row["change"] = lo, hi, *last.Score-*first.Score
			}
			out = append(out, row)
		}
		return out, []string{"read through an unpublished Forward API; a window of the last 90 days, at most 60 points per scorecard; points with no score (no data for that snapshot) are counted but not averaged", "a score is Forward's own calculation for the organization's license tier"}, nil
	}},
	"cve_index": {false, "the vulnerability (CVE) index", func(ctx context.Context, s session.Session, _ string) ([]any, []string, error) {
		m, _, err := s.API().CVEIndex.Metadata(ctx)
		if err != nil {
			return nil, nil, err
		}
		r, err := rowsOf([]*domain.CVEIndexMetadata{m}, nil)
		return r, nil, err
	}},
}

func platformAreaNames() []string {
	out := make([]string, 0, len(platformAreas))
	for k := range platformAreas {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// inspectPlatform reads what an administrator sets up and looks after, one area at a time, with every secret removed: credentials, jump servers, proxies, collectors, schedules,
// cloud and controller setups, locations, tag definitions, access labels, API tokens, webhooks, integrations, licensing, backups, banners, trusted certificates, SAML, organizations
// and the CVE index. It reads only; the edit skills change these.
func inspectPlatform(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in inspectPlatformInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	a, ok := platformAreas[in.Area]
	if !ok {
		return result.Result{}, fmt.Errorf("%w: area is one of %s", ErrInvalidInput, strings.Join(platformAreaNames(), ", "))
	}
	cx := result.Context{NetworkID: in.NetworkID, Scope: "account", State: "current"}
	if a.network && in.NetworkID == "" && in.Area != "integrations" {
		return result.Result{}, fmt.Errorf("%w: area %s belongs to a network: give network_id", ErrInvalidInput, in.Area)
	}
	if !a.network && in.NetworkID != "" && in.Area != "integrations" && in.Area != "org_properties" {
		return result.Result{}, fmt.Errorf("%w: area %s belongs to the organization, not a network: leave network_id out", ErrInvalidInput, in.Area)
	}
	var rows []any
	var limits []string
	var err error
	differ := -1
	if in.View != "" && !(in.View == "effective" && (in.Area == "collection_settings" || in.Area == "custom_command_groups")) && !(in.View == "overrides" && in.Area == "org_properties") {
		return result.Result{}, fmt.Errorf("%w: view %q is not offered here; view effective is for area collection_settings (every setting against its default) or custom_command_groups (the groups that apply to one device: name), and view overrides for area org_properties (one property, name, across every organization)", ErrInvalidInput, in.View)
	}
	if in.View == "effective" && in.Area == "custom_command_groups" {
		return effectiveCustomCommands(ctx, s, in.NetworkID, in.Name, cx)
	}
	if in.View == "effective" {
		rows, limits, differ, err = effectiveSettingRows(ctx, s)
	} else if in.Area == "licensing" && in.OrgID != "" { // another organization's stored licenses (support)
		rows, limits, err = orgLicenseRows(ctx, s, in.OrgID)
	} else if in.Area == "license_usage" {
		rows, limits, err = licenseUsageRows(ctx, s, in)
	} else if in.Area == "org_properties" && in.View == "overrides" {
		rows, limits, err = orgPropertyOverrides(ctx, s, in)
	} else if in.Area == "org_properties" { // needs org_id, which the generic list signature does not carry
		rows, limits, err = orgPropertyRows(ctx, s, in)
	} else {
		rows, limits, err = a.list(ctx, s, in.NetworkID)
	}
	if err != nil {
		if r, ok := denialResult(inspectPlatformName, err, cx, "could not read "+a.what); ok {
			return r, nil
		}
		if errors.Is(err, domain.ErrEndpointNotServed) {
			return result.NewUnknown(inspectPlatformName, fmt.Sprintf("Could not read %s", a.what), cx,
				[]string{"this Forward deployment does not serve that route (it is not mapped here: for example backups exist only on Kubernetes deployments); that is not a permissions problem, and nothing was read"}, result.Options{NextActions: []string{"inspect-environment"}})
		}
		// a login without the role, a Forward build without the route, or a route that wants other parameters is a fact about this read, not a failure of the tool
		if st := session.Status(err); st == 400 || st == 403 || st == 404 || st == 405 || st == 501 {
			lim := []string{fmt.Sprintf("Forward answered %d: %v", st, err), "this login lacks the role, or this Forward build does not serve that route; nothing was read, which is not proof the area is empty (inspect-access view explain names the role)"}
			if st == 403 && strings.Contains(strings.ToLower(err.Error()), "support authority") {
				// seen live: an organization administrator is not enough; the same read works for a login that has it
				lim = append(lim, "this area needs a login with Forward support authority, which an organization administrator does not have; ask a platform administrator to run it, or read the properties with an administrator's client. This tool knows no lower-privilege route to the effective values")
			}
			return result.NewUnknown(inspectPlatformName, fmt.Sprintf("Could not read %s", a.what), cx,
				lim, result.Options{NextActions: []string{"inspect-access"}})
		}
		return result.Result{}, err
	}
	redacted := 0
	for _, r := range rows {
		redacted += model.RedactSecrets(r)
	}
	if in.Command != "" {
		if in.Area != "custom_command_groups" {
			return result.Result{}, fmt.Errorf("%w: command belongs to area custom_command_groups", ErrInvalidInput)
		}
		kept := rows[:0:0]
		for _, r := range rows {
			if m, ok := r.(map[string]any); ok {
				cmds, _ := m["commands"].([]string)
				for _, c := range cmds {
					if strings.Contains(strings.ToLower(c), strings.ToLower(in.Command)) {
						kept = append(kept, r)
						break
					}
				}
			}
		}
		rows = kept
	}
	if in.Name != "" {
		kept := rows[:0:0]
		for _, r := range rows {
			if m, ok := r.(map[string]any); ok && (m["row"] == "build" || strings.Contains(strings.ToLower(fmt.Sprint(m["name"])), strings.ToLower(in.Name))) {
				kept = append(kept, r)
			}
		}
		rows = kept
	}
	if redacted > 0 {
		limits = append(limits, fmt.Sprintf("%d secret value(s) were present in Forward's answer and were replaced with <redacted>; no secret is ever returned by this skill", redacted))
	}
	limits = append(limits, "this reads what Forward holds now; it does not test that a credential, account or webhook works (the edit skills' test actions do)")
	if len(rows) == 0 {
		return result.NewUnknown(inspectPlatformName, fmt.Sprintf("No %s returned", a.what), cx, append(limits, "an empty list is what Forward returned to this login: another login with wider roles may see more"), result.Options{NextActions: []string{"inspect-access"}})
	}
	plain := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			plain = append(plain, m)
		} else {
			plain = append(plain, map[string]any{"value": r})
		}
	}
	win, wl, wok := window(plain, in.Limit, in.Offset, 50, 500, "rows")
	if !wok {
		return result.NewUnknown(inspectPlatformName, fmt.Sprintf("Offset %d is beyond the %d rows", in.Offset, len(plain)), cx, []string{"offset is past the end of the list"}, result.Options{})
	}
	finding := fmt.Sprintf("%d %s", len(plain), a.what)
	if differ >= 0 {
		finding = fmt.Sprintf("%d collection setting rows (organization and collectors); %d setting(s) differ from Forward's default", len(plain), differ)
	}
	d := map[string]any{"area": in.Area, "total": len(plain), "offset": in.Offset, "rows": win}
	return result.Build(inspectPlatformName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: wl, NextActions: []string{"inspect-access", "inspect-collection"},
		Evidence: []result.Evidence{result.NewEvidence(result.EvState, "platform_"+in.Area, nil, d, finding)}})
}

// soft records that one of several reads in an area failed, without failing the area: the rows that could be read are still returned.
func soft(lim []string, what string, err error) []string {
	if err == nil {
		return lim
	}
	return append(lim, fmt.Sprintf("%s could not be read (%v)", what, err))
}

// maxCollectorNetworkReads bounds the per-network reads that say which collector serves which network.
const maxCollectorNetworkReads = 100

// collectorNetworks adds `networks` (id and name of each network the collector is attached to) to each collector row, from one read of the network's collector per network
// (Forward has no list of attachments). It returns the limits that say what was and was not read.
func collectorNetworks(ctx context.Context, s session.Session, rows []any) []string {
	nets, err := s.Networks(ctx)
	if err != nil {
		return []string{"which networks each collector serves was not read (the networks could not be listed): " + err.Error()}
	}
	by := map[string][]string{}
	read, failed := 0, 0
	for _, n := range nets {
		if read >= maxCollectorNetworkReads {
			break
		}
		read++
		a, _, aerr := s.API().Collectors.Attachment(ctx, idOf(&n))
		if aerr != nil {
			failed++
			continue
		}
		if a.IsSet {
			by[a.CollectorUsername] = append(by[a.CollectorUsername], idOf(&n)+" "+n.Name)
		}
	}
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			u, _ := m["username"].(string)
			ns := by[u]
			if ns == nil {
				ns = []string{}
			}
			m["networks"] = ns
		}
	}
	lim := []string{fmt.Sprintf("networks lists the networks each collector is attached to, from one read per network (%d of %d networks read)", read-failed, len(nets))}
	if failed > 0 || len(nets) > read {
		lim = append(lim, fmt.Sprintf("%d network read(s) failed and %d network(s) were beyond the first %d: a collector may serve one of those", failed, max(0, len(nets)-read), maxCollectorNetworkReads))
	}
	return lim
}
