package skills

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const vulnerabilitiesName = "inspect-vulnerabilities"

func init() { Register(vulnerabilitiesName, investigateVulnerabilities) }

type vulnInput struct {
	NetworkID           string `json:"network_id"`
	SnapshotID          string `json:"snapshot_id"`
	CVEID               string `json:"cve_id"`
	Device              string `json:"device"`
	MinSeverity         string `json:"min_severity"`
	KnownExploitedOnly  bool   `json:"known_exploited_only"`
	InternetAddressable *bool  `json:"internet_addressable"`
	// DetectionLogic is set by view detection_logic: the one-CVE view plus the CVE's configuration detection source (EXPERIMENTAL: needs the organization property CVE_DETECTION_LOGIC_EXPOSED).
	DetectionLogic bool `json:"-"`
	Limit          int  `json:"limit"`
	// View is "cves" (the default: the CVEs, worst first) or "devices" (one row per device, with its internet_addressable flag).
	View string `json:"view"`

	// adv is the snapshot's advanced reachability state, read from the snapshot (not an input)
	adv string
	// flow is what the organization properties say about flow computation (read only when internet exposure is unavailable)
	flow flowFacts
}

func (in vulnInput) keep(c model.CVE) bool {
	if in.MinSeverity != "" && model.SeverityRank(c.Severity) < model.SeverityRank(in.MinSeverity) {
		return false
	}
	return !in.KnownExploitedOnly || c.KnownExploit
}

// addressableCaveat is said wherever internet_addressable is read: the flag is one yes or no per device, so it must not be read as "open".
const addressableCaveat = "internet_addressable is per DEVICE, not per address or service: Forward flags a device when a valid path from the internet ends on any one of its interfaces (it keeps one arbitrary qualifying interface and does not say which), so a flagged load balancer or firewall can still deny a particular VIP or port. Read it as 'can receive some traffic from the internet', not as 'open': investigate-reachability from the internet to the exact address and port says whether that flow is delivered or denied"

const (
	listedDescChars = 130
	singleDescChars = 300
)

// cveDetail is one CVE as evidence. A list of them is the largest result any skill returns, so a listed CVE keeps only
// the start of its description (enough to recognise it); a single CVE keeps more.
func cveDetail(c model.CVE, descChars int) map[string]any {
	m := map[string]any{"cve": c.ID, "severity": c.Severity, "known_exploit": c.KnownExploit, "results": c.Results,
		"exposed_devices": c.ExposedDevices(), "unsettled_devices": c.PotentialDevices()}
	if c.TopScore != nil {
		m["top_score"] = *c.TopScore
	}
	if c.Description != "" {
		d := c.Description
		if len(d) > descChars {
			d = d[:descChars] + "..."
		}
		m["description"] = strings.TrimSpace(d)
	}
	return m
}

