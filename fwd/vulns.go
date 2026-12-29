package fwd

import (
	"context"
	"sort"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

// NetworkVulnerabilities lists the CVEs that may affect a network, worst first: highest severity, then known
// exploited, then most exposed devices. indexInfo says which CVE index the answer came from.
func (s *Session) NetworkVulnerabilities(ctx context.Context, networkID, snapshotID string, internet *bool) ([]CVE, string, error) {
	a, _, err := s.Client.Vulnerabilities.List(ctx, networkID, ports.VulnerabilityListOptions{SnapshotID: snapshotID, InternetAddressable: internet})
	if err != nil {
		return nil, "", err
	}
	s.Annotate(intp(len(a.Vulnerabilities)), false)
	out := make([]CVE, 0, len(a.Vulnerabilities))
	for _, v := range a.Vulnerabilities {
		c := CVE{ID: v.ID, Description: v.Description, KnownExploit: v.HasCISAKEVEntry, Severity: "NONE", Results: map[string]int{}}
		for _, o := range v.OSInfos {
			if SeverityRank(string(o.Severity)) > SeverityRank(c.Severity) {
				c.Severity = string(o.Severity)
			}
			if o.AdvisoryMentionsExploit {
				c.KnownExploit = true
			}
			for _, sc := range []*float64{o.V4Score, o.V3Score, o.V2Score} {
				if sc != nil && (c.TopScore == nil || *sc > *c.TopScore) {
					v := *sc
					c.TopScore = &v
				}
			}
			for _, rc := range o.ResultCounts {
				c.Results[string(rc.Result)] += rc.DeviceCount
			}
			if o.OS != "" {
				c.OSes = append(c.OSes, o.OS)
			}
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ra, rb := SeverityRank(a.Severity), SeverityRank(b.Severity); ra != rb {
			return ra > rb
		}
		if a.KnownExploit != b.KnownExploit {
			return a.KnownExploit
		}
		return a.ExposedDevices() > b.ExposedDevices()
	})
	info := a.IndexCreatedAt
	return out, info, nil
}

// CVEDetail reads one CVE with its per-device verdicts. found is false when Forward has no such CVE among
// those that may affect the network (it does not say whether the CVE exists at all).
func (s *Session) CVEDetail(ctx context.Context, networkID, cveID, snapshotID string) (CVEDetail, bool, error) {
	v, _, err := s.Client.Vulnerabilities.Get(ctx, networkID, cveID, snapshotID)
	if forwardNotFound(err) {
		return CVEDetail{}, false, nil
	}
	if err != nil {
		return CVEDetail{}, false, err
	}
	d := CVEDetail{CVE: CVE{ID: v.ID, Description: v.Description, KnownExploit: v.HasCISAKEVEntry, Severity: "NONE", Results: map[string]int{}}}
	for _, o := range v.OSInfos {
		if SeverityRank(string(o.Severity)) > SeverityRank(d.CVE.Severity) {
			d.CVE.Severity = string(o.Severity)
		}
		if o.AdvisoryMentionsExploit {
			d.CVE.KnownExploit = true
		}
		for _, sc := range []*float64{o.V4Score, o.V3Score, o.V2Score} {
			if sc != nil && (d.CVE.TopScore == nil || *sc > *d.CVE.TopScore) {
				x := *sc
				d.CVE.TopScore = &x
			}
		}
		if d.CVE.Description == "" {
			d.CVE.Description = o.Description
		}
		for _, dev := range o.Devices {
			d.CVE.Results[string(dev.Result)]++
			d.Devices = append(d.Devices, CVEDevice{Name: dev.Name, OS: o.OS, OSVersion: dev.OSVersion, Result: string(dev.Result),
				Status: string(dev.Status), InternetAddressable: dev.InternetAddressable, Config: len(dev.FileRanges) > 0})
		}
		if o.OS != "" {
			d.CVE.OSes = append(d.CVE.OSes, o.OS)
		}
	}
	s.Annotate(intp(len(d.Devices)), false)
	sort.SliceStable(d.Devices, func(i, j int) bool {
		a, b := d.Devices[i], d.Devices[j]
		ea, eb := Exposed(a.Result), Exposed(b.Result)
		if ea != eb {
			return ea
		}
		return a.Name < b.Name
	})
	return d, true, nil
}

// CVEDetectionLogic reads it. A feature-gated answer (the property is off) and an unknown CVE are returned as the error Forward gave; the caller says which.
func (s *Session) CVEDetectionLogic(ctx context.Context, cveID string) (CVEDetectionLogic, error) {
	d, _, err := s.Client.Vulnerabilities.DetectionLogic(ctx, cveID)
	if err != nil {
		return CVEDetectionLogic{}, err
	}
	return CVEDetectionLogic{CVEID: d.CVEID, SourceType: d.SourceType, Source: d.Source}, nil
}
