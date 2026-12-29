package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const editNetworkName = "edit-network"

func init() { Register(editNetworkName, editNetwork) }

type editNetworkInput struct {
	NetworkID  string          `json:"network_id"`
	Object     string          `json:"object"`
	Action     string          `json:"action"`
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
	Confirm    string          `json:"confirm"`
	Apply      bool            `json:"apply"`
}

// networkPlan is one change ready to show and, with apply, to make: how it reads now, how it would read, how to put it back, and the one call.
type networkPlan struct {
	target, action string
	before, after  any
	reversible     bool
	undo           string
	limits         []string
	confirm        string // the exact value apply needs ("" when none)
	do             func(ctx context.Context) error
	verify         func(ctx context.Context) (bool, any, error) // reads back; ok says the change is visible
	// noop, when set, says the thing is already as asked: the run reports it and sends nothing, in a dry run or an apply alike (an idempotent create).
	noop string
	// unconfirmable, when set, says why no read-back can confirm this change (what was there before could not be read): an accepted apply is then unknown, not ok.
	unconfirmable string
	// learn, when set, receives what the read-back returned once the change is proven, and may add to the change (the id of a thing just created, an undo that names it).
	learn func(got any, ch *result.Change)
}

// editNetwork manages the objects around a network: the network itself (create, rename, note, delete), its locations and device clusters, and its device tag definitions. The
// type-specific body is one `definition` object, as edit-alias does, and every change is a dry run unless apply is true with a before, an after and the undo. Deleting a network, a
// tag definition or anything else that cannot be put back needs confirm.
func editNetwork(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in editNetworkInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	cx := result.Context{NetworkID: in.NetworkID, Scope: "account", State: "current"}
	var plan *networkPlan
	var err error
	switch in.Object {
	case "network":
		plan, err = planNetwork(ctx, s, in)
	case "location":
		plan, err = planLocation(ctx, s, in)
	case "cluster":
		plan, err = planCluster(ctx, s, in)
	case "tag":
		plan, err = planTag(ctx, s, in)
	case "collector":
		plan, err = planCollector(ctx, s, in)
	case "threat_exposure":
		plan, err = planThreatExposure(ctx, s, in)
	case "asset_criticality":
		plan, err = planAssetCriticality(ctx, s, in)
	default:
		return result.Result{}, fmt.Errorf("%w: object must be network, location, cluster, tag, collector, threat_exposure or asset_criticality", ErrInvalidInput)
	}
	if err != nil {
		return result.Result{}, err
	}
	return finishPlan(ctx, editNetworkName, cx, plan, in.Object, in.Action, in.Apply, in.Confirm)
}

