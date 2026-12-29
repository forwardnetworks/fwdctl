package main

import (
	"fmt"
	"io"

	"github.com/forwardnetworks/fwdctl/nqelint"
)

// nqeAvailable says whether this build has the NQE authoring tools; a variable so a test can stand in for a build without them.
var nqeAvailable = nqelint.Available

// exitNotChecked is the exit status of an NQE command that could not look at the query at all: neither a pass (0) nor a finding (1).
const exitNotChecked = 2

// nqeMissing says on stderr that a command was not run because the tools are not in this build.
func nqeMissing(stderr io.Writer, what string) int {
	fmt.Fprintf(stderr, "error: not checked: %s needs the NQE authoring tools, which this build does not have: use an official fwdctl release binary\n", what)
	return exitNotChecked
}
