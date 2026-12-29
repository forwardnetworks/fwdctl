package skills

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// What every meraki_setup result says about its basis: the shapes were read from Forward's source and from recorded wire shapes, not from a live Forward.
const merakiShapes = "the Meraki request and response shapes come from Forward's source (two builds) and recorded wire shapes; they have not been tested against a live Forward"

const merakiPublicOnly = "private API collection is off: Forward collects only Catalyst IOS-XE routers (26.1+) and switches (17.18+) through the public API"

// merakiProbe runs a test or a discovery. ran says Forward answered with a real result; when it did not, why says what happened, and the result is unknown.
type merakiProbe func(ctx context.Context) (detail map[string]any, ran bool, why string)

// merakiRefusal is a setup Forward (or the SDK) would refuse at apply. A dry run reports it as a failed plan, with the reason and nothing sent; an apply refuses it as invalid input.
type merakiRefusal struct{ reason string }

func (e *merakiRefusal) Error() string {
	return fmt.Sprintf("%s: %s", ErrInvalidInput.Error(), e.reason)
}
func (e *merakiRefusal) Unwrap() error { return ErrInvalidInput }

// merakiRefused is the result of a dry run whose plan would be refused at apply: failed, with the reason and what was not sent.
func merakiRefused(cx result.Context, in editSourceInput, e *merakiRefusal) (result.Result, error) {
	d := map[string]any{"object": in.Object, "action": in.Action, "mode": result.ModeDryRun, "refused": e.reason}
	return result.Build(editSourceName, result.Failed, "Dry run: this plan would be refused at apply: "+e.reason, result.Deterministic, cx,
		result.Options{Mode: result.ModeDryRun, Evidence: []result.Evidence{result.NewEvidence(result.EvState, editSourceName, nil, d, "")},
			Limits: []string{merakiShapes, "nothing was sent: a dry run reads the network and its credentials only"}, NextActions: []string{"inspect-collection", "inspect-platform"}})
}

// merakiCredential checks that an HTTP credential of the network exists and has the type the setup needs.
func merakiCredential(ctx context.Context, s session.Session, networkID, field, id, wantType string) error {
	c, _, err := s.API().Credentials.GetHTTP(ctx, networkID, id)
	if err != nil {
		return fmt.Errorf("%w: %s %q could not be read on network %s (it must be an existing %s HTTP credential; edit-source object credential creates one): %v", ErrInvalidInput, field, id, networkID, wantType, err)
	}
	if c == nil || !strings.EqualFold(c.Type, wantType) {
		got := ""
		if c != nil {
			got = c.Type
		}
		return fmt.Errorf("%w: %s %q is a %q credential, not %s", ErrInvalidInput, field, id, got, wantType)
	}
	return nil
}

