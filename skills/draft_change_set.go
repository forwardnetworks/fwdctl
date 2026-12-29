package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// draftCleanupTime bounds the delete of a draft that is not kept.
const draftCleanupTime = 30 * time.Second

const draftChangeSetName = "edit-change-set"

func init() { Register(draftChangeSetName, draftChangeSet) }

type draftDevice struct {
	Device   string `json:"device"`
	Commands string `json:"commands"`
	// Config is the device's WHOLE replacement configuration (the "config file" option), instead of Commands; exactly one of the two.
	Config string `json:"config"`
}

// UnmarshalJSON accepts commands as one string of CLI text or as an array of lines (joined with newlines).
func (d *draftDevice) UnmarshalJSON(b []byte) error {
	var raw struct {
		Device   string          `json:"device"`
		Commands json.RawMessage `json:"commands"`
		Config   string          `json:"config"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	d.Device, d.Config = raw.Device, raw.Config
	if len(raw.Commands) == 0 {
		return nil
	}
	var text string
	if err := json.Unmarshal(raw.Commands, &text); err == nil {
		d.Commands = text
		return nil
	}
	var lines []string
	if err := json.Unmarshal(raw.Commands, &lines); err != nil {
		return fmt.Errorf("commands is a string of CLI text (lines separated by newlines) or an array of lines")
	}
	d.Commands = strings.Join(lines, "\n")
	return nil
}

type draftAdvert struct {
	// Action is inject (the default) or modify: stage an advertisement; withdraw: stage the loss of a received one; restore: drop what is staged for the key. Type below is the PEER type (EBGP or IBGP), not the action.
	Action       string   `json:"action"`
	Device       string   `json:"device"`
	VRF          string   `json:"vrf"`
	ExternalPeer string   `json:"external_peer"`
	Prefix       string   `json:"prefix"`
	NextHop      string   `json:"next_hop"`
	Type         string   `json:"type"`
	Origin       string   `json:"origin"`
	LocalPref    *int64   `json:"local_pref"`
	ASPath       []int64  `json:"as_path"`
	MED          *int64   `json:"med"`
	Communities  []string `json:"communities"`
}

// firewallActions are the rule actions Forward models (DeviceSecurityRuleAction; the SDK's SecurityAction* names).
var firewallActions = map[string]bool{domain.SecurityActionPermit: true, domain.SecurityActionDeny: true, domain.SecurityActionDrop: true, domain.SecurityActionResetClient: true, domain.SecurityActionResetClientAndServer: true, domain.SecurityActionResetServer: true}

// maxBaseReads is how many other change sets on the base are asked for what a dry run checks; one whose reads fail is followed by the next.
const maxBaseReads = 3

// draftFirewallRule stages a firewall security rule change (PAN-OS and similar) in the change set: add a rule after a predecessor, or remove one by its id.
type draftFirewallRule struct {
	Op          string                         `json:"op"`
	Device      string                         `json:"device"`
	ScopeID     string                         `json:"scope_id"`
	RulebaseID  string                         `json:"rulebase_id"`
	Predecessor string                         `json:"predecessor"`
	RuleID      string                         `json:"rule_id"`
	Rule        *domain.SecurityRuleDefinition `json:"rule"`
}

// draftLifecycle works on an EXISTING change set (change_set_id): rename or describe it, copy it, delete it, throw away one device's uncommitted edits, or restore an earlier version.
type draftLifecycle struct {
	Op       string `json:"op"`
	Name     string `json:"name"`
	Device   string `json:"device"`
	CommitID string `json:"commit_id"`
	// CheckID and Check belong to the check ops (add_check, edit_check, remove_check): a check the change set carries, evaluated on its base and on each prediction.
	CheckID string      `json:"check_id"`
	Check   *draftCheck `json:"check"`
	// Note, TargetNetworkID, BaseSnapshotID, Tags and Directory belong to the version, copy, tag and filing ops.
	Note            string   `json:"note"`
	TargetNetworkID string   `json:"target_network_id"`
	BaseSnapshotID  string   `json:"base_snapshot_id"`
	Tags            []string `json:"tags"`
	Directory       string   `json:"directory"`
	// AnalysisMode belongs to op commit: BEHAVIORAL (Forward's default) or CONFIG_ONLY (compare configuration only; Forward honours it only when the
	// org property PREDICT_CONFIG_ONLY is on, the first commit fixes it for the change set, and a different one later is a 409).
	AnalysisMode string `json:"analysis_mode"`
	// Commands belongs to op prettify; Path to op export_zip.
	Commands string `json:"commands"`
	Path     string `json:"path"`
	// ChangeRequest belongs to op raise_change_request; SysID to attach_to_change_request and download_change_request_attachment (with
	// Path), FileSysID to download_change_request_attachment.
	ChangeRequest *draftChangeRequest `json:"change_request"`
	SysID         string              `json:"sys_id"`
	FileSysID     string              `json:"file_sys_id"`
}

// draftChangeRequest is a ServiceNow change request to raise for a change set (Forward's NewServiceNowChangeRequest).
type draftChangeRequest struct {
	Summary   string `json:"summary"`
	Details   string `json:"details"`
	Impact    string `json:"impact"`
	Priority  string `json:"priority"`
	WorkNotes string `json:"work_notes"`
}

type draftChangeSetInput struct {
	ChangeSetID string              `json:"change_set_id"`
	Lifecycle   *draftLifecycle     `json:"lifecycle"`
	DirectoryOp *draftDirectoryOp   `json:"directory_op"`
	BulkDelete  []string            `json:"bulk_delete"`
	Confirm     string              `json:"confirm"`
	NetworkID   string              `json:"network_id"`
	SnapshotID  string              `json:"snapshot_id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Devices     []draftDevice       `json:"devices"`
	BGP         []draftAdvert       `json:"bgp_advertisements"`
	Firewall    []draftFirewallRule `json:"firewall_rules"`
	Run         bool                `json:"run"`
	Apply       bool                `json:"apply"`
}

// draftChangeSet builds a Predict change set from a change the caller wrote, so its effect can be predicted with no device
// touched. It authors nothing: the commands are staged exactly as given. The draft is created, every command is validated,
// and only a draft that validates is kept; otherwise it is deleted again. Running the prediction costs compute and leaves a
// predicted snapshot no skill can delete, so it needs run as well as apply.
func draftChangeSet(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in draftChangeSetInput
	if err := json.Unmarshal(raw, &in); err != nil {
		if strings.Contains(err.Error(), "Specification") {
			return result.Result{}, fmt.Errorf("%w: %v. In a firewall rule the address, user, application and service fields are OBJECTS, not lists: sourceAddresses and destinationAddresses {\"subnets\":[\"8.8.8.8/32\"]} (objects and groups by id; {} means any), sourceUsers, applications and services objects too ({} means any); sourceZones and destinationZones are plain lists (empty means any); action is DENY, DROP or PERMIT", ErrInvalidInput, err)
		}
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if err := unreadRuleMember(raw); err != nil {
		return result.Result{}, err
	}
	if len(in.BulkDelete) > 0 {
		return changeSetBulkDelete(ctx, s, in)
	}
	if in.DirectoryOp != nil {
		return changeSetDirectoryOp(ctx, s, in)
	}
	if in.Lifecycle != nil || in.ChangeSetID != "" {
		return changeSetLifecycle(ctx, s, in)
	}
	if strings.TrimSpace(in.Name) == "" {
		return result.Result{}, fmt.Errorf("%w: name is required", ErrInvalidInput)
	}
	if len(in.Devices) == 0 && len(in.BGP) == 0 && len(in.Firewall) == 0 {
		return result.Result{}, fmt.Errorf("%w: give devices (with commands), bgp_advertisements or firewall_rules", ErrInvalidInput)
	}
	touched := map[string]bool{}
	cfgDevices := false
	for i, d := range in.Devices {
		hasCmd, hasCfg := strings.TrimSpace(d.Commands) != "", strings.TrimSpace(d.Config) != ""
		if strings.TrimSpace(d.Device) == "" || hasCmd == hasCfg {
			return result.Result{}, fmt.Errorf("%w: devices[%d] needs device and exactly one of commands (CLI to apply on top of the collected config) or config (the whole replacement configuration)", ErrInvalidInput, i)
		}
		if hasCfg {
			cfgDevices = true
		}
		touched[d.Device] = true
	}
	bgpWarn, injectWarn, droppedConfigure := false, false, false
	var ebgpNoPath []int // injects of type EBGP (the default) with no as_path
	for i, a := range in.BGP {
		switch a.Action {
		case "", "inject", "modify":
			if a.Device == "" || a.Prefix == "" || a.ExternalPeer == "" || a.NextHop == "" {
				return result.Result{}, fmt.Errorf("%w: bgp_advertisements[%d] (%s) needs device, external_peer, prefix and next_hop", ErrInvalidInput, i, firstNonEmpty(a.Action, "inject"))
			}
		case "withdraw", "restore":
			if a.Device == "" || a.Prefix == "" || a.ExternalPeer == "" {
				return result.Result{}, fmt.Errorf("%w: bgp_advertisements[%d] (%s) needs device, external_peer and prefix (and vrf when not default)", ErrInvalidInput, i, a.Action)
			}
		default:
			return result.Result{}, fmt.Errorf("%w: bgp_advertisements[%d].action is inject, modify, withdraw or restore", ErrInvalidInput, i)
		}
		if a.Action == "modify" || a.Action == "withdraw" {
			bgpWarn = true
		}
		if a.Action == "" || a.Action == "inject" || a.Action == "modify" {
			injectWarn = true
			if strings.EqualFold(firstNonEmpty(a.Type, "EBGP"), "EBGP") && len(a.ASPath) == 0 {
				ebgpNoPath = append(ebgpNoPath, i)
			}
		}
		touched[a.Device] = true
	}
	for i := range in.Devices {
		// commands are applied in configuration mode already, and Forward rejects a leading "configure terminal" as an invalid command (a patch file often starts with it)
		lines := strings.Split(in.Devices[i].Commands, "\n")
		for len(lines) > 0 {
			t := strings.ToLower(strings.TrimSpace(lines[0]))
			if t != "configure terminal" && t != "conf t" && t != "configure" && t != "" {
				break
			}
			if t != "" {
				droppedConfigure = true
			}
			lines = lines[1:]
		}
		in.Devices[i].Commands = strings.Join(lines, "\n")
	}
	cliShutdown := false
	for _, d := range in.Devices {
		if neighborShutdown.MatchString(d.Commands) {
			cliShutdown = true
		}
	}
	for i, f := range in.Firewall {
		switch {
		case f.Device == "":
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d] needs device", ErrInvalidInput, i)
		case f.Op == "add" && (f.Rule == nil || strings.TrimSpace(f.Rule.Name) == "" || f.Rule.Action == ""):
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d] (add) needs rule with name and action", ErrInvalidInput, i)
		case (f.Op == "remove" || f.Op == "move" || f.Op == "discard" || f.Op == "edit") && f.RuleID == "":
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d] (%s) needs rule_id (the rule's id, from verify-change view describe with device; Forward 26.12 sends the id in a place this version does not read yet, so there the list has names and no ids)", ErrInvalidInput, i, f.Op)
		case f.Op == "edit" && (f.Rule == nil || strings.TrimSpace(f.Rule.Name) == "" || f.Rule.Action == ""):
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d] (edit) needs rule: the rule's WHOLE new definition, with name and action", ErrInvalidInput, i)
		case f.Op != "add" && f.Op != "remove" && f.Op != "edit" && f.Op != "move" && f.Op != "discard":
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d].op must be add, remove, edit, move or discard", ErrInvalidInput, i)
		case unusedField(f) != "":
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d] (%s) does not take %s", ErrInvalidInput, i, f.Op, unusedField(f))
		case slices.ContainsFunc(in.Devices, func(d draftDevice) bool { return strings.EqualFold(d.Device, f.Device) }): // Forward ignores the case of a device name
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d]: %s is in devices too, and Forward takes either commands or a configuration or firewall rules for a device in one change set, so nothing was created. Put one of them in another change set", ErrInvalidInput, i, f.Device)
		case nameless(f) != "":
			return result.Result{}, fmt.Errorf("%w: firewall_rules[%d]: one of its %s has no name", ErrInvalidInput, i, nameless(f))
		}
		if f.Rule != nil && f.Rule.Action != "" {
			a := strings.ToUpper(strings.TrimSpace(f.Rule.Action))
			if !firewallActions[a] {
				return result.Result{}, fmt.Errorf("%w: firewall_rules[%d].rule.action %q is not one Forward models: PERMIT, DENY, DROP, RESET_CLIENT, RESET_CLIENT_AND_SERVER or RESET_SERVER (DENY blocks and sends the default rejection, DROP blocks silently, the RESET_ actions block and reset the client, the server or both)", ErrInvalidInput, i, f.Rule.Action)
			}
			if strings.HasPrefix(a, "RESET_") {
				return result.Result{}, fmt.Errorf("%w: firewall_rules[%d].rule.action %s is not staged: on PAN-OS (the only firewall whose rules a change set edits) a RESET_ rule stages but breaks the prediction, emptying the predicted rulebase so every flow is permitted (observed on a live PAN-OS run, reported by the Skyforge session; not reproduced here). Use DENY or DROP (DROP predicts as DENY there)", ErrInvalidInput, i, a)
			}
			f.Rule.Action = a
		}
		touched[f.Device] = true
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	sn, err := resolveSnapshot(ctx, s, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	if sn == nil {
		return result.NewUnknown(draftChangeSetName, "There is no processed snapshot to base a change set on", cx,
			[]string{"no such snapshot (or none processed); nothing was created"}, result.Options{NextActions: []string{"inspect-snapshots"}})
	}
	cx = modelport.SnapshotContext(in.NetworkID, sn)
	if !session.IsReady(sn) {
		return result.NewUnknown(draftChangeSetName, fmt.Sprintf("Base snapshot %s is %s, not PROCESSED: nothing was created", sn.ID, sn.State), cx,
			[]string{"a change set created on a snapshot that is still processing is staged and reports success but never produces a predicted snapshot; wait for PROCESSED (fwdctl wait snapshot, or inspect-snapshots) and run this again"}, result.Options{NextActions: []string{"inspect-snapshots"}})
	}
	base := string(sn.ID)
	list, lerr := s.ChangeSets(ctx, in.NetworkID)
	if lerr != nil {
		// the cheapest call that the licence and the role gate: an unlicensed organization or a login without the permission is answered here, not by an ok dry run
		if r, ok := denialResult(draftChangeSetName, lerr, cx, "listing the network's change sets (the check before creating one)"); ok {
			return r, nil
		}
		// an unread list does not show that the name is free, so nothing is created
		return result.NewUnknown(draftChangeSetName, fmt.Sprintf("The network's change sets could not be listed, so the duplicate-name check could not run: whether %q on snapshot %s already exists is unknown, and nothing was created", in.Name, base), cx,
			[]string{"listing the change sets failed: " + lerr.Error(), "nothing was changed; running this again is safe"}, result.Options{NextActions: []string{"verify-change"}})
	}
	var limits []string
	if missing, checked := missingSnapshotDevices(ctx, s, in.NetworkID, base, devicesOf(touched)); len(missing) > 0 {
		return result.Result{}, fmt.Errorf("%w: not in snapshot %s: %s (a change set can only edit devices of its base snapshot)", ErrInvalidInput, base, strings.Join(missing, ", "))
	} else if !checked {
		limits = append(limits, "whether the named devices exist in the base snapshot could not be checked")
	}
	for _, c := range list {
		if c.Name == in.Name && string(c.SnapshotID) == base {
			return result.NewUnknown(draftChangeSetName, fmt.Sprintf("A change set named %q on snapshot %s already exists (id %s); nothing was created", in.Name, base, c.ID), cx,
				[]string{"an existing change set with this name and base was left alone; review it, or pick another name"}, result.Options{NextActions: []string{"verify-change"},
					Evidence: []result.Evidence{result.NewEvidence(result.EvPredict, "draftChangeSet", cx.SnapshotID, map[string]any{"refused": "name_exists", "name": in.Name, "base_snapshot_id": base, "existing_change_set_id": string(c.ID)}, "a change set with this name and base already exists; nothing was created")}})
		}
	}
	// after the name check, so a refused name pays for no address read
	collectedPeers, peerLimits := collectedBGPPeers(ctx, s, in.NetworkID, base, in.BGP)
	limits = append(limits, peerLimits...)
	keyRows, keyLimits := receivedKeyCheck(ctx, s, in.NetworkID, base, in.BGP)
	limits = append(limits, keyLimits...)
	readyRows, readyLimits := bgpDeviceReadiness(ctx, s, in.NetworkID, in.BGP, keyRows)
	limits = append(limits, readyLimits...)
	devices := make([]string, 0, len(touched))
	for d := range touched {
		devices = append(devices, d)
	}
	plan := map[string]any{"name": in.Name, "base_snapshot_id": base, "devices": devices, "cli_devices": len(in.Devices), "bgp_advertisements": len(in.BGP), "firewall_rules": len(in.Firewall), "run_prediction": in.Run}
	if len(in.Firewall) > 0 {
		plan["firewall_rule_changes"] = plannedRules(in.Firewall)
	}
	if len(collectedPeers) > 0 {
		plan["collected_external_peers"] = collectedPeers
	}
	if len(keyRows) > 0 {
		plan["received_advertisement_check"] = keyRows
	}
	if len(readyRows) > 0 {
		plan["bgp_readiness"] = readyRows
	}
	var notChecked []string
	if len(in.Firewall) > 0 {
		// the rulebases are read through a change set, so before there is a draft only one that is already on this base can show them.
		// Forward answers from that base snapshot: what the other change set edits does not change its rulebases or services
		unchecked := "no other change set on this base snapshot shows the firewall's rulebases"
		lists, whyServices := serviceLists(in.Firewall), "no other change set on this base snapshot shows the firewall's services"
		tried := 0
		for _, c := range list {
			if string(c.SnapshotID) != base {
				continue
			}
			if tried++; tried > maxBaseReads || (unchecked == "" && len(lists) == 0) {
				break
			}
			if unchecked != "" {
				targets, notes, terr := firewallTargets(ctx, s, in.NetworkID, string(c.ID), in.Firewall)
				switch {
				case errors.Is(terr, errRulebaseRefused):
					return result.Result{}, fmt.Errorf("%w: %v (nothing was created)", ErrInvalidInput, terr)
				case terr != nil:
					unchecked = terr.Error()
				default:
					unchecked, plan["firewall_rulebases"] = "", targetRows(in.Firewall, targets)
					if !in.Apply { // an apply reads them again from its own draft and says it then
						limits = append(limits, notes...)
						limits = append(limits, fmt.Sprintf("the firewall's rulebases were read through change set %s, which is on the same base snapshot; apply reads them again from its own draft", c.ID))
					}
				}
			}
			missing, left, serr := unknownServices(ctx, s, in.NetworkID, string(c.ID), in.Firewall, lists)
			if len(missing) > 0 {
				return result.Result{}, fmt.Errorf("%w: %s (nothing was created). verify-change view objects with object_kind service-objects or service-groups lists those the firewall has", ErrInvalidInput, strings.Join(missing, "; "))
			}
			if lists = left; serr != nil {
				whyServices = serr.Error()
			}
		}
		if ids := ruleReferences(in.Firewall)[identities]; len(ids) > 0 {
			limits = append(limits, "Forward takes the identity references "+strings.Join(ids, ", ")+" as they are: a wrong one is never reported")
		}
		if unchecked != "" && !in.Apply {
			limits = append(limits, "the rulebase of the firewall rules is not checked until apply ("+unchecked+"): apply reads the editable one, and deletes the draft when the rules cannot go there")
		}
		if !in.Apply {
			if unchecked != "" {
				notChecked = append(notChecked, "which rulebase the rules go to")
			}
			if names := servicesIn(in.Firewall, lists); len(names) > 0 {
				notChecked = append(notChecked, "that the firewall has the services "+strings.Join(names, ", "))
				limits = append(limits, "services that the rules name were not looked up ("+whyServices+"): Forward refuses one that the firewall does not have, and the draft is then deleted")
			}
			if others := otherReferences(in.Firewall); len(others) > 0 {
				notChecked = append(notChecked, "that the firewall has the "+strings.Join(others, "; "))
				limits = append(limits, "of what the rules name only services are looked up; the rest was not looked up: Forward refuses a name that the firewall does not have, and the draft is then deleted. verify-change view objects with object_kind lists the address, application, user and URL objects and groups")
			}
			if ids := ruleIDs(in.Firewall); len(ids) > 0 {
				notChecked = append(notChecked, "that the rules "+strings.Join(ids, ", ")+" exist")
				limits = append(limits, "the rule ids were not looked up: verify-change view describe with device lists a firewall's rules with their ids and names; read there which rule an id is before this is approved (Forward 26.12 sends the id in a place this version does not read yet, so there the list has names and no ids). Forward refuses an id that it does not have, and the draft is then deleted")
			}
		}
	}
	ch := result.Change{Action: "create_change_set", Target: fmt.Sprintf("network %s, base snapshot %s", in.NetworkID, base), After: plan, Reversible: true,
		Undo: "delete the draft change set (nothing reaches a device)"}
	ev := func(mode string, extra map[string]any) []result.Evidence {
		d := map[string]any{"mode": mode}
		for k, v := range plan {
			d[k] = v
		}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvPredict, "draftChangeSet", cx.SnapshotID, d, "")}
	}
	if bgpWarn {
		limits = append(limits, "modify and withdraw need received-advertisement collection on the device (collectBgpAdvertisements on, BGP table type BOTH or ADJ_RIB_IN covering the peer): without it the route is left unchanged in the predicted snapshot and Forward itself gives no warning, so a prediction can look like it did nothing; bgp_readiness in the plan checks each device with a withdraw or modify, and preflight (verify-change view preflight) counts the devices that collect it. A key that matches no received advertisement is ignored when the change set runs",
			"a withdraw models the loss of a peer OUTSIDE the snapshot (an ISP); a peer that is itself a collected device needs no withdrawal and a withdraw for one changes nothing: check who owns external_peer (inspect-inventory kind ip_owner), and for a collected peer shut the session on this device with commands, or change the peer device itself (for example remove its network statement)")
	}
	if cfgDevices {
		limits = append(limits, "a device given config has its WHOLE running configuration replaced (send the complete configuration, at most 2 MB); Forward stores the text unchecked, so it is not validated here, and whether Predict can model the result depends on the device type, which Forward finds out when it runs")
	}
	if droppedConfigure {
		limits = append(limits, "dropped the leading \"configure terminal\" line of a device's commands: they are applied in configuration mode already, and Forward rejects that line as an invalid command")
	}
	if injectWarn {
		limits = append(limits, "inject and modify are not confirmed to take effect on every build: they can finish with status ok and change nothing (an injected prefix appeared on no device on one build, and a modify left route attributes unchanged). Pick a prefix the inbound policy permits (a denied or documentation prefix looks identical to a failure), and check the predicted snapshot (verify-change impact, or an NQE read of the prefix) before relying on one")
	}
	if len(ebgpNoPath) > 0 {
		limits = append(limits, fmt.Sprintf("bgp_advertisements %v: type EBGP (the default) with no as_path. The SDK's note from Forward's source says an EBGP advertisement needs a non-empty AS path, so Forward may refuse this at apply and the change set is then not created (read from source, not confirmed live): give as_path, or type IBGP for a route with no AS path", ebgpNoPath))
	}
	if cliShutdown {
		limits = append(limits, "a CLI `neighbor ... shutdown` (or `no neighbor`) depends on who the peer is. For a peer OUTSIDE the snapshot (an ISP Forward does not collect) the session is removed but the routes learned from it stay in the prediction (they are seeded from the collected received routes), so a de-peering what-if shows no impact: model that loss with a bgp_advertisements withdraw. For a peer that is a collected device in the snapshot the routes learned from it were removed in the prediction (seen once on one lab, matching the applied change). inspect-inventory kind ip_owner tells which case a neighbor address is")
	}
	if !in.Apply {
		then, again := "stage them", "apply=true (and run=true to also predict it)"
		changes := []result.Change{ch}
		if in.Run { // the plan is made with the input that will be applied, run included
			then, again = "stage them, then commit it and start a prediction", "apply=true"
			changes = append(changes, result.Change{Action: "run_prediction", Target: fmt.Sprintf("change set %q", in.Name), After: "a predicted snapshot", Reversible: false})
			limits = append(limits, predictedSnapshotStays)
		}
		unread := "Dry run: would"
		if len(notChecked) > 0 { // first, so that a reader who stops there still sees it
			unread = "Dry run, NOT checked: " + strings.Join(notChecked, "; ") + ". It would"
		}
		finding := fmt.Sprintf("%s create change set %q on snapshot %s editing %d device(s), validate the commands and %s. Nothing reaches a device; nothing was created. Run again with %s", unread, in.Name, base, len(devices), then, again)
		return result.Build(draftChangeSetName, result.OK, finding,
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: changes, Evidence: ev(result.ModeDryRun, nil), NextActions: []string{"verify-change"},
				Limits: append(limits, "the commands are not validated until the draft exists, so this dry run cannot say they parse", "the licence and the permission to list change sets were checked, and the named devices were looked up in the base snapshot; the staging itself is not tried")})
	}
	cs, err := s.CreateChangeSet(ctx, in.NetworkID, in.Name, in.Description, base)
	if err != nil {
		return result.Result{}, fmt.Errorf("creating the change set failed, nothing is known to have been created: %w", err)
	}
	csID := string(cs.ID)
	ch.Applied = true
	ch.After = map[string]any{"change_set_id": csID, "name": in.Name}
	ch.Undo = fmt.Sprintf("delete change set %s (nothing reaches a device)", csID)
	changes := []result.Change{ch}
	var secrets []string // what a message about these commands must not repeat
	for _, d := range in.Devices {
		secrets = append(secrets, secretWords(d.Commands+"\n"+d.Config)...)
	}
	rollback := func(why string, detail map[string]any) (result.Result, error) {
		why = maskMessage(why, secrets)
		// the draft goes even when the caller's time is up: that may be why we are here
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), draftCleanupTime)
		defer cancel()
		derr := s.DeleteChangeSet(dctx, in.NetworkID, csID)
		finding := "The change set was not kept: " + why
		limits := []string{why}
		if derr != nil {
			finding = fmt.Sprintf("The change failed and its draft, change set %s, could NOT be deleted: %s", csID, why)
			limits = append(limits, maskMessage(fmt.Sprintf("the draft %s could NOT be deleted and still exists: %v", csID, derr), secrets))
		} else {
			changes = append(changes, result.Change{Action: "delete_change_set", Target: "change set " + csID, Applied: true, Reversible: false})
		}
		detail["change_set_id"] = csID
		detail["draft_deleted"] = derr == nil
		return result.Build(draftChangeSetName, result.Failed, finding, result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: changes, Evidence: ev(result.ModeApplied, detail), Limits: limits, NextActions: []string{"verify-change"}})
	}
	var unmodelled []string // lines kept although Forward calls them UNSUPPORTED
	var unmodelledRows []map[string]any
	for _, d := range in.Devices {
		if d.Config != "" {
			continue // a whole configuration is stored as given and not validated by Forward
		}
		errs, verr := s.ValidateCommands(ctx, in.NetworkID, csID, d.Device, d.Commands)
		if verr != nil {
			return rollback(fmt.Sprintf("the commands for %s could not be validated: %v", d.Device, verr), map[string]any{"device": d.Device})
		}
		if len(errs) > 0 {
			for i := range errs { // the parser's message can repeat the line
				errs[i].ErrorMsg = maskMessage(errs[i].ErrorMsg, secrets)
			}
			rows := make([]map[string]any, 0, len(errs))
			lines := strings.Split(d.Commands, "\n")
			refused := false
			for _, e := range errs {
				rows = append(rows, map[string]any{"line": e.LineNumber, "type": e.ErrorType, "message": e.ErrorMsg})
				refused = refused || e.ErrorType != "UNSUPPORTED"
			}
			if !refused {
				for i, e := range errs {
					text, applied := "", "not sent"
					if e.LineNumber >= 1 && e.LineNumber <= len(lines) {
						text, _ = redact(strings.TrimSpace(lines[e.LineNumber-1]))
					}
					if e.Applied != nil {
						applied = fmt.Sprint(*e.Applied)
					}
					rows[i]["device"], rows[i]["command"], rows[i]["applied"] = d.Device, text, applied
					unmodelled = append(unmodelled, fmt.Sprintf("%s line %d: %q (%s applied=%s)", d.Device, e.LineNumber, text, e.ErrorMsg, applied))
				}
				unmodelledRows = append(unmodelledRows, rows...)
				continue
			}
			var named []string
			for i, e := range errs {
				if i == 3 {
					named = append(named, fmt.Sprintf("and %d more", len(errs)-3))
					break
				}
				text := ""
				if e.LineNumber >= 1 && e.LineNumber <= len(lines) {
					text, _ = redact(strings.TrimSpace(lines[e.LineNumber-1]))
				}
				named = append(named, fmt.Sprintf("line %d: %q (%s)", e.LineNumber, text, firstNonEmpty(e.ErrorMsg, e.ErrorType)))
			}
			return rollback(fmt.Sprintf("Forward rejected %d line(s) of the commands for %s: %s", len(errs), d.Device, strings.Join(named, "; ")), map[string]any{"device": d.Device, "command_errors": rows})
		}
	}
	for _, d := range in.Devices {
		if d.Config != "" {
			if _, err := s.API().Predict.SaveDeviceConfig(ctx, in.NetworkID, csID, d.Device, d.Config); err != nil {
				return rollback(fmt.Sprintf("saving the configuration of %s failed: %v", d.Device, err), map[string]any{"device": d.Device})
			}
			continue
		}
		if err := s.StageCommands(ctx, in.NetworkID, csID, d.Device, d.Commands); err != nil {
			return rollback(fmt.Sprintf("staging the commands for %s failed: %v", d.Device, err), map[string]any{"device": d.Device})
		}
	}
	byDev := map[string][]domain.BGPAdvertisement{}
	keysDev := map[string]map[string][]domain.BGPAdvertisementKey{} // action -> device -> keys
	for _, a := range in.BGP {
		if a.Action == "withdraw" || a.Action == "restore" {
			if keysDev[a.Action] == nil {
				keysDev[a.Action] = map[string][]domain.BGPAdvertisementKey{}
			}
			keysDev[a.Action][a.Device] = append(keysDev[a.Action][a.Device], domain.BGPAdvertisementKey{VRF: firstNonEmpty(a.VRF, "default"), ExternalPeer: a.ExternalPeer, Prefix: a.Prefix})
			continue
		}
		byDev[a.Device] = append(byDev[a.Device], domain.BGPAdvertisement{Device: a.Device, VRF: a.VRF, ExternalPeer: a.ExternalPeer, Prefix: a.Prefix, NextHop: a.NextHop,
			Type: a.Type, Origin: a.Origin, LocalPref: a.LocalPref, ASPath: a.ASPath, MED: a.MED, Communities: a.Communities})
	}
	for dev, ads := range byDev {
		if err := s.StageBGPAdvertisements(ctx, in.NetworkID, csID, dev, ads); err != nil {
			return rollback(fmt.Sprintf("staging the BGP advertisements for %s failed: %v", dev, err), map[string]any{"device": dev})
		}
	}
	for dev, keys := range keysDev["withdraw"] {
		if _, err := s.API().Predict.WithdrawBGPAdvertisements(ctx, in.NetworkID, csID, dev, keys); err != nil {
			return rollback(fmt.Sprintf("staging the BGP withdrawals for %s failed: %v", dev, err), map[string]any{"device": dev})
		}
	}
	for dev, keys := range keysDev["restore"] {
		if _, err := s.API().Predict.RestoreBGPAdvertisements(ctx, in.NetworkID, csID, dev, keys); err != nil {
			return rollback(fmt.Sprintf("restoring the BGP advertisements for %s failed: %v", dev, err), map[string]any{"device": dev})
		}
	}
	var targets []rulebaseKey
	if len(in.Firewall) > 0 {
		var notes []string
		var terr error
		delete(plan, "firewall_rulebases") // what another change set showed is not what this draft has
		if targets, notes, terr = firewallTargets(ctx, s, in.NetworkID, csID, in.Firewall); terr != nil {
			return rollback("no firewall rule was staged: "+terr.Error(), map[string]any{})
		}
		limits = append(limits, notes...)
		plan["firewall_rulebases"] = targetRows(in.Firewall, targets)
	}
	for i, f := range in.Firewall {
		scope, rb := targets[i].scope, targets[i].rulebase
		var ferr error
		switch f.Op {
		case "add":
			_, ferr = s.API().Predict.AddSecurityRule(ctx, in.NetworkID, csID, f.Device, scope, rb, domain.NewSecurityRule{Predecessor: f.Predecessor, Definition: *f.Rule})
		case "edit":
			_, ferr = s.API().Predict.EditSecurityRule(ctx, in.NetworkID, csID, f.Device, scope, rb, f.RuleID, *f.Rule)
		case "move":
			_, ferr = s.API().Predict.MoveSecurityRule(ctx, in.NetworkID, csID, f.Device, scope, rb, f.RuleID, f.Predecessor)
		case "discard":
			_, ferr = s.API().Predict.DiscardSecurityRuleChange(ctx, in.NetworkID, csID, f.Device, scope, rb, f.RuleID)
		default:
			_, ferr = s.API().Predict.RemoveSecurityRule(ctx, in.NetworkID, csID, f.Device, scope, rb, f.RuleID)
		}
		if ferr != nil {
			return rollback(fmt.Sprintf("staging the firewall rule change (%s) for %s failed: %v", f.Op, f.Device, ferr), map[string]any{"device": f.Device})
		}
	}
	extra := map[string]any{"change_set_id": csID}
	if len(in.Firewall) > 0 {
		diffs := map[string]any{}
		seen := map[string]bool{}
		for _, f := range in.Firewall {
			if seen[f.Device] {
				continue
			}
			seen[f.Device] = true
			if d, derr := s.SecurityRulesDiff(ctx, in.NetworkID, csID, f.Device); derr == nil && d != nil {
				diffs[f.Device] = d.Entries
			} else if derr != nil {
				limits = append(limits, fmt.Sprintf("the staged rule changes of %s could not be read back: %v", f.Device, derr))
			}
		}
		extra["firewall_rules_diff"] = diffs
	}
	staged := "commands validated and staged"
	if len(unmodelled) > 0 {
		staged = fmt.Sprintf("commands staged, but whether %d line(s) Forward calls UNSUPPORTED take effect is not known: %s", len(unmodelled), strings.Join(unmodelled, "; "))
	}
	finding := fmt.Sprintf("Created change set %q (id %s) on snapshot %s editing %d device(s); %s, nothing reached a device", in.Name, csID, base, len(devices), staged)
	for _, a := range in.BGP {
		if a.Action == "withdraw" {
			finding += "; a withdraw only changes the prediction for a peer outside the snapshot (a peer that is itself a collected device needs none, and a withdraw from it changes nothing)"
			break
		}
	}
	if in.Run {
		run, err := s.RunPrediction(ctx, in.NetworkID, csID, "fwdctl")
		p := run.Done
		if err != nil || p == nil {
			why := "no predicted snapshot was returned"
			if err != nil {
				why = maskMessage(err.Error(), secrets)
			}
			limits = append(limits, "the change set was created and staged but the prediction did not finish: "+why)
			switch {
			case run.ID != "" && strings.EqualFold(run.State, "FAILED"), run.ID != "" && (strings.EqualFold(run.State, "CANCELED") || strings.EqualFold(run.State, "TIMED_OUT")):
				extra["predicted_snapshot_id"] = run.ID
				finding += fmt.Sprintf("; the prediction was started but snapshot %s ended %s (no result): Forward stores no reason for it. inspect-snapshots with snapshot_id %s shows the stage it stopped at, and the exceptions when this login may read them; otherwise only the Forward server's log has the reason. Check the change set (verify-change view describe) before running it again", run.ID, strings.ToUpper(run.State), run.ID)
			case run.ID != "":
				extra["predicted_snapshot_id"], extra["predicted_snapshot_state"] = run.ID, run.State
				finding += "; processing: " + s.Processing(ctx, run.ID).Line()
				finding += fmt.Sprintf("; NOT predicted yet: snapshot %s was started (state %s) and the wait ended (%s); a long prediction finishes after this call returns, so wait for it with `fwdctl wait snapshot --network %s --snapshot %s` or read verify-change view list before trusting any result (the wait never cancels it: to stop a wedged job, edit-jobs cancels jobs past a threshold, a dry run first, needs an ADMINISTER_SYSTEM credential)", run.ID, run.State, why, in.NetworkID, run.ID)
			default:
				finding += "; NOT predicted: the prediction could not be started (" + why + ")"
			}
		} else {
			extra["predicted_snapshot_id"] = string(p.ID)
			changes = append(changes, result.Change{Action: "run_prediction", Target: "change set " + csID, After: string(p.ID), Applied: true, Reversible: false})
			finding += fmt.Sprintf("; predicted as snapshot %s", p.ID)
			if run.FirstFailed {
				finding += " (the wait first read FAILED and a re-read found it PROCESSED)"
			}
			limits = append(limits, predictedSnapshotStays)
		}
	} else {
		limits = append(limits, "the change was not predicted (run=false), so its effect is not measured")
	}
	status, confidence := result.OK, result.Deterministic
	if len(unmodelled) > 0 {
		status, confidence = result.Unknown, result.NoBasis
		extra["unsupported_lines"] = unmodelledRows
		for _, l := range unmodelled {
			limits = append(limits, "UNSUPPORTED: "+l)
		}
		limits = append(limits, "Predict does not say it models these lines, and applied=false has been wrong for a `no` line: check the predicted configuration and routes (run=true, then inspect-device-files or compare-device-config on the predicted snapshot) before relying on the prediction")
	}
	return result.Build(draftChangeSetName, status, finding, confidence, cx,
		result.Options{Mode: result.ModeApplied, Changes: changes, Evidence: ev(result.ModeApplied, extra), Limits: limits, NextActions: []string{"verify-change"}})
}