// finishPlan shows a plan as a dry run or, with apply, makes the change and reads it back. A nil plan is "nothing matches". It is shared by the edit skills whose body is a
// networkPlan (edit-network, edit-source, edit-platform).
func finishPlan(ctx context.Context, name string, cx result.Context, plan *networkPlan, object, action string, apply bool, confirm string) (result.Result, error) {
	if plan == nil {
		return result.NewUnknown(name, "Nothing matches, so nothing was planned", cx, []string{"the object named was not found; nothing was changed"}, result.Options{NextActions: []string{"inspect-platform"}})
	}
	mode := result.ModeDryRun
	if apply {
		mode = result.ModeApplied
	}
	if plan.noop != "" {
		return result.Build(name, result.OK, "Already as asked, nothing to change: "+plan.noop, result.Deterministic, cx,
			result.Options{Mode: mode, Limits: plan.limits, Evidence: []result.Evidence{result.NewEvidence(result.EvState, name, nil, map[string]any{"object": object, "action": action, "mode": mode, "current": plan.before}, "")}})
	}
	if apply && plan.confirm != "" && confirm != plan.confirm {
		return result.Result{}, fmt.Errorf("%w: %s cannot be undone; set confirm to the exact value %q to apply", ErrInvalidInput, plan.action, plan.confirm)
	}
	if plan.confirm == "" && confirm != "" {
		return result.Result{}, fmt.Errorf("%w: confirm belongs to the actions that cannot be undone", ErrInvalidInput)
	}
	ch := result.Change{Action: plan.action, Target: plan.target, Before: plan.before, After: plan.after, Reversible: plan.reversible, Undo: plan.undo}
	ev := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"object": object, "action": action, "mode": mode, "before": plan.before, "after": plan.after}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, name, nil, d, "")}
	}
	next := []string{"inspect-platform", "inspect-collection"}
	if !apply {
		hint := ""
		if plan.confirm != "" {
			hint = fmt.Sprintf(" and confirm=%q", plan.confirm)
		}
		return result.Build(name, result.OK, fmt.Sprintf("Dry run: would %s. Nothing was changed; run again with apply=true%s", plan.target, hint), result.Deterministic, cx,
			result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Evidence: ev(nil), Limits: plan.limits, NextActions: next})
	}
	if err := plan.do(ctx); err != nil {
		var pe *partialApplyError
		if errors.As(err, &pe) {
			ch.Applied = true
			return result.Build(name, result.Failed, pe.Error(), result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"partial": pe.detail}), Limits: plan.limits, NextActions: next})
		}
		return result.Result{}, fmt.Errorf("the change failed, nothing is known to have changed: %w", err)
	}
	ch.Applied = true
	if plan.unconfirmable != "" {
		extra := map[string]any{}
		if plan.verify != nil {
			if _, got, verr := plan.verify(ctx); verr == nil {
				extra["read_back"] = got
			} else {
				extra["read_back"] = "could not be read: " + verr.Error()
			}
		}
		return result.Build(name, result.Unknown, fmt.Sprintf("Forward accepted the change (%s), but it cannot be confirmed: %s", plan.target, plan.unconfirmable), result.NoBasis, cx,
			result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(extra),
				Limits:      append(append([]string{}, plan.limits...), "the request was sent and Forward accepted it; read the current state before running it again"),
				NextActions: next})
	}
	if plan.verify != nil {
		ok, got, verr := plan.verify(ctx)
		if verr != nil {
			return result.Result{}, fmt.Errorf("the change was sent but reading it back failed, so it is not proven: %w", verr)
		}
		if !ok {
			return result.Build(name, result.Failed, fmt.Sprintf("Forward accepted the change but the read-back does not show it (%s)", plan.target), result.Deterministic, cx,
				result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"read_back": got}),
					Limits:      append(append([]string{}, plan.limits...), "the request was sent and Forward accepted it; do NOT run it again with apply: a repeat can create a duplicate or be refused. Read the current state first (the inspect skills in next_actions), and use the undo in the change if the state is wrong"),
					NextActions: next})
		}
	}
	extra := map[string]any(nil)
	if plan.learn != nil && plan.verify != nil {
		_, got, _ := plan.verify(ctx)
		plan.learn(got, &ch)
		extra = map[string]any{"read_back": got}
	}
	return result.Build(name, result.OK, fmt.Sprintf("Done: %s", plan.target), result.Deterministic, cx,
		result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(extra), Limits: plan.limits, NextActions: next})
}

// decodeDefinition reads the definition refusing fields it does not know.
func decodeDefinition(raw json.RawMessage, into any, fields string) error {
	if len(raw) == 0 {
		return fmt.Errorf("%w: this needs a definition: {%s}", ErrInvalidInput, fields)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("%w: definition: %v (fields: %s)", ErrInvalidInput, err, fields)
	}
	return nil
}

