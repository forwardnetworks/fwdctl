package skills

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const (
	defaultFailureRows = 50
	maxFailureRows     = 200
)

// failedDevicesQuery lists the devices that did not collect or did not process, with the error Forward recorded and the platform
// (a device that failed before it could be identified has a null platform).
const failedDevicesQuery = `stage(r) =
  when r is
    collectionFailed(e) -> "collection";
    processingFailed(e) -> "processing";
    completed -> "";

reason(r) =
  when r is
    collectionFailed(e) -> toString(e);
    processingFailed(e) -> toString(e);
    completed -> "";

foreach device in network.devices
let result = device.snapshotInfo.result
where stage(result) != ""
select {
  device: device.name,
  stage: stage(result),
  reason: reason(result),
  vendor: device.platform.vendor,
  os: device.platform.os,
  osVersion: device.platform.osVersion,
  model: device.platform.model,
  collectionIp: device.snapshotInfo.collectionIp
}`

// completedDevicesQuery lists the devices that completed collection and processing in a snapshot: the check for "when did this device last collect".
const completedDevicesQuery = `completed(r) =
  when r is
    collectionFailed(e) -> false;
    processingFailed(e) -> false;
    completed -> true;

foreach device in network.devices
where completed(device.snapshotInfo.result)
select { device: device.name }`

// maxLastCollectedSnapshots is how many earlier processed snapshots are read to find when a failed device last collected.
const maxLastCollectedSnapshots = 5

// addLastCollected sets, on each failed-device row, the newest earlier processed snapshot in which the device completed (up to maxLastCollectedSnapshots are read, newest first). A device that completed in none of them says so, which
// is not proof it never collected.
func addLastCollected(ctx context.Context, s session.Session, networkID, currentSnapshot string, kept []map[string]any, limits *[]string) {
	if len(kept) == 0 || currentSnapshot == "" {
		return
	}
	snaps, err := s.Snapshots(ctx, networkID)
	if err != nil {
		*limits = append(*limits, "the earlier snapshots could not be listed ("+err.Error()+"), so when each failed device last collected is not shown")
		return
	}
	var earlier []domain.Snapshot
	for _, sn := range snaps {
		if string(sn.ID) != currentSnapshot && session.IsReady(&sn) && !sn.IsPredicted && !sn.IsDraft {
			earlier = append(earlier, sn)
		}
	}
	// only snapshots older than the current one
	var cur domain.Snapshot
	for _, sn := range snaps {
		if string(sn.ID) == currentSnapshot {
			cur = sn
		}
	}
	older := earlier[:0:0]
	for _, sn := range earlier {
		if snapCreated(cur) == "" || snapCreated(sn) < snapCreated(cur) {
			older = append(older, sn)
		}
	}
	sort.SliceStable(older, func(i, j int) bool { return snapCreated(older[i]) > snapCreated(older[j]) })
	older, _ = result.CapRow(older, maxLastCollectedSnapshots)
	if len(older) == 0 {
		*limits = append(*limits, "there is no earlier processed snapshot, so when each failed device last collected is not shown")
		return
	}
	pending := map[string]map[string]any{}
	for _, r := range kept {
		pending[str(r["device"])] = r
	}
	read := 0
	for _, sn := range older {
		if len(pending) == 0 {
			break
		}
		rows, _, _, qerr := s.RunNQEAll(ctx, networkID, string(sn.ID), completedDevicesQuery, maxModelRows)
		if qerr != nil {
			*limits = append(*limits, fmt.Sprintf("snapshot %s could not be read for the last-collected check (%v)", sn.ID, qerr))
			continue
		}
		read++
		for _, row := range rows {
			if r, ok := pending[str(row["device"])]; ok {
				r["last_collected_snapshot"] = string(sn.ID)
				if at := snapCreated(sn); at != "" {
					r["last_collected_at"] = at
				}
				delete(pending, str(row["device"]))
			}
		}
	}
	for _, r := range pending {
		r["last_collected_snapshot"] = nil
	}
	*limits = append(*limits, fmt.Sprintf("last_collected_snapshot is the newest of the %d earlier processed snapshots read (at most %d) in which the device completed; null means it did not complete in any of them, which is not proof it never collected", read, maxLastCollectedSnapshots))
}

