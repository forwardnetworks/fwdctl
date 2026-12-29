package skills_test

import (
	"testing"

	"github.com/forwardnetworks/fwdctl/nqelint"
)

// Every skip asks nqelint.Available, false only in the public source build: data that stops loading here fails its test.
// The public source build carries no NQE authoring tools, data model or property and role tables, and not every directory of the
// repository. A test whose subject is one of those skips there and says which.

func needsNQETools(t *testing.T) {
	t.Helper()
	if !nqelint.Available() {
		t.Skip("this build does not have the NQE authoring tools")
	}
}

func needsDataModel(t *testing.T) {
	t.Helper()
	if !nqelint.Available() {
		t.Skip("this build does not have the NQE data model")
	}
}

func needsReleaseTables(t *testing.T) {
	t.Helper()
	if !nqelint.Available() {
		t.Skip("this build does not have the role and organization property tables")
	}
}

func needsPluginTree(t *testing.T) {
	t.Helper()
	if !nqelint.Available() {
		t.Skip("this tree does not carry the forward-mcp plugin")
	}
}
