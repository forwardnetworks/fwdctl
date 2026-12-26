package model

// AreaCount is one diff family's count.
type AreaCount struct {
	Area     string
	Count    int64
	Complete bool
	// Unavailable is true when Forward would not answer for this family; it is not a count of zero.
	Unavailable bool
}

// CheckState is one check's outcome on one snapshot.
type CheckState struct {
	ID         string
	Name       string
	Status     string
	Violations int64
	Enabled    bool
}

// IsBad reports a failing status: FAIL, ERROR or TIMEOUT.
func IsBad(status string) bool { return status == "FAIL" || status == "ERROR" || status == "TIMEOUT" }

// ACLRule is one side of a changed ACL rule in a stable shape: its action, name, where it applies, its match conditions as "FIELD=values" text and the config lines it
// came from ("file": "10-12, 20-20").
type ACLRule struct {
	Name, Action, Context string
	InputInterfaces       []string
	OutputInterfaces      []string
	Matches               []string
	FileLines             map[string]string
}

// ACLDeviceChange is one device whose ACLs changed between two snapshots, with the count of rules added, deleted and modified.
type ACLDeviceChange struct {
	Device                   string
	Added, Deleted, Modified int
}

// ACLRuleChange is one rule that was added (After only), deleted (Before only) or modified (both).
type ACLRuleChange struct {
	Change        string // ADDED | DELETED | MODIFIED
	Before, After *ACLRule
}

// Regression is a check that got worse between two snapshots.
type Regression struct {
	CheckID          string `json:"check_id"`
	Name             string `json:"name"`
	StatusBefore     string `json:"status_before"`
	StatusAfter      string `json:"status_after"`
	ViolationsBefore *int64 `json:"violations_before"`
	ViolationsAfter  int64  `json:"violations_after"`
}

// Connectivity is the subnet-connectivity comparison once Forward has finished computing it.
type Connectivity struct {
	// Settled is false when the computation did not finish in time; its zeros mean "not finished".
	Settled bool
	// Compared is false when zero subnet pairs were evaluated. Forward's v0.8.48 doc says a settled zero means no forwarding change, and zero locations only when there are no device
	// subnets at all: the two look identical in the counts, so this code keeps reading zero as unmeasured, which errs on the side of never reporting a pass.
	Compared       bool
	NewlyIsolated  int64
	NewlyConnected int64
	Modified       int64
	TotalPairs     int64
	// Unavailable carries Forward's reason when the comparison is switched off for this organization (403).
	// It is not a failure of the skill and not a zero: the connectivity impact was simply not measured.
	Unavailable string
}
