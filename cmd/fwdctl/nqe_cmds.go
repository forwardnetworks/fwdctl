package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/forwardnetworks/fwdctl/cliport"
	"github.com/forwardnetworks/fwdctl/nqelint"
	"github.com/forwardnetworks/fwdctl/skills"
)

func (a *app) nqeCmd() *cobra.Command {
	c := parent(&cobra.Command{
		Use: "nqe", GroupID: "nqe", Short: "write, check, run and assemble NQE queries",
		Example: "  fwdctl nqe lint query.nqe\n  fwdctl nqe run --network 123 --file query.nqe --format table",
		Long: "NQE (Network Query Engine) tools. Write NQE with real field names: fwdctl context schema NAME, then fwdctl nqe lint FILE, in any language. Offline, no Forward connection: lint, fmt, lsp, complete, hover, template. Connected: run, bundle, synthesize.\n" +
			"Before a connected command: FORWARD_URL, FORWARD_USERNAME, FORWARD_PASSWORD (or fwdctl login). Long queries: FORWARD_TIMEOUT, FORWARD_NQE_MODE, FORWARD_NQE_WAIT (fwdctl docs troubleshooting).",
	})
	c.AddCommand(a.nqeParams(), a.nqeDiff(), a.nqeCompare(), a.nqeExplain(), a.nqeMetrics(), a.nqeLint(), a.nqeFmt(), a.nqeLSP(), a.nqePos("complete", "what could be written at a position"), a.nqePos("hover", "what is at a position: its type and documentation"),
		a.nqeTemplate(), a.nqeFeatures(), a.nqeRun(), a.nqeBundle(), a.nqeExport(), a.nqePack(), a.nqeSynth())
	return c
}

