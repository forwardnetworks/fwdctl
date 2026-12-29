package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const editLinkOverridesName = "edit-link-overrides"

func init() { Register(editLinkOverridesName, editLinkOverrides) }

type linkPair struct {
	Port1 string `json:"port1"`
	Port2 string `json:"port2"`
}

type editLinkOverridesInput struct {
	NetworkID     string     `json:"network_id"`
	SnapshotID    string     `json:"snapshot_id"`
	AddPresent    []linkPair `json:"add_present"`
	RemovePresent []linkPair `json:"remove_present"`
	AddAbsent     []linkPair `json:"add_absent"`
	RemoveAbsent  []linkPair `json:"remove_absent"`
	Apply         bool       `json:"apply"`
	// Staged edits or backdates the network-level staged overrides (Forward 26.8 and later); BackdateTo is the snapshot to push them onto (alone, with Confirm equal to it).
	Staged     bool   `json:"staged"`
	BackdateTo string `json:"backdate_to_snapshot_id"`
	Confirm    string `json:"confirm"`
	// Force lets an add_present name a port the snapshot does not have; without it such an edit is refused, dry run or applied.
	Force bool `json:"force"`
}

const maxLinkEdits = 100

// same reports whether two overrides name the same link: a link has no direction, so (a, b) and (b, a) are one link.
func (l linkPair) same(o linkPair) bool {
	return (l.Port1 == o.Port1 && l.Port2 == o.Port2) || (l.Port1 == o.Port2 && l.Port2 == o.Port1)
}

func hasLink(list []domain.TopologyOverrideLink, l linkPair) bool {
	return slices.ContainsFunc(list, func(x domain.TopologyOverrideLink) bool { return l.same(linkPair{x.Port1, x.Port2}) })
}

func toSDK(ls []linkPair) []domain.TopologyOverrideLink {
	var out []domain.TopologyOverrideLink
	for _, l := range ls {
		out = append(out, domain.TopologyOverrideLink{Port1: l.Port1, Port2: l.Port2})
	}
	return out
}

