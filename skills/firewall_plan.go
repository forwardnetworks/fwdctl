package skills

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/session"
)

// plannedRules shows each firewall rule change as it would be staged, so that the plan can be approved without reading the input again.
func plannedRules(changes []draftFirewallRule) []map[string]any {
	rows := make([]map[string]any, 0, len(changes))
	for _, f := range changes {
		row := map[string]any{"op": f.Op, "device": f.Device}
		if f.RuleID != "" {
			row["rule_id"] = f.RuleID
		}
		if f.Op == "add" || f.Op == "move" {
			row["after_rule_id"] = cmp.Or(f.Predecessor, "(none: first in the rulebase)")
		}
		if f.Rule != nil && (f.Op == "add" || f.Op == "edit") {
			row["rule"] = f.Rule
		}
		rows = append(rows, row)
	}
	return rows
}

// ruleIDs are the rules that the changes name by id, each once.
func ruleIDs(changes []draftFirewallRule) []string {
	var out []string
	for _, f := range changes {
		for _, id := range []string{f.RuleID, f.Predecessor} {
			if id != "" {
				out = appendNew(out, id)
			}
		}
	}
	return out
}

// stagedServices are the service objects or groups that a change stages by reference. Forward looks them up even beside useApplicationDefaults.
func stagedServices(f draftFirewallRule, kind domain.FirewallObjectKind) []string {
	if f.Rule == nil || (f.Op != "add" && f.Op != "edit") {
		return nil
	}
	refs := f.Rule.Services.Objects
	if kind == "service-groups" {
		refs = f.Rule.Services.Groups
	}
	var out []string
	for _, r := range refs {
		// Forward looks an object up by its objectId, which is its name when none is given, and ignores the scope
		out = append(out, cmp.Or(r.ObjectID, r.Name))
	}
	return out
}

// serviceList is one list of services that the changes need: the objects or the groups of one firewall.
type serviceList struct {
	device string
	kind   domain.FirewallObjectKind
}

// serviceLists are the lists that hold the services the changes name, each once.
func serviceLists(changes []draftFirewallRule) []serviceList {
	var out []serviceList
	for _, f := range changes {
		for _, kind := range []domain.FirewallObjectKind{"service-objects", "service-groups"} {
			if at := (serviceList{f.Device, kind}); len(stagedServices(f, kind)) > 0 && !slices.Contains(out, at) {
				out = append(out, at)
			}
		}
	}
	return out
}

// servicesIn are the services that the changes look for in these lists, each once.
func servicesIn(changes []draftFirewallRule, lists []serviceList) []string {
	var out []string
	for _, at := range lists {
		for _, f := range changes {
			if f.Device == at.device {
				out = appendNew(out, stagedServices(f, at.kind)...)
			}
		}
	}
	return out
}