// failureType strips the enum prefix NQE prints ("DeviceCollectionError.TIMEOUT" is TIMEOUT).
func failureType(reason string) string {
	if i := strings.LastIndexByte(reason, '.'); i >= 0 {
		return reason[i+1:]
	}
	return reason
}

// firstLine is the head of a stack trace: the exception class and message, without the frames.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// failureDevices is view devices: which devices failed, why, and (for processing failures, when the caller may read them) Forward's
// exception for them. It filters by category (credentials, network_path, device_session, unclassified, processing), type or device.
func failureDevices(ctx context.Context, s session.Session, in collectionInput, cx result.Context) (result.Result, error) {
	sid := cx.SnapshotID
	rows, _, trunc, err := s.RunNQEAll(ctx, in.NetworkID, modelport.SnapshotID(cx), failedDevicesQuery, maxModelRows)
	if err != nil {
		return result.Result{}, err
	}
	var limits []string
	if trunc {
		limits = append(limits, fmt.Sprintf("the device read hit its %d-row bound", maxModelRows))
	}
	byType, byCategory := map[string]int{}, map[string]int{}
	var kept []map[string]any
	processingKept := 0
	for _, r := range rows {
		typ := failureType(str(r["reason"]))
		cat := "processing"
		if str(r["stage"]) == "collection" {
			cat = model.FailureCategory(typ)
		}
		byType[typ]++
		byCategory[cat]++
		if (in.Failure != "" && !strings.EqualFold(cat, in.Failure) && !strings.EqualFold(typ, in.Failure)) ||
			(in.Device != "" && !strings.Contains(strings.ToLower(str(r["device"])), strings.ToLower(in.Device))) {
			continue
		}
		if cat == "processing" {
			processingKept++
		}
		kept = append(kept, map[string]any{"device": r["device"], "stage": r["stage"], "category": cat, "type": typ, "vendor": r["vendor"], "os": r["os"],
			"os_version": r["osVersion"], "model": r["model"], "collection_ip": r["collectionIp"]})
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if a, b := str(kept[i]["type"]), str(kept[j]["type"]); a != b {
			return a < b
		}
		return str(kept[i]["device"]) < str(kept[j]["device"])
	})
	byPlatform, ulimits := explainUnsupported(ctx, s, in.NetworkID, kept)
	limits = append(limits, ulimits...)
	addLastCollected(ctx, s, in.NetworkID, modelport.SnapshotID(cx), kept, &limits)
	// the metrics count every failed device; the model lists only devices Forward built a record for
	m, merr := s.SnapshotMetrics(ctx, modelport.SnapshotID(cx))
	want := -1
	if merr == nil {
		want = sum(m.CollectionFailures) + sum(m.ProcessingFailures)
		if want != len(rows) {
			limits = append(limits, fmt.Sprintf("the snapshot's metrics count %d failed device(s) but the device model lists %d; a device that failed before Forward could record it is in the count only, so the difference is not named here", want, len(rows)))
		}
	}
	if len(rows) == 0 {
		if want == 0 && m.SuccessfulDevices > 0 {
			return result.Build(collectionFailureName, result.OK, fmt.Sprintf("No device failed: the device model lists none and the snapshot's metrics count none (%d collected)", m.SuccessfulDevices),
				result.Deterministic, cx, result.Options{Limits: limits, Evidence: []result.Evidence{result.NewEvidence(result.EvCollection, "runNqeQuery", sid, map[string]any{"total_failed": 0, "successful_devices": m.SuccessfulDevices}, "")}})
		}
		limits = append(limits, "the device model lists no failed device, and the metrics do not confirm none failed; this is not proof every device collected (see the summary view)")
		return result.NewUnknown(collectionFailureName, "No device in the model is recorded as failed", cx, limits, result.Options{NextActions: []string{"inspect-collection"}})
	}
	var omitted []result.Omission
	finding := fmt.Sprintf("%d device(s) failed (%s)", len(rows), typesText(byType))
	if in.Failure != "" || in.Device != "" {
		finding = fmt.Sprintf("%d of %d failed device(s) match the filter", len(kept), len(rows))
	}
	if len(byPlatform) > 0 {
		finding += "; " + platformsText(byPlatform) + " unsupported device type"
	}
	detail := map[string]any{"total_failed": len(rows), "by_type": byType, "by_category": byCategory, "matching": len(kept), "offset": in.Offset}
	if len(byPlatform) > 0 {
		detail["by_platform"] = byPlatform
	}
	rowsDefault := defaultFailureRows
	if in.Failure != "" { // a filtered list is read whole by default
		rowsDefault = maxFailureRows
	}
	win, wl, ok := window(kept, in.Limit, in.Offset, rowsDefault, maxFailureRows, "failed devices")
	if ok {
		detail["devices"] = win
		omitted = append(omitted, wl...)
	} else if len(kept) > 0 {
		return result.NewUnknown(collectionFailureName, fmt.Sprintf("Offset %d is beyond the %d matching devices", in.Offset, len(kept)), cx, []string{"offset is past the end of the list"}, result.Options{})
	}
	// Forward's exception for each processing failure type: the device names and the head of its stack trace (the parser's message)
	if processingKept > 0 {
		exc, readable, eerr := s.SnapshotExceptions(ctx, modelport.SnapshotID(cx))
		switch {
		case eerr != nil:
			return result.Result{}, eerr
		case !readable:
			limits = append(limits, "the exception message for processing failures was not read (it needs the DEBUG_SNAPSHOTS permission the caller lacks)")
		default:
			var cited []map[string]any
			for _, e := range exc {
				if f := in.Failure; f != "" && !strings.EqualFold(f, "processing") && !strings.Contains(strings.ToUpper(e.Type), strings.ToUpper(f)) {
					continue
				}
				devs, devsTotal := result.CapRow(e.Devices, 25)
				cited = append(cited, map[string]any{"type": e.Type, "occurrences": e.Occurrences, "devices": devs, "devices_total": devsTotal, "message": firstLine(e.StackTrace)})
			}
			sort.SliceStable(cited, func(i, j int) bool { return cited[i]["occurrences"].(int) > cited[j]["occurrences"].(int) })
			var capped []result.Omission
			cited, capped = result.Cap(cited, 10, "kinds of exception", "the 10 most frequent are cited")
			omitted = append(omitted, capped...)
			if len(cited) == 0 {
				msg := "Forward's exception list holds no record for these processing failures, so no exception message, class or line exists to read"
				if byType["PARSER_EXCEPTION"] > 0 {
					msg += ". That is expected: Forward marks a supported device PARSER_EXCEPTION whenever it fails to process, even when it stored no exception"
				}
				if byType["LICENSE_EXHAUSTED"] > 0 {
					msg += ". LICENSE_EXHAUSTED is a licence limit, not a parse problem: the devices past the licence were not processed"
				}
				limits = append(limits, msg+". The failed devices come from the device model; collectionError on a device is sometimes the root cause (see their category), and the raw files are in inspect-device-files")
				break
			}
			detail["exceptions"] = cited
			limits = append(limits, "exceptions name the device and the exception class and message; Forward's API gives no line or file region of the device's raw config for a parser exception, so read the device's files with inspect-device-files")
		}
	}
	limits = append(limits, "category groups the error type: credentials, network_path, device_session, unclassified (collection), processing (parse or model). Failed devices are read from the snapshot's device model")
	return result.Build(collectionFailureName, result.Failed, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted,
		NextActions: []string{"inspect-device-files", "inspect-collection"},
		Evidence:    []result.Evidence{result.NewEvidence(result.EvCollection, "runNqeQuery", sid, detail, finding)}})
}

