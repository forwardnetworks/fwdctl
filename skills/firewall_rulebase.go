package skills

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// firewallScopeVsys is the scope of a PAN-OS firewall's own rules since Forward 26.12; before, it was LOCAL (domain.FirewallScopeLocal).
const firewallScopeVsys = "VSYS"

// errRulebaseRefused says the rulebases were read and the rule cannot go where it is asked to.
var errRulebaseRefused = errors.New("no rulebase to stage the rule in")

type rulebaseKey struct{ scope, rulebase string }

func (k rulebaseKey) String() string {
	return fmt.Sprintf("scope_id %s rulebase_id %s", k.scope, k.rulebase)
}

// pickRulebase chooses where a rule goes from the rulebases Forward lists for the device. A scope or rulebase that was not given is taken from the
// only editable one that fits; renamed says that a given LOCAL was read as VSYS.
func pickRulebase(list []domain.SecurityRulebase, scope, rulebase string) (picked rulebaseKey, renamed bool, err error) {
	given := scope
	if scope == domain.FirewallScopeLocal {
		has := func(id string) bool {
			return slices.ContainsFunc(list, func(b domain.SecurityRulebase) bool { return b.ScopeID == id })
		}
		if !has(scope) && has(firewallScopeVsys) {
			scope, renamed = firewallScopeVsys, true
		}
	}
	var editable, fit []rulebaseKey
	for _, b := range list {
		if !b.Editable {
			continue
		}
		k := rulebaseKey{b.ScopeID, b.RulebaseID}
		editable = append(editable, k)
		if (scope == "" || scope == k.scope) && (rulebase == "" || rulebase == k.rulebase) {
			fit = append(fit, k)
		}
	}
	if len(fit) == 1 {
		return fit[0], renamed, nil
	}
	names := make([]string, 0, len(editable))
	for _, k := range editable {
		names = append(names, k.String())
	}
	switch {
	case len(editable) == 0:
		return rulebaseKey{}, false, fmt.Errorf("%w: Forward lists no editable rulebase for this device (%d listed)", errRulebaseRefused, len(list))
	case len(fit) > 1:
		return rulebaseKey{}, false, fmt.Errorf("%w: several rulebases are editable, so scope_id and rulebase_id must name one: %s", errRulebaseRefused, strings.Join(names, "; "))
	}
	return rulebaseKey{}, false, fmt.Errorf("%w: the given scope_id %s rulebase_id %s is not editable; editable: %s", errRulebaseRefused,
		cmp.Or(given, "(none)"), cmp.Or(rulebase, "(none)"), strings.Join(names, "; "))
}

// firewallTargets says in which rulebase each rule change goes, from the rulebases that change set csID shows for each firewall. The error wraps
// errRulebaseRefused when the rulebases were read and one of the changes has no place; that is said before a firewall that could not be read.
func firewallTargets(ctx context.Context, s session.Session, networkID, csID string, changes []draftFirewallRule) ([]rulebaseKey, []string, error) {
	lists := map[string][]domain.SecurityRulebase{}
	out := make([]rulebaseKey, 0, len(changes))
	var notes []string
	var unread error
	failed := map[string]bool{}
	for i, f := range changes {
		if failed[f.Device] {
			continue
		}
		list, read := lists[f.Device]
		if !read {
			d, err := s.SecurityRulesDiff(ctx, networkID, csID, f.Device)
			if err == nil && d == nil {
				err = errors.New("Forward answered without them")
			}
			if err != nil {
				failed[f.Device] = true
				unread = cmp.Or(unread, fmt.Errorf("the rulebases of %s could not be read: %w", f.Device, err))
				continue
			}
			list = d.Rulebases
			lists[f.Device] = list
		}
		k, renamed, err := pickRulebase(list, f.ScopeID, f.RulebaseID)
		if err != nil {
			return nil, nil, fmt.Errorf("firewall_rules[%d] (%s): %w", i, f.Device, err)
		}
		if renamed {
			notes = append(notes, fmt.Sprintf("firewall_rules[%d]: scope_id LOCAL is %s on this Forward, which renamed it in 26.12; the rule goes to %s", i, firewallScopeVsys, k))
		}
		out = append(out, k)
	}
	if unread != nil {
		return nil, nil, unread
	}
	return out, notes, nil
}

func targetRows(changes []draftFirewallRule, targets []rulebaseKey) []map[string]any {
	rows := make([]map[string]any, 0, len(targets))
	for i, k := range targets {
		rows = append(rows, map[string]any{"device": changes[i].Device, "op": changes[i].Op, "scope_id": k.scope, "rulebase_id": k.rulebase})
	}
	return rows
}

const maxDescribedRules = 100

// describedRules lists a firewall's rulebases and its rules, with the ids that a rule change needs, the changed rules first.
// unnamed counts the rules that came without an id.
func describedRules(device string, d *domain.SecurityRuleTableDiff) (detail map[string]any, omitted []result.Omission, unnamed int) {
	bases := make([]map[string]any, 0, len(d.Rulebases))
	for _, b := range d.Rulebases {
		bases = append(bases, map[string]any{"scope_id": b.ScopeID, "rulebase_id": b.RulebaseID, "editable": b.Editable})
	}
	counts := map[string]int{}
	changed, same := []map[string]any{}, []map[string]any{}
	for _, e := range d.Entries {
		counts[e.DiffType]++
		r := e.B // as staged; a removed rule has only the collected side
		if r == nil {
			r = e.A
		}
		if r == nil {
			continue
		}
		if r.Definition.ID == "" {
			unnamed++
		}
		row := map[string]any{"rule_id": r.Definition.ID, "name": r.Definition.Name, "rank": r.Rank, "scope_id": r.ScopeID, "rulebase_id": r.RulebaseID, "change": e.DiffType}
		if e.DiffType == "UNCHANGED" {
			same = append(same, row)
		} else {
			changed = append(changed, row)
		}
	}
	rows, omitted := result.Cap(append(changed, same...), maxDescribedRules, "firewall rules of "+device, "read the rules in the device's configuration with inspect-device-files")
	return map[string]any{"device": device, "rulebases": bases, "entries_by_change": counts, "rules": rows}, omitted, unnamed
}