func (a *app) nqeLint() *cobra.Command {
	var modules, synthetic, file, schemaFile string
	var org, errorsOnly bool
	c := &cobra.Command{
		Use: "lint [FILE|-]", Short: "check a query: syntax, names, types, deprecations (offline, or against an organization's live schema with --org, or a schema file with --schema-file)",
		Long: "Offline NQE check, no Forward connection: syntax errors with line and column, unknown names, wrong argument counts, fields and enum values the data model does not have,\n" +
			"type errors, and deprecations with Forward's own advice. Exit 1 on an error. The type check is gradual (it says nothing where it cannot tell a type), so\n" +
			"validate-nqe-query, which runs the query on Forward, is still the last word. An import of your own organization's saved query (not @fwd/...) warns rather than being\n" +
			"checked, since that library is per-organization and not sealed into this binary: `fwdctl nqe bundle` first for full coverage of it too.\n" +
			"Dead code is warned about, never an error (exit stays 0): an import none of whose names is used (unused-import), a parameter or let nothing reads (unused-param, unused-let) and a definition nothing reachable from the @query, the main\n" +
			"expression or an export refers to (unused-definition). Lint a `nqe bundle` to find what a whole module tree never uses; an exported definition is never called dead, since\n" +
			"another module may import it.\n" +
			"Performance advice is reported as `info` (never an error, exit stays 0): the query will not run device-parallel (perf-device-parallel), a device filter that is not an exact name equality (perf-device-filter), a very large inline query (perf-inline-size), a function called per list element that rebuilds shared group trees (perf-repeated-tree-per-row), a device-level value bound inside a row loop (perf-device-value-in-row-loop), a list held as a record field filtered by a field (perf-record-field-not-indexed), a large function called from three or more places (perf-call-site-expansion). The experimental rule perf-catalog-outer-join (two bare lists joined by a field: the smaller should be the outer) is off unless asked for with --experimental, because it cannot tell which list is larger and flags both forms. See `fwdctl describe author-nqe-query reference/performance.md`.\n" +
			"The embedded schema is a release's; an organization on a newer build has fields it lacks (and may have dropped fields it still has). --org reads the organization's live schema\n" +
			"(GET /api/nqe/schema; needs a login) and checks against that, so a field the organization no longer has is reported as an error, and the result says how many field paths the live schema\n" +
			"has that the embedded one lacks and the reverse (schema.source, fields_added, fields_removed).\n" +
			"--schema-file PATH does the same with a schema you already hold, with no login: for a release no reachable organization runs yet (an organization that has not upgraded, or one ahead of it), check a query against that release's schema before it is committed. " +
			"The file is the NQE schema as Forward serves it (GET /api/nqe/schema, saved to a file); the result gives the same schema.source (file), fields_added and fields_removed against the embedded schema. " +
			"It reads the file you name and nothing else; --org and --schema-file do not combine.",
		Example: "  fwdctl nqe lint query.nqe\n  fwdctl nqe lint --file query.nqe\n  cat query.nqe | fwdctl nqe lint -\n  fwdctl nqe lint --schema-file ./network-inlined-type-all query.nqe",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tool := []string{}
			lintSchema = nil
			if err := a.applyNQEFeatures(cmd); err != nil {
				return err
			}
			if org && schemaFile != "" {
				return a.fail("give --org or --schema-file, not both (the organization's live schema or a schema file)")
			}
			if schemaFile != "" {
				st, serr := os.Stat(schemaFile)
				if serr != nil {
					return a.fail("could not read the schema file: %v", serr)
				}
				if !st.Mode().IsRegular() || st.Size() > 64<<20 {
					return a.fail("--schema-file must be a regular file of at most 64 MiB")
				}
				raw, rerr := os.ReadFile(schemaFile)
				if rerr != nil {
					return a.fail("could not read the schema file: %v", rerr)
				}
				added, removed, removedPaths, uerr := nqelint.UseOrgSchemaDiff(escapeRawControlsInStrings(raw))
				if uerr != nil {
					return a.fail("could not use the schema file %s (it must be the NQE schema JSON: a Record named Network with its fields): %v", filepath.Base(schemaFile), uerr)
				}
				lintSchema = map[string]any{"source": "file", "file": filepath.Base(schemaFile), "fields_added": added, "fields_removed": removed, "removed_paths": removedPaths,
					"note": "fields_added are field paths the schema file has that this binary's embedded schema lacks; fields_removed are the reverse (a query using one of those fails against the file's release)"}
			}
			if org {
				sess, err := a.session()
				if err != nil {
					return a.fail("%v", err)
				}
				raw, err := sess.NQESchema(cmd.Context())
				if err != nil {
					return a.fail("could not read the organization's schema: %v", err)
				}
				added, removed, removedPaths, err := nqelint.UseOrgSchemaDiff(raw)
				if err != nil {
					return a.fail("could not use the organization's schema: %v", err)
				}
				lintSchema = map[string]any{"source": "org", "fields_added": added, "fields_removed": removed, "removed_paths": removedPaths,
					"note": "fields_added are field paths the organization's schema has that this binary's embedded schema lacks; fields_removed are the reverse (a query using one of those fails on this organization)"}
			}
			if synthetic != "" {
				tool = append(tool, "--synthetic", synthetic)
			}
			if modules != "" {
				tool = append(tool, "--modules", modules)
			}
			if errorsOnly {
				tool = append(tool, "--errors-only")
			}
			// --file is accepted too, as nqe run takes it; it and a positional FILE together are refused
			if file != "" {
				if len(args) > 0 {
					return a.fail("give the file once: as --file or as the argument, not both")
				}
				args = []string{file}
			}
			return a.exit(nqeTool(append(append(tool, "lint"), args...), a.in, a.out, a.err))
		},
	}
	c.Flags().StringVar(&file, "file", "", "the query file (the same as the FILE argument; - reads stdin), as nqe run takes it")
	addFeaturesFlag(c)
	addExperimentalFlag(c)
	c.Flags().StringVar(&modules, "modules", "", "where \"import\" statements are read from (default: the directory of FILE)")
	c.Flags().BoolVar(&org, "org", false, "check against the organization's live schema instead of the embedded one (needs a login)")
	c.Flags().StringVar(&schemaFile, "schema-file", "", "check against this NQE schema file (Forward's /api/nqe/schema JSON) instead of the embedded one: no login, for a release no reachable organization runs yet")
	c.Flags().BoolVar(&errorsOnly, "errors-only", false, "report errors only, no warnings or deprecations (the exit status is the same)")
	c.Flags().StringVar(&synthetic, "synthetic", "", "check the file as a synthetic-device query of this kind ("+join(nqelint.SyntheticKindNames())+")")
	_ = c.RegisterFlagCompletionFunc("synthetic", cobra.FixedCompletions(nqelint.SyntheticKindNames(), cobra.ShellCompDirectiveNoFileComp))
	return c
}

func (a *app) nqeFmt() *cobra.Command {
	var write, check bool
	c := &cobra.Command{
		Use: "fmt [FILE...]", Short: "format NQE in the standard style",
		Example: "  fwdctl nqe fmt -w queries/*.nqe\n  fwdctl nqe fmt --check queries/*.nqe",
		Long:    "Lay NQE out in the standard style. With no file it filters stdin to stdout. -w rewrites the files; --check prints the files that would change and exits 1 if any would.",
		RunE: func(cmd *cobra.Command, args []string) error {
			var tool []string
			if write {
				tool = append(tool, "-w")
			}
			if check {
				tool = append(tool, "--check")
			}
			return a.exit(nqeTool(append([]string{"fmt"}, append(tool, args...)...), a.in, a.out, a.err))
		},
	}
	c.Flags().BoolVarP(&write, "write", "w", false, "rewrite the files in place")
	c.Flags().BoolVar(&check, "check", false, "list the files that would change and exit 1 if any would")
	return c
}