// unmodelledNeighbors is view neighbors: the neighbours Forward sees (CDP, LLDP, iBGP, OSPF) but does not model, each marked when a
// modelled device peers with it over BGP, which is how an unmodelled upstream shows up.
func unmodelledNeighbors(ctx context.Context, s session.Session, in collectionInput, cx result.Context) (result.Result, error) {
	missing, err := s.MissingDevices(ctx, in.NetworkID, modelport.SnapshotID(cx))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr == nil {
			// a timeout against Forward, not a cancelled request: this one call can take minutes on a very large network, raise FORWARD_TIMEOUT rather than retry blind
			return result.Result{}, fmt.Errorf("reading unmodelled neighbours failed (it is one REST call with no paging; on a large network it can run past the HTTP timeout): %w; FORWARD_TIMEOUT=10m raises the per-call limit", err)
		}
		return result.Result{}, err
	}
	if len(missing) == 0 {
		return result.NewUnknown(collectionFailureName, "Forward lists no unmodelled neighbour", cx,
			[]string{"an empty list is what Forward returned for this snapshot; it does not prove nothing is missing beyond what its neighbours advertise"}, result.Options{})
	}
	var limits []string
	byAddr, byName := map[string][]map[string]any{}, map[string][]map[string]any{}
	bgp, _, trunc, err := s.RunNQEAll(ctx, in.NetworkID, modelport.SnapshotID(cx), bgpNeighborQuery, maxModelRows)
	bgpKnown := err == nil
	if err != nil {
		limits = append(limits, "bgp_peer could not be derived (the BGP neighbors could not be read: "+err.Error()+"), so it is null")
	} else if trunc {
		bgpKnown = false
		limits = append(limits, "bgp_peer could not be derived: the BGP neighbor read hit its row bound, so it is null")
	}
	for _, r := range bgp {
		p := map[string]any{"device": r["device"], "vrf": r["vrf"], "peer_as": r["peerAS"], "state": r["state"]}
		byAddr[str(r["peer"])] = append(byAddr[str(r["peer"])], p)
		if n := str(r["peerDevice"]); n != "" {
			byName[n] = append(byName[n], p)
		}
	}
	rows := make([]map[string]any, 0, len(missing))
	peers := 0
	for _, d := range missing {
		row := map[string]any{"name": d.Name, "vendor": d.Vendor, "type": d.Type, "discovery_method": d.DiscoveryMethod, "ip_addresses": d.IPAddresses, "seen_by": d.Neighbors, "bgp_peer": nil}
		if bgpKnown {
			sessions := append([]map[string]any{}, byName[d.Name]...)
			for _, ip := range d.IPAddresses {
				sessions = append(sessions, byAddr[ip]...)
			}
			row["bgp_peer"] = len(sessions) > 0
			if len(sessions) > 0 {
				peers++
				row["bgp_sessions"] = sessions
			}
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i]["bgp_peer"] == true, rows[j]["bgp_peer"] == true
		return a && !b
	})
	win, wl, ok := window(rows, in.Limit, in.Offset, defaultFailureRows, maxFailureRows, "unmodelled neighbours")
	if !ok {
		return result.NewUnknown(collectionFailureName, fmt.Sprintf("Offset %d is beyond the %d neighbours", in.Offset, len(rows)), cx, []string{"offset is past the end of the list"}, result.Options{})
	}
	limits = append(limits, "BGP peers come first; bgp_peer matches a neighbour's name or addresses to a modelled device's BGP neighbor address, so a peer reached by an address Forward did not list is not matched. A peer that is unmodelled is usually the upstream or edge")
	finding := fmt.Sprintf("%d neighbour device(s) are seen but not modelled; %d of them are BGP peers of a modelled device", len(missing), peers)
	if !bgpKnown {
		finding = fmt.Sprintf("%d neighbour device(s) are seen but not modelled; whether they are BGP peers could not be derived", len(missing))
	}
	d := map[string]any{"total": len(missing), "bgp_peers": peers, "offset": in.Offset, "neighbors": win}
	return result.Build(collectionFailureName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: wl,
		NextActions: []string{"inspect-bgp-neighbors", "plan-synthetic-device"},
		Evidence:    []result.Evidence{result.NewEvidence(result.EvCollection, "getMissingDevices", cx.SnapshotID, d, finding)}})
}

