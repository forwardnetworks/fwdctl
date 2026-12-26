package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/forwardnetworks/fwdctl/cliport"
	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/session"
	"github.com/forwardnetworks/fwdctl/skills"
)

// app carries what every command needs: its input and output, how to open a Forward session, and which top-level command ran (for the update notice).
type app struct {
	in       io.Reader
	out, err io.Writer
	session  func() (cliport.Session, error)
	conn     connOptions
	top      string
	root     *cobra.Command
	// quiet drops the limit and other-list lines a table or CSV prints on stderr (the status line stays)
	quiet bool
}

// connOptions are the connection flags every command accepts; applyConnectionOptions turns them (and the saved login) into the environment a session reads.
type connOptions struct {
	url, username, passwordFile, tokenFile, configFile string
	profile                                            string // a named saved connection (~/.config/fwdctl/profiles/NAME.json)
	profileMayBeNew                                    bool   // login --profile creates it
	supportTokenFile                                   string // a second login, for changes that need Forward-support authority (edit-org-property org_id)
	insecure                                           bool
	caBundle                                           string
}

func (a *app) emit(v any) {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// fail prints a usage-style error and returns the usage exit status.
func (a *app) fail(format string, args ...any) error {
	fmt.Fprintf(a.err, "error: "+format+"\n", args...)
	return exitCode(usage)
}

// heartbeatEvery is how often a long run says it is alive on stderr.
var heartbeatEvery = 30 * time.Second

const rootLong = `EXPERIMENTAL: a dogfooding project, not an official Forward Networks release or product; unsupported, and it may change without notice.

fwdctl asks questions about a Forward network and answers them with evidence. Each question is a named analysis: give "fwdctl run NAME" a JSON object on stdin and it returns one result
(status, evidence, limits, next actions). Names that start with edit- change Forward and do nothing unless the input says "apply": true.

Start here, and read --help before you run anything: "fwdctl run" lists every name and what it answers; "fwdctl run NAME --help" shows one name's inputs, what each view, kind or object
answers, and an example; "fwdctl which \"<question>\"" finds the name for a question in words; "fwdctl help --tree" lists every command (each answers --help). Then run it, for example
"echo '{}' | fwdctl run inspect-networks" lists the networks you can see.
Writing NQE in any language (a script, an SDK): run 'fwdctl context schema NAME' for the real field names and 'fwdctl nqe lint FILE' before sending a query; a guessed field name fails with: Record does not have field.

Credentials (environment): FORWARD_URL, FORWARD_USERNAME, FORWARD_PASSWORD (an API token's access key and secret work).
Or flags: --url URL --username NAME --password-file FILE [--ca-bundle FILE | --insecure] [--config FILE]; or a saved login (fwdctl login; with several Forwards, name each one: fwdctl login --profile NAME --file TOKENFILE, then fwdctl --profile NAME ...), or a file
~/.config/fwdctl/config.json {"url", "username", "password_file", "ca_bundle"} (the password is read from that file, which must be mode 600).
Flags win over the environment, the environment over the file.
To run once against another org without saving or changing a login: --token-file FILE (a netrc file; it supplies the URL, login and secret, and nothing is written).
To act as another org user without their credential (an administrator Forward allows to impersonate): FORWARD_IMPERSONATE=<user id> with the administrator's login. The session is read-only and every result says it was impersonated.
For a Forward with a private or self-signed certificate prefer --ca-bundle FILE (or FORWARD_CA_BUNDLE): it trusts only that PEM file and verification stays on. Set FORWARD_INSECURE=true only as a last resort: it turns TLS verification off and every result records it.

Queries run through Forward's asynchronous execution API by default (a query's duration and size cannot be known beforehand; no gateway timeout). FORWARD_NQE_MODE=sync
runs one request instead (FORWARD_TIMEOUT=600s raises its HTTP limit), =syncfirst is sync with an async fallback; FORWARD_NQE_WAIT=20m bounds the wait. More: fwdctl docs troubleshooting.

Exit status: 0 ok, 1 failed (a finding), 2 unknown (could not decide: never a pass), 3 error, 64 bad usage or input.`

// execute runs one command line and returns the exit status.
func (a *app) execute(args []string) int {
	root := a.newRoot()
	root.SetArgs(args)
	root.SetIn(a.in)
	root.SetOut(a.out)
	root.SetErr(a.err)
	err := root.Execute()
	var ec exitCode
	if err != nil && !errors.As(err, &ec) {
		// cobra rejected the command line (an unknown command or flag, a missing flag, a wrong argument count): say so and where the usage is
		fmt.Fprintf(a.err, "error: %v\n", err)
		if c, _, ferr := root.Find(args); ferr == nil && c != nil {
			fmt.Fprintf(a.err, "Run '%s --help' for usage.\n", c.CommandPath())
		} else {
			fmt.Fprintln(a.err, "Run 'fwdctl --help' for usage.")
		}
		return usage
	}
	return a.code(err)
}

func (a *app) newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "fwdctl",
		Short:         "Forward Networks: questions, NQE and the Forward API from a shell or an agent",
		Long:          rootLong,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		Version:       fmt.Sprintf("%s (commit %s, built %s)", version, commit, date),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SetOut(a.err) // no command: the help goes to stderr and the status is "bad usage"
			_ = cmd.Help()
			return exitCode(usage)
		},
	}
	a.root = root
	root.SetVersionTemplate("fwdctl {{.Version}}\n")
	root.AddGroup(
		&cobra.Group{ID: "skills", Title: "Skills:"},
		&cobra.Group{ID: "nqe", Title: "NQE:"},
		&cobra.Group{ID: "setup", Title: "Setup and help:"},
	)
	pf := root.PersistentFlags()
	pf.StringVar(&a.conn.url, "url", "", "Forward URL (overrides FORWARD_URL)")
	pf.StringVar(&a.conn.username, "username", "", "login name or API token access key (overrides FORWARD_USERNAME)")
	pf.StringVar(&a.conn.passwordFile, "password-file", "", "file holding the password or token secret, mode 600 (overrides FORWARD_PASSWORD)")
	pf.StringVar(&a.conn.tokenFile, "token-file", "", "a token file in netrc format (machine HOST, login USER, password SECRET), mode 600")
	pf.StringVar(&a.conn.supportTokenFile, "support-token-file", "", "a second token file (same format) for a Forward-support login: used only by changes that need support authority, such as edit-org-property with org_id; the main login is used for everything else")
	pf.StringVar(&a.conn.profile, "profile", "", "use a named saved connection (fwdctl login --profile NAME --file TOKENFILE), so switching between tenants is a name on every command (and each run prints the Forward and login it used on stderr)")
	pf.StringVar(&a.conn.configFile, "config", "", "connection config file (default ~/.config/fwdctl/config.json)")
	pf.StringVar(&a.conn.caBundle, "ca-bundle", "", "PEM file of the certificate authorities to trust for Forward's certificate, for a private or self-signed CA (overrides FORWARD_CA_BUNDLE; verification stays on; not with --insecure)")
	pf.BoolVar(&a.conn.insecure, "insecure", false, "do NOT verify the TLS certificate (a self-signed Forward; every result records it)")
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		a.top = topLevel(cmd)
		switch a.top {
		case "completion", "help", "man", "__complete", "__completeNoDesc", "":
			// these read no connection
		default:
			a.conn.profileMayBeNew = a.top == "login"
			if err := applyConnectionOptions(a.conn); err != nil {
				return a.fail("%v", err)
			}
		}
		autoUpdate(a.top, a.err)
		return nil
	}

	root.AddCommand(a.listCmd(), a.describeCmd(), a.runCmd(), a.whichCmd(), a.contextCmd())
	root.AddCommand(a.nqeCmd(), a.waitCmd(), a.collectorCmd(), a.sourceCmd(), a.deviceFileCmd())
	root.AddCommand(a.installCmd(), a.loginCmd(), a.whoamiCmd(), a.updateCmd(), a.docsCmd(), a.versionCmd(), a.commandsCmd(), a.edgeAssetsCmd())
	root.AddCommand(a.manCmd())
	root.SetCompletionCommandGroupID("setup")
	root.SetHelpCommand(a.helpCmd(root))
	return root
}