func (a *app) nqeLSP() *cobra.Command {
	c := &cobra.Command{
		Use: "lsp", Short: "a language server for NQE (editors: diagnostics, completion, hover, quick fixes)",
		Example: "  fwdctl nqe lsp   # an editor launches this over stdin/stdout",
		Long:    "A language server for NQE over stdin/stdout (diagnostics, completion, hover, quick fixes), for an editor to launch. Hover and completion mark a field that exists only for a feature Forward marks experimental as EXPERIMENTAL (none in 26.12: the PAN-OS and FortiOS security rules, device.securityPolicy, were experimental through 26.11 and are released, on by default, in 26.12); a field behind a feature that is off is hidden. Features, first that applies: --features or FORWARD_NQE_FEATURES; the editor's initializationOptions {\"features\": [...]}; the nearest .fwdctl.json at or above the editor's workspace folder; the one above the working directory; Forward's defaults. The server says on stderr which it used.",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.applyNQEFeatures(cmd); err != nil {
				return err
			}
			// features given on the command line or in the environment win over what the editor or its workspace names
			v, _ := cmd.Flags().GetStringSlice("features")
			fixed := len(v) > 0 || strings.TrimSpace(os.Getenv("FORWARD_NQE_FEATURES")) != ""
			errw := a.err
			if err := nqelint.ServeLSPWith(a.in, a.out, nqelint.LSPOptions{FeaturesFixed: fixed, Files: nqeFiles, Log: func(s string) { fmt.Fprintln(errw, s) }}); err != nil {
				fmt.Fprintf(a.err, "error: %v\n", err)
				return a.exit(1)
			}
			return a.exit(0)
		},
	}
	addFeaturesFlag(c)
	addExperimentalFlag(c)
	return c
}

func (a *app) nqePos(name, short string) *cobra.Command {
	c := &cobra.Command{
		Use: name + " FILE|- LINE COL", Short: short + " (1-based line and column)", Args: cobra.ExactArgs(3),
		Example: "  fwdctl nqe " + name + " query.nqe 3 12",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.applyNQEFeatures(cmd); err != nil {
				return err
			}
			return a.exit(nqeTool(append([]string{name}, args...), a.in, a.out, a.err))
		},
	}
	addFeaturesFlag(c)
	addExperimentalFlag(c)
	return c
}

func (a *app) nqeTemplate() *cobra.Command {
	kinds := nqelint.SyntheticKindNames()
	return &cobra.Command{
		Use: "template KIND", Short: "a starter query for a synthetic device (" + join(kinds) + ")", Args: cobra.ExactArgs(1), ValidArgs: kinds,
		Example: "  fwdctl nqe template internet > internet.nqe",
		Long:    "Print a starter query for a synthetic device (the CLI's \"add new query from template\").",
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.exit(nqeTool([]string{"template", args[0]}, a.in, a.out, a.err))
		},
	}
}

