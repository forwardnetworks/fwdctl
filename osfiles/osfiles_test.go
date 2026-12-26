package osfiles_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/forwardnetworks/fwdctl/osfiles"
)

// A write that must not overwrite looks with Lstat: a symlink is something at that path even when its target is missing.
func TestLstatSeesADanglingSymlinkAndCreateExclusiveDoesNotFollowIt(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	h := osfiles.NewHost()
	st, err := h.Lstat(link)
	if err != nil || st.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat should report the link itself: %v %v", st, err)
	}
	if _, err := h.Stat(link); !os.IsNotExist(err) {
		t.Fatalf("Stat follows the link to a missing target: %v", err)
	}
	if f, err := h.CreateExclusive(link); err == nil {
		f.Discard()
		t.Fatal("CreateExclusive wrote through a symlink")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("the target was created: %v", err)
	}
}