// topLevel is the name of the command directly under the root that the line selected ("nqe" for "nqe run").
func topLevel(cmd *cobra.Command) string {
	for cmd.HasParent() && cmd.Parent().HasParent() {
		cmd = cmd.Parent()
	}
	if !cmd.HasParent() {
		return ""
	}
	return cmd.Name()
}

func skillNames(toComplete string) []string {
	var out []string
	for _, n := range skills.Names() {
		if strings.HasPrefix(n, toComplete) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func (a *app) listCmd() *cobra.Command {
	return &cobra.Command{
		Use: "list", GroupID: "skills", Short: "every skill: name, description, input schema (JSON)",
		Example: "  fwdctl list | jq -r '.[] | select(.class==\"write\") | .name'",
		Long:    "Prints every runnable name as JSON: name, description, input_schema, class (read or write), effect, secrets, runnable. `fwdctl run` with no name prints the same as a short readable menu.",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			all, err := skills.All()
			if err != nil {
				return a.fail("%v", err)
			}
			a.emit(all)
			return nil
		},
	}
}

func (a *app) describeCmd() *cobra.Command {
	return &cobra.Command{
		Use: "describe NAME [reference-file]", GroupID: "skills", Short: "one name's full procedure (JSON); with a reference file name, that file's text",
		Example: "  fwdctl describe plan-investigation\n  fwdctl describe inspect-environment properties.md",
		Long:    "Prints one name's full procedure: what it answers, its inputs, how to read the result and its limits. Its reference files (see \"references\") print as plain text when named.",
		Args:    cobra.RangeArgs(1, 2),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return skillNames(toComplete), cobra.ShellCompDirectiveNoFileComp
			}
			if len(args) == 1 {
				if m, err := skills.Describe(args[0]); err == nil {
					return m.References, cobra.ShellCompDirectiveNoFileComp
				}
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := skills.Describe(args[0])
			if err != nil {
				return a.fail("%v; try `list`", err)
			}
			if len(args) == 2 { // a reference file is plain markdown, not JSON: it is meant to be read
				text, err := skills.Reference(args[0], args[1])
				if err != nil {
					return a.fail("%v; this name's references: %s", err, strings.Join(m.References, ", "))
				}
				fmt.Fprint(a.out, text)
				return nil
			}
			a.emit(struct {
				skills.Meta
				Procedure string `json:"procedure"`
				AliasOf   string `json:"alias_of,omitempty"`
			}{m, m.Body, skills.AliasNote(args[0])})
			return nil
		},
	}
}