func planNetwork(ctx context.Context, s session.Session, in editNetworkInput) (*networkPlan, error) {
	switch in.Action {
	case "create":
		if in.NetworkID != "" || strings.TrimSpace(in.Name) == "" || len(in.Definition) > 0 {
			return nil, fmt.Errorf("%w: create takes name only (no network_id, no definition)", ErrInvalidInput)
		}
		name := strings.TrimSpace(in.Name)
		var created *domain.Network
		list, _, err := s.API().Networks.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, n := range list {
			if strings.EqualFold(n.Name, name) {
				return nil, fmt.Errorf("%w: a network named %q already exists (id %s)", ErrInvalidInput, n.Name, n.ID)
			}
		}
		return &networkPlan{target: "create network " + name, action: "create_network", before: nil, after: map[string]any{"name": name}, reversible: true, undo: "delete the new network (edit-network object network action delete, confirm its id)",
			do: func(ctx context.Context) error {
				var err error
				created, _, err = s.API().Networks.Create(ctx, name)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				return created != nil && created.ID != "", map[string]any{"id": idOf(created)}, nil
			},
			learn: func(got any, ch *result.Change) {
				m, _ := got.(map[string]any)
				id, _ := m["id"].(string)
				if id == "" {
					return
				}
				ch.After = map[string]any{"name": name, "id": id}
				ch.Undo = fmt.Sprintf("delete the new network (edit-network object network action delete, network_id %s, confirm %s)", id, id)
			}}, nil
	case "update", "delete":
	default:
		return nil, fmt.Errorf("%w: object network takes action create, update or delete", ErrInvalidInput)
	}
	if in.NetworkID == "" {
		return nil, fmt.Errorf("%w: network_id is required", ErrInvalidInput)
	}
	list, _, err := s.API().Networks.List(ctx)
	if err != nil {
		return nil, err
	}
	var cur *domain.Network
	for i := range list {
		if string(list[i].ID) == in.NetworkID {
			cur = &list[i]
		}
	}
	if cur == nil {
		return nil, nil
	}
	before := map[string]any{"id": string(cur.ID), "name": cur.Name, "note": nilIfEmpty(cur.Note)}
	if in.Action == "delete" {
		if len(in.Definition) > 0 || in.Name != "" {
			return nil, fmt.Errorf("%w: delete takes network_id and confirm only", ErrInvalidInput)
		}
		limits := []string{"deleting a network removes everything in it; a network that is a workspace's parent may be refused by Forward"}
		var holding string
		if sl, serr := s.Snapshots(ctx, in.NetworkID); serr == nil {
			before["snapshots"] = len(sl)
			holding = fmt.Sprintf("with its %d snapshot(s)", len(sl))
		} else {
			// no number: an unread list is not an empty one, and this delete cannot be undone
			before["snapshots"] = "unknown: they could not be listed: " + serr.Error()
			holding = "with its snapshots (how many is unknown: they could not be listed: " + serr.Error() + ")"
			limits = append(limits, "how many snapshots the network holds is unknown: they could not be listed ("+serr.Error()+"); they are deleted with it however many there are")
		}
		return &networkPlan{target: fmt.Sprintf("delete network %q (%s) %s", cur.Name, cur.ID, holding), action: "delete_network", before: before, after: nil, reversible: false, confirm: in.NetworkID,
			undo:   "none: the network, its snapshots, checks and settings are gone (a backup restore may bring snapshots back)",
			limits: limits,
			do:     func(ctx context.Context) error { return s.DeleteNetwork(ctx, in.NetworkID) },
			verify: func(ctx context.Context) (bool, any, error) {
				l, _, e := s.API().Networks.List(ctx)
				for _, n := range l {
					if string(n.ID) == in.NetworkID {
						return false, map[string]any{"still_listed": true}, e
					}
				}
				return true, nil, e
			}}, nil
	}
	var def struct {
		Name          *string `json:"name"`
		Note          *string `json:"note"`
		RetentionDays *int32  `json:"retention_days"`
	}
	if err := decodeDefinition(in.Definition, &def, "name, note, retention_days"); err != nil {
		return nil, err
	}
	if def.Name == nil && def.Note == nil && def.RetentionDays == nil {
		return nil, fmt.Errorf("%w: update must change name, note or retention_days", ErrInvalidInput)
	}
	after := map[string]any{"id": string(cur.ID), "name": cur.Name, "note": nilIfEmpty(cur.Note)}
	if def.Name != nil {
		after["name"] = *def.Name
	}
	if def.Note != nil {
		after["note"] = nilIfEmpty(*def.Note)
	}
	if def.RetentionDays != nil {
		before["retention_days"], after["retention_days"] = cur.RetentionDays, *def.RetentionDays
	}
	return &networkPlan{target: fmt.Sprintf("update network %q (%s)", cur.Name, cur.ID), action: "update_network", before: before, after: after, reversible: true, undo: "update it again with the before values",
		do: func(ctx context.Context) error {
			_, _, err := s.API().Networks.Update(ctx, in.NetworkID, domain.NetworkUpdate{Name: def.Name, Note: def.Note, RetentionDays: def.RetentionDays})
			return err
		},
		verify: func(ctx context.Context) (bool, any, error) {
			l, _, e := s.API().Networks.List(ctx)
			for _, n := range l {
				if string(n.ID) == in.NetworkID {
					ok := (def.Name == nil || n.Name == *def.Name) && (def.Note == nil || n.Note == *def.Note)
					return ok, map[string]any{"name": n.Name, "note": n.Note}, e
				}
			}
			return false, nil, e
		}}, nil
}

