package fwd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/forwardnetworks/fwdctl/session"
)

// ReadSecret returns the secret named by a file path (which must not be readable by group or others) or an environment variable. Exactly one of file and env is given. The secret
// is never part of the skill's input JSON, so it does not land in shell history, agent transcripts or the operations log.
func ReadSecret(file, env string) (Secret, error) {
	return readSecret(os.LookupEnv, os.Stat, os.ReadFile, file, env)
}

// readSecretFrom is ReadSecret through a session's host.
func readSecretFrom(h session.Host, file, env string) (Secret, error) {
	return readSecret(h.LookupEnv, h.Stat, h.ReadFile, file, env)
}

func readSecret(lookup func(string) (string, bool), stat func(string) (fs.FileInfo, error), readFile func(string) ([]byte, error), file, env string) (Secret, error) {
	switch {
	case file != "" && env != "":
		return Secret{}, errors.New("give secret_file or secret_env, not both")
	case file == "" && env == "":
		return Secret{}, errors.New("this needs a secret: give secret_file (a path, mode 600) or secret_env (an environment variable name)")
	case env != "":
		v, ok := lookup(env)
		if !ok || v == "" {
			return Secret{}, fmt.Errorf("the environment variable %s is not set", env)
		}
		return SecretFromString(v), nil
	}
	st, err := stat(file)
	if err != nil {
		return Secret{}, fmt.Errorf("secret_file: %w", err)
	}
	if st.IsDir() {
		return Secret{}, fmt.Errorf("secret_file %s is a directory", file)
	}
	if st.Mode().Perm()&0o077 != 0 {
		return Secret{}, fmt.Errorf("secret_file %s is readable by other users (mode %o): chmod 600 it", file, st.Mode().Perm())
	}
	b, err := readFile(file)
	if err != nil {
		return Secret{}, fmt.Errorf("secret_file: %w", err)
	}
	v := strings.TrimRight(string(b), "\r\n")
	if v == "" {
		return Secret{}, fmt.Errorf("secret_file %s is empty", file)
	}
	return SecretFromString(v), nil
}
