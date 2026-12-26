package model

// SeverityRank orders NVD severities; unknown and NONE are lowest.
func SeverityRank(s string) int {
	switch s {
	case "CRITICAL":
		return 4
	case "HIGH":
		return 3
	case "MEDIUM":
		return 2
	case "LOW":
		return 1
	}
	return 0
}

// Exposed reports a detection result that means the device is vulnerable as far as Forward can tell:
// VULNERABLE (confirmed from the configuration) or OS_VULNERABLE (the OS version is affected and the CVE does
// not depend on configuration).
func Exposed(result string) bool { return result == "VULNERABLE" || result == "OS_VULNERABLE" }

// Potential reports a result Forward could not settle: UNCONFIRMED (depends on configuration it could not
// confirm) or UNIMPLEMENTED (no configuration analysis for this CVE yet). Neither is a pass.
func Potential(result string) bool { return result == "UNCONFIRMED" || result == "UNIMPLEMENTED" }

// CVE is one CVE's exposure across the network, summed over the affected OSes.
type CVE struct {
	ID           string         `json:"id"`
	Description  string         `json:"description,omitempty"`
	KnownExploit bool           `json:"known_exploit"`
	Severity     string         `json:"severity"`
	TopScore     *float64       `json:"top_score,omitempty"`
	Results      map[string]int `json:"results"` // detection result -> device count
	OSes         []string       `json:"oses,omitempty"`
}

// ExposedDevices counts devices with an exposed result.
func (c CVE) ExposedDevices() int {
	n := 0
	for r, k := range c.Results {
		if Exposed(r) {
			n += k
		}
	}
	return n
}

// PotentialDevices counts devices Forward could not settle.
func (c CVE) PotentialDevices() int {
	n := 0
	for r, k := range c.Results {
		if Potential(r) {
			n += k
		}
	}
	return n
}

// CVEDevice is one device's verdict for one CVE.
type CVEDevice struct {
	Name                string `json:"name"`
	OS                  string `json:"os,omitempty"`
	OSVersion           string `json:"os_version,omitempty"`
	Result              string `json:"result"`
	Status              string `json:"status"`
	InternetAddressable *bool  `json:"internet_addressable"`
	Config              bool   `json:"config_evidence"` // true when Forward cites configuration lines
}

// CVEDetail is one CVE with a verdict per affected device.
type CVEDetail struct {
	CVE     CVE
	Devices []CVEDevice
}

// CVEDetectionLogic is the configuration detection logic of one CVE: the config block pattern or NQE query that decides whether a device is vulnerable (EXPERIMENTAL: the organization
// property CVE_DETECTION_LOGIC_EXPOSED must be on). Forward sends no source for a CVE whose impact is not configuration-dependent.
type CVEDetectionLogic struct {
	CVEID, SourceType, Source string
}