func idOf(n *domain.Network) string {
	if n == nil {
		return ""
	}
	return string(n.ID)
}

func planLocation(ctx context.Context, s session.Session, in editNetworkInput) (*networkPlan, error) {
	if in.NetworkID == "" {
		return nil, fmt.Errorf("%w: network_id is required", ErrInvalidInput)
	}
	locs, _, err := s.API().Locations.List(ctx, in.NetworkID)
	if err != nil {
		return nil, err
	}
	switch in.Action {
	case "create":
		var def domain.LocationCreateRequest
		if err := decodeDefinition(in.Definition, &def, "name, lat, lng, city, adminDivision, country, id"); err != nil {
			return nil, err
		}
		if in.Name != "" && def.Name == "" {
			def.Name = in.Name
		}
		if strings.TrimSpace(def.Name) == "" {
			return nil, fmt.Errorf("%w: a location needs a name", ErrInvalidInput)
		}
		for _, l := range locs {
			if strings.EqualFold(l.Name, def.Name) {
				return nil, fmt.Errorf("%w: a location named %q already exists (id %s)", ErrInvalidInput, l.Name, l.ID)
			}
		}
		return &networkPlan{target: fmt.Sprintf("create location %q on network %s", def.Name, in.NetworkID), action: "create_location", before: nil, after: def, reversible: true,
			undo:   "delete the location (action delete)",
			limits: []string{"a location is placed by lat and lng; devices join it with action assign (device name to location id) or by a device glob in the UI"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().Locations.Create(ctx, in.NetworkID, def)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				l, _, e := s.API().Locations.List(ctx, in.NetworkID)
				for _, x := range l {
					if strings.EqualFold(x.Name, def.Name) {
						return true, nil, e
					}
				}
				return false, nil, e
			}}, nil
	case "assign":
		var mapping map[string]string
		if err := decodeDefinition(in.Definition, &mapping, `"<device name>": "<location id>", ...`); err != nil {
			return nil, err
		}
		if len(mapping) == 0 {
			return nil, fmt.Errorf("%w: assign needs at least one device name mapped to a location id", ErrInvalidInput)
		}
		known := map[string]bool{}
		for _, l := range locs {
			known[string(l.ID)] = true
		}
		var bad []string
		for d, id := range mapping {
			if !known[id] {
				bad = append(bad, fmt.Sprintf("%s -> %s", d, id))
			}
		}
		if len(bad) > 0 {
			sort.Strings(bad)
			return nil, fmt.Errorf("%w: these location ids do not exist on the network: %s (inspect-platform area locations lists them)", ErrInvalidInput, strings.Join(bad, ", "))
		}
		// Forward places only the network's registered (classic) devices and refuses the whole call otherwise ("Unrecognized devices cannot be
		// moved", seen live by a peer session on 26.10.6), even for devices present in every snapshot, as on a network fed only by snapshot uploads.
		assignLimits := []string{"device names are compared ignoring case (Forward keeps source names unique ignoring case); whether its placement matches names the same way is not seen live"}
		// registered = every collection source: classic devices, controller setups, their controllers and managed devices. Forward refused
		// unregistered devices live (26.10.6); the refusal here fires only when every source list was read, otherwise the miss is a limit.
		reg := map[string]bool{}
		readAll := true
		if devs, derr := s.ClassicDevices(ctx, in.NetworkID); derr != nil {
			readAll = false
			assignLimits = append(assignLimits, "the collection list could not be read ("+derr.Error()+"), so whether each device is registered was not checked; Forward refuses the whole assign if one is not")
		} else {
			for _, d := range devs {
				reg[strings.ToLower(d.Name)] = true
			}
		}
		if setups, _, serr := s.API().ControllerManagedSetups.List(ctx, in.NetworkID); serr != nil {
			readAll = false
			assignLimits = append(assignLimits, "the controller setups could not be read ("+serr.Error()+"), so a controller-managed device was not checked")
		} else {
			for _, st := range setups {
				reg[strings.ToLower(st.Name)] = true
				for _, c := range st.Controllers {
					reg[strings.ToLower(c.Name)] = true
				}
				for _, m := range st.ManagedDevices {
					reg[strings.ToLower(m.Name)] = true
				}
			}
		}
		var unreg []string
		for d := range mapping {
			if !reg[strings.ToLower(d)] {
				unreg = append(unreg, d)
			}
		}
		sort.Strings(unreg)
		if len(unreg) > 0 && readAll {
			return nil, fmt.Errorf("%w: not registered in any collection source of the network, so Forward refuses to place them (\"Unrecognized devices cannot be moved\", seen live on 26.10.6): %s. A device that is only in uploaded snapshots can be registered without being collected: edit-source object classic_device action create with {\"name\", \"host\", \"collect\": false} (no credentials needed), then assign again", ErrInvalidInput, strings.Join(unreg, ", "))
		}
		if len(unreg) > 0 {
			assignLimits = append(assignLimits, "not found in the source lists that could be read: "+strings.Join(unreg, ", ")+"; Forward refuses the whole assign if one is unregistered")
		}
		return &networkPlan{target: fmt.Sprintf("assign %d device(s) to locations on network %s", len(mapping), in.NetworkID), action: "assign_locations", before: "not read: the SDK has no read of current device locations", after: mapping, reversible: false,
			undo:   "assign the devices to their earlier locations: the earlier ones are not read here, so note them first",
			limits: assignLimits,
			do: func(ctx context.Context) error {
				_, err := s.API().Locations.Assign(ctx, in.NetworkID, mapping)
				var er *ports.ErrorResponse
				if errors.Is(err, domain.ErrUnrecognizedDevices) && errors.As(err, &er) {
					names := strings.Join(er.UnrecognizedDevices, ", ")
					if names == "" {
						names = "(Forward did not name them)"
					}
					return fmt.Errorf("%w. Forward refused the whole assign; these devices are not registered: %s. Register each without collecting it (edit-source object classic_device action create with {\"name\", \"host\", \"collect\": false}), then assign again", err, names)
				}
				return err
			}}, nil
	case "update", "delete":
		var cur *domain.Location
		for i := range locs {
			if string(locs[i].ID) == in.Name || strings.EqualFold(locs[i].Name, in.Name) {
				cur = &locs[i]
			}
		}
		if cur == nil {
			return nil, nil
		}
		id := string(cur.ID)
		before, _ := model.Generic(cur)
		gone := func(ctx context.Context) (bool, any, error) {
			l, _, e := s.API().Locations.List(ctx, in.NetworkID)
			for _, x := range l {
				if string(x.ID) == id {
					return false, x, e
				}
			}
			return true, nil, e
		}
		if in.Action == "delete" {
			return &networkPlan{target: fmt.Sprintf("delete location %q on network %s", cur.Name, in.NetworkID), action: "delete_location", before: before, reversible: false, confirm: id,
				undo:   "none: create the location again from the before values; devices assigned to it must be assigned again",
				limits: []string{"confirm is the location id"},
				do: func(ctx context.Context) error {
					_, err := s.API().Locations.Delete(ctx, in.NetworkID, id)
					return err
				},
				verify: gone}, nil
		}
		var def struct {
			Name          *string  `json:"name"`
			Lat           *float64 `json:"lat"`
			Lng           *float64 `json:"lng"`
			City          *string  `json:"city"`
			AdminDivision *string  `json:"adminDivision"`
			Country       *string  `json:"country"`
			DeviceGlobs   []string `json:"deviceGlobs"`
		}
		if err := decodeDefinition(in.Definition, &def, "name, lat, lng, city, adminDivision, country, deviceGlobs"); err != nil {
			return nil, err
		}
		if def.Name == nil && def.Lat == nil && def.Lng == nil && def.City == nil && def.AdminDivision == nil && def.Country == nil && def.DeviceGlobs == nil {
			return nil, fmt.Errorf("%w: update must change at least one field", ErrInvalidInput)
		}
		patch := domain.LocationPatch{Name: def.Name, Lat: def.Lat, Lng: def.Lng, City: def.City, AdminDivision: def.AdminDivision, Country: def.Country, DeviceGlobs: def.DeviceGlobs}
		return &networkPlan{target: fmt.Sprintf("update location %q on network %s", cur.Name, in.NetworkID), action: "update_location", before: before, after: def, reversible: true,
			undo: "update again with the before values",
			do: func(ctx context.Context) error {
				_, _, err := s.API().Locations.Patch(ctx, in.NetworkID, id, patch)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				got, _, e := s.API().Locations.Get(ctx, in.NetworkID, id)
				if e != nil || got == nil {
					return false, nil, e
				}
				return (def.Name == nil || got.Name == *def.Name) && (def.City == nil || got.City == *def.City) && (def.Country == nil || got.Country == *def.Country), got, nil
			}}, nil
	}
	return nil, fmt.Errorf("%w: object location takes action create, update, delete or assign", ErrInvalidInput)
}

