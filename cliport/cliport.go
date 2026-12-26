// Package cliport is the port between the fwdctl commands and what the composition root gives them: the session, and the domain values a
// command prints or reads, which an adapter may not import from the domain itself.
package cliport

import (
	"context"
	"time"

	"github.com/forwardnetworks/fwdctl/knowledge"
	"github.com/forwardnetworks/fwdctl/model"
	"github.com/forwardnetworks/fwdctl/nqeschema"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// Session is what a command needs from a Forward session: what a skill needs, and the few calls only the command line makes.
type Session interface {
	session.Session

	// OrgModuleSource reads one library module's source as committed.
	OrgModuleSource(ctx context.Context, commitID, path string) (string, bool, error)
	// OrgModuleAt is OrgModuleSource with the module's query id.
	OrgModuleAt(ctx context.Context, commitID, path string) (source, queryID string, found bool, err error)
	// RunNQEAsync runs a query as an asynchronous execution and reads its rows.
	RunNQEAsync(ctx context.Context, networkID string, r model.NQERun, maxRows int, timeout time.Duration) ([]map[string]any, int64, model.NQEMeta, error)
	// RunNQEPage reads one page of a query's rows.
	RunNQEPage(ctx context.Context, networkID string, r model.NQERun, limit, offset int, async bool, timeout time.Duration) ([]map[string]any, int64, model.NQEMeta, error)
	// SetProgress sets the hook long transfers report to.
	SetProgress(model.ProgressFunc)
}

// The result envelope, as a command prints it.
type (
	Result  = result.Result
	Status  = result.Status
	Context = result.Context
)

// The result's statuses and modes.
const (
	OK         = result.OK
	Failed     = result.Failed
	Unknown    = result.Unknown
	Error      = result.Error
	ModeDryRun = result.ModeDryRun
)

// NewError is result.NewError.
func NewError(skill, message string, ctx Context) Result { return result.NewError(skill, message, ctx) }

// The NQE data model, as the schema commands read it.
type (
	Model   = nqeschema.Model
	Feature = nqeschema.Feature
	Finding = nqeschema.Finding
)

// LoadModel is nqeschema.Load.
func LoadModel() (*Model, error) { return nqeschema.Load() }

// Features is nqeschema.Features.
func Features() []Feature { return nqeschema.Features() }

// EnabledFeatures is nqeschema.EnabledFeatures.
func EnabledFeatures() []string { return nqeschema.EnabledFeatures() }

// AuthoringRef is knowledge.AuthoringRef.
func AuthoringRef(name string) (string, bool) { return knowledge.AuthoringRef(name) }