// predictedSnapshotStays is what cannot be undone about a prediction; the plan and the result both say it.
const predictedSnapshotStays = "the predicted snapshot stays after the draft is removed; edit-snapshot action delete (confirm = the snapshot id) is the way to remove it, and Forward decides whether it allows it (not verified for a predicted snapshot)"

// neighborShutdown matches a BGP neighbor shut down or removed in CLI text (IOS, EOS, NX-OS style).
var neighborShutdown = regexp.MustCompile(`(?im)^\s*(neighbor\s+\S+\s+shutdown\b|no\s+neighbor\b)`)

func devicesOf(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// maxDeviceExistenceChecks bounds the per-device lookups of a change set's devices in its base snapshot (each is a keyed lookup by exact name).
const maxDeviceExistenceChecks = 20

// missingSnapshotDevices returns the devices not found in the snapshot, by an exact-name lookup each. checked is false when the lookups could not be made (or there were too many): then nothing is claimed.
func missingSnapshotDevices(ctx context.Context, s session.Session, networkID, snapshotID string, names []string) (missing []string, checked bool) {
	if len(names) == 0 || len(names) > maxDeviceExistenceChecks {
		return nil, false
	}
	for _, n := range names {
		q := fmt.Sprintf("foreach device in network.devices where device.name == %q select {name: device.name}", n)
		rows, _, _, err := s.RunNQEAll(ctx, networkID, snapshotID, q, 2)
		if err != nil {
			return nil, false
		}
		if len(rows) == 0 {
			missing = append(missing, n)
		}
	}
	return missing, true
}

// collectedBGPPeers checks each bgp_advertisements external_peer (inject, modify, withdraw; restore only drops a staged entry) against the interface addresses of
// the base snapshot, on a dry run and on apply. Forward's withdraw and inject model a peer OUTSIDE the snapshot: a key whose peer is an interface of a collected
// device changed nothing in the prediction (seen live for a withdraw). A hit is a warning naming the owning device and interface, not a refusal; a peer that could
// not be checked (not an IP, IPv6, a failed read or an address class that could not be read) says so, never a pass.
func collectedBGPPeers(ctx context.Context, s session.Session, networkID, snapshotID string, ads []draftAdvert) (hits []map[string]any, limits []string) {
	peers := map[int]netip.Addr{}
	var v6 []string
	for i, a := range ads {
		if a.Action == "restore" {
			continue
		}
		ip, err := netip.ParseAddr(strings.TrimSpace(a.ExternalPeer))
		switch {
		case err != nil:
			limits = append(limits, fmt.Sprintf("bgp_advertisements[%d]: external_peer %q is not an IP address, so whether it is a collected device was not checked", i, a.ExternalPeer))
		case ip.Unmap().Is4():
			peers[i] = ip.Unmap()
		default:
			v6 = append(v6, a.ExternalPeer)
		}
	}
	if len(v6) > 0 {
		limits = append(limits, fmt.Sprintf("external_peer %s: IPv6, so whether it is an interface of a collected device was not checked (the owner read is IPv4 only)", strings.Join(v6, ", ")))
	}
	if len(peers) == 0 {
		return nil, limits
	}
	addrs, truncated, notes, err := loadIfaceAddrs(ctx, s, networkID, snapshotID)
	if err != nil {
		return nil, append(limits, fmt.Sprintf("whether each external_peer is an interface of a collected device could not be checked (reading the interface addresses of snapshot %s failed: %v); check with inspect-inventory kind ip_owner before relying on the prediction", snapshotID, err))
	}
	owners := ownersOf(addrs)
	for i, a := range ads {
		ip, ok := peers[i]
		if !ok || len(owners[ip]) == 0 {
			continue
		}
		o := owners[ip][0]
		action := firstNonEmpty(a.Action, "inject")
		iface := o.Iface
		if o.Sub != "" && o.Sub != o.Iface {
			iface = o.Sub
		}
		hits = append(hits, map[string]any{"index": i, "external_peer": ip.String(), "action": action, "owner": o.row()})
		what := "a withdraw for it changed nothing in the prediction when seen live; to model losing this peer, shut the session on " + a.Device + " with CLI commands, or change " + o.Device + " itself"
		if action != "withdraw" {
			what = "this " + action + " is expected to change nothing too (seen live for a withdraw only, not confirmed for " + action + "); to change what " + o.Device + " sends, change " + o.Device + " itself with CLI commands"
		}
		limits = append(limits, fmt.Sprintf("bgp_advertisements[%d] (%s): external_peer %s is interface %s of %s, a collected device in snapshot %s. A BGP advertisement models a peer OUTSIDE the snapshot: %s",
			i, action, ip, iface, o.Device, snapshotID, what))
	}
	for _, n := range notes {
		limits = append(limits, "external_peer check: "+n)
	}
	if truncated {
		limits = append(limits, fmt.Sprintf("the interface-address read hit its %d-row bound, so an external_peer that is a collected device may not have been flagged", maxModelRows))
	}
	return hits, limits
}

// maxReceivedKeyChecks bounds the per-key reads of the received advertisements (one GET per bgp_advertisements entry checked).
const maxReceivedKeyChecks = 20

// receivedKeyCheck reads, for each withdraw, modify and inject entry, the device's received BGP advertisements for that key's VRF and prefix in the base snapshot
// (Devices.BGPAdvertisements: Forward needs the VRF and the prefix, there is no list-all). A withdraw or modify whose external_peer matches no received row is
// ignored by Forward, so the prediction changes nothing; an inject or modify whose peer type differs from the received row's is added beside it instead of
// replacing it. Both are warnings. A read that fails, or an entry past the bound, says it was not checked. Seen live: the read returns a host route bare
// (10.0.0.2, not 10.0.0.2/32) and answers on platforms with no Adj-RIB-In in NQE.
func receivedKeyCheck(ctx context.Context, s session.Session, networkID, snapshotID string, ads []draftAdvert) (rows []map[string]any, limits []string) {
	checked := 0
	var skipped []int
	for i, a := range ads {
		action := firstNonEmpty(a.Action, "inject")
		if action == "restore" {
			continue
		}
		peer, perr := netip.ParseAddr(strings.TrimSpace(a.ExternalPeer))
		if perr != nil {
			limits = append(limits, fmt.Sprintf("bgp_advertisements[%d]: external_peer %q is not an IP address, so whether it matches a received advertisement was not checked", i, a.ExternalPeer))
			continue
		}
		if checked >= maxReceivedKeyChecks {
			skipped = append(skipped, i)
			continue
		}
		checked++
		vrf := firstNonEmpty(a.VRF, "default")
		got, _, err := s.API().Devices.BGPAdvertisements(ctx, networkID, a.Device, snapshotID, vrf, a.Prefix)
		row := map[string]any{"index": i, "action": action, "device": a.Device, "vrf": vrf, "prefix": a.Prefix, "external_peer": peer.String()}
		if err != nil {
			row["checked"] = false
			rows = append(rows, row)
			limits = append(limits, fmt.Sprintf("bgp_advertisements[%d] (%s): the received advertisements of %s for %s in VRF %s could not be read (%v), so whether this key matches one was not checked", i, action, a.Device, a.Prefix, vrf, err))
			continue
		}
		var match *domain.BGPAdvertisement
		for j := range got {
			if p, e := netip.ParseAddr(got[j].ExternalPeer); e == nil && p.Unmap() == peer.Unmap() && samePrefix(got[j].Prefix, a.Prefix) {
				match = &got[j]
				break
			}
		}
		row["checked"], row["received_rows"], row["matched"] = true, len(got), match != nil
		if match != nil {
			row["received_type"] = match.Type
		}
		rows = append(rows, row)
		switch {
		case match == nil && (action == "withdraw" || action == "modify"):
			limits = append(limits, fmt.Sprintf("bgp_advertisements[%d] (%s): %s has no received advertisement for %s from %s in VRF %s in snapshot %s (%d from other peers), so Forward ignores this key and the prediction changes nothing; check the prefix, VRF and peer, and that the device collects received advertisements (verify-change view preflight)",
				i, action, a.Device, a.Prefix, peer, vrf, snapshotID, len(got)))
		case match != nil && action != "withdraw" && match.Type != "" && !strings.EqualFold(firstNonEmpty(a.Type, "EBGP"), match.Type):
			limits = append(limits, fmt.Sprintf("bgp_advertisements[%d] (%s): the received advertisement for %s from %s is type %s but this entry is %s, so it is added beside the received one instead of replacing it; set type %s to replace it",
				i, action, a.Prefix, peer, match.Type, strings.ToUpper(firstNonEmpty(a.Type, "EBGP")), match.Type))
		}
	}
	if len(skipped) > 0 {
		limits = append(limits, fmt.Sprintf("bgp_advertisements %v: past the %d-entry bound, so whether these keys match a received advertisement was not checked", skipped, maxReceivedKeyChecks))
	}
	return rows, limits
}

// samePrefix compares two prefixes as Forward writes them: a host route may come back bare (10.0.0.2 for 10.0.0.2/32). Text that does not parse is compared as text.
func samePrefix(a, b string) bool {
	parse := func(x string) (netip.Prefix, bool) {
		x = strings.TrimSpace(x)
		if !strings.Contains(x, "/") {
			ip, err := netip.ParseAddr(x)
			if err != nil {
				return netip.Prefix{}, false
			}
			ip = ip.Unmap()
			return netip.PrefixFrom(ip, ip.BitLen()), true
		}
		p, err := netip.ParsePrefix(x)
		if err != nil {
			return netip.Prefix{}, false
		}
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), true
	}
	pa, oka := parse(a)
	pb, okb := parse(b)
	if !oka || !okb {
		return strings.TrimSpace(a) == strings.TrimSpace(b)
	}
	return pa == pb
}