func planCluster(ctx context.Context, s session.Session, in editNetworkInput) (*networkPlan, error) {
	if in.NetworkID == "" {
		return nil, fmt.Errorf("%w: network_id is required", ErrInvalidInput)
	}
	var def struct {
		LocationID string   `json:"location_id"`
		Name       string   `json:"name"`
		Devices    []string `json:"devices"`
	}
	if err := decodeDefinition(in.Definition, &def, "location_id, name, devices"); err != nil {
		return nil, err
	}
	if def.LocationID == "" {
		return nil, fmt.Errorf("%w: a cluster belongs to a location: give location_id", ErrInvalidInput)
	}
	clusters, _, err := s.API().Locations.ListClusters(ctx, in.NetworkID, def.LocationID)
	if err != nil {
		return nil, err
	}
	switch in.Action {
	case "create":
		if strings.TrimSpace(def.Name) == "" || len(def.Devices) == 0 {
			return nil, fmt.Errorf("%w: create needs name and devices", ErrInvalidInput)
		}
		for _, c := range clusters {
			if c.Name == def.Name {
				return nil, fmt.Errorf("%w: a cluster named %q already exists at that location", ErrInvalidInput, def.Name)
			}
		}
		return &networkPlan{target: fmt.Sprintf("create device cluster %q (%d devices) at location %s", def.Name, len(def.Devices), def.LocationID), action: "create_cluster", before: nil,
			after: map[string]any{"name": def.Name, "devices": def.Devices}, reversible: true, undo: "delete it (action delete, name it, confirm its name); or rename or empty it with action update",
			do: func(ctx context.Context) error {
				_, err := s.API().Locations.CreateCluster(ctx, in.NetworkID, def.LocationID, domain.DeviceCluster{Name: def.Name, Devices: def.Devices})
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				cs, _, e := s.API().Locations.ListClusters(ctx, in.NetworkID, def.LocationID)
				for _, c := range cs {
					if c.Name == def.Name {
						return true, nil, e
					}
				}
				return false, nil, e
			}}, nil
	case "update":
		if in.Name == "" {
			return nil, fmt.Errorf("%w: update needs name (the cluster to change); definition.name is its new name", ErrInvalidInput)
		}
		var cur *domain.DeviceCluster
		for i := range clusters {
			if clusters[i].Name == in.Name {
				cur = &clusters[i]
			}
		}
		if cur == nil {
			return nil, nil
		}
		patch := domain.DeviceClusterPatch{Devices: def.Devices}
		after := map[string]any{"name": cur.Name, "devices": cur.Devices}
		if def.Name != "" {
			patch.Name = &def.Name
			after["name"] = def.Name
		}
		if len(def.Devices) > 0 {
			after["devices"] = def.Devices
		}
		if patch.Name == nil && len(patch.Devices) == 0 {
			return nil, fmt.Errorf("%w: update must change name or devices", ErrInvalidInput)
		}
		return &networkPlan{target: fmt.Sprintf("update device cluster %q at location %s", in.Name, def.LocationID), action: "update_cluster", before: map[string]any{"name": cur.Name, "devices": cur.Devices}, after: after,
			reversible: true, undo: "update it again with the before values",
			do: func(ctx context.Context) error {
				_, err := s.API().Locations.PatchCluster(ctx, in.NetworkID, def.LocationID, in.Name, patch)
				return err
			}}, nil
	case "delete":
		var cur *domain.DeviceCluster
		for i := range clusters {
			if clusters[i].Name == in.Name {
				cur = &clusters[i]
			}
		}
		if cur == nil {
			return nil, nil
		}
		before, _ := model.Generic(cur)
		return &networkPlan{target: fmt.Sprintf("delete device cluster %q at location %s", in.Name, def.LocationID), action: "delete_cluster", before: before, reversible: false, confirm: in.Name,
			undo: "none: create the cluster again with its devices (the devices themselves are not removed)",
			do: func(ctx context.Context) error {
				_, err := s.API().Locations.DeleteCluster(ctx, in.NetworkID, def.LocationID, in.Name)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				cs, _, e := s.API().Locations.ListClusters(ctx, in.NetworkID, def.LocationID)
				for _, c := range cs {
					if c.Name == in.Name {
						return false, c, e
					}
				}
				return true, nil, e
			}}, nil
	}
	return nil, fmt.Errorf("%w: object cluster takes action create, update or delete", ErrInvalidInput)
}

