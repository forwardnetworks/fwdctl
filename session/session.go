// Package session is the port between the skills and a Forward session: only what the skills call, grouped by what it is for.
package session

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/model"
)

// Session is what a skill needs from a Forward session. fwd.Session implements it.
type Session interface {
	State
	Snapshots
	Queries
	QueryLibrary
	Changes
	Collection
	Networks
	Inventory
	Topology
	Files
	Settings
	Monitoring
}

// State is what the session is allowed to do and what it has done.
type State interface {
	// AllowedNetworks returns the network allow-list (Config.AllowNetworks), or nil when the session may reach every network its login sees.
	AllowedNetworks() []string
	// Annotate attaches what a wrapper learned (row count, truncation) to the most recent operation.
	Annotate(rows *int, truncated bool)
	// ForceRedact reports whether the session refuses to turn redaction off (Config.ForceRedact).
	ForceRedact() bool
	// Impersonating returns the user id this session acts as through administrator impersonation, or "" when it acts as its own login.
	Impersonating() string
	// UI is the Forward UI base a person opens ("" when unknown) and the route table, for the links on results.
	UI() model.UI
	// Insecure reports whether TLS verification is off for this session.
	Insecure() bool
	// Operations returns a copy of the log.
	Operations() []model.Operation
	// ReadOnly reports whether the session refuses writes (Config.ReadOnly or impersonation).
	ReadOnly() bool
	// API is the SDK services the skills call.
	API() *API
	// SupportSession is the session for a change that needs Forward-support authority: the support login when one is configured, else this one.
	SupportSession() (s Session, viaSupport bool)
	// WriteRetries says an applied write may be retried.
	WriteRetries() bool
	// Host is the machine's files and environment; it is never nil. A session built without one answers every file operation with ErrNoHost.
	Host() Host
	// ReadSecret reads a secret from a file only its owner can read, or from an environment variable, through Host.
	ReadSecret(file, env string) (model.Secret, error)
	// DeletionRefused says the host refused a network deletion.
	DeletionRefused(err error) bool
}

// Snapshots is finding snapshots, their processing and long transfers.
type Snapshots interface {
	// ComputeAdvancedReachability asks Forward to compute advanced reachability (the flow analysis internet exposure is read from) for a processed snapshot: POST
	// /api/snapshots/{id}?action=computeAdvancedReachability. Forward answers as soon as it accepts and runs the work asynchronously.
	ComputeAdvancedReachability(ctx context.Context, snapshotID string) error
	// LatestProcessed is the newest PROCESSED snapshot that is not a prediction (a prediction is not a state the
	// network was ever in). nil means "nothing to read", NOT "empty network".
	LatestProcessed(ctx context.Context, networkID string) (*ports.Snapshot, error)
	// ReprocessSnapshot recomputes a snapshot's derived data from what was collected, and returns the state change Forward reports.
	ReprocessSnapshot(ctx context.Context, snapshotID string) (*ports.SnapshotStateTransition, error)
	// SetSnapshotNote replaces a snapshot's note and returns the snapshot as Forward now holds it.
	SetSnapshotNote(ctx context.Context, snapshotID string, note string) (*ports.Snapshot, error)
	// Snapshot finds one snapshot by id, or nil when the network holds no such snapshot.
	Snapshot(ctx context.Context, networkID string, snapshotID string) (*ports.Snapshot, error)
	// SnapshotProcessEstimate reads Forward's per-stage processing-time estimate for a snapshot (GET /api/snapshots/{id}/processEstimate; a preview endpoint).
	SnapshotProcessEstimate(ctx context.Context, snapshotID string) (*ports.SnapshotProcessEstimate, error)
	// SnapshotProgress reads how far a snapshot's processing has got (GET /api/snapshots/{id}/progress): one entry per stage with its state and, once started, when.
	SnapshotProgress(ctx context.Context, snapshotID string) (*ports.SnapshotProgress, error)
	// Snapshots lists every snapshot of a network, predicted ones included, newest first as Forward returns them.
	Snapshots(ctx context.Context, networkID string) ([]ports.Snapshot, error)
	// Processing reads a snapshot's processing progress. It never fails: a call that errors is in Err and the fields it would have filled stay nil.
	Processing(ctx context.Context, snapshotID string) Processing
	// NewMeter starts a meter for a stage; total is the byte total when known, else 0. With no hook set on the session it does nothing.
	NewMeter(stage string, total int64) *model.Meter
}