func investigateVulnerabilities(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in vulnInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if in.CVEID != "" && in.Device != "" {
		return result.NewError(vulnerabilitiesName, "give cve_id or device, not both", modelport.SnapshotContext(in.NetworkID, nil)), nil
	}
	te, wantTE, terr := parseThreatExposure(raw, in)
	if terr != nil {
		return result.Result{}, terr
	}
	switch in.View {
	case "", "cves":
	case "devices":
		if err := noDevicesViewInputs(in); err != nil {
			return result.Result{}, err
		}
	case "detection_logic":
		if in.CVEID == "" || in.Device != "" {
			return result.Result{}, fmt.Errorf("%w: view detection_logic takes cve_id (the detection source is read for one CVE), not device", ErrInvalidInput)
		}
		in.DetectionLogic = true
	case "scanners":
		if in.CVEID != "" || in.Device != "" || in.SnapshotID != "" {
			return result.Result{}, fmt.Errorf("%w: view scanners takes network_id (optional), not cve_id, device or snapshot_id", ErrInvalidInput)
		}
		return scannersView(ctx, s, in)
	default:
		return result.Result{}, fmt.Errorf("%w: view is cves, devices, detection_logic or scanners", ErrInvalidInput)
	}
	if in.NetworkID == "" {
		return result.Result{}, fmt.Errorf("%w: network_id is required (only view scanners takes none)", ErrInvalidInput)
	}
	if in.Limit <= 0 {
		in.Limit = 25
	}
	snap, err := resolveSnapshot(ctx, s, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	cx := modelport.SnapshotContext(in.NetworkID, snap)
	if !session.IsReady(snap) {
		return result.NewUnknown(vulnerabilitiesName, "No processed snapshot is available to analyse", cx,
			[]string{"no processed snapshot; nothing was analysed"}, result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	snapID := modelport.SnapshotID(cx)
	sid := session.SnapshotIDPtr(snap)
	if wantTE {
		return threatExposure(ctx, s, in, te, cx, snapID)
	}
	in.adv = advancedState(*snap)
	var limits []string
	if cx.State == "predicted" {
		limits = append(limits, "analysed a predicted snapshot, not collected state")
	}
	switch {
	case in.View == "devices":
		return vulnDevices(ctx, s, in, cx, sid, snapID, limits)
	case in.CVEID != "":
		return vulnOneCVE(ctx, s, in, cx, sid, snapID, limits)
	case in.Device != "":
		return vulnOneDevice(ctx, s, in, cx, sid, snapID, limits)
	}
	return vulnNetwork(ctx, s, in, cx, sid, snapID, limits)
}

func vulnNetwork(ctx context.Context, s session.Session, in vulnInput, cx result.Context, sid *string, snapID string, limits []string) (result.Result, error) {
	all, index, err := s.NetworkVulnerabilities(ctx, in.NetworkID, snapID, in.InternetAddressable)
	if code, ok := exposureUnavailable(err); ok {
		in.flow = readFlowFacts(ctx, s)
		return exposureUnknown(code, in, cx, limits), nil
	}
	if err != nil {
		return result.Result{}, err
	}
	if len(all) == 0 {
		limits = append(limits, "Forward returned no CVEs; that is either a clean network or a missing CVE index, and this skill cannot tell which")
		return result.NewUnknown(vulnerabilitiesName, "No CVE analysis was returned, so exposure is undetermined", cx, limits, result.Options{})
	}
	var kept []model.CVE
	for _, c := range all {
		if in.keep(c) {
			kept = append(kept, c)
		}
	}
	exposed, unsettled := 0, 0
	for _, c := range kept {
		if c.ExposedDevices() > 0 {
			exposed++
		} else if c.PotentialDevices() > 0 {
			unsettled++
		}
	}
	if index != "" {
		limits = append(limits, "CVE index created "+index)
	}
	if in.InternetAddressable != nil && *in.InternetAddressable {
		limits = append(limits, "only CVE results on internet-addressable devices are counted here; "+addressableCaveat)
		if l := inertInternetNodeLimit(ctx, s, in.NetworkID); l != "" {
			limits = append(limits, l)
		}
	}
	shown, omitted := result.Cap(kept, in.Limit, "CVEs", "the worst are shown")
	if len(omitted) > 0 {
		s.Annotate(nil, true)
	}
	var ev []result.Evidence
	for _, c := range shown {
		if c.ExposedDevices() == 0 && c.PotentialDevices() == 0 && exposed > 0 {
			continue
		}
		ev = append(ev, result.NewEvidence(result.EvState, "getVulnerabilities", sid, cveDetail(c, listedDescChars),
			fmt.Sprintf("%s %s: %d exposed, %d not settled", c.ID, c.Severity, c.ExposedDevices(), c.PotentialDevices())))
	}
	if len(ev) == 0 && len(kept) > 0 {
		ev = append(ev, result.NewEvidence(result.EvState, "getVulnerabilities", sid, cveDetail(kept[0], singleDescChars), kept[0].ID))
	}
	if len(kept) == 0 {
		return result.NewUnknown(vulnerabilitiesName, "No CVE matches the filters, so nothing was assessed", cx,
			append(limits, fmt.Sprintf("%d CVEs were returned; none met the filters", len(all))), result.Options{})
	}
	switch {
	case exposed > 0:
		names := make([]string, 0, 3)
		for _, c := range kept {
			if c.ExposedDevices() > 0 && len(names) < 3 {
				names = append(names, fmt.Sprintf("%s (%s, %d devices)", c.ID, c.Severity, c.ExposedDevices()))
			}
		}
		return result.Build(vulnerabilitiesName, result.Failed,
			fmt.Sprintf("%d CVE(s) expose devices; worst: %s", exposed, strings.Join(names, ", ")),
			result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted, Evidence: ev, NextActions: []string{"plan-vulnerability-response", "investigate-reachability", "verify-change"}})
	case unsettled > 0:
		return result.NewUnknown(vulnerabilitiesName, fmt.Sprintf("%d CVE(s) may affect devices but Forward could not settle them", unsettled), cx,
			append(limits, "UNCONFIRMED and UNIMPLEMENTED results are not exposure and not a pass: they depend on configuration Forward could not confirm or has no analysis for"),
			result.Options{Omitted: omitted, Evidence: ev})
	}
	return result.Build(vulnerabilitiesName, result.OK, fmt.Sprintf("No device is exposed to any of the %d CVE(s) assessed", len(kept)),
		result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted, Evidence: ev})
}

func vulnOneCVE(ctx context.Context, s session.Session, in vulnInput, cx result.Context, sid *string, snapID string, limits []string) (result.Result, error) {
	d, found, err := s.CVEDetail(ctx, in.NetworkID, in.CVEID, snapID)
	if err != nil {
		return result.Result{}, err
	}
	if in.DetectionLogic && !found {
		limits = append(limits, "detection_logic was not read: the CVE is not among those Forward found for this network, and the view answers only for those")
	}
	if !found {
		return result.NewUnknown(vulnerabilitiesName, in.CVEID+" is not among the CVEs Forward found that may affect this network", cx,
			append(limits, "Forward answers not-found both for a CVE that does not apply and for one absent from its CVE index; this skill cannot tell which"), result.Options{})
	}
	r, err := vulnFoundCVE(ctx, s, in, cx, sid, snapID, limits, d)
	return named(r, err, "cve", "CVE", in.CVEID)
}

// named declares the object a result reached, for its UI link: kind, and its id under the route's placeholder. An error result names nothing.
func named(r result.Result, err error, kind, placeholder, id string) (result.Result, error) {
	if err == nil && r.Status != result.Error && id != "" {
		r.Names = append(r.Names, model.UIRef{Kind: kind, IDs: map[string]string{placeholder: id}})
	}
	return r, err
}

// vulnFoundCVE is the cve_id view once Forward has the CVE for this network.
func vulnFoundCVE(ctx context.Context, s session.Session, in vulnInput, cx result.Context, sid *string, snapID string, limits []string, d model.CVEDetail) (result.Result, error) {
	exposed, unsettled := 0, 0
	devs := d.Devices
	nilRows, addressable := 0, 0
	for _, dv := range d.Devices {
		if dv.InternetAddressable == nil {
			nilRows++
		} else if *dv.InternetAddressable {
			addressable++
		}
	}
	if in.InternetAddressable != nil && len(d.Devices) > 0 && nilRows == len(d.Devices) {
		in.flow = readFlowFacts(ctx, s)
		if in.DetectionLogic {
			limits = append(limits, "detection_logic was not read: no device has an internet_addressable value, so the view answered with that instead")
		}
		return exposureUnknown("", in, cx, limits), nil
	}
	if nilRows > 0 {
		if nilRows == len(d.Devices) {
			// no device has a value: say which of the known causes applies, not only that the value is missing
			in.flow = readFlowFacts(ctx, s)
			limits = append(limits, fmt.Sprintf("internet_addressable is null on all %d device rows: Forward gave no value for any device, which is not 'no' (%s). The causes are, in order: no internet node in the snapshot (inspect-topology kind external; plan-synthetic-device), flow computation disabled (inspect-environment), or advanced reachability not PROCESSED for this snapshot (state %s)",
				nilRows, exposureWhyFlow("", in.adv, in.flow), advOrNotReported(in.adv)))
		} else {
			limits = append(limits, fmt.Sprintf("internet_addressable is null on %d of %d device rows: Forward gave no value, which is not 'no' (%s)", nilRows, len(d.Devices), exposureWhy("", in.adv)))
		}
	}
	if in.InternetAddressable != nil {
		kept := devs[:0:0]
		for _, dv := range devs {
			if dv.InternetAddressable != nil && *dv.InternetAddressable == *in.InternetAddressable {
				kept = append(kept, dv)
			}
		}
		devs = kept
	}
	for _, dv := range devs {
		if model.Exposed(dv.Result) {
			exposed++
		} else if model.Potential(dv.Result) {
			unsettled++
		}
	}
	sort.SliceStable(devs, func(i, j int) bool { return model.Exposed(devs[i].Result) && !model.Exposed(devs[j].Result) })
	shown, omitted := result.Cap(devs, in.Limit, "affected devices", "exposed devices come first")
	if len(omitted) > 0 {
		if in.InternetAddressable == nil && nilRows < len(d.Devices) {
			limits = append(limits, fmt.Sprintf("the %d shown are ordered by vulnerability verdict, not by internet exposure, so their internet_addressable flags say nothing about the rest: %d of the %d affected devices are internet addressable; give internet_addressable: true to list those", in.Limit, addressable, len(d.Devices)))
		}
	}
	if addressable > 0 || (in.InternetAddressable != nil && *in.InternetAddressable) {
		limits = append(limits, addressableCaveat)
	}
	detail := cveDetail(d.CVE, singleDescChars)
	if in.DetectionLogic {
		if dl, note := cveDetectionLogic(ctx, s, in.CVEID); dl != nil {
			detail["detection_logic"] = dl
		} else {
			limits = append(limits, note)
		}
	}
	if src, note := cveSources(ctx, s, in, snapID, d.CVE.KnownExploit); src != nil {
		detail["sources"] = src
	} else if note != "" {
		limits = append(limits, note)
	}
	if nilRows < len(d.Devices) {
		detail["internet_addressable_devices"] = addressable
	}
	rows := make([]map[string]any, 0, len(shown))
	for _, dv := range shown {
		rows = append(rows, map[string]any{"device": dv.Name, "os": dv.OS, "os_version": dv.OSVersion, "result": dv.Result,
			"status": dv.Status, "internet_addressable": dv.InternetAddressable, "config_evidence": dv.Config})
	}
	detail["devices"] = rows
	ev := []result.Evidence{result.NewEvidence(result.EvState, "getVulnerability", sid, detail,
		fmt.Sprintf("%s: %d exposed, %d not settled of %d devices", d.CVE.ID, exposed, unsettled, len(devs)))}
	switch {
	case len(devs) == 0:
		return result.NewUnknown(vulnerabilitiesName, "Forward lists no affected devices for "+in.CVEID, cx,
			append(limits, "the CVE has no device verdicts (or none after the filters); nothing was assessed"), result.Options{Omitted: omitted, Evidence: ev})
	case exposed > 0:
		return result.Build(vulnerabilitiesName, result.Failed,
			fmt.Sprintf("%s (%s) exposes %d device(s)", d.CVE.ID, d.CVE.Severity, exposed), result.Deterministic, cx,
			result.Options{Limits: limits, Omitted: omitted, Evidence: ev, NextActions: []string{"verify-change"}})
	case unsettled > 0:
		return result.NewUnknown(vulnerabilitiesName, fmt.Sprintf("%s may affect %d device(s) but Forward could not settle it", d.CVE.ID, unsettled), cx,
			append(limits, "UNCONFIRMED and UNIMPLEMENTED are not exposure and not a pass"), result.Options{Omitted: omitted, Evidence: ev})
	}
	return result.Build(vulnerabilitiesName, result.OK, fmt.Sprintf("No device is exposed to %s (%d assessed)", d.CVE.ID, len(devs)),
		result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted, Evidence: ev})
}

