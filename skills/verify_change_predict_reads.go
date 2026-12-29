package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

var firewallObjectKinds = []string{"address-objects", "address-groups", "application-objects", "application-groups", "url-objects", "service-objects", "service-groups", "user-objects", "zones"}

var predictProtocols = []string{"BGP", "OSPF", "IS_IS", "EIGRP", "RIP", "CONFIG", "OMP", "STP"}

const predictPreviewLimit = "Preview route, source-read from Forward, not run on a live Forward"

// predictBGPDiffs is verify-change view bgp_diffs: what a device's staged BGP advertisements change against the base snapshot, from the draft or one saved version.
func predictBGPDiffs(ctx context.Context, s session.Session, in verifyChangeInput) (result.Result, error) {
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	if in.ChangeSetID == "" || in.Device == "" {
		return result.Result{}, fmt.Errorf("%w: view bgp_diffs needs change_set_id and device", ErrInvalidInput)
	}
	var diffs []domain.BGPAdvertisementDiff
	var err error
	which := "the uncommitted draft"
	if in.CommitID != "" {
		which = "version " + in.CommitID
		diffs, _, err = s.API().Predict.CommittedBGPAdvertisementDiffs(ctx, in.NetworkID, in.ChangeSetID, in.CommitID, in.Device)
	} else {
		diffs, _, err = s.API().Predict.BGPAdvertisementDiffs(ctx, in.NetworkID, in.ChangeSetID, in.Device)
	}
	if err != nil {
		if r, ok := denialResult(verifyChangeName, err, cx, "reading the BGP advertisement diffs"); ok {
			return r, nil
		}
		return result.Result{}, err
	}
	rows := make([]map[string]any, 0, len(diffs))
	for _, d := range diffs {
		rows = append(rows, map[string]any{"change": d.Change, "original": d.Original, "added": d.UpdateAdded, "removed": d.UpdateRemoved})
	}
	shown, om := result.Cap(rows, 100, "advertisement diffs", "the first 100 are listed")
	finding := fmt.Sprintf("%s in %s of change set %s stages %d BGP advertisement change(s)", in.Device, which, in.ChangeSetID, len(diffs))
	return result.Build(verifyChangeName, result.OK, finding, result.Deterministic, cx, result.Options{Omitted: om, NextActions: []string{"edit-change-set"},
		Limits:   []string{"zero diffs means no staged advertisement changes on this device in " + which + ", not that the device is unaffected; " + predictPreviewLimit},
		Evidence: []result.Evidence{result.NewEvidence(result.EvPredict, "predictBGPDiffs", nil, map[string]any{"change_set_id": in.ChangeSetID, "device": in.Device, "source": which, "count": len(diffs), "diffs": shown}, finding)}})
}

// predictObjects is verify-change view objects: a firewall's address, service, application, url, user objects and zones as the change set holds them.
func predictObjects(ctx context.Context, s session.Session, in verifyChangeInput) (result.Result, error) {
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	if in.ChangeSetID == "" || in.Device == "" || in.ObjectKind == "" {
		return result.Result{}, fmt.Errorf("%w: view objects needs change_set_id, device and object_kind (%s)", ErrInvalidInput, strings.Join(firewallObjectKinds, ", "))
	}
	ok := false
	for _, k := range firewallObjectKinds {
		ok = ok || k == in.ObjectKind
	}
	if !ok {
		return result.Result{}, fmt.Errorf("%w: object_kind is one of %s", ErrInvalidInput, strings.Join(firewallObjectKinds, ", "))
	}
	raw, _, err := s.API().Predict.FirewallObjects(ctx, in.NetworkID, in.ChangeSetID, in.Device, domain.FirewallObjectKind(in.ObjectKind))
	if err != nil {
		if r, ok := denialResult(verifyChangeName, err, cx, "reading the firewall objects"); ok {
			return r, nil
		}
		return result.Result{}, err
	}
	items, counted := listedObjects(raw)
	shown, om := result.Cap(items, 100, "objects", "the first 100 are listed")
	finding := fmt.Sprintf("%s on %s in change set %s: %d item(s)", in.ObjectKind, in.Device, in.ChangeSetID, len(items))
	detail := map[string]any{"change_set_id": in.ChangeSetID, "device": in.Device, "object_kind": in.ObjectKind, "count": len(items), "items": shown}
	if !counted {
		finding = fmt.Sprintf("%s on %s in change set %s: the reply is not a list that this skill knows, so how many there are is unknown", in.ObjectKind, in.Device, in.ChangeSetID)
		delete(detail, "count")
	}
	return result.Build(verifyChangeName, result.OK, finding, result.Deterministic, cx, result.Options{Omitted: om, NextActions: []string{"edit-change-set"},
		Limits:   []string{"items are Forward's own JSON for the kind, unparsed; " + predictPreviewLimit},
		Evidence: []result.Evidence{result.NewEvidence(result.EvPredict, "predictObjects", nil, detail, finding)}})
}