// Queries is running NQE queries and path searches.
type Queries interface {
	// DiffNQE compares a committed (library) query's results across two snapshots. Only committed queries can be
	// diffed; Forward has no route to diff ad-hoc query text.
	DiffNQE(ctx context.Context, beforeID string, afterID string, queryID string, commitID string, limit int32) (NQEDiff, error)
	// NQELibrary lists the committed NQE queries, optionally under one directory.
	NQELibrary(ctx context.Context, dir string) ([]ports.NQEQuery, error)
	// RunNQE runs a query against a processed snapshot. It refuses (ErrSnapshotNotReady) to run against an
	// unprocessed one, so an unready snapshot can never surface as an empty result, and it maps Forward's own
	// not-ready refusal the same way. PredictedSnapshot marks results read from a Predict snapshot, where an
	// empty result means nothing.
	RunNQE(ctx context.Context, networkID string, r model.NQERun) (NQEOutcome, error)
	// RunNQEAll runs a query and pages through every row, up to maxRows (0 means 50,000). truncated says the result held more than maxRows. Each page is a normal RunNQE,
	// so an unready snapshot is still an error and never an empty result.
	RunNQEAll(ctx context.Context, networkID string, snapshotID string, query string, maxRows int) (rows []map[string]any, total int64, truncated bool, err error)
	// RunNQEAllWith is RunNQEAll for any run: query text or a saved query id (optionally at a commit), with parameters. Limit and Offset of base are ignored.
	RunNQEAllWith(ctx context.Context, networkID string, base model.NQERun, maxRows int) (rows []map[string]any, total int64, truncated bool, err error)
	// SearchPaths runs a bounded path search.
	SearchPaths(ctx context.Context, networkID string, q model.PathQuery) (model.PathResult, error)
	// SearchPathsBulk runs many path searches against one snapshot in one request and returns one cell per query, in order (POST /networks/{n}/paths-bulk). Hops carry device names only.
	SearchPathsBulk(ctx context.Context, networkID string, queries []model.PathQuery, o model.BulkOptions) ([]model.BulkCell, error)
}

// QueryLibrary is the organization's NQE library and the data model.
type QueryLibrary interface {
	// AddOrgDirectories stages the directories (top-down, each with a trailing slash) as drafts in the caller's workspace; they are committed with the queries that
	// sit in them. On a failure the ones added so far are discarded again, so nothing half-finished stays.
	AddOrgDirectories(ctx context.Context, dirs []string) error
	// CommitOrgPaths commits every staged change at paths as ONE commit and returns the new head commit id (the commit call returns none, so it is read back).
	CommitOrgPaths(ctx context.Context, paths []string, title string, body string) (string, error)
	// DeleteOrgQuery removes a query from the organization's library and commits the removal.
	DeleteOrgQuery(ctx context.Context, path string, title string, body string) error
	// DiscardOrgDirectories drops directory drafts, deepest first (a parent cannot go while a child draft is under it).
	DiscardOrgDirectories(ctx context.Context, dirs []string) error
	// DiscardOrgDraft drops the caller's draft at exactly path (never a bulk discard, never anything under it).
	DiscardOrgDraft(ctx context.Context, path string) error
	// DiscardOrgDrafts drops the caller's drafts at (and under) paths. A path with no draft is not an error.
	DiscardOrgDrafts(ctx context.Context, paths []string) error
	// DraftAt reads the caller's own uncommitted change at exactly path, or nil when there is none.
	DraftAt(ctx context.Context, path string) (*model.OrgDraft, error)
	// DraftConflicts lists the caller's own uncommitted drafts at paths, one entry per path a draft touches (a move touches two), sorted by path then type. A draft is matched by its own path, by its directory and
	// name, or by the path of the query it was edited from (an edit or a delete carries only that basis path).
	DraftConflicts(ctx context.Context, paths []string) ([]model.DraftConflict, error)
	// NQECommitDryRun types the staged changes at paths against the library (and a snapshot's data model when snapshotID is set), including the queries that
	// import them. It commits nothing, but it reads what is staged.
	NQECommitDryRun(ctx context.Context, paths []string, snapshotID string) (*ports.NQECommitDryRun, error)
	// NQEHead returns the library's head commit id.
	NQEHead(ctx context.Context) (string, error)
	// OrgCommitChanges reads what a library commit last changed. commitID "" or "head" is the head commit.
	OrgCommitChanges(ctx context.Context, commitID string) (*model.OrgCommitInfo, error)
	// OrgDirectoriesWithQueries returns every directory (with a trailing slash, root excluded) that holds at least one committed query at or below it. The
	// API lists queries, not directories, so an EMPTY committed directory is not in this set: absence here means "not known to exist", not "does not exist".
	OrgDirectoriesWithQueries(ctx context.Context) (map[string]int, error)
	// OrgQuery reads one committed query by path, or nil when the library has none there.
	OrgQuery(ctx context.Context, path string) (*model.OrgQuery, error)
	// OrgQueryAt reads a saved query by path at a library commit (empty: the head).
	OrgQueryAt(ctx context.Context, path string, commitID string) (*model.OrgQuery, error)
	// OrgQueryByID reads a committed organization query's source by its stable id ("Q_..."), or nil when there is none.
	OrgQueryByID(ctx context.Context, queryID string) (*ports.NQEQuerySourceAtCommit, error)
	// OrgQueryByIDAt reads a saved query's source at a library commit (empty: the head).
	OrgQueryByIDAt(ctx context.Context, queryID string, commitID string) (*ports.NQEQuerySourceAtCommit, error)
	// OrgQueryPathByID finds the head path of a saved query by its id ("" when the head has none).
	OrgQueryPathByID(ctx context.Context, queryID string) (string, error)
	// OrgQuerySourceByID reads a saved query's source by its id at a commit ("" is the head).
	OrgQuerySourceByID(ctx context.Context, commitID string, queryID string) (string, bool, error)
	// SaveOrgQuery adds or replaces a query and commits it to the organization's library. When the staging or the commit fails the draft is discarded again so
	// nothing half-finished stays in the workspace.
	SaveOrgQuery(ctx context.Context, path string, source string, title string, body string) error
	// SaveOrgQueryInNewDirectories creates the missing enclosing directories (top-down, parents first), adds the query and commits the directories and the
	// query together. On any failure the drafts are removed again (the query first, then the directories deepest first) so nothing half-finished stays in
	// the workspace. dirs are written with a trailing slash; commit paths carry none.
	SaveOrgQueryInNewDirectories(ctx context.Context, dirs []string, path string, source string, title string, body string) error
	// StageOrgQuery stages a query's new source in the caller's workspace as a draft (nothing is committed or visible to the organization until a commit). A path that is
	// in the library's head is edited with Forward's editQuery; a new path is added (Forward refuses adding a path that exists, so the two are different calls).
	//
	// editQuery's basis is the query's id and the commit that LAST CHANGED that query (the lastCommitId of the head listing), NOT the library's head commit: Forward refuses
	// a new draft whose basis commit is not the query's own last changing commit (measured on a live library whose head had moved past the module's last change).
	StageOrgQuery(ctx context.Context, path string, source string) error
	// NQESchema reads the live NQE data model as this organization sees it: filtered by its feature settings and license tier, and with
	// network.extensions.<nqe_name> for each of its data files. A read: needs VIEW_NQE_LIBRARY, nothing else.
	NQESchema(ctx context.Context) (json.RawMessage, error)
}