func (a *app) whichCmd() *cobra.Command {
	return &cobra.Command{
		Use: "which <question>", GroupID: "skills", Short: "which name answers a question in words (an offline first guess)",
		Long: "Ranks the built-in question index against the question and prints the best names, with the row that matched.\n" +
			"Offline, no model: a first guess. `fwdctl run` lists every name with what it answers.",
		Example: `  fwdctl which "why can't host A reach host B"`,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sug, err := skills.Route(strings.Join(args, " "), 4)
			if err != nil {
				return a.fail("%v", err)
			}
			if sug == nil {
				sug = []skills.Suggestion{}
			}
			a.emit(map[string]any{"suggestions": sug, "note": "an offline first guess from plan-investigation's table; read the full table with `fwdctl describe plan-investigation reference/router.md`. A playbook (playbook: true) does not run: read it with `fwdctl describe <name>` and follow its steps."})
			return nil
		},
	}
}

func (a *app) contextCmd() *cobra.Command {
	c := parent(&cobra.Command{
		Use: "context", GroupID: "nqe", Short: "NQE authoring aids: worked examples, real field names",
		Example: "  fwdctl context nqe \"interfaces that are down\"\n  fwdctl context schema vrf",
		Long:    "NQE authoring aids: worked examples closest to a question, or real field names matching a term.",
	})
	for _, kind := range []string{"nqe", "schema"} {
		kind := kind
		k := 3
		short := map[string]string{"nqe": "NQE worked examples closest to a question", "schema": "real NQE field names (and enum values) matching a term; a record is expanded one level; enum_values lists matching values such as command types (VXLAN_STATE), with where they are used and their documentation"}[kind]
		sub := &cobra.Command{
			Use: kind + " <" + map[string]string{"nqe": "question", "schema": "term"}[kind] + ">", Short: short, Args: cobra.ExactArgs(1),
			Example: map[string]string{"nqe": "  fwdctl context nqe \"bgp neighbors that are down\" -k 2", "schema": "  fwdctl context schema vrf\n  fwdctl context schema vxlan   # finds the command types CommandType.VXLAN_STATE and VXLAN_MAC_TABLE too"}[kind],
			RunE: func(cmd *cobra.Command, args []string) error {
				// context needs no login (it is read offline from this binary's sealed corpus); schema uses one when the
				// environment has it configured, to search the organization's own live data model instead of the static one.
				if kind == "schema" {
					if err := a.applyNQEFeatures(cmd); err != nil {
						return err
					}
				}
				sess, _ := a.session()
				out, err := skills.Context(cmd.Context(), kind, args[0], k, sess)
				if err != nil {
					return a.fail("%v", err)
				}
				a.emit(out)
				return nil
			},
		}
		sub.Flags().IntVarP(&k, "top", "k", 3, "how many to return")
		if kind == "schema" {
			addFeaturesFlag(sub)
		}
		c.AddCommand(sub)
	}
	return c
}

