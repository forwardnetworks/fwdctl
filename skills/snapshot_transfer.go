package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// snapshotExport writes one snapshot (or a subset of its devices) to a ZIP file on this machine; snapshotImport uploads ZIP files as a new snapshot of a network. Neither changes an
// existing snapshot. Export writes a file of network configuration, so it never overwrites, creates the file readable by its owner only, and an obfuscation key comes from a
// secret, never the input.
func snapshotExport(ctx context.Context, s session.Session, in editSnapshotInput) (result.Result, error) {
	if in.NetworkID == "" || in.SnapshotID == "" {
		return result.Result{}, fmt.Errorf("%w: export needs network_id and snapshot_id", ErrInvalidInput)
	}
	var def struct {
		Path           string        `json:"path"`
		OnlyConfig     bool          `json:"only_config"`
		IncludeDevices []string      `json:"include_devices"`
		ExcludeDevices []string      `json:"exclude_devices"`
		ObfuscateNames bool          `json:"obfuscate_names"`
		Select         *exportSelect `json:"select"`
	}
	if err := decodeDefinition(in.Definition, &def, "path (a new .zip file), only_config, include_devices, exclude_devices, select ({vendor, os} or {query} or {query_id, commit_id}, as include|exclude), obfuscate_names (the obfuscation key comes from secret_file or secret_env)"); err != nil {
		return result.Result{}, err
	}
	if def.Path == "" {
		return result.Result{}, fmt.Errorf("%w: export needs definition.path, the new file to write", ErrInvalidInput)
	}
	if len(def.IncludeDevices) > 0 && len(def.ExcludeDevices) > 0 {
		return result.Result{}, fmt.Errorf("%w: give include_devices or exclude_devices, not both", ErrInvalidInput)
	}
	withKey := in.SecretFile != "" || in.SecretEnv != ""
	if def.ObfuscateNames && !withKey {
		return result.Result{}, fmt.Errorf("%w: obfuscate_names needs the obfuscation key: secret_file or secret_env", ErrInvalidInput)
	}
	if _, err := s.Host().Stat(def.Path); err == nil {
		return result.Result{}, fmt.Errorf("%w: %s already exists; export never overwrites a file", ErrInvalidInput, def.Path)
	}
	if st, err := s.Host().Stat(filepath.Dir(def.Path)); err != nil || !st.IsDir() {
		return result.Result{}, fmt.Errorf("%w: the directory of %s does not exist", ErrInvalidInput, def.Path)
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	sn, err := s.Snapshot(ctx, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	if sn == nil {
		return result.NewUnknown(editSnapshotName, fmt.Sprintf("The network holds no snapshot %s", in.SnapshotID), cx,
			[]string{"no such snapshot in this network; nothing was written"}, result.Options{NextActions: []string{"inspect-snapshots"}})
	}
	cx = modelport.SnapshotContext(in.NetworkID, sn)
	var selectedHow string
	var selectedCount int
	if def.Select != nil {
		if !session.IsReady(sn) {
			return result.NewUnknown(editSnapshotName, fmt.Sprintf("Snapshot %s is %s, so the devices select picks cannot be read from it; nothing was exported", in.SnapshotID, session.StateOf(sn)), cx,
				[]string{"select reads the snapshot with an NQE query, which needs a processed snapshot; export by include_devices or exclude_devices instead"}, result.Options{NextActions: []string{"inspect-snapshots"}})
		}
		names, how, err := resolveExportSelect(ctx, s, in.NetworkID, in.SnapshotID, def.Select)
		if err != nil {
			return result.Result{}, err
		}
		if len(names) == 0 {
			return result.NewUnknown(editSnapshotName, fmt.Sprintf("The selection (%s) matched no device in snapshot %s; nothing was exported", how, in.SnapshotID), cx,
				[]string{"an empty include list would export every device, so an empty selection is refused rather than exported"}, result.Options{NextActions: []string{"inspect-inventory"}})
		}
		selectedHow, selectedCount = how, len(names)
		if def.Select.As == "exclude" {
			def.ExcludeDevices = append(def.ExcludeDevices, names...)
		} else {
			def.IncludeDevices = append(def.IncludeDevices, names...)
		}
		if len(def.IncludeDevices) > 0 && len(def.ExcludeDevices) > 0 {
			return result.Result{}, fmt.Errorf("%w: give include_devices or exclude_devices, not both (select adds to the one it names)", ErrInvalidInput)
		}
	}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	after := map[string]any{"path": def.Path, "only_config": def.OnlyConfig, "include_devices": def.IncludeDevices, "exclude_devices": def.ExcludeDevices, "obfuscated": withKey}
	var selectedOmitted []result.Omission
	if selectedHow != "" {
		// the selected names can be thousands: the result shows a bounded sample and the count, and the full list is what is sent
		sample, om := result.Cap(append(append([]string(nil), def.IncludeDevices...), def.ExcludeDevices...), 100, "selected devices", "the first 100 are shown; the whole selection is exported")
		after["selected_by"], after["selected_devices"], after["selected_sample"] = selectedHow, selectedCount, sample
		after["include_devices"], after["exclude_devices"] = len(def.IncludeDevices), len(def.ExcludeDevices)
		selectedOmitted = om
	}
	ch := result.Change{Action: "export_snapshot", Target: fmt.Sprintf("snapshot %s to %s", in.SnapshotID, def.Path), After: after, Reversible: true, Undo: "delete the file (nothing changes in Forward)"}
	limits := []string{"the file holds the network's configuration: keep it private" + map[bool]string{true: "; it is obfuscated with the key you gave, and un-obfuscating needs that key", false: "; it is NOT obfuscated"}[withKey],
		"Forward may reject a snapshot that is still processing"}
	if selectedHow != "" {
		limits = append(limits, fmt.Sprintf("select (%s) picked %d device(s) on snapshot %s; Forward also adds a selected device's related devices (a cloud account's devices, a parent and its virtual contexts), so the file can hold more", selectedHow, selectedCount, in.SnapshotID))
	}
	ev := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"action": "export", "mode": mode, "snapshot_id": in.SnapshotID, "state": sn.State, "after": after}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, "editSnapshot", cx.SnapshotID, d, "")}
	}
	if !in.Apply {
		return result.Build(editSnapshotName, result.OK, fmt.Sprintf("Dry run: would write snapshot %s to %s. Nothing was written; run again with apply=true", in.SnapshotID, def.Path), result.Deterministic, cx,
			result.Options{Omitted: selectedOmitted, Mode: mode, Changes: []result.Change{ch}, Evidence: ev(nil), Limits: limits, NextActions: []string{"inspect-snapshots"}})
	}
	opts := domain.SnapshotExportOptions{IncludeDevices: def.IncludeDevices, ExcludeDevices: def.ExcludeDevices, ObfuscateNames: def.ObfuscateNames, Timeout: -1}
	if def.OnlyConfig {
		opts.Only = "CONFIG"
	}
	if withKey {
		sec, err := s.ReadSecret(in.SecretFile, in.SecretEnv)
		if err != nil {
			return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		opts.ObfuscationKey = strings.TrimSpace(sec.Reveal())
	}
	tmp, err := s.Host().CreateTemp(filepath.Dir(def.Path), ".export-*.part")
	if err != nil {
		return result.Result{}, fmt.Errorf("%w: cannot write beside %s: %v", ErrInvalidInput, def.Path, err)
	}
	defer tmp.Discard() // the final name is a hard link, so it survives; the temporary name goes
	h := sha256.New()
	meter := s.NewMeter("export", 0)
	n, _, err := s.API().Snapshots.Export(ctx, in.SnapshotID, opts, meter.Writer(io.MultiWriter(tmp, h)))
	meter.Done()
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return result.Result{}, fmt.Errorf("the export failed and no file was kept: %w", err)
	}
	if err := s.Host().Link(tmp.Name(), def.Path); err != nil {
		return result.Result{}, fmt.Errorf("%w: %s appeared while exporting or cannot be created: %v", ErrInvalidInput, def.Path, err)
	}
	ch.Applied = true
	ch.After = map[string]any{"path": def.Path, "bytes": n, "sha256": hex.EncodeToString(h.Sum(nil))}
	return result.Build(editSnapshotName, result.OK, fmt.Sprintf("Wrote snapshot %s to %s (%d bytes)", in.SnapshotID, def.Path, n), result.Deterministic, cx,
		result.Options{Omitted: selectedOmitted, Mode: mode, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"bytes": n, "sha256": hex.EncodeToString(h.Sum(nil))}), Limits: limits, NextActions: []string{"inspect-snapshots"}})
}