func (a *app) nqeRun() *cobra.Command {
	var o nqeRunOpts
	c := &cobra.Command{
		Use: "run", Short: "run a query (a file, stdin or a saved one at a commit) and print every row, or one page",
		Long: `Run an NQE query on Forward and print the rows (stdout), with timing and scope on stderr. Every row is fetched, paged for you (up to --max), or with --limit/--offset ONE page.
A saved library query runs by id at a commit. Runs are ASYNCHRONOUS by default (Forward's execution API: a query's duration and size cannot be known beforehand, and a polled execution holds no connection open, so there is no gateway timeout; it costs a few hundred milliseconds on a small query). --sync, or FORWARD_NQE_MODE=sync, runs one synchronous request instead; FORWARD_NQE_MODE=syncfirst is the older sync-then-async-on-timeout; FORWARD_NQE_WAIT bounds the wait.
--meta records how the run went: the execution key, outcome, Forward's execution time (millis_executing), the time spent queued (queued_millis, measured here) and whether the result came from Forward's cache, response_bytes (the bytes of rows the run wrote) and a hint when an inline query waited long in the queue (Forward analyses an inline program afresh; a saved query run by id caches that). A failed run served from the cache says so: repeating the same request cannot succeed until the query text or parameters change (--fresh does that). A synchronous run (--sync, FORWARD_NQE_MODE=sync) has no execution key, outcome or millis_executing: Forward's sync endpoint does not return them, so null is expected there and elapsed_seconds (client wall time) is the only timing. Over ~100 KB sent inline, save the query and use --query-id.
Exit status: 0 ok, 1 the query does not compile, 2 no processed snapshot, 3 error, 64 bad usage.`,
		Example: `  fwdctl nqe run --network 123 --file q.nqe --format table
  fwdctl nqe run --network 123 --query-id Q_abc --commit-id "$COMMIT" --param threshold=10 --meta run.json
  fwdctl nqe run --network 123 --file q.nqe --offset 200 --limit 100 --meta page.json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if o.network == "" {
				return a.fail("--network is required (the network id; `echo '{}' | fwdctl run inspect-networks` lists them)")
			}
			if !validFormat(o.format) {
				return a.fail("--format is json, jsonl, table or csv")
			}
			if o.queryID == "" && o.commitID != "" {
				return a.fail("--commit-id needs --query-id")
			}
			requestTimeout = o.waitMax
			return a.exit(nqeRunCmd(a, o))
		},
	}
	f := c.Flags()
	f.StringVar(&o.network, "network", "", "network id (required)")
	f.StringVar(&o.file, "file", "", "file with the NQE query (default: stdin)")
	f.StringVar(&o.snapshot, "snapshot", "", "snapshot id (default: the latest processed)")
	f.StringVar(&o.format, "format", "json", "json, jsonl, table or csv")
	f.StringVar(&o.countBy, "count-by", "", "print how many rows have each value of this field instead of the rows (counts every row: it reads past --max, up to 2,000,000, or refuses)")
	f.IntVar(&o.max, "max", 50000, "stop after this many rows (stated on stderr when more exist)")
	f.StringVar(&o.queryID, "query-id", "", "run a saved query by id instead of a file (a library query: see fwdctl run find-nqe-query)")
	f.StringVar(&o.commitID, "commit-id", "", "with --query-id: the library commit to run it at (default: the head)")
	f.StringVar(&o.paramsFile, "params", "", "JSON file with the query's parameters, an object of name to typed value")
	f.StringArrayVar(&o.params, "param", nil, "one parameter as NAME=JSON (repeatable; a value that is not JSON is a string), overrides --params")
	f.IntVar(&o.retryTransient, "retry-transient", 0, "retry up to N more times (waiting 5s, 10s, ... up to 30s) when Forward or its gateway answers 502, 503 or 504, for a long run that a Forward restart would kill; --meta records attempts and transport_clean")
	f.BoolVar(&o.allowLarge, "allow-large", false, "write a result of more than 100 MB (by default it is refused before anything is written, so a redirect cannot fill the disk)")
	f.BoolVar(&o.asyncRun, "async", false, "(the default) run through Forward's asynchronous execution API (the default; the execution key, outcome and times are in --meta)")
	f.BoolVar(&o.syncRun, "sync", false, "run as one synchronous request instead (faster for a small query; a long one can be cut off by the gateway)")
	f.BoolVar(&o.fresh, "fresh", false, "EXPERIMENTAL: add an always-true filter after the first loop so Forward's result cache sees a new program (a cold timing, or a retry of a cached failure); rows are identical")
	f.StringVar(&o.metaOut, "meta", "", "write a JSON object about the run (mode, execution key, outcome, Forward's execution time, rows, HTTP status and diagnostics on failure) to this file, or - for stderr")
	f.IntVar(&o.pageOffset, "offset", 0, "read one page: skip this many rows (with --limit; the page, the total and the offset are in --meta)")
	f.IntVar(&o.pageLimit, "limit", 0, "read one page of at most this many rows instead of every row (0: every row, up to --max)")
	f.DurationVar(&o.waitMax, "timeout", 10*time.Minute, "how long to wait: the whole synchronous request (response included; the default HTTP limit is 120s), or with --async the execution")
	c.MarkFlagsMutuallyExclusive("file", "query-id")
	_ = c.RegisterFlagCompletionFunc("format", cobra.FixedCompletions([]string{"json", "jsonl", "table", "csv"}, cobra.ShellCompDirectiveNoFileComp))
	_ = c.RegisterFlagCompletionFunc("network", a.completeNetworks)
	_ = c.RegisterFlagCompletionFunc("snapshot", a.completeSnapshots)
	return c
}

func (a *app) nqePack() *cobra.Command {
	var o nqePackOpts
	c := &cobra.Command{
		Use: "pack DIR|UI.zip", Short: "turn a folder tree of .nqe files into the input of edit-nqe-query, to commit it to a library as ONE commit",
		Long: `Read DIR (as nqe export writes it: <library path>.nqe files, with manifest.json when there is one) and print the edit-nqe-query input that commits the tree in ONE commit:
{"changes": [{"path", "source"}...]}. It only reads the directory and prints JSON; the write is edit-nqe-query's own dry run, so pipe the file to "fwdctl run edit-nqe-query", read the plan,
then add "apply": true. With a manifest, stderr says which files changed since the export, which are new and which are gone (pack never deletes), and --changed-only sends just the edited
ones. A zip in the Forward UI's export format (it holds queries-export.proto) is read too, so a package the UI's Export produced can be committed with fwdctl; it has no manifest, so there is no change report. --create-directory makes missing library folders in the same commit (needed to load a tree into a library that lacks them); --typecheck has Forward type every query and every
importer first; --basis-commit-id C (or "manifest" for the export's commit) refuses the commit if the library head is not C. A commit carries at most ` + fmt.Sprint(skills.MaxQueryChanges) + ` queries.`,
		Example: `  fwdctl nqe pack tree/ --message "Load parser modules" --create-directory --typecheck > load.json
  fwdctl run edit-nqe-query < load.json                       # the dry run: the plan, the lint, Forward's typecheck
  fwdctl nqe pack tree/ --changed-only --basis-commit-id manifest > edits.json   # push only what was edited since the export`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return a.exit(nqePackCmd(a, args[0], o)) },
	}
	f := c.Flags()
	f.StringVar(&o.message, "message", "", "the commit title")
	f.BoolVar(&o.createDirectory, "create-directory", false, "create missing library directories in the same commit")
	f.BoolVar(&o.typecheck, "typecheck", false, "have Forward typecheck the changed queries and their importers before committing")
	f.StringVar(&o.basis, "basis-commit-id", "", `refuse to commit if the library head is not this commit ("manifest": the commit the tree was exported at)`)
	f.BoolVar(&o.changedOnly, "changed-only", false, "send only files that differ from manifest.json or are not in it")
	return c
}

