package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forwardnetworks/fwdctl/nqelint"
)

// needsNQETools skips a test whose subject is the NQE authoring tools, which the public source build does not carry.
func needsNQETools(t *testing.T) {
	t.Helper()
	if !nqelint.Available() {
		t.Skip("this build does not have the NQE authoring tools")
	}
}

// A build without the tools never answers as if it had looked: no verdict, no empty answer, and an exit status that is not success.
func TestNQEWithoutTheAuthoringToolsSaysNotChecked(t *testing.T) {
	was := nqeAvailable
	nqeAvailable = func() bool { return false }
	t.Cleanup(func() { nqeAvailable = was })

	bad := filepath.Join(t.TempDir(), "bad.nqe")
	if err := os.WriteFile(bad, []byte("foreach d in network.devices select {"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"nqe", "lint", bad},
		{"nqe", "lint", "--errors-only", bad},
		{"nqe", "lint", "--synthetic", "internet", bad},
		{"nqe", "params", bad},
		{"nqe", "features"},
		{"nqe", "complete", bad, "1", "1"},
		{"nqe", "hover", bad, "1", "1"},
		{"nqe", "template", "internet"},
	} {
		var out, errb bytes.Buffer
		code := run(args, strings.NewReader(""), &out, &errb, nil)
		if code != exitNotChecked || out.Len() != 0 || !strings.Contains(errb.String(), "not checked") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want exit %d, no stdout and \"not checked\"", args[:2], code, out.String(), errb.String(), exitNotChecked)
		}
	}
}

// needsDataModel skips a test whose subject is Forward's NQE data model, which the public source build does not carry.
func needsDataModel(t *testing.T) {
	t.Helper()
	if !nqelint.Available() {
		t.Skip("this build does not have the NQE data model")
	}
}
