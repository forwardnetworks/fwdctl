package skills_test

import (
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/fwdtest"
	"github.com/forwardnetworks/fwdctl/skills"
)

// A field agent waiting hours for advanced reachability wrote its own pollers around inspect-snapshots because nothing named the CLI's wait.
// Every result that leaves a snapshot or its advanced reachability running names `fwdctl wait snapshot` with the real ids, and the flag for
// advanced reachability when that is what runs; a result with nothing running does not.

const waitCmd = "fwdctl wait snapshot --network n1 --snapshot s1"
const waitAdv = waitCmd + " --advanced-reachability"

func TestAdvancedReachabilityNamesTheWaitCommand(t *testing.T) {
	for _, tc := range []struct{ name, before, in string }{
		{"dry run", "UNPROCESSED", `{"network_id":"n1","snapshot_id":"s1"}`},
		{"apply", "UNPROCESSED", `{"network_id":"n1","snapshot_id":"s1","apply":true}`},
		{"already running", "PROCESSING", `{"network_id":"n1","snapshot_id":"s1","apply":true}`},
	} {
		r, _ := mustRun(t, "edit-advanced-reachability", advRoutes(tc.before, "PROCESSING", accept()), tc.in)
		if l := strings.Join(r.Limits, "|"); !strings.Contains(l, waitAdv) {
			t.Errorf("%s: limits do not name %q: %s", tc.name, waitAdv, l)
		}
	}
}

func TestInspectSnapshotsNamesTheWaitCommandOnlyWhileSomethingRuns(t *testing.T) {
	processing := fwdtest.Snap("s1", "PROCESSING", "COLLECTION", "2026-09-01T00:00:00.000Z")
	for _, tc := range []struct {
		name string
		sn   map[string]any
		want string // "" = no wait command at all
	}{
		{"snapshot processing", processing, waitCmd},
		{"advanced reachability processing", advSnap("PROCESSING"), waitAdv},
		{"all done", advSnap("PROCESSED"), ""},
	} {
		r, _ := mustRun(t, "inspect-snapshots", map[string]fwdtest.Handler{snapsPath: fwdtest.Snapshots(tc.sn)}, `{"network_id":"n1","snapshot_id":"s1"}`)
		l := strings.Join(r.Limits, "|")
		if tc.want == "" {
			if strings.Contains(l, "fwdctl wait") {
				t.Errorf("%s: nothing runs, yet the limits name a wait: %s", tc.name, l)
			}
			continue
		}
		if !strings.Contains(l, tc.want) {
			t.Errorf("%s: limits do not name %q: %s", tc.name, tc.want, l)
		}
		if tc.want == waitCmd && strings.Contains(l, waitAdv) {
			t.Errorf("%s: only the snapshot runs, yet the wait asks for advanced reachability: %s", tc.name, l)
		}
	}
}

func TestRouterSendsWaitQuestionsToTheSnapshotRead(t *testing.T) {
	for _, q := range []string{
		"wait until the snapshot is processed",
		"wait for advanced reachability to finish",
		"is the reprocess done yet",
		"watch the snapshot until processing finishes",
	} {
		got, err := skills.Route(q, 1)
		if err != nil || len(got) == 0 || got[0].Skill != "inspect-snapshots" {
			t.Errorf("%q routes to %+v (%v), want inspect-snapshots", q, got, err)
		}
	}
}