const deviceCVEsSummary = `@query
query(deviceName: String) =
foreach device in network.devices
where device.name == deviceName
let vulnerable = (foreach finding in device.cveFindings where finding.isVulnerable select finding.cveId)
select {
  Device: device.name,
  Vendor: device.platform.vendor,
  OS: device.platform.os,
  Findings: length(device.cveFindings),
  Vulnerable: length(vulnerable)
};
`

const deviceCVEsDetail = `import "@fwd/Security/CVEs/CVE Utilities";

@query
query(deviceName: String) =
foreach device in network.devices
where device.name == deviceName
foreach finding in device.cveFindings
where finding.isVulnerable
let cve = getCve(finding.cveId)
select {
  CVE: finding.cveId,
  Basis: finding.basis,
  KnownExploit: hasKnownExploit(cve),
  Vendors: (foreach v in cve.vendorInfos
    select { own: v.vendor == device.platform.vendor, severity: v.severity, description: v.description })
};
`

func asString(r map[string]json.RawMessage, k string) string {
	var s string
	_ = json.Unmarshal(r[k], &s)
	return s
}

func asInt(r map[string]json.RawMessage, k string) int {
	var n int
	_ = json.Unmarshal(r[k], &n)
	return n
}

func vulnOneDevice(ctx context.Context, s session.Session, in vulnInput, cx result.Context, sid *string, snapID string, limits []string) (result.Result, error) {
	if in.InternetAddressable != nil {
		limits = append(limits, "internet_addressable is not applied to the single-device view: it is read in the network view and per device in the cve_id view")
	}
	params := map[string]any{"deviceName": in.Device}
	sum, err := s.RunNQE(ctx, in.NetworkID, model.NQERun{Query: deviceCVEsSummary, Parameters: params, SnapshotID: snapID, Limit: 1})
	if errors.Is(err, model.ErrSnapshotNotReady) {
		return result.NewUnknown(vulnerabilitiesName, "The snapshot became unavailable; nothing was analysed", cx, []string{err.Error()}, result.Options{})
	}
	if err != nil {
		return result.Result{}, err
	}
	if len(sum.Items) == 0 {
		return result.NewUnknown(vulnerabilitiesName, "No device named "+in.Device+" is in this snapshot", cx,
			append(limits, "the device was not found in the snapshot; nothing was assessed"), result.Options{})
	}
	r, err := vulnFoundDevice(ctx, s, in, cx, sid, snapID, limits, sum.Items[0], params)
	return named(r, err, "device_vulnerabilities", "D", in.Device)
}