func snapshotImport(ctx context.Context, s session.Session, in editSnapshotInput) (result.Result, error) {
	if in.NetworkID == "" {
		return result.Result{}, fmt.Errorf("%w: import needs network_id", ErrInvalidInput)
	}
	if in.SnapshotID != "" {
		return result.Result{}, fmt.Errorf("%w: import creates a new snapshot; snapshot_id does not apply", ErrInvalidInput)
	}
	var def struct {
		Files                []string `json:"files"`
		ExcludeFailedDevices bool     `json:"exclude_failed_devices"`
		SkipProcessing       bool     `json:"skip_processing"`
		// MergeIntoLatest merges the ONE ZIP into the network's latest snapshot and creates a NEW snapshot (Forward: POST ...?action=merge): NONE, REPLACE_EXISTING or PRESERVE_EXISTING.
		MergeIntoLatest string `json:"merge_into_latest"`
	}
	if err := decodeDefinition(in.Definition, &def, "files (one or more .zip paths), exclude_failed_devices, merge_into_latest (NONE, REPLACE_EXISTING or PRESERVE_EXISTING: merge ONE zip into the network's latest snapshot)"); err != nil {
		return result.Result{}, err
	}
	if len(def.Files) == 0 {
		return result.Result{}, fmt.Errorf("%w: import needs definition.files", ErrInvalidInput)
	}
	// Refused rather than sent: Forward does not read the parameter the SDK sends (forward-go-sdk#54), so the upload would be processed anyway.
	if def.SkipProcessing {
		return result.Result{}, fmt.Errorf("%w: skip_processing cannot be sent to Forward yet, so the upload would be processed anyway; nothing was sent, leave it out", ErrInvalidInput)
	}
	if def.MergeIntoLatest != "" {
		return snapshotMergeImport(ctx, s, in, def.Files, def.MergeIntoLatest, def.ExcludeFailedDevices)
	}
	var total int64
	for _, f := range def.Files {
		st, err := s.Host().Stat(f)
		if err != nil || st.IsDir() {
			return result.Result{}, fmt.Errorf("%w: %s is not a readable file", ErrInvalidInput, f)
		}
		total += st.Size()
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	after := map[string]any{"files": def.Files, "bytes": total, "note": in.Note, "exclude_failed_devices": def.ExcludeFailedDevices}
	ch := result.Change{Action: "import_snapshot", Target: fmt.Sprintf("%d file(s) into network %s", len(def.Files), in.NetworkID), After: after, Reversible: true,
		Undo: "delete the new snapshot (edit-snapshot action delete, confirm = its id)"}
	limits := []string{"this adds a snapshot; it changes no existing one. Several files are merged into one snapshot", "the snapshot then processes in Forward: inspect-snapshots shows its state"}
	if l := largeUploadLimit(total); l != "" {
		limits = append(limits, l)
	}
	ev := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"action": "import", "mode": mode, "after": after}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, "editSnapshot", nil, d, "")}
	}
	if !in.Apply {
		return result.Build(editSnapshotName, result.OK, fmt.Sprintf("Dry run: would upload %d file(s) (%d bytes) as a new snapshot of network %s. Nothing was uploaded; run again with apply=true", len(def.Files), total, in.NetworkID), result.Deterministic, cx,
			result.Options{Mode: mode, Changes: []result.Change{ch}, Evidence: ev(nil), Limits: limits, NextActions: []string{"inspect-snapshots"}})
	}
	var files []domain.SnapshotUploadFile
	meter := s.NewMeter("import", total)
	for _, f := range def.Files {
		fh, err := s.Host().Open(f)
		if err != nil {
			return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		defer fh.Close()
		files = append(files, domain.SnapshotUploadFile{Name: filepath.Base(f), Reader: meter.Reader(fh)})
	}
	before := map[string]bool{}
	listedBefore := false
	if ex, lerr := s.Snapshots(ctx, in.NetworkID); lerr == nil {
		listedBefore = true
		for _, x := range ex {
			before[string(x.ID)] = true
		}
	}
	started := time.Now()
	snap, _, err := s.API().Snapshots.Upload(ctx, in.NetworkID, files, ports.SnapshotUploadOptions{Note: in.Note, ExcludeFailedDevices: def.ExcludeFailedDevices, Timeout: -1})
	meter.Done()
	took := time.Since(started).Round(time.Second)
	if err != nil {
		if !uploadOutcomeUnknown(err) {
			return result.Result{}, fmt.Errorf("the import failed, nothing is known to have been added (%d bytes, %s): %w", total, took, err)
		}
		// A gateway or client timeout on a large upload says nothing about whether Forward kept the file: look for the new snapshot
		// before reporting, and never invite a blind retry (it would add a duplicate).
		var found *domain.Snapshot
		if listedBefore { // with no list of the snapshots that existed, an old one cannot be told from the new one
			found = waitForNewSnapshot(ctx, s, in.NetworkID, before)
		}
		if found == nil {
			return result.NewUnknown(editSnapshotName, fmt.Sprintf("The upload ended with an error (%v) and no new snapshot has appeared yet; it may still have been accepted", err), modelport.SnapshotContext(in.NetworkID, nil),
				[]string{fmt.Sprintf("sent %d bytes in %s before the error; a 502/503/504 or a timeout does not mean Forward discarded the file", total, took),
					"do NOT retry yet: run inspect-snapshots for a new IMPORT snapshot (UNPACKING, PROCESSING or PROCESSED) first; a blind retry would add a duplicate",
					"for a file over about 100 MB, raise the client timeout (FORWARD_TIMEOUT=600s or more) and apply again only if no new snapshot appears"},
				result.Options{Mode: mode, NextActions: []string{"inspect-snapshots"}})
		}
		snap = found
		limits = append(limits, fmt.Sprintf("the upload call ended with an error (%v) after %s, but Forward had accepted the file: this snapshot appeared while the skill waited; it was not retried", err, took))
	}
	limits = append(limits, fmt.Sprintf("uploaded %d bytes in %s", total, took))
	if l := largeUploadLimit(total); l != "" {
		limits = append(limits, l)
	}
	ch.Applied = true
	ch.After = map[string]any{"snapshot_id": string(snap.ID), "state": snap.State}
	ch.Undo = fmt.Sprintf("delete snapshot %s (edit-snapshot action delete, confirm = %s)", snap.ID, snap.ID)
	return result.Build(editSnapshotName, result.OK, fmt.Sprintf("Imported %d file(s) as snapshot %s (state %s)", len(def.Files), snap.ID, snap.State), result.Deterministic, modelport.SnapshotContext(in.NetworkID, snap),
		result.Options{Mode: mode, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"snapshot_id": string(snap.ID), "state": snap.State}), Limits: limits, NextActions: []string{"inspect-snapshots"}})
}