// editLinkOverrides adds or removes the manual links ("present": a link Forward did not discover) and the suppressed links ("absent":
// a discovered link to ignore) of one snapshot. It reads the current overrides first, sends only the edits that change something,
// and returns the exact inverse edit as the undo.
func editLinkOverrides(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in editLinkOverridesInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if in.Staged || in.BackdateTo != "" {
		in.Staged = true
		return editStagedLinkOverrides(ctx, s, in)
	}
	if in.Confirm != "" {
		return result.Result{}, fmt.Errorf("%w: confirm belongs to a staged backdate", ErrInvalidInput)
	}
	total := len(in.AddPresent) + len(in.RemovePresent) + len(in.AddAbsent) + len(in.RemoveAbsent)
	if in.NetworkID == "" || in.SnapshotID == "" || total == 0 {
		return result.Result{}, fmt.Errorf("%w: network_id, snapshot_id and at least one of add_present, remove_present, add_absent, remove_absent are required", ErrInvalidInput)
	}
	if total > maxLinkEdits {
		return result.Result{}, fmt.Errorf("%w: at most %d link edits per run", ErrInvalidInput, maxLinkEdits)
	}
	for _, group := range [][]linkPair{in.AddPresent, in.RemovePresent, in.AddAbsent, in.RemoveAbsent} {
		for _, l := range group {
			if strings.TrimSpace(l.Port1) == "" || strings.TrimSpace(l.Port2) == "" || l.Port1 == l.Port2 {
				return result.Result{}, fmt.Errorf("%w: a link names two different ports (port1, port2)", ErrInvalidInput)
			}
		}
	}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	sn, err := s.Snapshot(ctx, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	if sn == nil {
		return result.NewUnknown(editLinkOverridesName, fmt.Sprintf("The network holds no snapshot %s", in.SnapshotID), cx,
			[]string{"no such snapshot in this network (ids are matched exactly); nothing was changed"}, result.Options{NextActions: []string{"inspect-snapshots"}})
	}
	cx = modelport.SnapshotContext(in.NetworkID, sn)
	cur, err := s.LinkOverrides(ctx, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	// only the edits that change something
	var edit, undo domain.TopologyOverridesEdit
	pick := func(want []linkPair, list []domain.TopologyOverrideLink, mustHave bool) []linkPair {
		var out []linkPair
		for _, l := range want {
			if hasLink(list, l) == mustHave && !slices.ContainsFunc(out, l.same) {
				out = append(out, l)
			}
		}
		return out
	}
	addP, remP := pick(in.AddPresent, cur.Present, false), pick(in.RemovePresent, cur.Present, true)
	addA, remA := pick(in.AddAbsent, cur.Absent, false), pick(in.RemoveAbsent, cur.Absent, true)
	edit = domain.TopologyOverridesEdit{PresentAdditions: toSDK(addP), PresentRemovals: toSDK(remP), AbsentAdditions: toSDK(addA), AbsentRemovals: toSDK(remA)}
	undo = domain.TopologyOverridesEdit{PresentAdditions: toSDK(remP), PresentRemovals: toSDK(addP), AbsentAdditions: toSDK(remA), AbsentRemovals: toSDK(addA)}
	n := len(addP) + len(remP) + len(addA) + len(remA)
	problems, notes, vlimits := checkNewLinks(ctx, s, in.NetworkID, in.SnapshotID, addP, addA)
	ev := func(extra map[string]any) []result.Evidence {
		// counts, not the lists: a snapshot can hold hundreds of overrides, and inspect-topology (kind link_overrides) reads them
		apiBody := map[string]any{"route": "POST /api/snapshots/" + in.SnapshotID + "/topology/overrides", "body": edit, "curl": linkOverridesCurl("POST", "/api/snapshots/"+in.SnapshotID+"/topology/overrides")}
		d := map[string]any{"snapshot_id": in.SnapshotID, "edit": edit, "mode": mode, "api": apiBody,
			"present_before": len(cur.Present), "absent_before": len(cur.Absent),
			"present_after": len(cur.Present) + len(addP) - len(remP), "absent_after": len(cur.Absent) + len(addA) - len(remA)}
		if len(problems) > 0 {
			d["problems"] = problems
		}
		if len(notes) > 0 {
			d["notes"] = notes
		}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvTopology, "topologyOverrides", cx.SnapshotID, d, "")}
	}
	next := []string{"edit-snapshot", "edit-advanced-reachability", "inspect-topology", "verify-change"}
	limits := []string{
		"applying INVALIDATES this snapshot (and the snapshots after it up to the end of its override range), setting them UNPROCESSED; Forward does not reprocess an invalidated snapshot by itself (confirmed live), so their answers are unavailable until edit-snapshot is run for each one, then edit-advanced-reachability if internet exposure is needed (it only runs after a snapshot is PROCESSED) (Forward's LinkOverridesService invalidates the affected snapshots on a snapshot-scoped write)",
		"overrides are stored per snapshot here; whether a snapshot collected later carries them is not stated by Forward's API, so inspect-topology (kind link_overrides, compare_to_snapshot_id) on the next snapshot shows what it actually holds",
		"this skill uses Forward's snapshot-scoped override endpoint, which Forward has deprecated for removal in release 26.11; the network-level operations (staged for the next snapshot, no invalidation until a backdate) are this skill's staged mode (staged: true)"}
	limits = append(limits, vlimits...)
	limits = append(limits, reprocessAskLimit)
	later := laterSnapshots(ctx, s, in.NetworkID, in.SnapshotID)
	if len(later) > 0 {
		limits = append(limits, fmt.Sprintf("snapshots this write can invalidate (this one and the ones created after it; the exact range is not stated by Forward): %v", later))
	}
	if n == 0 {
		return result.Build(editLinkOverridesName, result.OK, "The overrides are already as requested; nothing to change", result.Deterministic, cx,
			result.Options{Mode: mode, Evidence: ev(nil), NextActions: next})
	}
	if len(problems) > 0 && !in.Force {
		return result.Build(editLinkOverridesName, result.Failed, fmt.Sprintf("Refused, nothing was changed: %s. An override naming a port Forward cannot find cannot take effect, and applying one invalidates the snapshot. Fix the port names (inspect-topology kind link_overrides, inspect-inventory kind interfaces), or set force=true", strings.Join(problems, "; ")),
			result.Deterministic, cx, result.Options{Mode: mode, Evidence: ev(nil), Limits: limits, NextActions: []string{"inspect-inventory", "inspect-topology"}})
	}
	undoJSON, _ := json.Marshal(undo)
	ch := result.Change{Action: "edit_link_overrides", Target: "snapshot " + in.SnapshotID, Before: fmt.Sprintf("present %d, absent %d", len(cur.Present), len(cur.Absent)),
		After: fmt.Sprintf("%d link edit(s)", n), Reversible: true,
		Undo: "apply the inverse edit " + string(undoJSON) + " (as add_present/remove_present/add_absent/remove_absent) with apply=true"}
	if !in.Apply {
		warn := ""
		if len(notes) > 0 {
			warn = " Notes: " + strings.Join(notes, "; ") + "."
		}
		return result.Build(editLinkOverridesName, result.OK, fmt.Sprintf("Dry run: would make %d link edit(s) on snapshot %s (present %d to %d, absent %d to %d). Nothing was changed; run again with apply=true to make them.%s", n, in.SnapshotID,
			len(cur.Present), len(cur.Present)+len(addP)-len(remP), len(cur.Absent), len(cur.Absent)+len(addA)-len(remA), warn),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Evidence: ev(nil), Limits: limits, NextActions: next})
	}
	if err := s.EditLinkOverrides(ctx, in.SnapshotID, edit); err != nil {
		return result.Result{}, fmt.Errorf("the edit failed, nothing is known to have changed: %w", err)
	}
	ch.Applied = true
	after, err := s.LinkOverrides(ctx, in.SnapshotID)
	if err != nil {
		return result.Build(editLinkOverridesName, result.Unknown, "The edit was sent but could not be read back, so it is NOT proven (the snapshot is probably UNPROCESSED while it reprocesses); do not apply it again", result.NoBasis, cx,
			result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"read_back_error": err.Error()}),
				Limits: append(limits, "verify with inspect-topology kind link_overrides once the snapshot is processed (inspect-snapshots shows the state); a retry of this apply is not needed and the 409 on the read-back is the unprocessed snapshot, not a failed write"), NextActions: []string{"inspect-snapshots", "inspect-topology"}})
	}
	held := true
	for _, l := range addP {
		held = held && hasLink(after.Present, l)
	}
	for _, l := range remP {
		held = held && !hasLink(after.Present, l)
	}
	for _, l := range addA {
		held = held && hasLink(after.Absent, l)
	}
	for _, l := range remA {
		held = held && !hasLink(after.Absent, l)
	}
	if !held {
		return result.Build(editLinkOverridesName, result.Failed, "Forward accepted the edit but the snapshot's overrides are not in the requested state", result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"held": false}), Limits: limits})
	}
	return result.Build(editLinkOverridesName, result.OK, fmt.Sprintf("Applied %d link edit(s) on snapshot %s", n, in.SnapshotID), result.Deterministic, cx,
		result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"held": true}), Limits: limits, NextActions: next})
}