const (
	maxLogBytes     = 512 << 10
	maxLogScanBytes = 64 << 20
	defaultLogLines = 100
	maxLogLines     = 500
)

// deviceLog is view logs: a window of one device's collection log at or above a level (default WARN).
func deviceLog(ctx context.Context, s session.Session, in collectionInput, cx result.Context) (result.Result, error) {
	level := strings.ToUpper(in.Failure)
	if level == "" {
		level = "WARN"
	}
	switch level {
	case "TRACE", "DEBUG", "INFO", "WARN", "ERROR":
	default:
		return result.Result{}, fmt.Errorf("%w: for view logs, failure is the minimum log level: TRACE, DEBUG, INFO, WARN or ERROR", ErrInvalidInput)
	}
	if strings.TrimSpace(in.Device) == "" {
		return result.Result{}, fmt.Errorf("%w: view logs needs device (the name the device was collected under)", ErrInvalidInput)
	}
	scan, err := s.SnapshotLogScan(ctx, modelport.SnapshotID(cx), in.Device, level, maxLogBytes, maxLogScanBytes)
	if session.NotFound(err) || session.NotAcceptable(err) {
		return result.NewUnknown(collectionFailureName, "Forward holds no collection log for this snapshot", cx,
			[]string{"Forward answered 404 or 406 for the log: an imported, forked or reprocessed snapshot keeps no collection log (a 406 is Forward refusing its own JSON error page for a text request, so the real cause is not stated); nothing was read. The log of the snapshot that was collected is the one to ask for"}, result.Options{NextActions: []string{"inspect-snapshots"}})
	}
	if err != nil {
		return result.Result{}, err
	}
	text, trunc := strings.TrimRight(scan.Head, "\n"), scan.HeadTruncated
	if text == "" {
		return result.NewUnknown(collectionFailureName, fmt.Sprintf("No %s-or-higher log lines for %s", level, in.Device), cx,
			[]string{"the log is empty at this level, or the device name is not the one it was collected under (Forward matches the requested name exactly): that is not proof the collection was clean. Try failure INFO, or find the name with view devices or slow"}, result.Options{})
	}
	lines := strings.Split(text, "\n")
	win, wl, ok := window(lines, in.Limit, in.Offset, defaultLogLines, maxLogLines, "log lines")
	if !ok {
		return result.NewUnknown(collectionFailureName, fmt.Sprintf("Offset %d is beyond the %d log lines read", in.Offset, len(lines)), cx, []string{"offset is past the end of the log read"}, result.Options{})
	}
	var limits []string
	if trunc {
		limits = append(limits, fmt.Sprintf("the log was cut at %d KiB; later lines were not read", maxLogBytes>>10))
	}
	limits = append(limits, "log lines are Forward's own collection log for this device at "+level+" and above; they can quote commands and device output, so do not paste them into an issue or a public place")
	finding := fmt.Sprintf("%d %s-or-higher log line(s) for %s", len(lines), level, in.Device)
	d := map[string]any{"device": in.Device, "level": level, "lines_read": len(lines), "offset": in.Offset, "lines": win}
	// what only the whole log shows: its length, its last line and time, and any line that says the device was cancelled or timed out
	d["log"] = map[string]any{"lines_in_log": scan.Lines, "first_line": scan.First, "last_line": scan.Last, "last_lines": scan.Tail, "cancel_or_timeout_lines": scan.Marks}
	if scan.BlockedCount > 0 {
		d["log"].(map[string]any)["forbidden_command_lines"] = scan.Blocked
		d["log"].(map[string]any)["forbidden_command_line_count"] = scan.BlockedCount
		finding += fmt.Sprintf("; %d line(s) say a command was refused as forbidden (a disabled command, not sent to the device)", scan.BlockedCount)
		limits = append(limits, "forbidden_command_lines are the lines that name a command in the list of forbidden commands (an edit-platform disable_commands entry): per the collector source such a command returns an empty result and is never sent to the device; the wording is read from that source, not seen on a live Forward. They are matched at the level you asked for or above (the source logs them at ERROR), so the default WARN shows them")
	}
	if scan.StreamCut {
		limits = append(limits, fmt.Sprintf("the log is longer than %d MiB, so last_line is where the scan stopped, not the end of the log", maxLogScanBytes>>20))
	}
	limits = append(limits, "log.last_line and its time (the line's first token) say where the device's log ends; a log that ends mid-work with no line about cancelling or timing out is not proof the device hung. At level WARN the last line is the last WARN, so give failure INFO to see the real end. cancel_or_timeout_lines are the first lines that mention it (Forward's own wording is not documented)")
	return result.Build(collectionFailureName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: wl,
		NextActions: []string{"inspect-device-files", "inspect-collection"},
		Evidence:    []result.Evidence{result.NewEvidence(result.EvCollection, "getSnapshotLogs", cx.SnapshotID, d, finding)}})
}