func (a *app) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use: "whoami", GroupID: "setup", Short: "who this connects as: Forward URL, login, organization, Forward version",
		Example: "  fwdctl whoami",
		Long:    "Prints the Forward URL, the login, the organization (its name and numeric id: the id is what edit-org-property with org_id needs through a Forward-support login) and the Forward version this connects with (one request each); exit 3 if the login does not work.",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, args []string) error { return a.exit(whoami(a.session, a.out, a.err)) },
	}
}

func (a *app) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use: "version", GroupID: "setup", Short: "the release this binary was built from", Args: cobra.NoArgs,
		Example: "  fwdctl version",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Fprintf(a.out, "fwdctl %s (commit %s, built %s)\n", version, commit, date)
			return nil
		},
	}
}

func (a *app) docsCmd() *cobra.Command {
	entries, _ := guide.ReadDir("guide")
	var topics []string
	for _, e := range entries {
		topics = append(topics, strings.TrimSuffix(e.Name(), ".md"))
	}
	sort.Strings(topics)
	return &cobra.Command{
		Use: "docs [topic]", Aliases: []string{"guide"}, GroupID: "setup", Short: "the built-in guide, readable offline",
		Example:   "  fwdctl docs\n  fwdctl docs nqe\n  fwdctl docs cli",
		Long:      "The built-in guide, readable offline. Topics: " + strings.Join(topics, ", ") + ".",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: topics,
		RunE:      func(cmd *cobra.Command, args []string) error { return a.exit(docsCmd(args, a.out, a.err)) },
	}
}

func (a *app) loginCmd() *cobra.Command {
	var file string
	var forget bool
	c := &cobra.Command{
		Use: "login", GroupID: "setup", Short: "remember a login so every run and every agent session uses it",
		Long: "Remember where the login is, so every later fwdctl run (and every agent session that runs it) works with no environment.\n" +
			"TOKENFILE is in netrc format (machine HOST, login USER, password SECRET; the username may be an API token's access key and the password its secret) and must be mode 600.\n" +
			"The login is checked, then only the PATH of the file is saved in ~/.config/fwdctl/config.json; the password is never copied. Flags and FORWARD_* variables still win.",
		Example: "  fwdctl login --file ~/customer.netrc\n  fwdctl login --profile staging --file ~/staging.netrc   # then: fwdctl --profile staging whoami\n  fwdctl login --forget",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(loginRun(a.conn.profile, file, forget, a.out, a.err, func() int { return whoami(a.session, a.out, a.err) }))
		},
	}
	c.Flags().StringVar(&file, "file", "", "a token file in netrc format: machine HOST, login USER, password SECRET (mode 600)")
	c.Flags().BoolVar(&forget, "forget", false, "remove the saved login")
	c.MarkFlagsMutuallyExclusive("file", "forget")
	c.MarkFlagsOneRequired("file", "forget")
	return c
}

func (a *app) updateCmd() *cobra.Command {
	var check, force bool
	var tag string
	c := &cobra.Command{
		Use: "update", GroupID: "setup", Short: "update fwdctl to the newest release (checksum verified)",
		Example: "  fwdctl update --check\n  fwdctl update",
		Long: "Replaces this binary with the newest release after checking it against the release's SHA256SUMS. --check only reports (exit 2 when an update\n" +
			"exists). A private repository needs GITHUB_TOKEN. FWDCTL_AUTO_UPDATE=1 applies updates by itself; FWDCTL_NO_UPDATE_CHECK=1 silences the daily notice.\n" +
			"A Homebrew install is updated with: brew upgrade fwdctl.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(updateRun(check, force, tag, a.out, a.err))
		},
	}
	c.Flags().BoolVar(&check, "check", false, "only report whether a newer release exists (exit 2 when one does)")
	c.Flags().StringVar(&tag, "version", "", "install this release (for example v26.12.1) instead of the newest")
	c.Flags().BoolVar(&force, "force", false, "install even when it is not newer, or replace a development build")
	return c
}