// Changes is change sets, predictions and comparisons between snapshots.
type Changes interface {
	// ACLChangedDevices lists the devices whose ACLs changed, the most changed first. It carries counts, not rules: ACLRuleChanges lists one device's rules.
	ACLChangedDevices(ctx context.Context, beforeID string, afterID string) ([]model.ACLDeviceChange, error)
	// ACLRuleChanges lists one device's ACL rules that changed between two snapshots, in the order Forward returns them, with Forward's counts by kind of change.
	ACLRuleChanges(ctx context.Context, beforeID string, afterID string, device string) ([]model.ACLRuleChange, map[string]int, error)
	// AIPredictOverview has Forward's AI propose a name, description and tags for a change set (POST .../change-sets/{id}/overview-assists).
	AIPredictOverview(ctx context.Context, networkID string, changeSetID string) (*ports.PredictOverviewAssist, error)
	// AISummarizeChangeImpact has Forward's AI summarize the modeled impact between two snapshots (POST /api/diffs/{a}/{b}/impact-summary-assists).
	AISummarizeChangeImpact(ctx context.Context, beforeID string, afterID string) (string, error)
	// AISummarizeConfigDiff has Forward's AI summarize the configuration differences between two snapshots (POST /api/diffs/{a}/{b}/config-summary-assists). The diff content goes to Forward's AI service.
	AISummarizeConfigDiff(ctx context.Context, beforeID string, afterID string) (string, error)
	// AISummarizeFailures has Forward's AI explain why checks fail between two snapshots (GET /api/diffs/{a}/{b}/failure-summary-assist). Every uncached call is a model call and the route is a GET, so it is sent without retry.
	AISummarizeFailures(ctx context.Context, beforeID string, afterID string) (string, error)
	// AreaCounts reads every countable diff family. One request per family.
	AreaCounts(ctx context.Context, beforeID string, afterID string) ([]model.AreaCount, error)
	// BaseSnapshotID is the snapshot a change set was built on, or "" when the change set does not exist.
	BaseSnapshotID(ctx context.Context, networkID string, changeSetID string) (string, error)
	// ChangeContent reads the head commit and the draft of a change set.
	ChangeContent(ctx context.Context, networkID string, changeSetID string) ChangeContent
	// ChangeSet finds one change set by id. nil means the network has no such change set.
	ChangeSet(ctx context.Context, networkID string, changeSetID string) (*ports.ChangeSet, error)
	// ChangeSetChecks lists the change set's checks with their results on one snapshot (its base, or one of its predictions).
	ChangeSetChecks(ctx context.Context, networkID string, changeSetID string, snapshotID string) ([]ports.ChangeSetCheckResult, error)
	// ChangeSets lists the network's change sets.
	ChangeSets(ctx context.Context, networkID string) ([]ports.ChangeSet, error)
	// CheckRegressions lists checks with more violations, or that went from passing to FAIL/ERROR/TIMEOUT.
	// A check already failing before and unchanged is not a regression.
	CheckRegressions(ctx context.Context, beforeID string, afterID string) ([]model.Regression, error)
	// Checks lists a snapshot's checks. Disabled checks are returned marked, not dropped.
	Checks(ctx context.Context, snapshotID string) ([]model.CheckState, error)
	// CreateChangeSet makes an empty draft change set on a base snapshot.
	CreateChangeSet(ctx context.Context, networkID string, name string, description string, snapshotID string) (*ports.ChangeSet, error)
	// DeleteChangeSet removes a draft change set. Predicted snapshots it already made stay.
	DeleteChangeSet(ctx context.Context, networkID string, changeSetID string) error
	// FindPredictedSnapshot finds a predicted snapshot among the predictions of a change set (changeSetID, or every change set of the network when
	// empty) and returns it as a snapshot with the change set it belongs to. A prediction still being processed is listed there and not with the
	// network's snapshots. It returns nil when no change set lists it.
	FindPredictedSnapshot(ctx context.Context, networkID string, snapshotID string, changeSetID string) (*ports.Snapshot, string, error)
	// PredictedSnapshot is the newest PROCESSED predicted snapshot of a change set. Running Predict creates a
	// snapshot and costs compute, so it happens only when run is true. nil means there is nothing to compare,
	// which callers must report as unknown, never as "no change".
	PredictedSnapshot(ctx context.Context, networkID string, changeSetID string, run bool) (*ports.Snapshot, error)
	// PredictedSnapshots lists a change set's predictions (running none).
	PredictedSnapshots(ctx context.Context, networkID string, changeSetID string) ([]ports.PredictedSnapshot, error)
	// RunPrediction starts a prediction of the change set and waits for the predicted snapshot. The id and last state come back even when the wait ends in an error (a failed state, or a poll that failed), so a caller can name the snapshot and
	// say whether it failed or may still be running. err is nil only when the snapshot is PROCESSED.
	RunPrediction(ctx context.Context, networkID string, changeSetID string, note string) (PredictionRun, error)
	// SecurityRulesDiff reads a device's rulebases marked with how the change set alters them.
	SecurityRulesDiff(ctx context.Context, networkID string, changeSetID string, device string) (*ports.SecurityRuleTableDiff, error)
	// StageBGPAdvertisements records external BGP advertisements on a device of the draft.
	StageBGPAdvertisements(ctx context.Context, networkID string, changeSetID string, device string, ads []ports.BGPAdvertisement) error
	// StageCommands records CLI text on a device of the draft. It reaches no device.
	StageCommands(ctx context.Context, networkID string, changeSetID string, device string, commands string) error
	// SubnetConnectivity waits for the comparison to settle, up to timeout.
	SubnetConnectivity(ctx context.Context, beforeID string, afterID string, timeout time.Duration) (model.Connectivity, error)
	// UnlistedPredictions finds predicted snapshots that the network's snapshot list leaves out (Forward lists a prediction still being
	// processed only under its change set), reading the predictions of at most maxSets change sets. It returns them, how many change sets were
	// read and how many exist.
	UnlistedPredictions(ctx context.Context, networkID string, listed map[string]bool, maxSets int) ([]ports.Snapshot, int, int, error)
	// ValidateCommands asks Forward whether CLI text parses for a device, without staging it. An empty error list is not proof the
	// commands are right: the validator only knows the commands in its grammar.
	ValidateCommands(ctx context.Context, networkID string, changeSetID string, device string, commands string) ([]ports.CommandError, error)
	// PredictBGPAdvertisementReadinessFor reads whether devices are ready to take staged BGP advertisements.
	PredictBGPAdvertisementReadinessFor(ctx context.Context, networkID string, deviceNames []string) ([]*BGPReadiness, *ports.Response, error)
}

