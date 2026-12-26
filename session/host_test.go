package session_test

import (
	"testing"

	"github.com/forwardnetworks/fwdctl/session"
)

// A Session whose Host() returns nil has no host: it must be refused like the none-host, not reach a nil call.
func TestHasHostIsFalseForNilAndTheNoHost(t *testing.T) {
	if session.HasHost(nil) {
		t.Error("HasHost(nil) is true")
	}
	if session.HasHost(session.NoHost()) {
		t.Error("HasHost(NoHost()) is true")
	}
}
