package session

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// Request is one request a run sent that can change something, and how Forward answered it. Status 0 is no answer.
type Request struct {
	Method, Path string
	Status       int
}

// Name is how a result names the request: "DELETE /api/networks/n1/classic-devices/old1".
func (r Request) Name() string { return r.Method + " " + r.Path }

// Accepted: Forward answered with success. Refused: a 4xx to this request itself, so it did not act. Uncertain: a 5xx or no answer, so it may have acted.
func (r Request) Accepted() bool  { return r.Status >= 200 && r.Status < 400 }
func (r Request) Refused() bool   { return r.Status >= 400 && r.Status < 500 }
func (r Request) Uncertain() bool { return !r.Accepted() && !r.Refused() }

// Run is what one skill run sent. It travels in the run's context, so runs that share a session and a client do not see each other's requests.
type Run struct {
	mu      sync.Mutex
	sent    []Request
	refused map[string]int // requests a guard in this process refused before they were sent, by "METHOD path"
}

type runKey struct{}

// WithRun returns a context that records, in the returned Run, every request sent with it that can change something.
func WithRun(ctx context.Context) (context.Context, *Run) {
	r := &Run{}
	return context.WithValue(ctx, runKey{}, r), r
}

// RunFrom returns the Run recording for ctx, or nil.
func RunFrom(ctx context.Context) *Run {
	r, _ := ctx.Value(runKey{}).(*Run)
	return r
}

// NoteRequest records a request of the run in ctx, when it can change something. It does nothing outside a run.
func NoteRequest(ctx context.Context, method, path, operation string, status int) {
	r := RunFrom(ctx)
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if k := method + " " + path; status == 0 && r.refused[k] > 0 {
		r.refused[k]-- // a local guard refused it: it was not sent, so the transport error that follows is not an unknown outcome
		return
	}
	if CanChange(method, path, operation) {
		r.sent = append(r.sent, Request{method, path, status})
	}
}

// NoteNotSent records that a guard in this process refused a request before it was sent; the transport error that follows for it is then not counted.
func NoteNotSent(ctx context.Context, method, path string) {
	if r := RunFrom(ctx); r != nil && CanChange(method, path, "") { // a refused read is never recorded, so it needs no count
		r.mu.Lock()
		if r.refused == nil {
			r.refused = map[string]int{}
		}
		r.refused[method+" "+path]++
		r.mu.Unlock()
	}
}

// NoteHostDelete records a deletion a host's injected deleter performed: the module cannot see its requests, so the run is told what it asked for.
func NoteHostDelete(ctx context.Context, kind, id string, err error) {
	status := 200
	if err != nil {
		status = 0 // the deleter failed after it may have sent: unknown
	}
	NoteRequest(ctx, http.MethodDelete, fmt.Sprintf("%s %s (through the host's deleter)", kind, id), "", status)
}

// Sent returns the requests of the run in the order they were sent.
func (r *Run) Sent() []Request {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Request(nil), r.sent...)
}

// MayHaveChanged reports whether any request of the run was accepted or has an unknown outcome, and names the accepted ones.
func (r *Run) MayHaveChanged() (bool, []string) {
	var accepted []string
	may := false
	for _, q := range r.Sent() {
		if q.Accepted() {
			accepted = append(accepted, q.Name())
			may = true
		} else if q.Uncertain() {
			may = true
		}
	}
	return may, accepted
}

// readOperations are the requests that use another method than GET and only read. This is the one list; a request that is not on it counts as a write, so a new call is treated as one until it is added here.
// A request is matched by the operation name the SDK gives it, or by method and path when it has none.
var readOperations = map[string]bool{
	"Licensing.Decode":           true,
	"Networks.Paths":             true,
	"Networks.PathsBulk":         true,
	"Networks.PathsBulkSeq":      true,
	"Networks.InterestingPaths":  true,
	"Networks.CheckAccess":       true,
	"NQERepository.CommitDryRun": true,
	"NQE.RunMetrics":             true,
}

// readPaths are the NQE runs and diffs, which the SDK does not name: POST /api/nqe (sync), POST /api/networks/{id}/nqe-executions (async start) and
// POST /api/nqe-diffs/{before}/{after}. Matched on the path without its query, exactly.
var readPaths = regexp.MustCompile(`^POST (/api/nqe|/api/networks/[^/]+/nqe-executions|/api/nqe-diffs/[^/]+/[^/]+)$`)

// CanChange is the one rule for whether a request can change something: every request that is not a GET or HEAD, except the reads named in readOperations and readPaths.
func CanChange(method, path, operation string) bool {
	switch strings.ToUpper(method) {
	case http.MethodGet, http.MethodHead:
		return false
	}
	if readOperations[operation] || readPaths.MatchString(strings.ToUpper(method)+" "+path) {
		return false
	}
	return true
}