// Collection is collection, collectors and what a collection left out.
type Collection interface {
	// CollectionMetrics reads each device's collection duration and slowest command (an empty snapshotID means the latest processed).
	CollectionMetrics(ctx context.Context, networkID string, snapshotID string) (*ports.SnapshotCollectionMetrics, error)
	// DeviceConnTypes lists Forward's device connection types (GET /api/deviceConnTypes?for=ui) with their vendor, source type and related types.
	DeviceConnTypes(ctx context.Context) ([]ports.ConnTypeInfo, error)
	// DeviceTestStatuses lists a network's classic devices with their last connectivity test (configured type, discovered type, controllers).
	DeviceTestStatuses(ctx context.Context, networkID string) ([]ports.SourceTestStatus, error)
	// MissingDevices lists the unmodeled neighbours of a snapshot. Paths through them are incomplete.
	MissingDevices(ctx context.Context, networkID string, snapshotID string) ([]model.MissingDevice, error)
	// NewestSnapshot is the newest non-predicted snapshot in ANY state: a failed collection is the point of
	// looking. nil means the network has none.
	NewestSnapshot(ctx context.Context, networkID string) (*ports.Snapshot, error)
	// SNMPCollection reads the classic sources and their SNMP collection status. Forward sends a status only for a source with SNMP
	// collection enabled, so a source with none is "off or never ran", not "succeeded".
	SNMPCollection(ctx context.Context, networkID string) (model.SNMPState, error)
	// SnapshotExceptions returns the processing exceptions, and false when the caller may not read them (they
	// need the DEBUG_SNAPSHOTS permission). "Not read" must be reported as such, never as "none".
	SnapshotExceptions(ctx context.Context, snapshotID string) ([]model.Exception, bool, error)
	// SnapshotLogScan reads a device's whole collection log (up to scanBytes) in one pass, keeping the first headBytes of it as text and the summary of all of it.
	SnapshotLogScan(ctx context.Context, snapshotID string, device string, level string, headBytes int64, scanBytes int64) (*model.LogScan, error)
	// SnapshotMetrics reads the counts.
	SnapshotMetrics(ctx context.Context, snapshotID string) (model.Metrics, error)
	// Task reads a collector task.
	Task(ctx context.Context, taskID string) (model.CollectorTask, error)
	// CollectionProgress is the collection currently running for a network, if any.
	CollectionProgress(ctx context.Context, networkID string) (*ports.CollectionProgress, error)
	// CollectorAttachment reads which collector serves the network.
	CollectorAttachment(ctx context.Context, networkID string) (*ports.CollectorAttachment, error)
	// CollectorConcurrency says how many devices the network's collector collects at once: the configured value when one is set, the documented default otherwise (isDefault).
	// A collector is attached per network; a network with none, or a login that may not read collectors, is an error for the caller to say as a limit.
	CollectorConcurrency(ctx context.Context, networkID string) (name string, concurrency int, isDefault bool, err error)
	// CollectorTask reads one collector task. nil means there is no such task.
	CollectorTask(ctx context.Context, taskID string) (*ports.CollectorTask, error)
	// DeviceCollectionStatuses reads each device's collection status.
	DeviceCollectionStatuses(ctx context.Context, networkID string) ([]ports.DeviceCollectionStatus, error)
	// RecentTasks lists the network's most recent collector tasks (Forward filters the window before the network, so older
	// matching tasks can be outside it).
	RecentTasks(ctx context.Context, networkID string, limit int32) ([]ports.CollectorTask, error)
	// StartCollection starts a network collection and returns its task id. active is true when Forward refused because one is running.
	StartCollection(ctx context.Context, networkID string) (taskID string, active bool, err error)
	// StopCollectorTask cancels a running task (CANCEL, no snapshot) or ends it with what was collected (SKIP, makes a snapshot).
	StopCollectorTask(ctx context.Context, taskID string, action string, note string) error
}

