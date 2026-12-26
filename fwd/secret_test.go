package fwd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSecretRefusesALooseFileAndBothOrNeither(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "s")
	_ = os.WriteFile(f, []byte("abc\n"), 0o644)
	if _, err := ReadSecret(f, ""); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a group-readable file is refused: %v", err)
	}
	_ = os.Chmod(f, 0o600)
	if s, err := ReadSecret(f, ""); err != nil || s.Reveal() != "abc" {
		t.Errorf("%v %q", err, s.Reveal())
	}
	t.Setenv("FWD_TEST_SECRET", "from-env")
	if s, err := ReadSecret("", "FWD_TEST_SECRET"); err != nil || s.Reveal() != "from-env" {
		t.Errorf("%v", err)
	}
	if _, err := ReadSecret(f, "FWD_TEST_SECRET"); err == nil {
		t.Errorf("both is refused")
	}
	if _, err := ReadSecret("", ""); err == nil {
		t.Errorf("neither is refused")
	}
}