func (a *app) nqeExport() *cobra.Command {
	var o nqeExportOpts
	c := &cobra.Command{
		Use: "export", Short: "write the entry and every library module it imports to a folder tree that mirrors the library",
		Long: `Write the entry query and every organization library module it imports, transitively, to a folder tree: one <query name>.nqe per query under the library path
(/Team/Sub/Mod is DIR/Team/Sub/Mod.nqe), import statements left exactly as they are (they already name library paths, so the tree re-imports as it is), and manifest.json with each
file's library path, query id, commit id, sha256 and imports. Unlike bundle it inlines nothing. The tree and --zip are fwdctl's own format: the Forward UI's library import refuses them
("missing file queries-export.proto"); --ui-zip writes the package the UI's Export produces and Import reads (checked against a package Forward itself exported: the same queries with identical sources; Forward lists them in an arbitrary order, so two exports differ in order only). Imports of @fwd/... are listed, not fetched. The data files the queries read
(network.extensions.<name>) are reported in the manifest and on stderr: they are organization uploads, not part of the export. --override and --add-module behave as in bundle, and
one that matches nothing is an error. DIR must be empty (or pass --force); --zip also writes the same files as a zip.`,
		Example: `  fwdctl nqe export --path "/Team/Entry" --commit-id "$COMMIT" --out export/
  fwdctl nqe export --query-id Q_abc --out export/ --zip export.zip
  fwdctl nqe export --query-id Q_abc --out export/ --ui-zip for-the-ui.zip   # what the Forward UI imports`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if p := idsProblem(o.queryID, o.commit); p != "" {
				return a.fail("%s", p)
			}
			return a.exit(nqeExportCmd(a, o))
		},
	}
	f := c.Flags()
	f.StringVar(&o.queryID, "query-id", "", "the entry query, by id (its library path is read from the head listing)")
	f.StringVar(&o.path, "path", "", "the entry query, by library path")
	f.StringVar(&o.commit, "commit-id", "", "the library commit to read at (default: the head, recorded in the manifest)")
	f.StringVar(&o.out, "out", "", "the directory to write (required)")
	f.StringVar(&o.zipFile, "zip", "", "also write the tree and manifest as this zip (fwdctl's own format: the Forward UI cannot import it)")
	f.StringVar(&o.uiZip, "ui-zip", "", "also write the queries in the Forward UI's library import format (a zip holding queries-export.proto)")
	f.BoolVar(&o.force, "force", false, "write into a directory that is not empty")
	f.StringArrayVar(&o.overrides, "override", nil, "LIBRARY_PATH=FILE: use this local file instead of the module (or the entry) at that path; repeatable")
	f.StringArrayVar(&o.added, "add-module", nil, "LIBRARY_PATH=FILE: a module that exists only locally; repeatable")
	c.MarkFlagsMutuallyExclusive("query-id", "path")
	c.MarkFlagsOneRequired("query-id", "path")
	_ = c.MarkFlagRequired("out")
	return c
}