// Networks is networks, workspaces and organizations.
type Networks interface {
	// AddEndpoints adds endpoints of one type to a network.
	AddEndpoints(ctx context.Context, networkID string, endpointType string, eps []ports.Endpoint) error
	// CreateWorkspace creates a workspace network under a parent (never under another workspace; Forward refuses).
	CreateWorkspace(ctx context.Context, parentID string, req ports.WorkspaceNetworkRequest) (*ports.Network, error)
	// DeleteNetwork deletes a network and returns its last representation. Callers must only pass a workspace they created.
	DeleteNetwork(ctx context.Context, networkID string) error
	// DeleteOrganization deletes an organization through the OrganizationDeleter seam, or (CLI build only) directly.
	DeleteOrganization(ctx context.Context, orgID string) error
	// Networks lists every network the login can see.
	Networks(ctx context.Context) ([]ports.Network, error)
}

// Inventory is checks, synthetic nodes, WAN circuits and other network objects.
type Inventory interface {
	// AllChecks lists a snapshot's checks with the given statuses (all when empty).
	AllChecks(ctx context.Context, snapshotID string, statuses []string) ([]ports.Check, error)
	// BackdateSynthetic applies the CURRENT configuration of a synthetic device kind from an existing snapshot onward and invalidates that snapshot and
	// every later one, so they reprocess. kind "wan-circuit" is the WAN circuits; others are the SDK's synthetic node kinds.
	BackdateSynthetic(ctx context.Context, networkID string, kind string, snapshotID string) error
	// CVEIndex reads when the vulnerability index was built and last updated.
	CVEIndex(ctx context.Context) (*ports.CVEIndexMetadata, error)
	// CapabilityStatuses is what the SDK has learned about the build. Without a build profile these are "unknown" until a call
	// succeeds, so unknown is not unsupported.
	CapabilityStatuses() []ports.CapabilityStatus
	// CheckDetail reads one check with its diagnosis.
	CheckDetail(ctx context.Context, snapshotID string, checkID string) (*ports.CheckDetail, error)
	// ClassicDevices lists the devices Forward is told to collect. Credentials are ids here, never secrets.
	ClassicDevices(ctx context.Context, networkID string) ([]ports.ClassicDevice, error)
	// CompatibleSyntheticQueries lists the saved queries whose rows fit a node kind.
	CompatibleSyntheticQueries(ctx context.Context, networkID string, kind ports.SyntheticNodeKind) ([]ports.SyntheticDeviceQuery, error)
	// ComputeSyntheticQuery runs a query as if it were attached to a node of the kind, changing nothing, and returns the connections it would
	// generate or the reason it cannot.
	ComputeSyntheticQuery(ctx context.Context, networkID string, kind ports.SyntheticNodeKind, queryID string) (*ports.SyntheticQueryResult, error)
	// CreateCheck adds a check to a snapshot and returns it as Forward evaluated it. persistent makes later snapshots inherit it.
	CreateCheck(ctx context.Context, snapshotID string, c ports.NewCheck, persistent bool) (*ports.CheckDetail, error)
	// CurrentUser reads the login.
	CurrentUser(ctx context.Context) (*ports.User, error)
	// DeactivateCheck stops one check evaluating. It is the only deactivation the skills use: never the whole snapshot.
	DeactivateCheck(ctx context.Context, snapshotID string, checkID string) error
	DeleteWanCircuit(ctx context.Context, networkID string, name string) error
	// Endpoints lists the collection endpoints (cloud, controllers).
	Endpoints(ctx context.Context, networkID string) ([]ports.Endpoint, error)
	// InternetNode reads the network's internet node. nil with no error means none is modelled.
	InternetNode(ctx context.Context, networkID string) (*ports.SyntheticNode, error)
	// InternetSuggestions are the connections Forward suggests for the internet node, from the latest processed snapshot.
	InternetSuggestions(ctx context.Context, networkID string) ([]ports.InternetConnectionSuggestion, error)
	// JumpServers lists the jump servers.
	JumpServers(ctx context.Context, networkID string) ([]ports.JumpServer, error)
	// LinkOverrides reads the manual topology links (present) and suppressed links (absent) of a snapshot.
	LinkOverrides(ctx context.Context, snapshotID string) (*ports.TopologyOverrides, error)
	// NonDefaultProperties reads the organization properties that differ from Forward's defaults, sorted by name.
	NonDefaultProperties(ctx context.Context) (map[string]string, []string, error)
	// Organization reads the login's organization.
	Organization(ctx context.Context) (*ports.Organization, error)
	// PredefinedChecks lists Forward's built-in check catalogue.
	PredefinedChecks(ctx context.Context) ([]ports.PredefinedCheck, error)
	// Proxies lists the collection proxies.
	Proxies(ctx context.Context, networkID string) ([]ports.ProxyServer, error)
	// PutWanCircuit creates or replaces one circuit; DeleteWanCircuit removes one (an absent circuit is not an error).
	PutWanCircuit(ctx context.Context, networkID string, c ports.WanCircuit) error
	// SetInternetExcludedSubnets REPLACES the internet node's list of public subnets that must not be located at it, and returns the node as Forward now
	// holds it. An empty list clears it; the SDK refuses a nil one.
	SetInternetExcludedSubnets(ctx context.Context, networkID string, subnets []string) (*ports.SyntheticNode, error)
	// SetSyntheticQuery attaches a query to a node (queryID "" detaches it) and returns the node as Forward now holds it.
	SetSyntheticQuery(ctx context.Context, networkID string, kind ports.SyntheticNodeKind, name string, queryID string) (*ports.SyntheticNode, error)
	// SyntheticNode reads one synthetic node of any kind (nil when absent), including its NQE query and what the query generated.
	SyntheticNode(ctx context.Context, networkID string, kind ports.SyntheticNodeKind, name string) (*ports.SyntheticNode, error)
	// SyntheticNodes lists the network's intranet nodes or L3 VPNs.
	SyntheticNodes(ctx context.Context, networkID string, kind ports.SyntheticNodeKind) ([]ports.SyntheticNode, error)
	// Version reads the Forward build.
	Version(ctx context.Context) (*ports.APIVersion, error)
	WanCircuit(ctx context.Context, networkID string, name string) (*ports.WanCircuit, error)
	// WanCircuits lists the network's WAN circuits; WanCircuit reads one (nil when absent).
	WanCircuits(ctx context.Context, networkID string) ([]ports.WanCircuit, error)
	// DecoratorsGet reads one NQE decorator.
	DecoratorsGet(ctx context.Context, name string) (*ports.Decorator, *ports.Response, error)
	// PropertiesDescribeOrganization reads the catalogue of an organization's properties.
	PropertiesDescribeOrganization(ctx context.Context, orgID string) (*OrganizationPropertyCatalog, *ports.Response, error)
}