// vulnFoundDevice is the device view once the device is in the snapshot; row is its findings summary.
func vulnFoundDevice(ctx context.Context, s session.Session, in vulnInput, cx result.Context, sid *string, snapID string, limits []string, row ports.NQERecord, params map[string]any) (result.Result, error) {
	findings, vulnerable := asInt(row, "Findings"), asInt(row, "Vulnerable")
	head := map[string]any{"device": in.Device, "vendor": asString(row, "Vendor"), "os": asString(row, "OS"), "findings": findings, "vulnerable": vulnerable}
	if findings == 0 {
		return result.NewUnknown(vulnerabilitiesName, in.Device+" has no CVE findings, so its exposure is undetermined", cx,
			append(limits, "Forward recorded no CVE finding for this device, which can mean no CVE analysis exists for its platform; it is not evidence that the device is clean"),
			result.Options{Evidence: []result.Evidence{result.NewEvidence(result.EvNQE, "runNqeQuery", sid, head, "no findings")}})
	}
	if vulnerable == 0 {
		return result.Build(vulnerabilitiesName, result.OK, fmt.Sprintf("%s is not vulnerable to any of the %d CVE(s) Forward assessed", in.Device, findings),
			result.Deterministic, cx, result.Options{Limits: limits, Evidence: []result.Evidence{result.NewEvidence(result.EvNQE, "runNqeQuery", sid, head, "0 vulnerable")}})
	}
	det, err := s.RunNQE(ctx, in.NetworkID, model.NQERun{Query: deviceCVEsDetail, Parameters: params, SnapshotID: snapID, Limit: 1000})
	if err != nil {
		return result.Result{}, err
	}
	type row2 struct {
		cve, basis, sev, desc string
		kev                   bool
	}
	var rows []row2
	for _, r := range det.Items {
		x := row2{cve: asString(r, "CVE"), basis: asString(r, "Basis")}
		x.sev, x.desc = advisoryFor(r["Vendors"])
		_ = json.Unmarshal(r["KnownExploit"], &x.kev)
		if in.MinSeverity != "" && model.SeverityRank(x.sev) < model.SeverityRank(in.MinSeverity) {
			continue
		}
		if in.KnownExploitedOnly && !x.kev {
			continue
		}
		rows = append(rows, x)
	}
	if det.Truncated {
		limits = append(limits, fmt.Sprintf("%d findings; the first %d were read", det.Total, len(det.Items)))
	}
	if len(rows) == 0 {
		return result.NewUnknown(vulnerabilitiesName, fmt.Sprintf("%s has %d vulnerable CVE(s), none matching the filters", in.Device, vulnerable), cx,
			append(limits, "the filters excluded every vulnerable CVE; the device is not clean"), result.Options{Evidence: []result.Evidence{result.NewEvidence(result.EvNQE, "runNqeQuery", sid, head, "")}})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if a, b := model.SeverityRank(rows[i].sev), model.SeverityRank(rows[j].sev); a != b {
			return a > b
		}
		return rows[i].kev && !rows[j].kev
	})
	shown, omitted := result.Cap(rows, in.Limit, "vulnerable CVEs", "the worst are shown")
	out := make([]map[string]any, 0, len(shown))
	for _, r := range shown {
		d := r.desc
		if len(d) > 200 {
			d = d[:200] + "..."
		}
		out = append(out, map[string]any{"cve": r.cve, "basis": r.basis, "severity": r.sev, "known_exploit": r.kev, "description": strings.TrimSpace(d)})
	}
	head["cves"] = out
	names := make([]string, 0, 3)
	for _, r := range rows {
		if len(names) < 3 {
			names = append(names, fmt.Sprintf("%s (%s)", r.cve, r.sev))
		}
	}
	return result.Build(vulnerabilitiesName, result.Failed,
		fmt.Sprintf("%s is vulnerable to %d CVE(s); worst: %s", in.Device, len(rows), strings.Join(names, ", ")),
		result.Deterministic, cx, result.Options{Limits: limits, Omitted: omitted, NextActions: []string{"verify-change"},
			Evidence: []result.Evidence{result.NewEvidence(result.EvNQE, "runNqeQuery", sid, head, fmt.Sprintf("%d vulnerable CVE(s)", len(rows)))}})
}