func planTag(ctx context.Context, s session.Session, in editNetworkInput) (*networkPlan, error) {
	if in.NetworkID == "" || strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("%w: a tag definition needs network_id and name (the tag)", ErrInvalidInput)
	}
	tags, _, err := s.API().DeviceTags.List(ctx, in.NetworkID, "")
	if err != nil {
		return nil, err
	}
	var cur *domain.DeviceTag
	for i := range tags {
		if tags[i].Name == in.Name {
			cur = &tags[i]
		}
	}
	if in.Action == "create" {
		if cur != nil {
			return &networkPlan{noop: fmt.Sprintf("tag %q already exists on network %s", in.Name, in.NetworkID)}, nil
		}
		var def struct {
			Color string `json:"color"`
		}
		if len(in.Definition) > 0 {
			if err := decodeDefinition(in.Definition, &def, "color (#rrggbb, optional)"); err != nil {
				return nil, err
			}
		}
		if def.Color != "" && !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(def.Color) {
			return nil, fmt.Errorf("%w: color %q must be #rrggbb", ErrInvalidInput, def.Color)
		}
		return &networkPlan{target: fmt.Sprintf("create tag %q on network %s (no devices carry it yet)", in.Name, in.NetworkID), action: "create_tag", before: nil, after: map[string]any{"name": in.Name, "color": def.Color}, reversible: true,
			undo:   "delete the tag (object tag, action delete, confirm = the name); a tag with no devices loses no assignments",
			limits: []string{"uses Forward's add-batch for tag definitions, which ignores a definition that already exists; put the tag on devices with edit-device-tags"},
			do: func(ctx context.Context) error {
				_, err := s.API().DeviceTags.AddBatch(ctx, in.NetworkID, []domain.DeviceTag{{Name: in.Name, Color: def.Color}})
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				l, _, e := s.API().DeviceTags.List(ctx, in.NetworkID, "")
				for _, t := range l {
					if t.Name == in.Name {
						return true, nil, e
					}
				}
				return false, map[string]any{"listed": false}, e
			}}, nil
	}
	if cur == nil {
		return nil, nil
	}
	before, _ := model.Generic(cur)
	switch in.Action {
	case "update":
		var def struct {
			Name  *string `json:"name"`
			Color *string `json:"color"`
		}
		if err := decodeDefinition(in.Definition, &def, "name, color"); err != nil {
			return nil, err
		}
		if def.Name == nil && def.Color == nil {
			return nil, fmt.Errorf("%w: update must change name or color", ErrInvalidInput)
		}
		return &networkPlan{target: fmt.Sprintf("update tag %q on network %s", in.Name, in.NetworkID), action: "update_tag", before: before, after: def, reversible: true,
			undo:   "update it again with the before name and color (a rename moves the assignments with it)",
			limits: []string{"Forward treats a tag update as create-or-update; this checked the tag exists first"},
			do: func(ctx context.Context) error {
				_, _, err := s.API().DeviceTags.UpdateTag(ctx, in.NetworkID, in.Name, domain.DeviceTagPatch{Name: def.Name, Color: def.Color})
				return err
			}}, nil
	case "delete":
		if len(in.Definition) > 0 {
			return nil, fmt.Errorf("%w: delete takes name and confirm only", ErrInvalidInput)
		}
		return &networkPlan{target: fmt.Sprintf("delete tag %q from network %s and from every device, across its whole timeline", in.Name, in.NetworkID), action: "delete_tag", before: before, after: nil, reversible: false, confirm: in.Name,
			undo:   "none: re-creating the tag does not restore which devices had it (edit-device-tags takes a tag off named devices without deleting the definition)",
			limits: []string{"a tag used by a check, a saved query or an access label may break them"},
			do: func(ctx context.Context) error {
				_, err := s.API().DeviceTags.DeleteTag(ctx, in.NetworkID, in.Name)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				l, _, e := s.API().DeviceTags.List(ctx, in.NetworkID, "")
				for _, t := range l {
					if t.Name == in.Name {
						return false, map[string]any{"still_listed": true}, e
					}
				}
				return true, nil, e
			}}, nil
	}
	return nil, fmt.Errorf("%w: object tag takes action create, update or delete", ErrInvalidInput)
}

