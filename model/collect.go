package model

// Device collection failure types, by what an operator should look at. The vocabulary is Forward's own
// (SnapshotMetrics.deviceCollectionFailures).
var (
	credentialFailures = set("AUTHENTICATION_FAILED", "AUTHORIZATION_FAILED", "PRIV_PASSWORD_ERROR", "KEY_EXCHANGE_FAILED",
		"CONFIG_COLLECTION_UNAUTHORIZED", "AVI_SHELL_AUTH_FAILED", "JUMP_SERVER_PASSWORD_AUTH_FAILED", "JUMP_SERVER_KEY_EXCHANGE_FAILED", "PROXY_SERVER_AUTHENTICATION_FAILED")
	networkFailures = set("CONNECTION_TIMEOUT", "CONNECTION_REFUSED", "NETWORK_UNREACHABLE", "JUMP_SERVER_CONNECTION_TIMEOUT",
		"JUMP_SERVER_CONNECTION_FAILED", "PROXY_SERVER_PING_FAILED", "PROXY_SERVER_PORT_REACHABILITY_FAILED", "PROXY_SERVER_CONNECTION_FAILED")
	sessionFailures = set("IO_ERROR", "SESSION_CLOSED", "STATE_COLLECTION_FAILED", "NO_SPACE_LEFT_ON_COLLECTED_DEVICE", "AVI_CONTROLLER_WITHOUT_HEALTHY_SERVICE_ENGINES")
)

func set(v ...string) map[string]bool {
	m := map[string]bool{}
	for _, s := range v {
		m[s] = true
	}
	return m
}

// FailureCategory groups a collection failure type: credentials, network_path, device_session or unclassified.
func FailureCategory(t string) string {
	switch {
	case credentialFailures[t]:
		return "credentials"
	case networkFailures[t]:
		return "network_path"
	case sessionFailures[t]:
		return "device_session"
	}
	return "unclassified"
}

// InProgress reports snapshot states whose failure counts are not final.
func InProgress(state string) bool {
	switch state {
	case "UNPACKING", "UNPROCESSED", "PROCESSING", "RESTORING":
		return true
	}
	return false
}

// ProcessFailed reports terminal failure states.
func ProcessFailed(state string) bool {
	switch state {
	case "FAILED", "CANCELED", "TIMED_OUT", "RESTORE_FAILED":
		return true
	}
	return false
}

// CollectorTask is a collection task's outcome.
type CollectorTask struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Type       string `json:"type,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// Metrics is a snapshot's collection and processing counts. It is serialised into results as it is, so every field carries its json
// name: an untagged field is written under its Go name, which a garble release build rewrites to an opaque string.
type Metrics struct {
	SuccessfulDevices       int            `json:"successful_devices"`
	FailedDevices           int            `json:"collection_failed_devices"`
	ProcessingFailedDevices int            `json:"processing_failed_devices"`
	CollectionFailures      map[string]int `json:"collection_failures,omitempty"`
	ProcessingFailures      map[string]int `json:"processing_failures,omitempty"`
}

// Exception is one processing exception, grouped by Forward.
type Exception struct {
	Type        string   `json:"type"`
	Occurrences int      `json:"occurrences"`
	Devices     []string `json:"devices"`
	// StackTrace is Forward's raw trace for the exception; skills cite only its first line.
	StackTrace string `json:"-"`
}

// MissingDevice is a neighbour Forward sees (CDP, LLDP, iBGP, OSPF) but did not model.
type MissingDevice struct {
	Name            string   `json:"name"`
	IPAddresses     []string `json:"ip_addresses,omitempty"`
	Vendor          string   `json:"vendor,omitempty"`
	Type            string   `json:"type,omitempty"`
	DiscoveryMethod string   `json:"discovery_method,omitempty"`
	Neighbors       []string `json:"neighbors,omitempty"`
}

// SNMPState is what Forward reports for the network's SNMP collection: how many sources have it enabled, how many of those have a
// credential, and what the last collection did (reported = a status exists; errors by SnmpErrorType).
type SNMPState struct {
	Sources, Enabled, EnabledWithCredential int
	Reported, Succeeded                     int
	Errors                                  map[string]int
}

// LogScan is one pass over a device's collection log: the head of it (for paging), and what only the whole log shows: how many lines there are, the first and last
// line, the last lines, the lines that say a task was cancelled or timed out, and the lines that say a command was refused as forbidden.
type LogScan struct {
	Head          string
	HeadTruncated bool // the head was cut at the head limit; the rest was still scanned
	StreamCut     bool // the scan itself stopped at its byte limit, so the last line is not the log's last line
	Lines         int
	First, Last   string
	Tail          []string
	Marks         []string
	// Blocked holds the first lines that say a command was refused as forbidden (a disabled command: never sent to the device) and BlockedCount how many such lines the log has.
	Blocked      []string
	BlockedCount int
}