func (a *app) nqeBundle() *cobra.Command {
	var o nqeBundleOpts
	c := &cobra.Command{
		Use: "bundle", Short: "print ONE self-contained query: an entry and every library module it imports at a commit",
		Long: `Print ONE self-contained query: the entry and every library module it imports at a commit, names prefixed per module, local files substituted. Inline query text always imports
against the library head and a commit cannot be combined with inline text, so testing an older or an uncommitted version of a module needs this. An --override of the entry's own
path replaces the entry; an --override or --add-module the bundle never reads is an error. Run the result with: fwdctl nqe run --network ID --file FILE`,
		Example: `  fwdctl nqe bundle --path "/Team/Entry" --commit-id "$COMMIT" --out pre.nqe
  fwdctl nqe bundle --query-id Q_abc --override "/Team/Helpers=helpers.nqe" --out post.nqe`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if p := idsProblem(o.queryID, o.commit); p != "" {
				return a.fail("%s", p)
			}
			return a.exit(nqeBundleCmd(a, o))
		},
	}
	f := c.Flags()
	f.StringVar(&o.queryID, "query-id", "", "the entry query, by id")
	f.StringVar(&o.path, "path", "", "the entry query, by library path")
	f.StringVar(&o.commit, "commit-id", "", "the library commit to read modules at (default: the head)")
	f.StringVar(&o.out, "out", "", "write the bundle to this file (default: stdout)")
	f.StringArrayVar(&o.overrides, "override", nil, "LIBRARY_PATH=FILE: use this local file instead of the module (or the entry) at that path; repeatable")
	f.StringArrayVar(&o.added, "add-module", nil, "LIBRARY_PATH=FILE: a module that exists only locally, importable by the entry or an override; repeatable")
	c.MarkFlagsMutuallyExclusive("query-id", "path")
	c.MarkFlagsOneRequired("query-id", "path")
	return c
}

func (a *app) nqeSynth() *cobra.Command {
	c := parent(&cobra.Command{
		Use: "synthesize", Short: "derive a synthetic device's query from the model (internet)",
		Example: "  fwdctl nqe synthesize internet --network 123 --vrf default",
		Long:    "Derive a synthetic-device query from evidence in the network model, lint it and print it; exit 1 if its own output is not clean.",
	})
	var o nqeSynthOpts
	internet := &cobra.Command{
		Use: "internet", Short: "derive an internet node's connection query (the inspect-edge analysis)", Args: cobra.NoArgs,
		Long:    "Derive an internet node's connection query from the model (the inspect-edge analysis), lint it and print it; exit 1 if its own output is not clean. One row per likely internet edge: the parent port as the uplink, the subinterface as the gateway, the VLAN read from its name. A comment header names the snapshot, the reasons each edge was chosen, what the --discovery choice means and the claimants that would make it a double claim. Save it with edit-nqe-query and attach it with edit-synthetic-query (dry run first for both).",
		Example: "  fwdctl nqe synthesize internet --network 123 --vrf default",
		RunE:    func(cmd *cobra.Command, args []string) error { return a.exit(nqeSynthesizeCmd(a, o)) },
	}
	f := internet.Flags()
	f.StringVar(&o.network, "network", "", "network id (required)")
	f.StringVar(&o.vrf, "vrf", "", "only default routes in this VRF")
	f.StringVar(&o.device, "device", "", "only default routes on this device")
	f.StringVar(&o.discovery, "discovery", "interfaceAddresses", "interfaceAddresses, bgpRoutes, ipRoutes or none")
	f.StringVar(&o.subnets, "subnets", "", "comma-separated prefixes written on every row (required for --discovery none)")
	f.BoolVar(&o.unlikely, "include-unlikely", false, "also write rows for unowned exits that are not likely internet edges")
	f.StringVar(&o.snapshot, "snapshot", "", "snapshot id (default: the latest processed)")
	_ = internet.MarkFlagRequired("network")
	_ = internet.RegisterFlagCompletionFunc("network", a.completeNetworks)
	_ = internet.RegisterFlagCompletionFunc("snapshot", a.completeSnapshots)
	_ = internet.RegisterFlagCompletionFunc("discovery", cobra.FixedCompletions([]string{"interfaceAddresses", "bgpRoutes", "ipRoutes", "none"}, cobra.ShellCompDirectiveNoFileComp))
	c.AddCommand(internet)
	return c
}

func join(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += "|"
		}
		out += v
	}
	return out
}