// Topology is links, locations, tags and aliases.
type Topology interface {
	// Aliases lists a snapshot's aliases (named groups of hosts, devices, interfaces or headers).
	Aliases(ctx context.Context, snapshotID string) ([]ports.Alias, error)
	// Links lists a snapshot's physical links as port pairs (each port is "<device> <interface>").
	Links(ctx context.Context, snapshotID string) ([]ports.TopologyLink, error)
	// Locations lists the network's defined locations (sites).
	Locations(ctx context.Context, networkID string) ([]ports.Location, error)
	// Tags lists the network's device tags with the devices that carry them.
	Tags(ctx context.Context, networkID string) ([]ports.DeviceTag, error)
	// AddDeviceTagsAt puts existing tags on devices from one snapshot on (an empty snapshot id writes at the staging instant: the next snapshot). The devices must be names in the snapshot.
	AddDeviceTagsAt(ctx context.Context, networkID string, snapshotID string, devices []string, tags []string) error
	// DeviceTagsAt lists the tag definitions with the devices that carry each as of one snapshot (an empty snapshot id reads the staging instant, as DeviceTags does).
	DeviceTagsAt(ctx context.Context, networkID string, snapshotID string) ([]ports.DeviceTag, error)
	// EditLinkOverrides applies additions and removals of manual and suppressed links to one snapshot's topology.
	EditLinkOverrides(ctx context.Context, snapshotID string, e ports.TopologyOverridesEdit) error
	// RemoveDeviceTagsAt takes tags off devices from one snapshot on (an empty snapshot id writes at the staging instant).
	RemoveDeviceTagsAt(ctx context.Context, networkID string, snapshotID string, devices []string, tags []string) error
	// Alias reads one alias active at a snapshot; nil with no error means none is active under that name.
	Alias(ctx context.Context, snapshotID string, name string) (*ports.Alias, error)
	// DeactivateAlias ends an alias at a snapshot (and so for every later one); an alias not active there counts as success.
	DeactivateAlias(ctx context.Context, snapshotID string, name string) (*ports.Alias, error)
	// PutAlias creates an alias or replaces the definition of the one with that name. It applies to the snapshot and every later one.
	PutAlias(ctx context.Context, snapshotID string, b ports.AliasBuilder) (*ports.Alias, error)
}