// importPollEvery and importPollFor bound the wait for a snapshot after an upload that ended in an ambiguous error (variables so a test can shorten them).
var (
	importPollEvery = 5 * time.Second
	importPollFor   = 90 * time.Second
)

// importWait is how long to wait for a new snapshot after an ambiguous upload error: FORWARD_IMPORT_WAIT (a Go duration such as 20s;
// 0 does not wait) when set and valid, else importPollFor.
func importWait(s session.Session) time.Duration {
	if v := strings.TrimSpace(hostEnv(s, "FORWARD_IMPORT_WAIT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			return d
		}
	}
	return importPollFor
}

// uploadOutcomeUnknown says whether an upload error leaves open that Forward kept the file: a gateway error or a timeout.
func uploadOutcomeUnknown(err error) bool {
	var er *ports.ErrorResponse
	if errors.As(err, &er) && er.Response != nil {
		switch er.Response.StatusCode {
		case 408, 502, 503, 504:
			return true
		}
		return false
	}
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || (errors.As(err, &ne) && ne.Timeout())
}

// waitForNewSnapshot polls the network's snapshots for one that was not there before the upload.
func waitForNewSnapshot(ctx context.Context, s session.Session, networkID string, before map[string]bool) *domain.Snapshot {
	wait := importWait(s)
	if wait <= 0 {
		return nil
	}
	deadline := time.Now().Add(wait)
	for {
		if list, err := s.Snapshots(ctx, networkID); err == nil {
			for i := range list {
				if !before[string(list[i].ID)] && !list[i].Predicted() { // a Predict run finishing meanwhile is not the import
					return &list[i]
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil
		}
		time.Sleep(importPollEvery)
	}
}

// snapshotMergeImport is import with merge_into_latest: ONE snapshot ZIP is merged with the network's latest snapshot and Forward creates a NEW snapshot (it never overwrites). With NONE Forward answers
// 409 and creates nothing when a device is in both, naming them; with REPLACE_EXISTING the ZIP's data wins for a device in both, with PRESERVE_EXISTING the network's does (locations and tags follow). A
// full snapshot of a workspace collides with its parent on synthetic objects (400): export only the devices the parent lacks. Source-read (SDK v0.8.59, tested with fakes), not run live.
func snapshotMergeImport(ctx context.Context, s session.Session, in editSnapshotInput, files []string, mergeType string, excludeFailed bool) (result.Result, error) {
	var mt domain.SnapshotMergeType
	switch mergeType {
	case "NONE":
		mt = domain.SnapshotMergeNone
	case "REPLACE_EXISTING":
		mt = domain.SnapshotMergeReplaceExisting
	case "PRESERVE_EXISTING":
		mt = domain.SnapshotMergePreserveExisting
	default:
		return result.Result{}, fmt.Errorf("%w: merge_into_latest is NONE, REPLACE_EXISTING or PRESERVE_EXISTING", ErrInvalidInput)
	}
	if len(files) != 1 {
		return result.Result{}, fmt.Errorf("%w: merge_into_latest takes exactly ONE zip in definition.files (Forward's merge route takes one file); to combine several, import them together first", ErrInvalidInput)
	}
	if excludeFailed {
		return result.Result{}, fmt.Errorf("%w: exclude_failed_devices does not apply to merge_into_latest (the merge route has no such option)", ErrInvalidInput)
	}
	st, err := s.Host().Stat(files[0])
	if err != nil || st.IsDir() {
		return result.Result{}, fmt.Errorf("%w: %s is not a readable file", ErrInvalidInput, files[0])
	}
	if st.Size() == 0 {
		return result.Result{}, fmt.Errorf("%w: %s is empty", ErrInvalidInput, files[0])
	}
	cx := result.Context{NetworkID: in.NetworkID, State: "current"}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	// the snapshot the merge would start from: the newest PROCESSED snapshot that is not a prediction (what Forward's own "latest processed" is; whether the merge uses exactly that is Forward's decision)
	existing, lerr := s.Snapshots(ctx, in.NetworkID)
	listed := lerr == nil
	before := map[string]bool{}
	for i := range existing {
		before[string(existing[i].ID)] = true
	}
	var latest *domain.Snapshot
	if listed {
		for i := range existing {
			if !existing[i].Predicted() && existing[i].State == "PROCESSED" && !existing[i].IsDraft {
				latest = &existing[i]
				break
			}
		}
	}
	after := map[string]any{"file": files[0], "bytes": st.Size(), "note": in.Note, "merge_type": mergeType}
	if latest != nil {
		after["latest_processed_snapshot"] = string(latest.ID)
	}
	ch := result.Change{Action: "merge_snapshot_into_latest", Target: fmt.Sprintf("%s into the latest snapshot of network %s (%s)", filepath.Base(files[0]), in.NetworkID, mergeType), After: after, Reversible: true,
		Undo: "delete the new snapshot once it has processed (edit-snapshot action delete, confirm = its id; a snapshot that is still processing cannot be deleted); the snapshots that existed are not changed. Whether the merge also moves device locations or tags in the network, which deleting the snapshot would not undo, is not verified"}
	limits := []string{
		"the merge creates a NEW snapshot from the ZIP and the network's latest snapshot; no existing snapshot is changed or overwritten",
		mergeLimit(mergeType),
		"the ZIP's contents are not read here: which devices conflict is not known until Forward answers, and a full workspace snapshot collides with its parent on synthetic objects (L3 VPN, L2 VPN, intranet nodes, WAN circuits, encryptors, the internet node) with a 400; export only the devices the parent lacks to avoid that (see reference/transfer.md)",
		"the merged snapshot carries device data, not collection sources: the network cannot collect those devices until their sources exist there",
		"Forward can ACCEPT a merge (202, a new snapshot in state UNPACKING) and the new snapshot can still end FAILED at its creation stage with no stored reason: read inspect-snapshots (or fwdctl wait snapshot) after the apply before relying on it. A field test on one 26.11.1-01 tenant failed this way for every merge tried (a 371-device zip, and three single-device zips, into a workspace) although the same zip imported on its own processed fine; a merge into the latest snapshot has not completed successfully live on that build, and the cause is not known",
		"read from Forward's source and the SDK (v0.8.59, tested with fakes); a successful merge has not been seen live by this skill",
	}
	switch {
	case !listed:
		limits = append(limits, "the network's snapshots could not be listed ("+lerr.Error()+"), so the snapshot the merge would start from is not shown")
	case latest == nil:
		limits = append(limits, "no processed, non-predicted snapshot was found in the listing: with no snapshot to merge with, Forward decides what happens")
	default:
		limits = append(limits, "latest_processed_snapshot is the newest processed snapshot that is not a prediction; whether the merge uses exactly that one is Forward's decision")
	}
	if l := largeUploadLimit(st.Size()); l != "" {
		limits = append(limits, l)
	}
	ev := func(extra map[string]any) []result.Evidence {
		d := map[string]any{"action": "import", "mode": mode, "after": after}
		for k, v := range extra {
			d[k] = v
		}
		return []result.Evidence{result.NewEvidence(result.EvState, "editSnapshot", nil, d, "")}
	}
	if !in.Apply {
		return result.Build(editSnapshotName, result.OK, fmt.Sprintf("Dry run: would merge %s (%d bytes) into the latest snapshot of network %s as a NEW snapshot (%s). Nothing was uploaded%s; run again with apply=true", filepath.Base(files[0]), st.Size(), in.NetworkID, mergeType, map[bool]string{true: " and the ZIP was not read, so conflicts are not known: with NONE Forward refuses if any device is in both, and with no conflict it merges", false: ""}[mergeType == "NONE"]), result.Deterministic, cx,
			result.Options{Mode: mode, Changes: []result.Change{ch}, Evidence: ev(nil), Limits: limits, NextActions: []string{"inspect-snapshots", "inspect-inventory"}})
	}
	fh, err := s.Host().Open(files[0])
	if err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	defer fh.Close()
	meter := s.NewMeter("merge", st.Size())
	started := time.Now()
	res, _, err := s.API().Snapshots.MergeIntoLatest(ctx, in.NetworkID, domain.SnapshotUploadFile{Name: filepath.Base(files[0]), Reader: meter.Reader(fh)}, domain.SnapshotMergeOptions{Note: in.Note, MergeType: mt, Timeout: -1})
	meter.Done()
	took := time.Since(started).Round(time.Second)
	if err != nil {
		var er *ports.ErrorResponse
		if errors.Is(err, domain.ErrSnapshotMergeConflict) && errors.As(err, &er) {
			names := er.ConflictDevices
			shown, cutNames := result.Cap(names, 100, "conflicting devices", "the total is complete; list the rest by comparing the two device lists (inspect-inventory kind devices)")
			if len(names) == 0 {
				return result.Result{}, fmt.Errorf("Forward answered 409 (conflict) without naming devices; nothing is known to have been created: %w", err)
			}
			return result.Build(editSnapshotName, result.Failed, fmt.Sprintf("Forward refused the merge: %d device(s) are in both the ZIP and the latest snapshot, and merge_into_latest is NONE. Nothing was created", len(names)), result.Deterministic, cx,
				result.Options{Mode: mode, Omitted: cutNames, Limits: append(limits, "nothing was uploaded into the network: a refused NONE merge creates no snapshot", "choose PRESERVE_EXISTING (keep the network's data for those devices) or REPLACE_EXISTING (the ZIP's data wins), or drop those devices from the export"),
					Evidence: ev(map[string]any{"conflicting_devices": shown, "conflicting_devices_total": len(names), "intended": after}), NextActions: []string{"inspect-snapshots"}})
		}
		accepted := res != nil // the SDK returns a result with an error when Forward answered 202 but gave no snapshot id
		if !accepted && !uploadOutcomeUnknown(err) {
			return result.Result{}, fmt.Errorf("the merge failed, nothing is known to have been created (%d bytes, %s): %w", st.Size(), took, err)
		}
		var found *domain.Snapshot
		if listed {
			found = waitForNewSnapshot(ctx, s, in.NetworkID, before)
		}
		if found == nil {
			why := "the upload ended with an error (" + err.Error() + ") and no new snapshot has appeared yet; it may still have been accepted"
			if accepted {
				why = "Forward accepted the merge (202) but gave no snapshot id (" + err.Error() + ") and no new snapshot has appeared yet"
			}
			notes := []string{"do NOT retry yet: run inspect-snapshots for a new snapshot (UNPACKING, PROCESSING or PROCESSED) first; a blind retry would add a duplicate merge", "for a large file raise the client timeout (FORWARD_TIMEOUT=600s or more); a 503 can also be Forward refusing for low disk or backup space, in which case nothing was created"}
			if !listed {
				notes = append(notes, "the network's snapshots could not be listed before the upload, so a new snapshot cannot be told from an old one: check inspect-snapshots by hand")
			}
			return result.NewUnknown(editSnapshotName, "The merge: "+why, modelport.SnapshotContext(in.NetworkID, nil), notes, result.Options{Mode: mode, NextActions: []string{"inspect-snapshots"}})
		}
		res = &domain.SnapshotMergeResult{Snapshot: found, ID: domain.Identifier(found.ID)}
		limits = append(limits, fmt.Sprintf("the upload call ended with an error (%v) after %s, but Forward had accepted the file: this snapshot appeared while the skill waited; it was not retried", err, took))
	}
	id := string(res.ID)
	state := ""
	if res.Snapshot != nil {
		state = res.Snapshot.State
		if id == "" {
			id = string(res.Snapshot.ID)
		}
	}
	ch.Applied = true
	ch.After = map[string]any{"snapshot_id": id, "state": state, "merge_type": mergeType}
	ch.Undo = fmt.Sprintf("delete snapshot %s (edit-snapshot action delete, confirm = %s)", id, id)
	limits = append(limits, fmt.Sprintf("uploaded %d bytes in %s; the new snapshot then processes in Forward: inspect-snapshots shows its state", st.Size(), took))
	limits = append(limits, "the merge was ACCEPTED: this does not say the new snapshot will process. Check inspect-snapshots (or fwdctl wait snapshot) until it is PROCESSED; a merged snapshot has ended FAILED at creation on a 26.11.1-01 tenant")
	return result.Build(editSnapshotName, result.OK, fmt.Sprintf("Merged %s into the latest snapshot as new snapshot %s (state %s, %s): accepted, not yet processed", filepath.Base(files[0]), id, state, mergeType), result.Deterministic, cx,
		result.Options{Mode: mode, Changes: []result.Change{ch}, Evidence: ev(map[string]any{"snapshot_id": id, "state": state}), Limits: limits, NextActions: []string{"inspect-snapshots", "inspect-inventory"}})
}

func mergeLimit(mergeType string) string {
	switch mergeType {
	case "REPLACE_EXISTING":
		return "REPLACE_EXISTING: for a device in both, the ZIP's data replaces the network's in the new snapshot (Forward's source says locations and tags follow the ZIP)"
	case "PRESERVE_EXISTING":
		return "PRESERVE_EXISTING: for a device in both, the network's own data is kept in the new snapshot"
	}
	return "NONE: Forward refuses with a 409 naming the devices when any device is in both, and creates nothing; with no conflict the merge goes ahead and creates the snapshot"
}

// largeUploadLimit warns, before and after an upload over about 100 MB, that the response can be cut off while Forward keeps the
// file: by this client's HTTP timeout (FORWARD_TIMEOUT raises it) or by a gateway in front of Forward (a 504, which no client
// setting changes; a peer's 522 MB import ended so after 5m34s and the snapshot was there). The skill then waits for the new
// snapshot rather than retrying.
func largeUploadLimit(total int64) string {
	if total <= 100<<20 {
		return ""
	}
	return fmt.Sprintf("a large upload (%d MB): the response can be cut off while Forward keeps the file, by this client's HTTP timeout (default 120 s; set FORWARD_TIMEOUT=600s or more before applying, about 1 s per MB is safe) or by a gateway in front of Forward (a 502/504, which no client setting changes). Either way the skill then waits for the new snapshot instead of retrying: do not apply again until inspect-snapshots shows none appeared", total>>20)
}