// featuresFlagHelp is the help of --features on every command that reads the data model.
const featuresFlagHelp = "turn on NQE feature flags for the offline schema, as an organization with those org properties has them (comma list or repeat; names or Forward's org property names; all, none). " +
	"Forward's defaults apply otherwise (26.12's: the security-rules features that give device.securityPolicy are on by default there, and were experimental and off through 26.11). List them with `fwdctl nqe features`. Also FORWARD_NQE_FEATURES, or a .fwdctl.json in the project: {\"nqe\": {\"features\": [\"additional-host-info\"]}} (the nearest one above the working directory; flag, then environment, then file)"

// applyNQEFeatures puts the --features flag and FORWARD_NQE_FEATURES (the flag first) into effect for the schema the offline checker reads. An unknown name is a usage error that lists the known ones.
func (a *app) applyNQEFeatures(cmd *cobra.Command) error {
	var names []string
	if cmd != nil && cmd.Flags().Lookup("features") != nil {
		v, _ := cmd.Flags().GetStringSlice("features")
		names = append(names, v...)
	}
	if env := strings.TrimSpace(os.Getenv("FORWARD_NQE_FEATURES")); env != "" && len(names) == 0 {
		names = strings.Split(env, ",")
	}
	if len(names) == 0 {
		names = projectNQEFeatures()
	}
	if len(names) == 0 {
		nqelint.ResetFeatures()
	} else if err := nqelint.SetFeatures(names); err != nil {
		return a.fail("%v", err)
	}
	var rules []string
	if cmd != nil && cmd.Flags().Lookup("experimental") != nil {
		rules, _ = cmd.Flags().GetStringSlice("experimental")
	}
	if env := strings.TrimSpace(os.Getenv("FORWARD_NQE_EXPERIMENTAL")); env != "" && len(rules) == 0 {
		rules = strings.Split(env, ",")
	}
	if len(rules) == 0 {
		nqelint.ResetExperimental()
	} else if err := nqelint.SetExperimental(rules); err != nil {
		return a.fail("%v", err)
	}
	return nil
}

// experimentalFlagHelp is the help of --experimental.
const experimentalFlagHelp = "turn on fwdctl's experimental lint rules (comma list or repeat; all). They only warn, and each rests on a measurement: see `fwdctl nqe features`. Also FORWARD_NQE_EXPERIMENTAL"

func addExperimentalFlag(c *cobra.Command) {
	c.Flags().StringSlice("experimental", nil, experimentalFlagHelp)
	_ = c.RegisterFlagCompletionFunc("experimental", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		var out []string
		for _, r := range nqelint.ExperimentalRules() {
			out = append(out, r.Name)
		}
		return append(out, "all"), cobra.ShellCompDirectiveNoFileComp
	})
}

func addFeaturesFlag(c *cobra.Command) {
	c.Flags().StringSlice("features", nil, featuresFlagHelp)
	_ = c.RegisterFlagCompletionFunc("features", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		var out []string
		for _, f := range cliport.Features() {
			out = append(out, f.Name)
		}
		return append(out, "all", "none"), cobra.ShellCompDirectiveNoFileComp
	})
}