// Forward's own reasons internet exposure can be unavailable (InternetExposureError in its source).
var exposureCodes = []string{"PENDING_ADVANCED_REACHABILITY", "INTERNET_NODE_NOT_DEFINED", "REACHABILITY_COMPUTATION_DISABLED"}

// exposureUnavailable recognises Forward's refusal to filter by internetAddressable (a 400 that names the reason) and returns the reason code.
func exposureUnavailable(err error) (code string, ok bool) {
	if err == nil || !strings.Contains(err.Error(), "Internet exposure analysis is unavailable") {
		return "", false
	}
	for _, c := range exposureCodes {
		if strings.Contains(err.Error(), c) {
			return c, true
		}
	}
	return "", true
}

// exposureWhy says why internet_addressable has no value for a snapshot, from Forward's reason code when it gave one and the snapshot's advanced reachability state otherwise.
func exposureWhy(code, adv string) string { return exposureWhyFlow(code, adv, flowFacts{}) }

// exposureWhyFlow is exposureWhy with what the organization properties say about flow computation. The reasons are distinct: no internet node; flow computation disabled
// (and what is and is not known about the cause); advanced reachability blocked by disabled flow computation; never asked for (on demand); should have started itself (async) and
// did not; still computing; ended in a final state. UNKNOWN is said where the API cannot tell.
func exposureWhyFlow(code, adv string, flow flowFacts) string {
	switch code {
	case "INTERNET_NODE_NOT_DEFINED":
		return "the snapshot has no internet node, so exposure cannot be computed"
	case "REACHABILITY_COMPUTATION_DISABLED":
		return "flow computation is disabled for this network, so exposure cannot be computed: " + flow.disabledCause()
	}
	switch adv {
	case "UNPROCESSED":
		return flow.unprocessedWhy()
	case "PROCESSING":
		return "advanced reachability is still computing for this snapshot (state PROCESSING); exposure follows once it is PROCESSED"
	case "FAILED", "CANCELED", "TIMED_OUT":
		return "advanced reachability ended " + adv + " for this snapshot, so exposure was not computed"
	case "PROCESSED":
		return "advanced reachability is PROCESSED, so Forward's own reason (an internet node must exist and flow computation must be enabled) applies; read inspect-topology kind external and inspect-environment"
	}
	if code == "PENDING_ADVANCED_REACHABILITY" {
		return "Forward reports advanced reachability as pending (the DAG merge stage has not finished), and the snapshot carries no state to say why; " + flow.unprocessedWhy()
	}
	return "Forward did not say why internet exposure is unavailable"
}