// maxReadinessDevices bounds the readiness check (one call reads the organization configuration, the classic devices and the requirement groups
// once for all devices).
const maxReadinessDevices = 20

// bgpDeviceReadiness runs the SDK's BGP advertisement readiness check (Predict.BGPAdvertisementReadinessFor: the organization's predict_modeling,
// predict_model_bgp and predict_model_ext_adv, each device's CURRENT collection setup, the network's requirement groups; three reads for all
// devices) for the devices that have a withdraw or modify, the two actions that need received routes. An organization-wide problem, and a read
// that was refused for all devices, is said once. A device problem is a warning, unless the received-advertisement check already found this
// device's key in the base snapshot (then the snapshot has the routes and the current setting is only noted). Whatever could not be read (the
// SDK's Unknown: a property, a refused read, a device with no classic collection source) is "not checked", never ready. Confirmed live on 26.11
// (SDK v0.8.32, reasons per Unknown entry from v0.8.34): flags and device settings read; an unknown device reads Unknown collection-source:NAME.
func bgpDeviceReadiness(ctx context.Context, s session.Session, networkID string, ads []draftAdvert, keyRows []map[string]any) (rows []map[string]any, limits []string) {
	matched := map[string]bool{}
	for _, k := range keyRows {
		if m, _ := k["matched"].(bool); m {
			matched[strings.ToLower(fmt.Sprint(k["device"]))] = true
		}
	}
	seen := map[string]bool{}
	var devices []string
	for _, a := range ads {
		key := strings.ToLower(a.Device)
		if (a.Action == "withdraw" || a.Action == "modify") && !seen[key] {
			seen[key] = true
			devices = append(devices, a.Device)
		}
	}
	if len(devices) == 0 {
		return nil, nil
	}
	sort.Strings(devices)
	devices, cut := result.Cap(devices, maxReadinessDevices, "devices with a withdraw or modify checked for BGP readiness", "the others were not checked")
	for _, o := range cut {
		limits = append(limits, "BGP readiness: "+o.Text())
	}
	reports, _, err := s.PredictBGPAdvertisementReadinessFor(ctx, networkID, devices)
	if err != nil || len(reports) != len(devices) {
		why := fmt.Sprintf("%d answer(s) for %d device(s)", len(reports), len(devices))
		if err != nil {
			why = err.Error()
		}
		for _, d := range devices {
			rows = append(rows, map[string]any{"device": d, "checked": false})
		}
		return rows, append(limits, fmt.Sprintf("BGP readiness of %s could not be checked (%s)", strings.Join(devices, ", "), why))
	}
	said := map[string]bool{}
	once := func(key, text string) {
		if !said[key] {
			said[key] = true
			limits = append(limits, text)
		}
	}
	for i, r := range reports {
		d := devices[i]
		if r == nil {
			rows = append(rows, map[string]any{"device": d, "checked": false})
			limits = append(limits, fmt.Sprintf("BGP readiness of %s could not be checked (no answer)", d))
			continue
		}
		row := map[string]any{"device": d, "checked": len(r.Unknown) == 0, "device_found": r.DeviceFound, "collect_bgp_advertisements": r.CollectBGPAdvertisements, "bgp_table_type": r.BGPTableType,
			"bgp_peer_type": r.BGPPeerType, "required_by_network": r.RequiredByNetwork, "predict_modeling": r.PredictModeling, "predict_model_ext_adv": r.PredictModelExtAdv,
			"predict_model_bgp": r.PredictModelBGP, "ready": r.Ready()}
		for _, p := range r.Problems {
			switch {
			case strings.HasPrefix(p, "PREDICT_"):
				once("problem:"+p, "BGP readiness (organization): "+p+", so a withdraw or modify is expected to change nothing in the prediction")
			case matched[strings.ToLower(d)]:
				row["current_setting_note"] = p
				limits = append(limits, fmt.Sprintf("BGP readiness of %s: %s in the CURRENT setup, but the base snapshot has the received route for this key, so the prediction can still use it; a later collection would not", d, p))
			default:
				limits = append(limits, fmt.Sprintf("BGP readiness of %s: %s, so a withdraw or modify there is expected to change nothing in the prediction", d, p))
			}
		}
		for _, u := range r.Unknown {
			if strings.HasPrefix(u, "collection-source:") {
				limits = append(limits, fmt.Sprintf("BGP readiness of %s: no classic collection source has this name (a controller or cloud setup, or a name in another form), so its collection setup was not checked", d))
				continue
			}
			why := r.UnknownReasons[u]
			if why == "" {
				why = "could not be read"
			}
			once("unknown:"+u, "BGP readiness: "+u+" was not checked for any device ("+why+")")
		}
		if len(r.Problems) > 0 {
			row["problems"] = r.Problems
		}
		if len(r.Unknown) > 0 {
			row["unknown"] = r.Unknown
		}
		if len(r.Notes) > 0 {
			row["notes"] = r.Notes
		}
		rows = append(rows, row)
	}
	return rows, limits
}
