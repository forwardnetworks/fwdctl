// Package nqelint is the NQE linter, editor support and synthetic-device row checker. The public source tree carries only this stub: the NQE authoring
// tooling is not part of the public API client, and the official release binaries include the real one. Every function here reports that it is not available.
package nqelint

import (
	"errors"
	"io"

	"github.com/forwardnetworks/fwdctl/nqeport"
)

// ErrNotInThisBuild is what the authoring features answer in a build from the public source.
var ErrNotInThisBuild = errors.New("NQE authoring tools (lint, format, editor support) are not in this build: use an official fwdctl release binary")

// Available is false: nothing here parses or checks NQE, so no caller may report a query as checked, valid or without parameters.
func Available() bool { return false }

// UseOrgSchema is unavailable in the public source build.
func UseOrgSchema([]byte) (added, removed int, err error) { return 0, 0, ErrNotInThisBuild }

// UseOrgSchemaDiff is unavailable in the public source build.
func UseOrgSchemaDiff([]byte) (added, removed int, removedPaths []string, err error) {
	return 0, 0, nil, ErrNotInThisBuild
}

// ResetOrgSchema is a no-op in the public source build.
func ResetOrgSchema() {}

// SetFeatures is unavailable in the public source build.
func SetFeatures([]string) error { return ErrNotInThisBuild }

// ResetFeatures is a no-op in the public source build.
func ResetFeatures() {}

// ExperimentalRule is one experimental lint rule; the public source tree has none.
type ExperimentalRule struct {
	Name     string `json:"name"`
	Doc      string `json:"doc"`
	Evidence string `json:"evidence"`
}

// ExperimentalRules lists nothing in the public source build.
func ExperimentalRules() []ExperimentalRule { return nil }

// ExperimentalOn is false in the public source build.
func ExperimentalOn(string) bool { return false }

// SetExperimental is unavailable in the public source build.
func SetExperimental([]string) error { return ErrNotInThisBuild }

// ResetExperimental is a no-op in the public source build.
func ResetExperimental() {}

// Program is a parsed query; the public source build cannot parse NQE.
type Program struct{ Imports []string }

// Parse reports that the parser is not in this build.
func Parse(string) (*Program, []Diagnostic) {
	return nil, []Diagnostic{{Severity: "error", Code: "not-in-this-build", Message: ErrNotInThisBuild.Error()}}
}

// ExtensionRefs finds nothing in this build.
func ExtensionRefs(string) []string { return nil }

// Diagnostic is one finding. Line and Column are 1-based.
type Diagnostic struct {
	Severity string `json:"severity"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Length   int    `json:"length,omitempty"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	Fix      string `json:"fix,omitempty"`
	Hint     string `json:"hint,omitempty"`
}

// HasErrors reports whether any diagnostic is an error.
func HasErrors(d []Diagnostic) bool {
	for _, x := range d {
		if x.Severity == "error" {
			return true
		}
	}
	return false
}

// CorporaPresent is false in this build.
func CorporaPresent() bool { return false }

// Lint finds nothing in this build and says why in one warning, so a clean result is never read as a pass.
func Lint(src string) []Diagnostic {
	return []Diagnostic{{Severity: "warning", Line: 1, Column: 1, Code: "no-authoring-tools", Message: ErrNotInThisBuild.Error() + "; validate-nqe-query asks Forward"}}
}

// LintWith is Lint.
func LintWith(src string, _ ModuleSource) []Diagnostic { return Lint(src) }

// DeprecationNotes is empty in this build: Lint finds no deprecated construct here (its one warning says the tools are absent).
func DeprecationNotes([]Diagnostic) []string { return nil }

// ModuleSig is an imported module's signature (not available here).
type ModuleSig struct{}

// ModuleSource resolves imported modules.
type ModuleSource interface {
	Module(path string) (*ModuleSig, error)
}

type none struct{}

func (none) Module(string) (*ModuleSig, error) { return nil, ErrNotInThisBuild }

// Modules is the default module source.
var Modules ModuleSource = none{}

// Dir and LibraryDir read modules from a directory (not available here).
func Dir(nqeport.Files, string) ModuleSource        { return none{} }
func LibraryDir(nqeport.Files, string) ModuleSource { return none{} }

// Format is not available in this build.
func Format(string) (string, error) { return "", ErrNotInThisBuild }

// ServeLSP is not available in this build.
func ServeLSP(io.Reader, io.Writer) error { return ErrNotInThisBuild }

// LSPOptions tunes the language server (it does not run in this build).
type LSPOptions struct {
	FeaturesFixed bool
	Files         nqeport.Files
	Log           func(string)
}

// ServeLSPWith is ServeLSP with options; the language server is not in this build.
func ServeLSPWith(io.Reader, io.Writer, LSPOptions) error { return ErrNotInThisBuild }

// ProjectFeatures names no features in this build (it has no data model to gate).
func ProjectFeatures(nqeport.Files, string) ([]string, string) { return nil, "" }

// CompletionItem is one editor completion.
type CompletionItem struct {
	Label      string `json:"label"`
	Kind       string `json:"kind"`
	Detail     string `json:"detail,omitempty"`
	Doc        string `json:"doc,omitempty"`
	Deprecated bool   `json:"deprecated,omitempty"`
}

// CompleteAtWith offers nothing in this build.
func CompleteAtWith(string, int, int, ModuleSource) []CompletionItem { return nil }

// Hover is the text for a position.
type Hover struct {
	Span     Span
	Markdown string
}

// Span is a source range, 1-based line and column; the end column is exclusive.
type Span struct{ Line, Col, EndLine, EndCol int }

// Analysis is a parsed query (not available here).
type Analysis struct{}

// AnalyzeWith returns an empty analysis.
func AnalyzeWith(string, ModuleSource) *Analysis { return &Analysis{} }

// HoverAt has nothing to show in this build.
func (*Analysis) HoverAt(int, int) *Hover { return nil }

// CheckSyntheticRows cannot check in this build; the caller says so.
func CheckSyntheticRows(string, string) ([]Diagnostic, error) { return nil, nil }

// SyntheticKindNames lists the synthetic device kinds.
func SyntheticKindNames() []string {
	return []string{"adjacent-network", "internet", "intranet", "l2vpn", "l3vpn"}
}

// BundleSource gives a bundle the source of a library module (not available here).
type BundleSource interface {
	Source(path string) (string, error)
}

// ErrNoSuchModule is what a BundleSource returns for a path it does not hold.
var ErrNoSuchModule = errors.New("no such module")

// Bundle is not available in this build.
func Bundle(string, BundleSource) (string, []string, error) { return "", nil, ErrNotInThisBuild }

// BustCache is not available in the public build (it needs the query parser).
func BustCache(string, string) (string, error) { return "", ErrNotInThisBuild }

// QueryParams finds nothing in this build.
func QueryParams(string) []string { return nil }

// QueryParam is one parameter of a query's @query declaration (this build cannot read it).
type QueryParam struct {
	Name    string
	Type    string
	Example any
}

// QueryParamSpecs finds nothing in this build: the query language tooling is not part of the public source.
func QueryParamSpecs(string) ([]QueryParam, error) { return nil, nil }

// DecoratorColumn is one column a decorator joins on or shows (the check does not run in this build).
type DecoratorColumn struct {
	Name, Type, Role string
}

// CheckDecoratorColumns has nothing to check against in this build.
func CheckDecoratorColumns(string, []DecoratorColumn) []Diagnostic { return nil }