// listedObjects are the items of a reply. Forward wraps the list of a kind in an object, such as {"serviceObjects": [...]}. With no list, or more
// than one, the reply itself is the one item and is not counted.
func listedObjects(raw json.RawMessage) (items []json.RawMessage, counted bool) {
	if json.Unmarshal(raw, &items) == nil && items != nil {
		return items, true
	}
	var wrapped map[string]json.RawMessage
	_ = json.Unmarshal(raw, &wrapped) // what is not an object has no members
	lists := 0
	for _, v := range wrapped {
		var in []json.RawMessage
		if json.Unmarshal(v, &in) == nil && in != nil {
			items, lists = in, lists+1
		}
	}
	if lists == 1 {
		return items, true
	}
	return []json.RawMessage{raw}, false
}

// predictChecks is verify-change view checks: the NQE checks added to a change set.
func predictChecks(ctx context.Context, s session.Session, in verifyChangeInput) (result.Result, error) {
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	if in.ChangeSetID == "" {
		return result.Result{}, fmt.Errorf("%w: view checks needs change_set_id", ErrInvalidInput)
	}
	checks, _, err := s.API().Predict.ChangeSetNQEChecks(ctx, in.NetworkID, in.ChangeSetID)
	if err != nil {
		if r, ok := denialResult(verifyChangeName, err, cx, "reading the change set's NQE checks"); ok {
			return r, nil
		}
		return result.Result{}, err
	}
	rows := make([]map[string]any, 0, len(checks))
	for _, c := range checks {
		rows = append(rows, map[string]any{"query_id": c.QueryID, "present_in_head": c.PresentInHead, "restricted": c.Restricted, "repository": c.Repository})
	}
	shown, om := result.Cap(rows, 100, "NQE checks", "the first 100 are listed")
	finding := fmt.Sprintf("Change set %s has %d NQE check(s)", in.ChangeSetID, len(checks))
	return result.Build(verifyChangeName, result.OK, finding, result.Deterministic, cx, result.Options{Omitted: om, NextActions: []string{"edit-change-set"},
		Limits:   []string{"an empty list means no NQE check was added to this change set; the checks' results are in view describe. " + predictPreviewLimit},
		Evidence: []result.Evidence{result.NewEvidence(result.EvPredict, "predictChecks", nil, map[string]any{"change_set_id": in.ChangeSetID, "count": len(checks), "checks": shown}, finding)}})
}