// Files is collected files, data files and data connectors.
type Files interface {
	// DeviceFile downloads one raw file, at most maxBytes of it. truncated says the file was longer; the transfer
	// is stopped at the cap rather than downloaded and discarded.
	DeviceFile(ctx context.Context, networkID string, device string, file string, snapshotID string, maxBytes int) (data []byte, truncated bool, err error)
	// DeviceFiles lists the raw files Forward collected for one device.
	DeviceFiles(ctx context.Context, networkID string, device string, snapshotID string) ([]ports.DeviceFile, error)
	// DiffFiles lists which devices' collected files changed between two snapshots. fileType is CONFIG, STATE, CUSTOM or "".
	DiffFiles(ctx context.Context, before string, after string, fileType string) ([]FileDiff, error)
	// AddDataFile uploads a new data file, attached to no network yet.
	AddDataFile(ctx context.Context, req ports.DataFileCreateRequest, content []byte) (*ports.DataFile, error)
	// AssessDataFileReplacement reports whether content could replace the stored file without breaking queries that read it. Changes nothing.
	AssessDataFileReplacement(ctx context.Context, name string, content []byte, headers []string) (bool, error)
	// AttachDataFile attaches an existing data file to a network: its later snapshots carry it.
	AttachDataFile(ctx context.Context, networkID string, name string) error
	// DataFileContent reads up to maxBytes of a stored data file's content into dst; truncated says the file was longer.
	DataFileContent(ctx context.Context, name string, maxBytes int64, dst io.Writer) (truncated bool, err error)
	// DataFiles lists the organization's data files (uploaded datasets a network's queries can join, as network.extensions.<nqeName>).
	DataFiles(ctx context.Context) ([]ports.DataFile, error)
	// DataFilesForNetwork lists the data-file names attached to one network.
	DataFilesForNetwork(ctx context.Context, networkID string) ([]string, error)
	// DeleteDataFile removes a data file from the organization's library and so from every network that carries it; a file that does not exist counts as success. The content is not kept.
	DeleteDataFile(ctx context.Context, name string) error
	// DetachDataFile removes a data file from a network: its later snapshots stop carrying it (network.extensions.<nqeName>.status reads MISSING).
	DetachDataFile(ctx context.Context, networkID string, name string) error
	// ReplaceDataFile replaces an existing data file's content (the file keeps its name, type and attachments).
	ReplaceDataFile(ctx context.Context, name string, content []byte, headers []string) (*ports.DataFile, error)
	// AddDataConnector creates a connector on a network.
	AddDataConnector(ctx context.Context, networkID string, req ports.NewDataConnector) (*ports.DataConnector, error)
	// DataConnector reads one connector, or nil if it does not exist.
	DataConnector(ctx context.Context, networkID string, name string, opts ports.DataConnectorReadOptions) (*ports.DataConnector, error)
	// DeleteDataConnector removes a connector; a 404 counts as success.
	DeleteDataConnector(ctx context.Context, networkID string, name string) error
	// TestDataConnector runs a connectivity test of the stored connector and blocks until it finishes (its result is also stored by Forward as the
	// connector's TestResult). A failed test is a result with Error set, not a Go error; give the call enough deadline (Forward's own ceiling is 60s).
	TestDataConnector(ctx context.Context, networkID string, name string) (*ports.DataConnectorTestResult, error)
	// UpdateDataConnector changes the stated parts of an existing connector.
	UpdateDataConnector(ctx context.Context, networkID string, name string, patch ports.DataConnectorPatch) (*ports.DataConnector, error)
}