// noneIsNil maps Forward's "NONE" (no error) and "" to nil.
func noneIsNil(e string) any {
	if e == "" || strings.EqualFold(e, "NONE") {
		return nil
	}
	return e
}

// collectorExceptions is view exceptions: the exceptions the collectors hit while collecting the snapshot (deduplicated by Forward), each with the head of its stack trace, how many
// times it happened, and which devices (or cloud accounts) it happened on. It is where an error a collector ignored (a quota call that returned 400, a permission that was missing)
// shows up even though the collection finished and the account reads as collected.
func collectorExceptions(ctx context.Context, s session.Session, in collectionInput, cx result.Context) (result.Result, error) {
	lim := int32(200)
	occ := int32(50)
	ex, _, err := s.API().Snapshots.CollectionExceptions(ctx, modelport.SnapshotID(cx), domain.CollectionExceptionOptions{Limit: &lim, OccurrencesLimit: &occ})
	if err != nil {
		if dr, ok := denialResult(collectionFailureName, err, cx, "read the collectors' exceptions"); ok {
			return dr, nil
		}
		return result.Result{}, err
	}
	var rows []map[string]any
	for _, e := range ex.Exceptions {
		devs := map[string]int{}
		for _, o := range e.Occurrences {
			if o.DeviceName != "" {
				devs[o.DeviceName]++
			}
		}
		if in.Device != "" {
			hit := false
			for d := range devs {
				if strings.Contains(strings.ToLower(d), strings.ToLower(in.Device)) {
					hit = true
				}
			}
			if !hit {
				continue
			}
		}
		names := make([]string, 0, len(devs))
		for d := range devs {
			names = append(names, d)
		}
		sort.Strings(names)
		names, namesTotal := result.CapRow(names, 25)
		row := map[string]any{"message": firstLine(e.StackTrace), "occurrences": e.TotalOccurrences, "devices": names, "devices_total": namesTotal}
		if e.CollectorVersion != "" {
			row["collector_version"] = e.CollectorVersion
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i]["occurrences"].(int) > rows[j]["occurrences"].(int) })
	limits := []string{"these are the exceptions the collectors logged while collecting this snapshot, deduplicated by Forward; a collection can finish, and an account read as collected, with some of them in the log (an ignored warning from one API call, for example). The message is the first line of the stack trace; it can quote what the collector was doing, so keep it out of public places",
		"reading them needs the permission to view collector exceptions (a network administrator)"}
	if ex.Total > len(ex.Exceptions) {
		limits = append(limits, fmt.Sprintf("%d distinct exceptions exist; the first %d are read", ex.Total, len(ex.Exceptions)))
	}
	if len(rows) == 0 {
		if in.Device != "" {
			return result.NewUnknown(collectionFailureName, fmt.Sprintf("No collector exception names a device or account containing %q", in.Device), cx,
				append(limits, fmt.Sprintf("%d distinct exception(s) exist in all", ex.Total)), result.Options{})
		}
		return result.Build(collectionFailureName, result.OK, "The collectors logged no exception for this snapshot", result.Deterministic, cx, result.Options{Limits: limits,
			Evidence: []result.Evidence{result.NewEvidence(result.EvCollection, "collectionExceptions", cx.SnapshotID, map[string]any{"total": ex.Total, "exceptions": []any{}}, "")}})
	}
	win, wl, ok := window(rows, in.Limit, in.Offset, 20, 100, "exceptions")
	if !ok {
		return result.NewUnknown(collectionFailureName, fmt.Sprintf("Offset %d is beyond the %d exceptions", in.Offset, len(rows)), cx, []string{"offset is past the end of the list"}, result.Options{})
	}
	finding := fmt.Sprintf("%d distinct collector exception(s); most frequent: %v (%v time(s))", len(rows), win[0]["message"], win[0]["occurrences"])
	return result.Build(collectionFailureName, result.Failed, finding, result.Deterministic, cx, result.Options{Limits: limits, Omitted: wl, NextActions: []string{"inspect-collection", "inspect-device-files"},
		Evidence: []result.Evidence{result.NewEvidence(result.EvCollection, "collectionExceptions", cx.SnapshotID, map[string]any{"total": ex.Total, "offset": in.Offset, "exceptions": win}, finding)}})
}

// platformsText says "96 Cisco NXOS" for a count by platform (largest first).
func platformsText(by map[string]int) string {
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if by[keys[i]] != by[keys[j]] {
			return by[keys[i]] > by[keys[j]]
		}
		return keys[i] < keys[j]
	})
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", by[k], k))
	}
	return strings.Join(parts, ", ")
}