// predictCommands is verify-change view commands: the vendor OSes Predict models, and for one OS the commands it accepts per protocol (Forward's own rendering).
func predictCommands(ctx context.Context, s session.Session, in verifyChangeInput) (result.Result, error) {
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	if in.OS == "" {
		oses, _, err := s.API().Predict.PredictOSes(ctx)
		if err != nil {
			if r, ok := denialResult(verifyChangeName, err, cx, "reading the OSes Predict models"); ok {
				return r, nil
			}
			return result.Result{}, err
		}
		sort.Strings(oses)
		finding := fmt.Sprintf("Predict models %d vendor OS(es)", len(oses))
		return result.Build(verifyChangeName, result.OK, finding, result.Deterministic, cx, result.Options{NextActions: []string{"verify-change"},
			Limits:   []string{"pass os (one of these) and protocol to read the commands Predict accepts; " + predictPreviewLimit},
			Evidence: []result.Evidence{result.NewEvidence(result.EvPredict, "predictOSes", nil, map[string]any{"oses": oses, "protocols": predictProtocols}, finding)}})
	}
	proto := strings.ToUpper(strings.TrimSpace(in.Protocol))
	if proto == "" {
		proto = "CONFIG"
	}
	known := false
	for _, p := range predictProtocols {
		known = known || p == proto
	}
	if !known {
		return result.Result{}, fmt.Errorf("%w: protocol is one of %s", ErrInvalidInput, strings.Join(predictProtocols, ", "))
	}
	text, _, err := s.API().Predict.AllowedCommands(ctx, in.OS, domain.PredictProtocol(proto))
	if err != nil {
		if errors.Is(err, domain.ErrAllowedCommandsUnavailable) {
			return result.NewUnknown(verifyChangeName, fmt.Sprintf("Forward failed to build the command list for %s (HTTP 500)", in.OS), cx,
				[]string{"Forward answers 500 for the command list of every protocol on cisco_ios, cisco_ios_xe, cisco_ios_xr, cisco_nxos, cisco_asa and arista_eos: a Forward bug (its command-tree printer has no cycle guard and overflows the stack), found by running Forward's code on its trees, present in the primary, stable and master source we checked; only juniper_srx answers. This is not an empty list and not a statement that the OS has no commands. Do not rely on this view for those OSes; the change set's own validation (edit-change-set command_errors) still runs, and is advisory. " + predictPreviewLimit}, result.Options{NextActions: []string{"edit-change-set"}})
		}
		if r, ok := denialResult(verifyChangeName, err, cx, "reading the commands Predict accepts"); ok {
			return r, nil
		}
		return result.Result{}, err
	}
	if strings.TrimSpace(text) == "" {
		return result.NewUnknown(verifyChangeName, fmt.Sprintf("Predict lists no %s commands for %s", proto, in.OS), cx,
			[]string{noCommandTreeReason(in.OS)}, result.Options{})
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	shown, om := result.Cap(lines, 300, "command lines", "the first 300 lines are shown")
	finding := fmt.Sprintf("Predict accepts %d line(s) of %s commands for %s", len(lines), proto, in.OS)
	return result.Build(verifyChangeName, result.OK, finding, result.Deterministic, cx, result.Options{Omitted: om, NextActions: []string{"edit-change-set"},
		Limits:   []string{"Forward's rendering of its command tree; a command missing here is not modelled and edit-change-set will refuse it. " + predictPreviewLimit},
		Evidence: []result.Evidence{result.NewEvidence(result.EvPredict, "predictCommands", nil, map[string]any{"os": in.OS, "protocol": proto, "lines_total": len(lines), "commands": shown}, finding)}})
}

// noCommandTreeReason says why Forward answers an empty command list for an OS. Read from Forward's source (not confirmed on a live Forward): PAN-OS is edited through security rules, not
// commands, and Junos has no command tree (its commands are checked in code).
func noCommandTreeReason(os string) string {
	switch strings.ToLower(strings.TrimSpace(os)) {
	case "pan_os", "panos", "pan-os":
		return "PAN-OS has no command tree: its changes are staged as security rules (local rulebase only), never as CLI, and a CLI change set for it fails with 'OS not supported'. An empty list here does not mean nothing can be changed"
	case "juniper_junos", "junos":
		return "Junos has no command tree: Forward checks its commands in code, not against a grammar, so there is no list to read. An empty list here does not mean Junos is unmodelled; validation of a Junos change set is advisory"
	}
	return "Forward answers an empty text for an OS Predict does not model or a protocol it has no commands for; run without os to list the modelled OSes (read from Forward's source: only IOS, IOS-XE, NX-OS, IOS-XR, ASA, EOS, Junos and SRX take CLI changes)"
}