// planMerakiSetup manages a Meraki cloud-managed setup (create, update, test, discover, delete). The credentials are existing HTTP credentials named by id, so no secret is read here.
func planMerakiSetup(ctx context.Context, s session.Session, in editSourceInput) (*networkPlan, merakiProbe, error) {
	if err := noSecretInputs(in); err != nil {
		return nil, nil, err
	}
	if len(in.Definition) > 0 {
		return nil, nil, fmt.Errorf("%w: meraki_setup takes no definition: give name, api_key_credential, login_credential, private_api_collection and region", ErrInvalidInput)
	}
	switch in.Action {
	case "create", "update", "test", "discover", "delete":
	default:
		return nil, nil, refuseAction(in.Object)
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, nil, fmt.Errorf("%w: meraki_setup needs name (the setup's name)", ErrInvalidInput)
	}
	cur, _, err := s.API().CloudManagedSetups.ListMeraki(ctx, in.NetworkID)
	if err != nil {
		return nil, nil, err // a network that does not exist is an error here, not a success
	}
	var found *domain.MerakiSetup
	for i := range cur {
		if cur[i].Name == in.Name {
			found = &cur[i]
		}
	}
	present := func(want bool) func(context.Context) (bool, any, error) {
		return func(ctx context.Context) (bool, any, error) {
			l, _, e := s.API().CloudManagedSetups.ListMeraki(ctx, in.NetworkID)
			for _, x := range l {
				if x.Name == in.Name {
					return want, nil, e
				}
			}
			return !want, nil, e
		}
	}
	limits := []string{merakiShapes}

	if in.Action == "create" {
		if found != nil {
			return nil, nil, fmt.Errorf("%w: a Meraki setup named %q already exists", ErrInvalidInput, in.Name)
		}
		if in.APIKeyCredential == "" {
			return nil, nil, fmt.Errorf("%w: create needs api_key_credential (an existing API_KEY HTTP credential; edit-source object credential creates one)", ErrInvalidInput)
		}
		private := in.PrivateAPICollection == nil || *in.PrivateAPICollection
		if err := merakiLoginRule(in.LoginCredential, private); err != nil {
			return nil, nil, err
		}
		if err := merakiCredential(ctx, s, in.NetworkID, "api_key_credential", in.APIKeyCredential, "API_KEY"); err != nil {
			return nil, nil, err
		}
		if in.LoginCredential != "" {
			if err := merakiCredential(ctx, s, in.NetworkID, "login_credential", in.LoginCredential, "LOGIN"); err != nil {
				return nil, nil, err
			}
		}
		def := domain.NewMerakiSetup{Name: in.Name, APIKeyID: in.APIKeyCredential, CredentialID: in.LoginCredential, DisablePrivateAPICollection: !private, Region: domain.MerakiRegion(in.Region)}
		if private && in.LoginCredential == "" {
			return nil, nil, &merakiRefusal{"this setup needs a LOGIN credential: give login_credential (Forward refuses a create without one unless the setup collects through the public API only)"}
		}
		if err := def.Validate(); err != nil {
			return nil, nil, &merakiRefusal{err.Error()}
		}
		if !private {
			limits = append(limits, merakiPublicOnly)
		}
		limits = append(limits, "this does not test the credentials: run action test, then a collection, and read inspect-collection (view config)")
		return &networkPlan{target: fmt.Sprintf("create Meraki setup %q on network %s", in.Name, in.NetworkID), action: "create_meraki_setup", after: def, reversible: true,
			undo: fmt.Sprintf("delete the setup (action delete, name %s, confirm %s)", in.Name, in.Name), limits: limits,
			do: func(ctx context.Context) error {
				_, _, err := s.API().CloudManagedSetups.CreateMeraki(ctx, in.NetworkID, def)
				return err
			},
			verify: present(true)}, nil, nil
	}

	// every other action needs the setup, and refuses one that is not of type MERAKI
	if found == nil {
		_, _, gerr := s.API().CloudManagedSetups.GetMeraki(ctx, in.NetworkID, in.Name)
		if gerr == nil || session.Status(gerr) == 404 {
			return nil, nil, nil // nothing by that name: "nothing matches", nothing is changed
		}
		if session.Status(gerr) != 0 {
			return nil, nil, gerr
		}
		return nil, nil, fmt.Errorf("%w: setup %q is not a setup of type MERAKI, so meraki_setup does not touch it (%v)", ErrInvalidInput, in.Name, gerr)
	}
	m, _, gerr := s.API().CloudManagedSetups.GetMeraki(ctx, in.NetworkID, in.Name)
	if gerr != nil {
		if session.Status(gerr) != 0 {
			return nil, nil, gerr
		}
		return nil, nil, fmt.Errorf("%w: setup %q could not be read as a setup of type MERAKI: %v", ErrInvalidInput, in.Name, gerr)
	}
	if m == nil || m.Type != "MERAKI" {
		return nil, nil, fmt.Errorf("%w: setup %q is not a setup of type MERAKI, so meraki_setup does not touch it", ErrInvalidInput, in.Name)
	}
	before, _ := model.Generic(m)

	switch in.Action {
	case "delete":
		return &networkPlan{target: "delete Meraki setup " + m.Name, action: "delete_meraki_setup", before: before, reversible: false, confirm: m.Name,
			undo: "none: create it again from the before values", limits: limits,
			do: func(ctx context.Context) error {
				_, err := s.API().CloudManagedSetups.DeleteMeraki(ctx, in.NetworkID, m.Name)
				return err
			},
			verify: present(false)}, nil, nil
	case "update":
		patch := domain.MerakiSetupPatch{Region: domain.MerakiRegion(in.Region), APIKeyID: in.APIKeyCredential, CredentialID: in.LoginCredential}
		if in.Region == "" && in.APIKeyCredential == "" && in.LoginCredential == "" && in.PrivateAPICollection == nil {
			return nil, nil, fmt.Errorf("%w: update needs at least one of region, api_key_credential, login_credential or private_api_collection", ErrInvalidInput)
		}
		private := !m.DisablePrivateAPICollection
		if in.PrivateAPICollection != nil {
			private = *in.PrivateAPICollection
			disabled := !private
			patch.DisablePrivateAPICollection = &disabled
		}
		if err := merakiLoginRule(in.LoginCredential, private); err != nil {
			return nil, nil, err
		}
		if in.PrivateAPICollection != nil && private && m.DisablePrivateAPICollection && in.LoginCredential == "" && m.CredentialID == "" {
			return nil, nil, &merakiRefusal{"turning the setup back to the full collection needs a LOGIN credential: give login_credential (it was dropped when the collection was turned off)"}
		}
		if in.APIKeyCredential != "" {
			if err := merakiCredential(ctx, s, in.NetworkID, "api_key_credential", in.APIKeyCredential, "API_KEY"); err != nil {
				return nil, nil, err
			}
		}
		if in.LoginCredential != "" {
			if err := merakiCredential(ctx, s, in.NetworkID, "login_credential", in.LoginCredential, "LOGIN"); err != nil {
				return nil, nil, err
			}
		}
		after := map[string]any{}
		for k, v := range before.(map[string]any) {
			after[k] = v
		}
		if in.Region != "" {
			after["region"] = in.Region
		}
		if in.APIKeyCredential != "" {
			after["apiKeyId"] = in.APIKeyCredential
		}
		if in.LoginCredential != "" {
			after["credentialId"] = in.LoginCredential
		}
		turnsOff := !m.DisablePrivateAPICollection && !private
		if in.PrivateAPICollection != nil {
			after["disablePrivateApiCollection"] = !private
		}
		if turnsOff {
			delete(after, "credentialId")
			limits = append(limits, "turning private API collection off drops the LOGIN credential: Forward removes credentialId from the setup, and turning collection on again does not bring it back (give login_credential then)")
		}
		if !private {
			limits = append(limits, merakiPublicOnly)
		}
		return &networkPlan{target: fmt.Sprintf("update Meraki setup %q on network %s", m.Name, in.NetworkID), action: "update_meraki_setup", before: before, after: after, reversible: !turnsOff,
			undo: "update the setup back to the before values (a dropped LOGIN credential must be given again as login_credential)", limits: limits,
			do: func(ctx context.Context) error {
				_, _, err := s.API().CloudManagedSetups.PatchMeraki(ctx, in.NetworkID, m.Name, patch)
				return err
			},
			verify: func(ctx context.Context) (bool, any, error) {
				got, _, e := s.API().CloudManagedSetups.GetMeraki(ctx, in.NetworkID, m.Name)
				if e != nil || got == nil {
					return false, nil, e
				}
				ok := (in.Region == "" || string(got.Region) == in.Region) && (in.APIKeyCredential == "" || got.APIKeyID == in.APIKeyCredential) &&
					(in.LoginCredential == "" || got.CredentialID == in.LoginCredential) && (in.PrivateAPICollection == nil || got.DisablePrivateAPICollection == !private)
				g, _ := model.Generic(got)
				return ok, g, nil
			}}, nil, nil
	case "test":
		test := domain.MerakiConnectivityTest{Name: m.Name, APIKeyID: m.APIKeyID, CredentialID: m.CredentialID, Region: m.Region, CollectorID: m.CollectorID, DisablePrivateAPICollection: m.DisablePrivateAPICollection}
		probe := func(ctx context.Context) (map[string]any, bool, string) {
			if _, err := s.API().CloudManagedSetups.TestMeraki(ctx, in.NetworkID, test); err != nil {
				return nil, false, fmt.Sprintf("Forward did not report a passing connectivity test: %v", err)
			}
			return map[string]any{"setup": m.Name, "test": "passed"}, true, ""
		}
		limits = append(limits, "a test changes no configuration; it asks the collector to reach the Meraki dashboard with this setup's credentials and answers 204 when it can")
		return &networkPlan{target: fmt.Sprintf("test the connectivity of Meraki setup %q", m.Name), action: "test_meraki_setup", before: before,
			after: map[string]any{"setup": m.Name, "api_key_credential": m.APIKeyID, "login_credential": m.CredentialID}, reversible: true,
			undo: "none needed: a test changes no configuration", limits: limits}, probe, nil
	case "discover":
		probe := func(ctx context.Context) (map[string]any, bool, string) {
			dctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			defer cancel()
			d, _, err := s.API().CloudManagedSetups.DiscoverMeraki(dctx, in.NetworkID, m.Name)
			if err != nil || d == nil {
				return nil, false, fmt.Sprintf("Forward did not return a discovery: %v", err)
			}
			hosts := make([]string, 0, len(d.Hosts))
			for _, h := range d.Hosts {
				hosts = append(hosts, h.Name)
			}
			out := map[string]any{"setup": m.Name, "hosts": hosts, "host_count": len(hosts)}
			if len(hosts) == 0 {
				out["note"] = "Forward listed no device: an empty list proves nothing about the account (the key may see no organization, or the collector may not reach the dashboard)"
			}
			return out, true, ""
		}
		limits = append(limits, "a discovery changes no configuration; it asks the collector to list the devices of the Meraki account, which can take minutes")
		return &networkPlan{target: fmt.Sprintf("discover the devices of Meraki setup %q", m.Name), action: "discover_meraki_setup", before: before,
			after: map[string]any{"setup": m.Name}, reversible: true, undo: "none needed: a discovery changes no configuration", limits: limits}, probe, nil
	}
	return nil, nil, refuseAction(in.Object)
}