func (a *app) installCmd() *cobra.Command {
	c := parent(&cobra.Command{
		Use: "install", GroupID: "setup", Short: "put the skills where an agent loads them",
		Example: "  fwdctl install claude\n  fwdctl install agent-skills\n  fwdctl install agents --file AGENTS.md\n  fwdctl install lsp",
		Long:    "Install the skills for an agent: into Claude Code's skills directory, into the Agent Skills standard's cross-client folder (~/.agents/skills), or as a managed section of an AGENTS.md / CLAUDE.md file. `install lsp` sets up the NQE language server for Claude Code without the skills.",
	})
	var dir, file, agentDir string
	claude := &cobra.Command{
		Use: "claude", Short: "write the skills where Claude Code loads them (default ~/.claude/skills)", Args: cobra.NoArgs,
		Example: "  fwdctl install claude",
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(installRun("claude", dir, "", a.out, a.err))
		},
	}
	claude.Flags().StringVar(&dir, "dir", "", "directory to write the skills into (default ~/.claude/skills)")
	agentSkills := &cobra.Command{
		Use: "agent-skills", Short: "write the skills to the Agent Skills standard's cross-client location (default ~/.agents/skills)", Args: cobra.NoArgs,
		Long: "Write every skill as <name>/SKILL.md (with its reference notes) under ~/.agents/skills, the cross-client convention of the Agent Skills standard (https://agentskills.io): agents that support the convention " +
			"load skills from it (which ones do is theirs to say; `install claude` writes Claude Code's own folder). Use --dir for a project folder, for example <project>/.agents/skills. " +
			"The SKILL.md files are valid against the specification (strict YAML frontmatter, name equal to the folder). Re-running rewrites each skill's SKILL.md and reference notes and deletes nothing: a folder of a skill renamed or retired since an earlier install, and an old reference note, stay until you remove them.",
		Example: "  fwdctl install agent-skills\n  fwdctl install agent-skills --dir ./.agents/skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(installRun("agent-skills", agentDir, "", a.out, a.err))
		},
	}
	agentSkills.Flags().StringVar(&agentDir, "dir", "", "directory to write the skills into (default ~/.agents/skills)")
	agents := &cobra.Command{
		Use: "agents", Short: "add a managed skills section to an AGENTS.md / CLAUDE.md style file (stdout without --file)", Args: cobra.NoArgs,
		Example: "  fwdctl install agents --file AGENTS.md",
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(installRun("agents", "", file, a.out, a.err))
		},
	}
	agents.Flags().StringVar(&file, "file", "", "the file to add the section to (default: print it)")
	lsp := &cobra.Command{
		Use: "lsp", Short: "set up the NQE language server in Claude Code, without the skills (writes a local plugin, prints the two claude commands)", Args: cobra.NoArgs,
		Long:    "Write a small local Claude Code marketplace (default ~/.claude/plugins-local) holding one plugin that declares `fwdctl nqe lsp` as the language server for .nqe files. Claude Code takes a language server only from a plugin. This writes files only: it prints the two `claude plugin` commands to run, and does not run them. fwdctl must be on PATH; no login is needed. The forward-skills plugin already includes the server, so this is for using it without the skills.",
		Example: "  fwdctl install lsp\n  fwdctl install lsp --dir ~/plugins",
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(installRun("lsp", dir, "", a.out, a.err))
		},
	}
	lsp.Flags().StringVar(&dir, "dir", "", "directory to write the marketplace into (default ~/.claude/plugins-local)")
	c.AddCommand(claude, agentSkills, agents, lsp)
	return c
}

