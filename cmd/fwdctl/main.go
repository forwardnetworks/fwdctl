// Command fwdctl runs Forward Skills from a shell or any harness, and carries the NQE tools and the Forward API client's commands.
//
// The command line is a cobra tree (root.go, nqe_cmds.go): every command answers --help with its own usage and flags, `fwdctl completion bash|zsh|fish|powershell` prints a
// completion script that completes skill names, command words and flag values, and `fwdctl run <skill> --help` is the skill's own help (what it answers, its inputs, an example).
// A command that decides its own exit status returns it as an exitCode; cobra's own usage errors (an unknown command or flag, a missing flag) are status 64.
//
// Credentials come from FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD (an API token's access key and secret work), the connection flags (--url, --username,
// --password-file, --insecure), or the saved login (fwdctl login). TLS is verified against the system trust store. For a self-signed Forward set FORWARD_INSECURE=true, which
// turns verification off (a warning is printed and every result records it).
//
// Exit status: 0 ok, 1 failed, 2 unknown, 3 error, 64 bad usage or input. A harness can branch on the code without parsing JSON, and a skill that could not decide never
// exits 0.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/forwardnetworks/fwdctl/cliport"
	"github.com/forwardnetworks/fwdctl/fwd"
	"github.com/forwardnetworks/fwdctl/osfiles"
	"github.com/forwardnetworks/fwdctl/result"
)

// Set at build time by scripts/release.sh (-ldflags -X); "dev" for a plain go build.
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

const usage = 64

var exitFor = map[result.Status]int{result.OK: 0, result.Failed: 1, result.Unknown: 2, result.Error: 3}

// requestTimeout, when set (by nqe run --timeout), is how long one HTTP call may take; it replaces the default 120s that otherwise ends a long synchronous query.
var requestTimeout time.Duration

// init gives the NQE commands their files: this file is the composition root, so it is the one that knows the operating system's.
func init() { nqeFiles = osfiles.New() }

func main() {
	a := &app{in: os.Stdin, out: os.Stdout, err: os.Stderr, session: sessions(openSession)}
	code := a.execute(os.Args[1:])
	updateNotice(a.top, os.Stderr)
	os.Exit(code)
}

// run is the entry the tests use: the same command tree with its input, output and session injected.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, session func() (*fwd.Session, error)) int {
	return (&app{in: stdin, out: stdout, err: stderr, session: sessions(session)}).execute(args)
}

// openSession builds the session every command uses, from the environment and with the host's guards. It is the only place one is built.
func openSession() (*fwd.Session, error) {
	cfg := fwd.ConfigFromEnv()
	cfg.Host = osfiles.NewHost() // before SupportConfigFromEnv copies the config: the support session gets the host too
	guardFromEnv(&cfg)
	if requestTimeout > 0 {
		cfg.Timeout = requestTimeout
	}
	sess, err := fwd.NewSession(cfg)
	if err != nil {
		return nil, err
	}
	if sc, ok := fwd.SupportConfigFromEnv(cfg); ok {
		if sup, serr := fwd.NewSession(sc); serr == nil {
			sess.Support = sup
		}
	}
	return sess, nil
}

// sessions gives the commands the session through their port. A failure is a nil interface, never a nil *fwd.Session held in one, which a
// command could not tell from a session.
func sessions(open func() (*fwd.Session, error)) func() (cliport.Session, error) {
	if open == nil {
		return nil
	}
	return func() (cliport.Session, error) {
		s, err := open()
		if err != nil || s == nil {
			return nil, err
		}
		return s, nil
	}
}

// guardFromEnv sets the session guards from FWDCTL_READONLY, FWDCTL_FORCE_REDACT and FWDCTL_ALLOW_NETWORKS.
func guardFromEnv(cfg *fwd.Config) {
	if envOn("FWDCTL_READONLY") {
		cfg.ReadOnly = true
	}
	if envOn("FWDCTL_FORCE_REDACT") {
		cfg.ForceRedact = true
	}
	if v, ok := os.LookupEnv("FWDCTL_ALLOW_NETWORKS"); ok {
		cfg.AllowNetworks = strings.Split(v, ",") // set but empty is [""]: NewSession refuses it rather than allowing every network
	}
}

// exitCode is a command's exit status, returned as an error so cobra unwinds to execute.
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// code turns a command's result into the process exit status. A command that decided its own status returns an exitCode; anything else is cobra rejecting the command line
// (an unknown command or flag, a wrong argument count), which is a usage error.
func (a *app) code(err error) int {
	if err == nil {
		return 0
	}
	var ec exitCode
	if errors.As(err, &ec) {
		return int(ec)
	}
	fmt.Fprintf(a.err, "error: %v\n", err)
	return usage
}

// exit is how a command returns the status an older int-returning helper computed.
func (a *app) exit(code int) error {
	if code == 0 {
		return nil
	}
	return exitCode(code)
}
