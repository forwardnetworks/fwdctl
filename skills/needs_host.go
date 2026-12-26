package skills

import (
	"encoding/json"
	"fmt"

	"github.com/forwardnetworks/fwdctl/session"
)

// needsHost refuses, before anything is planned or sent, a run whose input names a file on this machine (an input file, an export or download path, a secret_file) or an
// environment variable (secret_env), when the session has no host to read or write them: a server's session, built without one. It never refuses a session with a host, nor an
// input that names no file. A run on the none-host that is not refused here still gets session.ErrNoHost if it reaches a file, so it is not mistaken for "no such file".
func needsHost(name string, s session.Session, in json.RawMessage) error {
	if session.HasHost(s.Host()) {
		return nil
	}
	var m struct {
		SecretFile string          `json:"secret_file"`
		SecretEnv  string          `json:"secret_env"`
		FilePath   string          `json:"file_path"`
		Area       string          `json:"area"`
		Action     string          `json:"action"`
		Lifecycle  json.RawMessage `json:"lifecycle"`
	}
	if json.Unmarshal(in, &m) != nil {
		return nil // nothing is read here: an input that does not decode fails the schema check that runs later, before the skill
	}
	if m.SecretFile != "" || m.SecretEnv != "" {
		return errNeedsHost()
	}
	switch name {
	case editDataFileName:
		if m.FilePath != "" {
			return errNeedsHost()
		}
	case editSnapshotName:
		if m.Action == "export" || m.Action == "import" {
			return errNeedsHost()
		}
	case editPlatformName:
		if (m.Area == "cve_index" && m.Action == "upload") || (m.Area == "collectors" && m.Action == "register") {
			return errNeedsHost()
		}
	case draftChangeSetName:
		var l struct {
			Op string `json:"op"`
		}
		_ = json.Unmarshal(m.Lifecycle, &l)
		switch l.Op {
		case "export_zip", "attach_to_change_request", "download_change_request_attachment":
			return errNeedsHost()
		}
	}
	return nil
}

// errNeedsHost is the refusal. The text after the guard's own is stable: callers (a server's tool layer) may match it.
func errNeedsHost() error {
	return fmt.Errorf("%w: %w", ErrRefused, session.ErrNoHost)
}

// hostEnv reads an environment variable through the session's host: a session without one reads it as unset.
func hostEnv(s session.Session, key string) string {
	h := s.Host()
	if !session.HasHost(h) {
		return ""
	}
	v, _ := h.LookupEnv(key)
	return v
}