// runCmd is `fwdctl run <skill>`: the skill's inputs as one JSON object on stdin (or --input FILE), the result envelope on stdout.
func (a *app) runCmd() *cobra.Command {
	var file, format, list string
	var withOps, quiet bool
	c := &cobra.Command{
		Use: "run [NAME]", GroupID: "skills", Short: "run an analysis by name: inputs as JSON on stdin, the result on stdout (no name: list them)",
		Long: "Run one named analysis. Reads its inputs as a JSON object from --input FILE or stdin and prints the result envelope (status, evidence, limits, next actions).\n" +
			"With no name it lists every name and what it answers. Exit status: 0 ok, 1 failed, 2 unknown (never a pass), 3 error, 64 bad usage. `fwdctl run NAME --help` shows that name's inputs and an example.",
		Example: `  echo '{}' | fwdctl run inspect-networks
  echo '{"network_id": "123"}' | fwdctl run inspect-snapshots
  fwdctl run edit-org-property --input plan.json`,
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return skillNames(toComplete), cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				// nothing to run yet: say what can follow, so the next call needs no outside knowledge
				return a.exit(a.runMenu())
			}
			a.quiet = quiet
			return a.exit(a.runSkill(args[0], file, format, list, withOps))
		},
	}
	c.Flags().StringVar(&file, "input", "", "JSON file with the inputs (default: stdin)")
	c.Flags().StringVar(&format, "format", "json", "json (the whole result), or table or csv (the largest list of rows in the evidence, or the one --list names)")
	c.Flags().StringVar(&list, "list", "", "with --format table or csv: print this list (the key it sits under, such as by_vendor) instead of the largest; the others are named on stderr")
	c.Flags().BoolVar(&quiet, "quiet", false, "with --format table or csv: print only the status line on stderr, not the limits and the other lists (the limits still matter: read them once)")
	c.Flags().BoolVar(&withOps, "ops", false, "include the log of Forward calls the run made (audit data; omitted by default to save tokens)")
	_ = c.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"json", "table", "csv"}, cobra.ShellCompDirectiveNoFileComp))
	// `run <skill> --help` is the skill's own help: what it answers, its inputs, an example
	def := c.HelpFunc()
	c.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		// cobra hands the help function the whole command line: the skill is the first word after "run" that is not a flag
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "run" && !strings.HasPrefix(args[i+1], "-") {
				if _, err := skills.Describe(args[i+1]); err == nil {
					skillHelp(a.out, args[i+1])
					return
				}
			}
		}
		def(cmd, args)
	})
	return c
}

func (a *app) helpCmd(root *cobra.Command) *cobra.Command {
	var tree bool
	c := &cobra.Command{
		Use: "help [command | name]", GroupID: "setup", Short: "help for any command, or for one runnable name; --tree lists every command",
		Long: "Help for any command (fwdctl help nqe run), or for a name `fwdctl run` accepts (fwdctl help inspect-snapshots: what it answers, its inputs, an example).\n" +
			"--tree prints every command and subcommand with its one-line purpose, so the whole command set can be read in one call. `fwdctl run` with no name lists the runnable names.",
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			var out []string
			for _, c := range root.Commands() {
				if !c.Hidden && strings.HasPrefix(c.Name(), toComplete) {
					out = append(out, c.Name())
				}
			}
			return append(out, skillNames(toComplete)...), cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if tree {
				printCommandTree(a.out, root, "")
				return nil
			}
			if len(args) == 0 {
				return root.Help()
			}
			if c, _, err := root.Find(args); err == nil && c != nil && c != root {
				return c.Help()
			}
			if _, err := skills.Describe(args[0]); err == nil {
				skillHelp(a.out, args[0])
				return nil
			}
			return a.fail("no command or name %q; `fwdctl help --tree` lists the commands and `fwdctl run` the runnable names", strings.Join(args, " "))
		},
	}
	c.Flags().BoolVar(&tree, "tree", false, "print every command and subcommand with its purpose")
	return c
}

// printCommandTree writes each command path with its one-line purpose, depth first, skipping hidden commands and the generated completion and help machinery.
func printCommandTree(w io.Writer, c *cobra.Command, prefix string) {
	for _, sub := range c.Commands() {
		if sub.Hidden || sub.Name() == "help" || sub.Name() == "completion" || !sub.IsAvailableCommand() {
			continue
		}
		path := strings.TrimSpace(prefix + " " + sub.Name())
		fmt.Fprintf(w, "fwdctl %-30s %s\n", path, sub.Short)
		printCommandTree(w, sub, path)
	}
}