// merakiLoginRule refuses a LOGIN credential when private API collection is off: Forward uses it only for the private (dashboard) collection.
func merakiLoginRule(login string, private bool) error {
	if login != "" && !private {
		return fmt.Errorf("%w: login_credential is refused while private_api_collection is off: the LOGIN credential serves only the private API collection (turn private_api_collection on, or leave login_credential out)", ErrInvalidInput)
	}
	return nil
}

// finishMerakiProbe applies a test or a discovery. It never reports ok unless Forward answered with a real result: otherwise the result is unknown and says why.
func finishMerakiProbe(ctx context.Context, cx result.Context, plan *networkPlan, probe merakiProbe, in editSourceInput) (result.Result, error) {
	detail, ran, why := probe(ctx)
	if !ran {
		return result.NewUnknown(editSourceName, "Not run: "+why, cx, append(append([]string{}, plan.limits...), why, "nothing was changed; this is not a pass"), result.Options{NextActions: []string{"inspect-collection", "inspect-platform"}})
	}
	limits := plan.limits
	if note, ok := detail["note"].(string); ok {
		limits = append(append([]string{}, limits...), note)
	}
	ch := result.Change{Action: plan.action, Target: plan.target, Before: plan.before, After: detail, Reversible: plan.reversible, Undo: plan.undo, Applied: true}
	d := map[string]any{"object": in.Object, "action": in.Action, "mode": result.ModeApplied, "before": plan.before, "after": detail}
	return result.Build(editSourceName, result.OK, "Done: "+plan.target, result.Deterministic, cx,
		result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: []result.Evidence{result.NewEvidence(result.EvState, editSourceName, nil, d, "")}, Limits: limits, NextActions: []string{"inspect-platform", "inspect-collection"}})
}