// Settings is organization properties and endpoint profiles.
type Settings interface {
	// ClearOrgProperty removes the organization's override, so the deployment default applies again (DELETE /api/config/{property}).
	ClearOrgProperty(ctx context.Context, name string) error
	// ClearOrgPropertyFor removes another organization's override (DELETE /api/orgs/{id}/config/{property}).
	ClearOrgPropertyFor(ctx context.Context, orgID string, name string) error
	// EffectiveOrgConfig reads only the effective values (one request): the property names are lower case, the values as Forward serialises them. It is what a skill
	// that needs one or two properties reads, instead of the five views OrgConfig takes.
	EffectiveOrgConfig(ctx context.Context) (map[string]string, error)
	// EffectiveOrgConfigFor reads another organization's effective values (one request).
	EffectiveOrgConfigFor(ctx context.Context, orgID string) (map[string]string, error)
	// OrgConfig reads the five views. It never returns an error: each failed read is recorded in Errs.
	OrgConfig(ctx context.Context) model.OrgConfig
	// OrgConfigFor reads another organization's configuration through the Forward-support routes (GET /api/orgs/{id}/config) plus the deployment defaults. Effective and Configured are
	// required: a login without support permission gets a 403 there and Effective stays nil with the reason in Errs. It never writes and never touches global-config.
	OrgConfigFor(ctx context.Context, orgID string) model.OrgConfig
	// OrgName is the name of the organization with this id, from the organization list ("" when the login cannot list it or the id is not there).
	OrgName(ctx context.Context, orgID string) string
	// PredictFlags reads the Predict flags one property at a time. The names are lower case, as OrgConfig.Effective has them. A flag that could not be read is absent and named in errs with Forward's reason;
	// a property this Forward does not define (an older release) is absent and not an error: the caller's release default says so.
	PredictFlags(ctx context.Context) (values map[string]string, errs map[string]string)
	// SetOrgProperty sets an organization override for the login's own organization (PUT /api/config/{property}; needs the organization-settings permission).
	SetOrgProperty(ctx context.Context, name string, value string) error
	// SetOrgPropertyFor sets an override on another organization (PUT /api/orgs/{id}/config/{property}; needs Forward support permission).
	SetOrgPropertyFor(ctx context.Context, orgID string, name string, value string) error
	// AssignEndpointProfile points one endpoint at a profile (its type must match the profile's).
	AssignEndpointProfile(ctx context.Context, networkID string, endpoint string, endpointType string, profileID string) error
	// CreateEndpointProfile creates a profile from a definition (the read type: only the fields of its type are sent) and returns the stored one.
	CreateEndpointProfile(ctx context.Context, def ports.EndpointProfile) (*ports.EndpointProfile, error)
	// DeleteEndpointProfile removes a profile. Forward refuses (ErrProfileInUse) while any endpoint in the organization uses it; a missing profile is success.
	DeleteEndpointProfile(ctx context.Context, profileID string) error
	// EndpointProfiles lists every endpoint profile of the organization (profiles are organization-wide, not per network).
	EndpointProfiles(ctx context.Context) ([]ports.EndpointProfile, error)
}

// Monitoring is performance metrics and vulnerabilities.
type Monitoring interface {
	// DeviceHistory returns the metric history of the named devices.
	DeviceHistory(ctx context.Context, networkID string, q ports.MetricQuery, devices []string) ([]ports.DeviceMetricHistory, error)
	// DeviceMetrics reads the latest device metric of one type.
	DeviceMetrics(ctx context.Context, networkID string, q ports.MetricQuery) ([]ports.DeviceMetric, error)
	// InterfaceHistory returns the metric history of interfaces, in the query's device/interface filter.
	InterfaceHistory(ctx context.Context, networkID string, q ports.MetricQuery, ifaces []ports.InterfaceWithDirection) ([]ports.InterfaceMetricHistory, error)
	// InterfaceMetrics reads the latest interface metric of one type and direction.
	InterfaceMetrics(ctx context.Context, networkID string, q ports.MetricQuery) ([]ports.InterfaceMetric, error)
	// UnhealthyDevices returns Forward's own unhealthy-device document.
	UnhealthyDevices(ctx context.Context, networkID string, q ports.MetricQuery) ([]byte, error)
	// UnhealthyInterfaces returns Forward's own unhealthy-interface document for the given devices.
	UnhealthyInterfaces(ctx context.Context, networkID string, q ports.MetricQuery, devices []string) ([]byte, error)
	// CVEDetail reads one CVE with its per-device verdicts. found is false when Forward has no such CVE among
	// those that may affect the network (it does not say whether the CVE exists at all).
	CVEDetail(ctx context.Context, networkID string, cveID string, snapshotID string) (model.CVEDetail, bool, error)
	// CVEDetectionLogic reads it. A feature-gated answer (the property is off) and an unknown CVE are returned as the error Forward gave; the caller says which.
	CVEDetectionLogic(ctx context.Context, cveID string) (model.CVEDetectionLogic, error)
	// NetworkVulnerabilities lists the CVEs that may affect a network, worst first: highest severity, then known
	// exploited, then most exposed devices. indexInfo says which CVE index the answer came from.
	NetworkVulnerabilities(ctx context.Context, networkID string, snapshotID string, internet *bool) ([]model.CVE, string, error)
	// PerformanceReadiness reads whether a network is ready to collect performance data.
	PerformanceReadiness(ctx context.Context, networkID string) (*PerformanceReadiness, *ports.Response, error)
	// PerformanceUploadPayload sends one performance data payload as a collector.
	PerformanceUploadPayload(ctx context.Context, networkID, collectorUsername, collectorPassword string, payload PerformancePayload) (*ports.Response, error)
}