// runSkill is the body of `fwdctl run`.
func (a *app) runSkill(name, file, format, list string, withOps bool) int {
	fail := func(f string, v ...any) int { fmt.Fprintf(a.err, "error: "+f+"\n", v...); return usage }
	// the name is checked before anything is read, so a typo or a fwdctl command given to `run` answers at once instead of waiting for stdin
	if _, err := skills.Describe(name); err != nil {
		if a.root != nil {
			if c, _, ferr := a.root.Find([]string{name}); ferr == nil && c != nil && c != a.root && c.Name() == name {
				return fail("%q is a fwdctl command, not a name to run: run `fwdctl %s` (`fwdctl run` lists the names)", name, name)
			}
		}
		msg := fmt.Sprintf("no command named %q", name)
		if near := nearNames(name, 4); len(near) > 0 {
			msg += "; did you mean " + strings.Join(near, ", ") + "?"
		}
		return fail("%s. `fwdctl run` lists every name, `fwdctl which \"<question>\"` finds one for a question", msg)
	}
	var raw []byte
	var err error
	if file != "" {
		raw, err = os.ReadFile(file)
	} else {
		if f, ok := a.in.(*os.File); ok {
			if st, serr := f.Stat(); serr == nil && st.Mode()&os.ModeCharDevice != 0 {
				return fail("`run %s` reads its inputs as JSON from stdin, and stdin is a terminal: pipe them (echo '{}' | fwdctl run %s) or give --input FILE", name, name)
			}
		}
		raw, err = io.ReadAll(a.in)
	}
	if err != nil {
		return fail("%v", err)
	}
	var obj map[string]any
	if uerr := json.Unmarshal(raw, &obj); uerr != nil || obj == nil {
		var se *json.SyntaxError
		if errors.As(uerr, &se) {
			return fail("inputs are not valid JSON: %v (at byte %d; a raw newline or tab inside a string must be written \\n or \\t)", se, se.Offset)
		}
		return fail("inputs must be a JSON object")
	}
	if !validFormat(format) || format == "jsonl" {
		return fail("--format is json, table or csv")
	}
	if list != "" && format != "table" && format != "csv" {
		return fail("--list chooses which list --format table or csv prints")
	}
	sess, err := a.session()
	if err != nil {
		// no session (credentials missing, an empty allow-list): a consumer that parses stdout still gets an error result with its kind
		if format == "json" {
			e := cliport.NewError(name, err.Error(), cliport.Context{NetworkID: networkOf(obj)})
			if e.ErrorKind = session.ErrorKind(err); e.ErrorKind == session.KindOther {
				e.ErrorKind = session.KindInvalidInput // missing credentials, an empty allow-list: the configuration given, not Forward
			}
			a.emit(e)
		}
		return fail("%v", err)
	}
	warnInsecure(a.err, sess)
	quiet := quietEnv()
	if quiet {
		a.quiet = true
	}
	if u := os.Getenv("FORWARD_URL"); u != "" && !quiet {
		// which Forward and login this run uses, so a run against the wrong tenant (customer, Skyforge, support) is seen at once; stderr only, stdout stays the result
		fmt.Fprintf(a.err, "fwdctl: %s against %s as %s\n", name, u, os.Getenv("FORWARD_USERNAME"))
	}
	stop := func() {}
	if !quiet {
		sess.SetProgress(func(stage string, done, total int64, elapsed time.Duration) {
			fmt.Fprintf(a.err, "fwdctl run %s: %s\n", name, modelport.ProgressLine(stage, done, total, elapsed))
		})
		stop = heartbeat(a.err, heartbeatEvery, "fwdctl run "+name)
	}
	r, err := skills.Run(context.Background(), name, sess, raw)
	stop()
	if r.Mode == cliport.ModeDryRun && !quiet {
		fmt.Fprintln(a.err, "dry run: nothing was changed (status ok means the plan is valid, not that it was done); add \"apply\": true to do it")
	}
	if errors.Is(err, skills.ErrInvalidInput) || errors.Is(err, skills.ErrUnknown) {
		// a consumer that parses stdout gets the same envelope as for any other failure, with status error; the plain line still goes to stderr and the exit status stays 64
		if format == "json" {
			e := cliport.NewError(name, err.Error(), cliport.Context{NetworkID: networkOf(obj)})
			e.ErrorKind = session.KindInvalidInput
			if errors.Is(err, modelport.ErrGuardRefused) {
				e.ErrorKind = session.KindRefused
			}
			a.emit(e)
		}
		return fail("%v", err)
	}
	if err != nil {
		// The skill could not run (transport, auth, an unexpected Forward answer). That is an `error` result, not a finding about the network.
		r = errorResult(name, err, obj, sess)
	}
	if !withOps {
		r.Operations = nil
	}
	if format == "table" || format == "csv" {
		rows, where, others, found := pickList(r, list)
		if !found {
			fmt.Fprintf(a.err, "error: this result has no list named %q; it holds: %s\n", list, strings.Join(others, ", "))
			return usage
		}
		if len(rows) > 0 {
			if !quiet {
				fmt.Fprintf(a.err, "status: %s; %s (%d rows from %s)\n", r.Status, r.Finding, len(rows), where)
			}
			if len(others) > 0 && !a.quiet {
				fmt.Fprintf(a.err, "other lists in this result (--list NAME prints one): %s\n", strings.Join(others, ", "))
			}
			for _, l := range r.Limits {
				if !a.quiet {
					fmt.Fprintf(a.err, "limit: %s\n", l)
				}
			}
			if err := renderRows(a.out, rows, format); err != nil {
				return fail("%v", err)
			}
			return exitFor[r.Status]
		}
		fmt.Fprintln(a.err, "note: this result has no list of rows to print as a "+format+"; showing the whole result as JSON")
	}
	if r.Status == cliport.Error && r.ErrorKind == "" {
		r.ErrorKind = session.KindOther // an error result a skill built itself: it gives no cause the CLI could classify
	}
	a.emit(r)
	return exitFor[r.Status]
}