// checkNewLinks validates the links an edit adds against the snapshot, reusing the ports_exist and link_in_topology derivation of
// inspect-topology. problems (a port or device the snapshot does not have) block the edit unless forced; notes are advisory (a link
// to add that is already discovered, a link to suppress that is not). A derivation that failed is said in limits and blocks nothing:
// unknown is never a pass, so the limit says the ports were not checked.
func checkNewLinks(ctx context.Context, s session.Session, networkID, snapshotID string, addP, addA []linkPair) (problems, notes, limits []string) {
	var page []linkOverride
	ordered := func(state string, l linkPair) linkOverride { // flagOverrideRows expects Forward's order, port1 <= port2
		if l.Port2 < l.Port1 {
			l.Port1, l.Port2 = l.Port2, l.Port1
		}
		return linkOverride{State: state, Port1: l.Port1, Port2: l.Port2}
	}
	for _, l := range addP {
		page = append(page, ordered("present", l))
	}
	for _, l := range addA {
		page = append(page, ordered("absent", l))
	}
	if len(page) == 0 {
		return nil, nil, nil
	}
	rows := make([]map[string]any, len(page))
	for i := range rows {
		rows[i] = map[string]any{}
	}
	limits = flagOverrideRows(ctx, s, networkID, snapshotID, page, rows)
	// the explanatory limit flagOverrideRows appends is about listed rows; here the flags are summarised in the finding instead
	if len(limits) > 0 && strings.HasPrefix(limits[len(limits)-1], "ports_exist:") {
		limits = limits[:len(limits)-1]
	}
	checked := false
	for i, l := range page {
		r := rows[i]
		label := l.Port1 + " <-> " + l.Port2
		if ok, known := r["ports_exist"].(bool); known {
			checked = true
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: %s", label, strings.Join(r["missing_ports"].([]string), ", ")))
			}
		}
		if in, known := r["link_in_topology"].(bool); known {
			switch {
			case l.State == "present" && in:
				notes = append(notes, label+" is already a discovered link")
			case l.State == "absent" && !in:
				notes = append(notes, label+" is not a link in the snapshot, so there is nothing to suppress")
			}
		}
	}
	if !checked {
		limits = append(limits, "the new links' ports were NOT checked against the snapshot; a wrong port name would not take effect")
	}
	return problems, notes, limits
}

// laterSnapshots names the snapshots of the network created at or after the target, which are the ones a snapshot-scoped write can invalidate (how far the override range reaches is not stated by Forward, so these are the candidates).
func laterSnapshots(ctx context.Context, s session.Session, networkID, snapshotID string) []map[string]any {
	list, err := s.Snapshots(ctx, networkID)
	if err != nil {
		return nil
	}
	var target string
	for _, sn := range list {
		if string(sn.ID) == snapshotID {
			target = sn.CreatedAt
		}
	}
	if target == "" {
		return nil
	}
	out := []map[string]any{}
	for _, sn := range list {
		if sn.CreatedAt >= target {
			out = append(out, map[string]any{"snapshot_id": string(sn.ID), "state": sn.State, "created_at": sn.CreatedAt})
		}
	}
	return out
}

const reprocessAskLimit = "after this write, ASK the person before any reprocess, one snapshot at a time, and never chain edit-snapshot reprocess onto the apply: a reprocess is slow (a 1,400-device snapshot takes about 40 minutes) and the person chooses which invalidated snapshots are worth it"

// linkOverridesCurl is the curl that sends the evidence's api body (saved as body.json) by hand: Forward's own request, with the address and credentials left as variables.
func linkOverridesCurl(method, route string) string {
	return fmt.Sprintf("curl -sS -X %s -u \"$FORWARD_USERNAME:$FORWARD_PASSWORD\" -H 'Content-Type: application/json' --data @body.json \"$FORWARD_URL%s\"", method, route)
}
