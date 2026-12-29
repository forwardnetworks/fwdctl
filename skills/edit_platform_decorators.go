package skills

import (
	"context"
	"fmt"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/session"
)

// planDecorator creates, changes or deletes an NQE decorator, or enables or disables one (Forward's own fwd-... decorators can only be enabled or
// disabled). A decorator's query and columns are checked offline before anything is sent, since Forward saves a bad decorator without
// complaint and reports it only when it decorates. Delete needs the decorator's name as confirm and is not reversible.
func planDecorator(ctx context.Context, s session.Session, in editPlatformInput) (*networkPlan, error) {
	var def struct {
		Name              string   `json:"name"`
		Type              string   `json:"type"`
		QueryID           string   `json:"queryId"`
		Description       string   `json:"description"`
		MetadataColNames  []string `json:"metadataColNames"`
		Enabled           *bool    `json:"enabled"`
		DeviceColName     string   `json:"deviceColName"`
		InterfaceColName  string   `json:"interfaceColName"`
		IPAddressColName  string   `json:"ipAddressColName"`
		HostColName       string   `json:"hostColName"`
		MACAddressColName string   `json:"macAddressColName"`
		HopIndexColName   string   `json:"hopIndexColName"`
		DirectionColName  string   `json:"directionColName"`
	}
	if in.Action == "create" || in.Action == "update" {
		if err := decodeDefinition(in.Definition, &def, "name, type (DEVICE, INTERFACE, HOST, PATH, PATH_DEVICE, PATH_INTERFACE), queryId (a saved library query), metadataColNames (the columns shown; omit for all), deviceColName, interfaceColName, ipAddressColName, hostColName, macAddressColName, hopIndexColName, directionColName, description, enabled"); err != nil {
			return nil, err
		}
	}
	name := strings.TrimSpace(firstNonEmpty(in.Name, def.Name))
	if name == "" {
		return nil, fmt.Errorf("%w: name (the decorator) is required", ErrInvalidInput)
	}
	cur, _, err := s.DecoratorsGet(ctx, name)
	if err != nil {
		return nil, err
	}
	verify := func(want func(*domain.Decorator) bool) func(context.Context) (bool, any, error) {
		return func(ctx context.Context) (bool, any, error) {
			d, _, err := s.DecoratorsGet(ctx, name)
			if err != nil || d == nil {
				return false, nil, err
			}
			g, _ := model.Generic(*d)
			return want(d), g, nil
		}
	}
	checkCols := func(typ domain.DecoratorEntityType, queryID string, meta []string, device, iface, ip, host, mac string) ([]string, error) {
		problems, note := checkDecoratorQuery(ctx, s, typ, queryID, decoratorColumns(typ, device, iface, ip, host, mac, meta))
		if len(problems) > 0 {
			return nil, fmt.Errorf("%w: the decorator would be saved but Forward would report it INVALID_DECORATOR or INVALID_QUERY on every entity: %s", ErrInvalidInput, strings.Join(problems, "; "))
		}
		if note != "" {
			return []string{note}, nil
		}
		return []string{"the decorator's columns were checked offline against its query (head commit): the type check is gradual; inspect-platform area decorators reads it back"}, nil
	}
	switch in.Action {
	case "create":
		if cur != nil {
			return nil, fmt.Errorf("%w: a decorator named %q already exists: use update", ErrInvalidInput, name)
		}
		if systemManagedDecorator(name) {
			return nil, fmt.Errorf("%w: names starting fwd- are Forward's own decorators", ErrInvalidInput)
		}
		typ := domain.DecoratorEntityType(strings.ToUpper(strings.TrimSpace(def.Type)))
		switch typ {
		case domain.DecoratorEntityDevice, domain.DecoratorEntityInterface, domain.DecoratorEntityHost, domain.DecoratorEntityPath, domain.DecoratorEntityPathDevice, domain.DecoratorEntityPathInterface:
		default:
			return nil, fmt.Errorf("%w: type is DEVICE, INTERFACE, HOST, PATH, PATH_DEVICE or PATH_INTERFACE", ErrInvalidInput)
		}
		need := map[domain.DecoratorEntityType][]string{domain.DecoratorEntityDevice: {def.DeviceColName}, domain.DecoratorEntityInterface: {def.DeviceColName, def.InterfaceColName}, domain.DecoratorEntityHost: {def.IPAddressColName}}[typ]
		for _, n := range need {
			if n == "" {
				return nil, fmt.Errorf("%w: a %s decorator needs its join columns (DEVICE: deviceColName; INTERFACE: deviceColName and interfaceColName; HOST: ipAddressColName)", ErrInvalidInput, typ)
			}
		}
		if def.QueryID == "" {
			return nil, fmt.Errorf("%w: create needs queryId, a query saved in the organization's library (find-nqe-query)", ErrInvalidInput)
		}
		limits, err := checkCols(typ, def.QueryID, def.MetadataColNames, def.DeviceColName, def.InterfaceColName, def.IPAddressColName, def.HostColName, def.MACAddressColName)
		if err != nil {
			return nil, err
		}
		meta := def.MetadataColNames
		if meta == nil {
			meta = []string{} // all columns
		}
		put := domain.DecoratorPut{Type: typ, Name: name, Description: def.Description, QueryID: def.QueryID, MetadataColNames: &meta, Enabled: def.Enabled,
			DeviceColName: def.DeviceColName, InterfaceColName: def.InterfaceColName, IPAddressColName: def.IPAddressColName, HostColName: def.HostColName,
			MACAddressColName: def.MACAddressColName, HopIndexColName: def.HopIndexColName, DirectionColName: def.DirectionColName}
		return &networkPlan{target: fmt.Sprintf("create %s decorator %q on query %s", typ, name, def.QueryID), action: "create_decorator", after: put, reversible: true,
			undo:   "action delete with confirm set to its name, or disable it (action disable) to keep it",
			limits: append(limits, "a new decorator is created disabled unless enabled is given", "enabled decides whether the Forward views use it: the UI asks only for enabled decorators of the entity type, so a disabled one is stored but never computed by page loads; an API decorate call that names it runs it anyway (only Forward's own fwd- decorators are skipped there when disabled)", "cost and scope: a device, host or interface decorator's query runs once for the WHOLE snapshot (not per device or per page); Forward indexes the result and reuses it on every page, and rebuilds it for a new snapshot, a new commit of the query, or a change to the decorator's columns; Forward gives the query 5 minutes. A large result is held whole: size it first with `fwdctl nqe run --query-id <id> --network <n> --limit 1 --meta -` (the meta's total is the row count) and narrow the query to the rows that matter", "metadataColNames empty (or left out) means every column of the query's rows is shown"),
			do: func(ctx context.Context) error {
				_, _, err := s.API().Decorators.Put(ctx, name, put)
				return err
			},
			verify: verify(func(d *domain.Decorator) bool { return d.QueryID == def.QueryID })}, nil
	case "update":
		if cur == nil {
			return nil, nil
		}
		if cur.SystemManaged || systemManagedDecorator(cur.Name) {
			return nil, fmt.Errorf("%w: %s is one of Forward's own decorators: it can only be enabled or disabled", ErrInvalidInput, cur.Name)
		}
		if def.Type != "" && !strings.EqualFold(def.Type, string(cur.Type)) {
			return nil, fmt.Errorf("%w: a decorator's type cannot change (it is %s): create another one", ErrInvalidInput, cur.Type)
		}
		pick := func(a, b string) string { return firstNonEmpty(a, b) }
		meta := cur.MetadataColNames
		if def.MetadataColNames != nil {
			meta = def.MetadataColNames
		}
		limits, err := checkCols(cur.Type, pick(def.QueryID, cur.QueryID), meta, pick(def.DeviceColName, cur.DeviceColName), pick(def.InterfaceColName, cur.InterfaceColName),
			pick(def.IPAddressColName, cur.IPAddressColName), pick(def.HostColName, cur.HostColName), pick(def.MACAddressColName, cur.MACAddressColName))
		if err != nil {
			return nil, err
		}
		put := domain.DecoratorPut{Type: cur.Type, Description: def.Description, QueryID: def.QueryID, Enabled: def.Enabled, DeviceColName: def.DeviceColName,
			InterfaceColName: def.InterfaceColName, IPAddressColName: def.IPAddressColName, HostColName: def.HostColName, MACAddressColName: def.MACAddressColName,
			HopIndexColName: def.HopIndexColName, DirectionColName: def.DirectionColName}
		if def.MetadataColNames != nil {
			put.MetadataColNames = &def.MetadataColNames
		}
		before, _ := model.Generic(*cur)
		return &networkPlan{target: fmt.Sprintf("change decorator %q", cur.Name), action: "update_decorator", before: before, after: put, reversible: true,
			undo:   "update again with the before values",
			limits: append(limits, "only the fields given change; the description and a host decorator's optional columns cannot be cleared here, only set to another value", "cost and scope: a device, host or interface decorator's query runs once for the WHOLE snapshot (not per device or per page); Forward indexes the result and reuses it on every page, and rebuilds it for a new snapshot, a new commit of the query, or a change to the decorator's columns; Forward gives the query 5 minutes. A large result is held whole: size it first with `fwdctl nqe run --query-id <id> --network <n> --limit 1 --meta -` (the meta's total is the row count) and narrow the query to the rows that matter", "to remove one: action delete (confirm = its name), or disable it to keep the definition"),
			do: func(ctx context.Context) error {
				_, _, err := s.API().Decorators.Put(ctx, cur.Name, put)
				return err
			},
			verify: verify(func(d *domain.Decorator) bool { return def.QueryID == "" || d.QueryID == def.QueryID })}, nil
	case "enable", "disable":
		if cur == nil {
			return nil, fmt.Errorf("%w: no decorator named %q (inspect-platform area decorators lists them)", ErrInvalidInput, name)
		}
		on := in.Action == "enable"
		if cur.Enabled == on {
			return &networkPlan{target: fmt.Sprintf("%s decorator %q", in.Action, cur.Name), action: in.Action + "_decorator", noop: fmt.Sprintf("decorator %q is already %sd", cur.Name, in.Action)}, nil
		}
		managed := cur.SystemManaged || systemManagedDecorator(cur.Name)
		lim := []string{"enabled decides whether the Forward views use it: the UI asks only for enabled decorators of the entity type, so a disabled one is stored but never computed by page loads; an API decorate call that names it runs it anyway (only Forward's own fwd- decorators are skipped there when disabled)", "cost and scope: a device, host or interface decorator's query runs once for the WHOLE snapshot (not per device or per page); Forward indexes the result and reuses it on every page, and rebuilds it for a new snapshot, a new commit of the query, or a change to the decorator's columns; Forward gives the query 5 minutes. A large result is held whole: size it first with `fwdctl nqe run --query-id <id> --network <n> --limit 1 --meta -` (the meta's total is the row count) and narrow the query to the rows that matter"}
		if managed {
			lim = []string{"Forward's own decorators run only when enabled"}
		}
		return &networkPlan{target: fmt.Sprintf("%s decorator %q", in.Action, cur.Name), action: in.Action + "_decorator", before: map[string]any{"enabled": cur.Enabled}, after: map[string]any{"enabled": on},
			reversible: true, undo: "the opposite action", limits: lim,
			do: func(ctx context.Context) error {
				if managed {
					_, err := s.API().Decorators.SetManagedEnabled(ctx, cur.Name, on)
					return err
				}
				_, _, err := s.API().Decorators.Put(ctx, cur.Name, domain.DecoratorPut{Type: cur.Type, Enabled: &on})
				return err
			},
			verify: verify(func(d *domain.Decorator) bool { return d.Enabled == on })}, nil
	case "delete":
		if cur == nil {
			return nil, nil
		}
		if cur.SystemManaged || systemManagedDecorator(cur.Name) {
			return nil, fmt.Errorf("%w: %s is one of Forward's own decorators: it cannot be deleted, only disabled (action disable)", ErrInvalidInput, cur.Name)
		}
		before, _ := model.Generic(*cur)
		state := "disabled"
		if cur.Enabled {
			state = "enabled"
		}
		return &networkPlan{target: fmt.Sprintf("delete %s decorator %q (query %s, %s)", cur.Type, cur.Name, cur.QueryID, state), action: "delete_decorator", before: before, reversible: false, confirm: cur.Name,
			undo: "none: create it again from the before values (action create with the same name, type, queryId and columns); its saved query is not deleted, so that works while the query is still in the library",
			limits: []string{"the decorator's columns disappear from Forward's device, host, interface or path views for every user of the organization, on every network",
				"disable (action disable) keeps the definition and stops the views from using it, if the aim is only to stop it showing or costing"},
			do: func(ctx context.Context) error {
				_, err := s.API().Decorators.Delete(ctx, cur.Name)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				d, _, err := s.DecoratorsGet(ctx, cur.Name)
				return err == nil && d == nil, nil, err
			}}, nil
	}
	return nil, fmt.Errorf("%w: area decorators takes action create, update, delete, enable or disable", ErrInvalidInput)
}