// warnInsecure tells the operator, once per process, that verification is off.
func warnInsecure(stderr io.Writer, s cliport.Session) {
	if s != nil && s.Insecure() {
		fmt.Fprintln(stderr, "warning: FORWARD_INSECURE is set: TLS certificate verification is DISABLED for this run.")
	}
}

// errorResult is the `error` result for a skill that could not run (transport, auth, an unexpected Forward answer).
func errorResult(name string, err error, obj map[string]any, sess cliport.Session) cliport.Result {
	r := cliport.NewError(name, err.Error(), cliport.Context{NetworkID: networkOf(obj)})
	r.ErrorKind = session.ErrorKind(err)
	r.Operations = sess.Operations()
	return r
}

func networkOf(obj map[string]any) string {
	if s, ok := obj["network_id"].(string); ok && s != "" {
		return s
	}
	return "unknown"
}

// parent makes a command that only groups subcommands: with no word it shows its help, with an unknown one it is a usage error (cobra would otherwise show the help for both).
func parent(c *cobra.Command) *cobra.Command {
	c.Args = cobra.ArbitraryArgs
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
		}
		return cmd.Help()
	}
	return c
}

// runMenu is `fwdctl run` with no name: every runnable name with what it answers, grouped by area, and how to go on from one. It writes to stdout and exits 0, since asking what can
// follow is not an error.
func (a *app) runMenu() int {
	byCluster := map[string][]string{}
	var unlisted []string
	for _, n := range skills.Names() {
		m, err := skills.Describe(n)
		if err != nil || !m.Runnable {
			continue // a playbook is read, not run
		}
		line := fmt.Sprintf("  %-34s %s", n, m.Summary)
		if m.Cluster == "" {
			unlisted = append(unlisted, line)
			continue
		}
		byCluster[m.Cluster] = append(byCluster[m.Cluster], line)
	}
	fmt.Fprintln(a.out, "fwdctl run NAME   reads one question's inputs as a JSON object on stdin and prints one result (status, evidence, limits, next actions).")
	fmt.Fprintln(a.out, "Names starting edit- change Forward and do nothing until the input says \"apply\": true; the rest only read.")
	fmt.Fprintln(a.out)
	for _, c := range skills.Clusters {
		lines := byCluster[c.Name]
		if len(lines) == 0 {
			continue
		}
		sort.Strings(lines)
		fmt.Fprintf(a.out, "%s:\n%s\n\n", c.Title, strings.Join(lines, "\n"))
	}
	if len(unlisted) > 0 {
		sort.Strings(unlisted)
		fmt.Fprintf(a.out, "Other:\n%s\n\n", strings.Join(unlisted, "\n"))
	}
	fmt.Fprintln(a.out, "Next:")
	fmt.Fprintln(a.out, "  fwdctl run NAME --help              the inputs of one name and an example")
	fmt.Fprintln(a.out, "  echo '{}' | fwdctl run inspect-networks   a first call: the networks you can see (their ids go in network_id)")
	fmt.Fprintln(a.out, "  fwdctl which \"<question>\"           the name that answers a question in words")
	fmt.Fprintln(a.out, "  fwdctl help --tree                  every fwdctl command in one page")
	return 0
}

// nearNames are up to n runnable names close to name: those that contain it or share its prefix first, then by edit distance.
func nearNames(name string, n int) []string {
	type cand struct {
		name string
		d    int
	}
	var cs []cand
	low := strings.ToLower(name)
	for _, s := range skills.Names() {
		d := editDistance(low, s)
		if strings.Contains(s, low) || strings.HasPrefix(s, low) {
			d = 0
		}
		if d <= max(3, len(low)/3) {
			cs = append(cs, cand{s, d})
		}
	}
	sort.Slice(cs, func(i, j int) bool {
		if cs[i].d != cs[j].d {
			return cs[i].d < cs[j].d
		}
		return cs[i].name < cs[j].name
	})
	var out []string
	for i, c := range cs {
		if i == n {
			break
		}
		out = append(out, c.name)
	}
	return out
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