// exposureUnknown is the answer when the internet_addressable view cannot be had: unknown with the reason and the next step, never an error and never zero. The unfiltered view works.
func exposureUnknown(code string, in vulnInput, cx result.Context, limits []string) result.Result {
	why := exposureWhyFlow(code, in.adv, in.flow)
	var next []string
	switch {
	case code == "INTERNET_NODE_NOT_DEFINED":
		next = []string{"inspect-topology", "plan-synthetic-device"}
	case code == "REACHABILITY_COMPUTATION_DISABLED":
		next = []string{"inspect-environment"}
	case in.adv == "UNPROCESSED" && in.flow.Read && in.flow.Disabled:
		next = []string{"inspect-environment"} // blocked: starting it would not help
	case in.adv == "UNPROCESSED" && in.flow.Read && in.flow.Mode == "ASYNC":
		next = []string{"inspect-environment", "edit-advanced-reachability", "inspect-snapshots"}
	case in.adv == "UNPROCESSED":
		next = []string{"edit-advanced-reachability", "inspect-snapshots"}
	case in.adv == "FAILED" || in.adv == "CANCELED" || in.adv == "TIMED_OUT":
		next = []string{"edit-snapshot", "edit-advanced-reachability"}
	default:
		next = []string{"inspect-snapshots"}
	}
	limits = append(limits, "Forward refused the internet_addressable view: "+why,
		"the unfiltered view still works: run again without internet_addressable. The order is: internet node modelled, advanced reachability computed (snapshot state PROCESSED), then internet_addressable is available per device (Forward computes exposure itself once advanced reachability finishes); an exclusion on the internet node matters only after that. Advanced reachability is on demand by default (organization property ADVANCED_REACHABILITY_ANALYSIS), asynchronous and compute-heavy, and a reprocess clears it",
		"exposure is per device and per snapshot; no internet_addressable value is not the same as 'not exposed'",
		"Forward reports PENDING_ADVANCED_REACHABILITY whenever the DAG merge stage has not finished, and marks the stages after reachability as not run when flow computation is disabled, so a pending or UNPROCESSED reading alone does not rule disabled flow computation out; a network-level override of DISABLE_FLOW_COMPUTATION and the license tier are returned by no API (inspect-environment shows the organization properties)")
	r, err := result.NewUnknown(vulnerabilitiesName, "Internet exposure is unavailable: "+why, cx, limits, result.Options{NextActions: next})
	if err != nil {
		return result.NewError(vulnerabilitiesName, err.Error(), cx)
	}
	return r
}