// cloudManagedSetupRows reads a network's Meraki and Mist setups for inspect-collection view config. read says both lists were read, whether or not they held anything.
func cloudManagedSetupRows(ctx context.Context, s session.Session, networkID string) (rows []map[string]any, read bool, err error) {
	meraki, _, err := s.API().CloudManagedSetups.ListMeraki(ctx, networkID)
	if err != nil {
		return nil, false, err
	}
	mist, _, err := s.API().CloudManagedSetups.ListMist(ctx, networkID)
	if err != nil {
		return nil, false, err
	}
	for _, m := range meraki {
		row := map[string]any{"name": m.Name, "type": "MERAKI", "private_api_collection": !m.DisablePrivateAPICollection, "region": string(m.Region), "host_count": len(m.Hosts)}
		if m.CollectorID != "" {
			row["collector"] = m.CollectorID
		}
		if m.TestResult != nil {
			last := map[string]any{"saved_at": m.TestResult.SavedAt}
			if len(m.TestResult.Error) > 0 && string(m.TestResult.Error) != "null" {
				last["error"] = string(m.TestResult.Error)
			}
			row["last_test"] = last
		}
		rows = append(rows, row)
	}
	for _, m := range mist {
		rows = append(rows, map[string]any{"name": m.Name, "type": "MIST", "region": fmt.Sprint(m.Region)})
	}
	return rows, true, nil
}