// planCollector attaches a registered collector to a network (action assign, definition {"username": "<collector username>"}). The SDK has no detach, so the undo is
// to attach the collector that was attached before; a network that had none cannot be put back that way, and the plan says so.
func planCollector(ctx context.Context, s session.Session, in editNetworkInput) (*networkPlan, error) {
	if in.Action != "assign" {
		return nil, fmt.Errorf("%w: object collector supports action assign (attach a collector to the network); this skill cannot detach one", ErrInvalidInput)
	}
	if in.NetworkID == "" {
		return nil, fmt.Errorf("%w: collector assign needs network_id", ErrInvalidInput)
	}
	var def struct {
		Username string `json:"username"`
	}
	if err := decodeDefinition(in.Definition, &def, `username (the collector's username, as inspect-platform area collectors lists it)`); err != nil {
		return nil, err
	}
	def.Username = strings.TrimSpace(def.Username)
	if def.Username == "" {
		return nil, fmt.Errorf("%w: definition.username is required (the collector's username; inspect-platform area collectors lists them)", ErrInvalidInput)
	}
	cols, _, err := s.API().Collectors.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the collectors failed, nothing was changed: %w", err)
	}
	var target *domain.Collector
	var names []string
	for i := range cols {
		names = append(names, cols[i].Username)
		if cols[i].Username == def.Username {
			target = &cols[i]
		}
	}
	if target == nil {
		sort.Strings(names)
		return nil, fmt.Errorf("%w: no collector with username %q in this organization (known: %s)", ErrInvalidInput, def.Username, strings.Join(names, ", "))
	}
	cur, _, err := s.API().Collectors.Attachment(ctx, in.NetworkID)
	if err != nil {
		return nil, fmt.Errorf("reading the network's collector failed, nothing was changed: %w", err)
	}
	before := map[string]any{"attached": cur.IsSet, "username": cur.CollectorUsername, "name": cur.CollectorName}
	connected := target.Connected || strings.EqualFold(target.ConnectionStatus, "CONNECTED")
	after := map[string]any{"attached": true, "username": target.Username, "name": target.Name, "status": firstNonEmpty(target.ConnectionStatus, target.Status), "connected": connected}
	limits := []string{"this changes which collector reaches this network's devices from the next collection; it starts nothing (edit-collection starts one)"}
	if !connected && firstNonEmpty(target.ConnectionStatus, target.Status) != "" {
		limits = append(limits, fmt.Sprintf("the collector reports status %q and is not connected: attaching works, but nothing collects until it connects", firstNonEmpty(target.ConnectionStatus, target.Status)))
	}
	undo := "attach the previous collector again (edit-network object collector action assign with its username)"
	reversible := cur.IsSet
	if cur.IsSet && cur.CollectorUsername == target.Username {
		limits = append(limits, "this collector is already attached to the network: the change would not alter anything")
	}
	if cur.IsSet {
		undo = fmt.Sprintf("attach %q again (edit-network object collector action assign, definition {\"username\": %q})", cur.CollectorUsername, cur.CollectorUsername)
	} else {
		undo = "none through the API this skill uses: there is no detach, so a network that had no collector cannot be put back to none; attach a different collector, or detach in the Forward UI"
		limits = append(limits, "the network has no collector now and this skill cannot detach one, so this is not reversible here")
	}
	return &networkPlan{target: fmt.Sprintf("attach collector %q to network %s", target.Username, in.NetworkID), action: "attach_collector", before: before, after: after, reversible: reversible, undo: undo, limits: limits,
		do: func(ctx context.Context) error {
			_, err := s.API().Collectors.Attach(ctx, in.NetworkID, domain.CollectorAttachmentRequest{Username: target.Username})
			return err
		},
		verify: func(ctx context.Context) (bool, any, error) {
			got, _, e := s.API().Collectors.Attachment(ctx, in.NetworkID)
			if e != nil {
				return false, nil, e
			}
			return got.IsSet && got.CollectorUsername == target.Username, map[string]any{"attached": got.IsSet, "username": got.CollectorUsername}, nil
		}}, nil
}