func advOrNotReported(v string) string {
	if v == "" {
		return "not reported"
	}
	return v
}

// advisoryFor is the severity and description of a CVE for one device: its own vendor's advisory, else the worst of the others.
func advisoryFor(raw json.RawMessage) (sev, desc string) {
	var vs []struct {
		Own         bool   `json:"own"`
		Severity    string `json:"severity"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(raw, &vs)
	for _, v := range vs {
		if v.Own {
			return cmp.Or(v.Severity, "NONE"), v.Description
		}
	}
	for _, v := range vs {
		if sev == "" || model.SeverityRank(v.Severity) > model.SeverityRank(sev) {
			sev, desc = v.Severity, v.Description
		}
	}
	return cmp.Or(sev, "NONE"), desc
}

// cveSourcesQuery reads where a CVE's facts come from in Forward's CVE index: whether CISA's Known Exploited Vulnerabilities (KEV) catalog lists it (and the entry's URL), each vendor's
// advisory (URL, publication date, whether the vendor reports exploitation, the CVSS v2, v3 and v4 base scores and the severity), and the CWE weaknesses. Forward's model carries no EPSS
// and no KEV date or ransomware field.
const cveSourcesQuery = `@query
query(cveId: String) =
foreach cve in network.cveDatabase.cves
where cve.cveId == cveId
foreach v in cve.vendorInfos
select {
  kev: isPresent(cve.cisaKevEntry),
  kevUrl: cve.cisaKevEntry?.url,
  weaknesses: cve.weaknesses,
  vendor: v.vendor,
  published: v.publicationDate,
  url: v.url,
  vendorExploit: v.hasKnownExploit,
  scoreV4: v.baseScoreV4,
  scoreV3: v.baseScoreV3,
  scoreV2: v.baseScoreV2,
  severity: v.severity
};
`

// cveSources reads the CVE's sources for the one-CVE view. known_exploit is Forward's flag (true when CISA's KEV catalog lists the CVE, or else when any vendor reports exploitation in its
// advisory); this says which. It returns nil and a note when the read fails: the CVE answer stands without it.
func cveSources(ctx context.Context, s session.Session, in vulnInput, snapID string, flag bool) (map[string]any, string) {
	out, err := s.RunNQE(ctx, in.NetworkID, model.NQERun{Query: cveSourcesQuery, Parameters: map[string]any{"cveId": in.CVEID}, SnapshotID: snapID, Limit: 200})
	if err != nil {
		return nil, "the CVE's sources (KEV, vendor advisories, scores) could not be read, so known_exploit is Forward's flag without its basis: " + err.Error()
	}
	if len(out.Items) == 0 {
		return nil, "the CVE has no vendor advisory in the CVE index NQE reads (or is not in it), so the basis of known_exploit is not shown"
	}
	row := out.Items[0] // kev, kevUrl and weaknesses repeat on every row (one row per vendor advisory)
	var kev bool
	_ = json.Unmarshal(row["kev"], &kev)
	var weaknesses []string
	_ = json.Unmarshal(row["weaknesses"], &weaknesses)
	type vendorRow struct {
		Vendor        string   `json:"vendor"`
		Published     string   `json:"published"`
		URL           string   `json:"url"`
		VendorExploit *bool    `json:"vendorExploit"`
		ScoreV4       *float64 `json:"scoreV4"`
		ScoreV3       *float64 `json:"scoreV3"`
		ScoreV2       *float64 `json:"scoreV2"`
		Severity      string   `json:"severity"`
	}
	var vendors []vendorRow
	for _, it := range out.Items {
		b, _ := json.Marshal(it)
		var v vendorRow
		if json.Unmarshal(b, &v) == nil {
			vendors = append(vendors, v)
		}
	}
	vendorExploit := false
	advisories := make([]map[string]any, 0, len(vendors))
	for _, v := range vendors {
		a := map[string]any{"vendor": v.Vendor, "severity": v.Severity}
		if v.URL != "" {
			a["advisory_url"] = v.URL
		}
		if v.Published != "" {
			a["published"] = v.Published
		}
		if v.VendorExploit != nil {
			a["vendor_reports_exploitation"] = *v.VendorExploit
			vendorExploit = vendorExploit || *v.VendorExploit
		}
		scores := map[string]float64{}
		if v.ScoreV4 != nil {
			scores["cvss_v4"] = *v.ScoreV4
		}
		if v.ScoreV3 != nil {
			scores["cvss_v3"] = *v.ScoreV3
		}
		if v.ScoreV2 != nil {
			scores["cvss_v2"] = *v.ScoreV2
		}
		if len(scores) > 0 {
			a["scores"] = scores
		}
		advisories = append(advisories, a)
	}
	basis := "none"
	switch {
	case kev:
		basis = "cisa_kev"
	case vendorExploit:
		basis = "vendor_advisory"
	}
	m := map[string]any{"known_exploit_basis": basis, "cisa_kev": kev, "vendor_advisories": advisories, "weaknesses": weaknesses,
		"not_in_forward": "EPSS, and a KEV date added, due date or ransomware-use field"}
	if u := asString(row, "kevUrl"); kev && u != "" {
		m["cisa_kev_url"] = u
	}
	if flag != (basis != "none") {
		m["basis_note"] = "Forward's known_exploit flag and the sources read here disagree; trust neither over the other and read the advisory"
	}
	return m, ""
}

// maxDetectionSourceChars caps the detection source returned (it is raw text; a long NQE query is cut and says so).
const maxDetectionSourceChars = 6000

// cveDetectionLogic reads the CVE's configuration detection source. It returns nil and a note when the property is off, the CVE is unknown, or the read fails: the CVE answer stands without it.
func cveDetectionLogic(ctx context.Context, s session.Session, cveID string) (map[string]any, string) {
	dl, err := s.CVEDetectionLogic(ctx, cveID)
	switch {
	case errors.Is(err, domain.ErrFeatureGated):
		return nil, "detection_logic: the organization property CVE_DETECTION_LOGIC_EXPOSED is off, so Forward does not give the detection source (an on-premises administrator or Forward support turns it on; inspect-environment shows it)"
	case errors.Is(err, domain.ErrEndpointNotServed):
		return nil, "detection_logic: this Forward does not serve the detection-logic route (an older build), so no detection source can be read"
	case err != nil && ports.IsStatus(err, 404):
		return nil, "detection_logic: " + cveID + " is not in Forward's CVE index, so it has no detection source"
	case err != nil:
		return nil, "detection_logic: the detection source could not be read: " + err.Error()
	}
	if dl.Source == "" || dl.SourceType == "" {
		return map[string]any{"has_logic": false, "note": "Forward has this CVE but no configuration detection logic for it (its impact is not configuration-dependent), so a device's verdict rests on the OS version alone"}, ""
	}
	src, truncated := dl.Source, false
	if len(src) > maxDetectionSourceChars {
		cut := maxDetectionSourceChars
		for cut > 0 && !utf8.RuneStart(src[cut]) { // never cut inside a multi-byte character
			cut--
		}
		src, truncated = src[:cut], true
	}
	m := map[string]any{"has_logic": true, "source_bytes": len(dl.Source), "source_type": dl.SourceType, "source": src,
		"note": "EXPERIMENTAL: the rule Forward evaluates against a device's configuration to decide this CVE; read it to see why a device is vulnerable, not vulnerable or unconfirmed"}
	if truncated {
		m["truncated"] = true
	}
	return m, ""
}