func appendNew(out []string, names ...string) []string {
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// unknownServices looks the services up in the given lists, read through change set csID, and names those that the firewall does not have.
// left are the lists that could not be read, and the error says why.
func unknownServices(ctx context.Context, s session.Session, networkID, csID string, changes []draftFirewallRule, lists []serviceList) (missing []string, left []serviceList, unread error) {
	for _, at := range lists {
		have, err := firewallServices(ctx, s, networkID, csID, at.device, at.kind)
		if err != nil {
			left, unread = append(left, at), cmp.Or(unread, fmt.Errorf("the %s of %s could not be read: %w", at.kind, at.device, err))
			continue
		}
		for i, f := range changes {
			if f.Device != at.device {
				continue
			}
			for _, name := range stagedServices(f, at.kind) {
				if !slices.Contains(have, name) {
					missing = append(missing, fmt.Sprintf("firewall_rules[%d]: %s has no %q among its %s", i, f.Device, name, at.kind))
				}
			}
		}
	}
	return missing, left, unread
}

const identities = "identity references"

// ruleReferences are the things other than services that the rules name on the firewall, by what they are. Forward looks each one up when the rule
// is staged and refuses one it does not find, but for an identity reference, which it takes as it is.
func ruleReferences(changes []draftFirewallRule) map[string][]string {
	names := map[string][]string{}
	add := func(what string, refs ...domain.SecurityObjectID) {
		for _, r := range refs {
			names[what] = appendNew(names[what], cmp.Or(r.ObjectID, r.Name))
		}
	}
	for _, f := range changes {
		if f.Rule == nil || (f.Op != "add" && f.Op != "edit") {
			continue
		}
		for _, zone := range slices.Concat(f.Rule.SourceZones, f.Rule.DestinationZones) {
			if zone != "any" { // always there
				names["zones"] = appendNew(names["zones"], zone)
			}
		}
		for _, a := range []domain.AddressSpecification{f.Rule.SourceAddresses, f.Rule.DestinationAddresses} {
			add("address objects", slices.Concat(a.Objects, a.DynamicAddressObjects)...)
			add("address groups", a.Groups...)
			add("regions", a.Regions...)
		}
		add("users", f.Rule.SourceUsers.Objects...)
		add("user groups", slices.Concat(f.Rule.SourceUsers.Groups, f.Rule.SourceUsers.DynamicGroups)...)
		names[identities] = appendNew(names[identities], slices.Concat(f.Rule.SourceUsers.IdentityReferences, f.Rule.Applications.IdentityReferences)...)
		add("applications", f.Rule.Applications.Objects...)
		add("application groups", slices.Concat(f.Rule.Applications.Groups, f.Rule.Applications.DynamicGroups)...)
		add("URL objects", f.Rule.URLObjects...)
		if f.Rule.Schedule != nil {
			add("schedules", *f.Rule.Schedule)
		}
	}
	return names
}

// otherReferences says what the rules name besides services. Nothing here looks them up.
func otherReferences(changes []draftFirewallRule) []string {
	names := ruleReferences(changes)
	var out []string
	for _, what := range []string{"zones", "address objects", "address groups", "regions", "users", "user groups", identities, "applications", "application groups", "URL objects", "schedules"} {
		if len(names[what]) > 0 {
			out = append(out, what+" "+strings.Join(names[what], ", "))
		}
	}
	return out
}

// nameless says which reference of a change has neither a name nor an objectId; Forward finds nothing by it.
func nameless(f draftFirewallRule) string {
	one := []draftFirewallRule{f}
	if slices.Contains(servicesIn(one, serviceLists(one)), "") {
		return "services"
	}
	names := ruleReferences(one)
	for _, what := range slices.Sorted(maps.Keys(names)) {
		if slices.Contains(names[what], "") {
			return what
		}
	}
	return ""
}

// unreadRuleMember refuses a firewall rule change with a member that is not known, at any depth. It would be dropped, and a rule without its
// misspelled zone or address matches more than was asked for.
func unreadRuleMember(raw json.RawMessage) error {
	var in struct {
		Rules []json.RawMessage `json:"firewall_rules"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	for i, r := range in.Rules {
		d := json.NewDecoder(bytes.NewReader(r))
		d.DisallowUnknownFields()
		if err := d.Decode(new(draftFirewallRule)); err != nil {
			return fmt.Errorf("%w: firewall_rules[%d]: %v; nothing was created. The members of a change are op, device, scope_id, rulebase_id, predecessor, rule_id and rule; those of a rule are name, description, enabled, action, sourceZones, destinationZones, sourceAddresses, destinationAddresses, sourceUsers, applications, services, schedule and urlObjects", ErrInvalidInput, i, err)
		}
	}
	return nil
}

// unusedField names a field that the operation does not send, so that a plan never shows what would be left out.
func unusedField(f draftFirewallRule) string {
	switch {
	case f.RuleID != "" && f.Op == "add":
		return "rule_id (Forward gives a new rule its id)"
	case f.Rule != nil && f.Rule.ID != "" && f.Rule.ID != f.RuleID:
		return "another id in rule (rule_id names the rule, and Forward gives a new one its id)"
	case f.Predecessor != "" && f.Op != "add" && f.Op != "move":
		return "predecessor (op move puts a rule elsewhere)"
	case f.Rule != nil && f.Op != "add" && f.Op != "edit":
		return "rule (op edit changes a rule)"
	}
	return ""
}

// firewallServices are the names of a firewall's service objects or groups in every scope, never nil when they were read.
func firewallServices(ctx context.Context, s session.Session, networkID, csID, device string, kind domain.FirewallObjectKind) ([]string, error) {
	raw, _, err := s.API().Predict.FirewallObjects(ctx, networkID, csID, device, kind)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Objects *[]struct{ Name string } `json:"serviceObjects"`
		Groups  *[]struct{ Name string } `json:"serviceGroups"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return nil, err
	}
	rows := reply.Objects
	if kind == "service-groups" {
		rows = reply.Groups
	}
	if rows == nil {
		return nil, fmt.Errorf("the reply holds no list of %s", kind)
	}
	out := make([]string, 0, len(*rows))
	for _, r := range *rows {
		out = append(out, r.Name)
	}
	return out, nil
}
