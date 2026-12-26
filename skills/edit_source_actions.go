package skills

import (
	"fmt"
	"slices"
)

// sourceActions is what each object of edit-source takes, in the order its refusal names them, and what the refusal adds. It is checked before Forward is asked anything: the schema lists the actions in its description only, so that
// an object refuses in its own words, and nothing else stands between an unknown action and the reads that a plan starts with.
var sourceActions = map[string]struct {
	actions []string
	note    string
}{
	"credential":            {actions: []string{"create", "update", "delete"}},
	"jump_server":           {actions: []string{"create", "update", "delete"}},
	"proxy":                 {actions: []string{"create", "update"}},
	"classic_device":        {actions: []string{"create", "update", "delete", "test"}},
	"endpoint":              {actions: []string{"create", "update", "delete"}},
	"schedule":              {actions: []string{"create", "update", "delete"}},
	"cloud_account":         {actions: []string{"create", "update", "rotate", "test", "delete"}},
	"rapid7_source":         {actions: []string{"create", "update", "delete"}, note: " (name is the source to update or delete)"},
	"tenable_source":        {actions: []string{"create", "update", "test", "delete"}, note: " (name is the source to update or delete)"},
	"vulnerability_scanner": {actions: []string{"create", "update", "test", "collect", "delete", "include"}, note: " (include takes network_id and name, the others are organization level and take no network_id)"},
	"org_credential":        {actions: []string{"create", "delete"}, note: " (name is the credential id to delete)"},
	"sase_setup":            {actions: []string{"create", "update", "delete", "test"}, note: " (name at the top level is the setup to update or delete)"},
	"controller_setup":      {actions: []string{"create", "migrate", "test", "update", "delete"}},
	"mist_setup":            {actions: []string{"create", "delete"}},
	"meraki_setup":          {actions: []string{"create", "update", "test", "discover", "delete"}},
	"custom_command_group":  {actions: []string{"create", "update", "delete"}},
	"discovery":             {actions: []string{"start", "stop", "add_discovered", "schedule_create", "schedule_delete"}},
}

// takesAction is nil when the object takes the action, or is not in the table (editSource refuses an unknown object itself).
func takesAction(object, action string) error {
	if known, ok := sourceActions[object]; ok && !slices.Contains(known.actions, action) {
		return refuseAction(object)
	}
	return nil
}

// refuseAction names the actions that the object takes.
func refuseAction(object string) error {
	known, list := sourceActions[object], ""
	for i, action := range known.actions {
		switch {
		case i == 0:
		case i == len(known.actions)-1:
			list += " or "
		default:
			list += ", "
		}
		list += action
	}
	return fmt.Errorf("%w: object %s takes action %s%s", ErrInvalidInput, object, list, known.note)
}