// nqeFeatures is `fwdctl nqe features`: Forward's NQE feature flags, what each does and whether it is on for the check in effect.
func (a *app) nqeFeatures() *cobra.Command {
	c := &cobra.Command{
		Use: "features", Short: "list Forward's NQE feature flags: org property, default, what it changes, whether it is on", Args: cobra.NoArgs,
		Example: "  fwdctl nqe features\n  fwdctl nqe features --features l3-transit-network,lldp-chassis-id",
		Long: "A feature flag is an org property that switches a change in the model or the data on: setting it enables the fields, types or functions listed against it, and an organization without it does not have them. Forward serves each organization an NQE schema filtered by its feature flags. The offline checker uses Forward's defaults; --features turns flags on, as an organization with them would have, " +
			"so a query using a field behind a flag checks clean. The Palo Alto and Fortinet security policy features (security-rules-panos and security-rules-fortios, org properties NQE_SECURITY_RULES_PANOS and NQE_SECURITY_RULES_FORTIOS) are released and on by default in Forward 26.12; through 26.11 they were EXPERIMENTAL and off by default, so on a 26.11 organization device.securityPolicy exists only where one of them is turned on (check with `nqe lint --org`). The 26.12 synthetic-device row types are behind l3-transit-network (L3TransitConnection), l2-switch-network (L2SwitchConnection and DeviceType.L2_SWITCH_NETWORK) and l2-bridge-network (L2BridgeConnection and DeviceType.L2_BRIDGE_NETWORK), all off by default in 26.12 (L3 transit networks are not released in 26.12). `nqe lint --org` reads the organization's own live schema and is the authority for one organization. " +
			"Kinds: schema (fields and types), language (a function), runtime (storage and summaries: no effect on the checker).",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !nqeAvailable() {
				return a.exit(nqeMissing(a.err, "fwdctl nqe features"))
			}
			if err := a.applyNQEFeatures(cmd); err != nil {
				return err
			}
			on := map[string]bool{}
			for _, n := range cliport.EnabledFeatures() {
				on[n] = true
			}
			type row struct {
				cliport.Feature
				Experimental bool `json:"experimental"`
				Enabled      bool `json:"enabled"`
			}
			rows := []row{}
			for _, f := range cliport.Features() {
				rows = append(rows, row{f, f.Experimental(), on[f.Name]})
			}
			type rule struct {
				nqelint.ExperimentalRule
				Enabled bool `json:"enabled"`
			}
			rules := []rule{}
			for _, r := range nqelint.ExperimentalRules() {
				rules = append(rules, rule{r, nqelint.ExperimentalOn(r.Name)})
			}
			a.emit(map[string]any{"features": rows, "experimental_rules": rules, "note": "enabled is for this run (Forward's defaults, plus --features or FORWARD_NQE_FEATURES). NQE_ORDERED_LIST, Forward's eleventh NQE feature, is retired: lists are always ordered and it is not settable. " +
				"The embedded schema is Forward's full master schema; these flags select what an organization with them sees. Check one organization exactly with `fwdctl nqe lint --org`."})
			return nil
		},
	}
	addFeaturesFlag(c)
	addExperimentalFlag(c)
	return c
}

// projectNQEFeatures reads the features a project says its organizations have, from the nearest .fwdctl.json at or above the working directory (see nqelint.ProjectFeatures).
func projectNQEFeatures() []string {
	dir, err := os.Getwd()
	if err != nil {
		return nil
	}
	names, _ := nqelint.ProjectFeatures(nqeFiles, dir)
	return names
}

// escapeRawControlsInStrings makes a schema JSON strict. A schema saved by some Forward tooling holds raw newlines inside its docString values,
// which a strict JSON parser refuses; this escapes a control character found inside a string and changes nothing else, so valid JSON is
// returned byte for byte.
func escapeRawControlsInStrings(b []byte) []byte {
	var out []byte
	inStr, esc := false, false
	last := 0
	for i, c := range b {
		switch {
		case !inStr:
			if c == '"' {
				inStr = true
			}
		case esc:
			esc = false
		case c == '\\':
			esc = true
		case c == '"':
			inStr = false
		case c < 0x20:
			out = append(out, b[last:i]...)
			switch c {
			case '\n':
				out = append(out, '\\', 'n')
			case '\r':
				out = append(out, '\\', 'r')
			case '\t':
				out = append(out, '\\', 't')
			default:
				out = append(out, []byte(fmt.Sprintf("\\u%04x", c))...)
			}
			last = i + 1
		}
	}
	if out == nil {
		return b
	}
	return append(out, b[last:]...)
}

func (a *app) nqeParams() *cobra.Command {
	c := &cobra.Command{
		Use: "params FILE", Short: "print a parameters file for a query, from its declared @query signature",
		Example: "  fwdctl nqe params query.nqe > params.json   # then fill the values in\n  fwdctl nqe run --network 123 --file query.nqe --params params.json",
		Long:    "Read the @query declaration of a query file and print a JSON object with one entry per parameter, each an example value of its declared type (an empty string, 0, false, an empty list, or an object of examples for a record), ready to fill in and pass to nqe run, nqe compare or nqe diff with --params. The declared types are printed to stderr, one per line, so stdout stays valid JSON. Offline: no Forward connection. A query with no @query declaration has no parameters and prints {}.",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, err := os.ReadFile(args[0])
			if err != nil {
				fmt.Fprintf(a.err, "error: %v\n", err)
				return a.exit(64)
			}
			if !nqeAvailable() {
				return a.exit(nqeMissing(a.err, "fwdctl nqe params"))
			}
			ps, err := nqelint.QueryParamSpecs(string(b))
			if err != nil {
				fmt.Fprintf(a.err, "error: the query does not parse: %v\n", err)
				return a.exit(1)
			}
			obj := make(map[string]any, len(ps))
			for _, p := range ps {
				obj[p.Name] = p.Example
				t := p.Type
				if t == "" {
					t = "(untyped)"
				}
				fmt.Fprintf(a.err, "%s: %s\n", p.Name, t)
			}
			out, _ := json.MarshalIndent(obj, "", "  ")
			fmt.Fprintln(a.out, string(out))
			return a.exit(0)
		},
	}
	return c
}
