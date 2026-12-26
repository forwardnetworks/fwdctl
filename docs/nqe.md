# NQE: lint, look up, validate

NQE is Forward's query language. `fwdctl` has three tools for writing it, from fastest to most authoritative.

## 1. `fwdctl nqe lint` (offline, milliseconds)

    fwdctl nqe lint query.nqe
    cat query.nqe | fwdctl nqe lint
    fwdctl nqe lint -            # read stdin
    fwdctl nqe lint --org q.nqe  # check against the organization's live schema (needs a login)
    fwdctl nqe lint --schema-file ./network-inlined-type-all q.nqe  # check against a schema file you hold (no login): a release no reachable organization runs yet

The embedded schema is Forward's full data model from a master build, and Forward serves each organization that model **filtered by its feature flags** (org properties). Offline lint applies Forward's defaults, so a field behind a flag that is off by default (the extra host fields; the 26.12 synthetic row types `L2SwitchConnection` and `L2BridgeConnection`; and, on 26.11 and earlier, the Palo Alto and Fortinet security policy, `device.securityPolicy`, experimental and off there but released and on by default in 26.12) shows "Record does not have field" for an organization that has the flag on. The diagnostic's `hint` names the flag, and `--features` turns flags on the way that organization has them:

    fwdctl nqe features                                        # every flag: Forward's org property, default, kind, on or off
    fwdctl nqe lint --features security-rules-fortios q.nqe    # names, or the org property names; comma list or repeat; all, none
    FORWARD_NQE_FEATURES=security-rules-panos,lldp-chassis-id fwdctl nqe lint q.nqe

A project can say which features its organizations have, so lint and the language server (`fwdctl nqe lsp`, which an editor starts with no flags) need none: put `{"nqe": {"features": ["security-rules-panos", "security-rules-fortios"]}}` in a `.fwdctl.json` at the project root. For `fwdctl nqe lint` the nearest file at or above the working directory is read; `--features` overrides it, then `FORWARD_NQE_FEATURES`, then the file. The language server also takes them from the editor: in order, `--features` or `FORWARD_NQE_FEATURES`, the editor's `initializationOptions` `{"features": [...]}`, the nearest `.fwdctl.json` at or above the editor's workspace folder, then the one above the working directory, then Forward's defaults; it says on stderr (the editor's language-server log) which it used.

The flags (`kind`: `schema` changes fields and types, `language` a function, `runtime` only how Forward stores or summarizes results and so nothing offline): `security-rules-panos` (`NQE_SECURITY_RULES_PANOS`, off through 26.11, on from 26.12), `security-rules-fortios` (`NQE_SECURITY_RULES_FORTIOS`, off through 26.11, on from 26.12), `cis-benchmarks` (`CIS_BENCHMARKS`, on), `additional-host-info` (`NQE_ADDITIONAL_HOST_INFO`, off), `peer-lldp-cdp-capability` (`PEER_LLDP_CDP_CAPABILITY`, on), `lldp-chassis-id` (`NQE_LLDP_CHASSIS_ID`, off), `device-services` (`NQE_DEVICE_SERVICES`, on: new in 26.11, on from 26.11.0-10, off in 26.11.0-01), `trim-builtin` (`NQE_TRIM_BUILTIN`, on), `enhanced-ip-match-conditions` (`NQE_ENHANCED_IP_MATCH_CONDITIONS`, on: new in 26.11; the `ipv4SrcSet`, `ipv4DstSet`, `ipv6SrcSet` and `ipv6DstSet` fields of an ACL or NAT entry's `headerMatches`, which deprecate `ipv4Src`, `ipv4Dst`, `ipv6Src`, `ipv6Dst` and `domains`), `parquet` (`NQE_PARQUET`, off), `numeric-column-summaries` (`NQE_DASHBOARD_METRIC_PANELS`, on; `NQE_DASHBOARD_PANELS` in 26.10 and earlier, both names are accepted). Fields 26.11 removed from the security policy (`scopes.regions`, `scopes.schedules` and a rule address set's `negated`) still exist on 26.10, so lint warns that they are removed in 26.11 and names the replacement (`regionObjects`, `scheduleObjects`, `negatedIpv4` and `negatedIpv6`) and does not call them errors. Forward's eleventh feature, `NQE_ORDERED_LIST`, is retired (lists are always ordered). `fwdctl context schema` shows the full model unless you pass features.

`fwdctl nqe features` also lists fwdctl's own **experimental lint rules**, off by default and turned on with `--experimental NAME` (or `FORWARD_NQE_EXPERIMENTAL`; `all`). They only warn and each states its evidence. Today: `perf-command-response`, which flags `regexMatches` or `substring` called directly on a command's `response` (copy it first: `let text = "" + command.response`), measured by another session at 18.0 s against 1.6 s and 427 s against 0.57 s on a large FortiGate with identical rows; the effect is measured, the mechanism is read from Forward's source and not profiled.

A Forward build newer or older than the embedded one can still differ (a field added or dropped since), so a correct query can show "Record does not have field" offline; the `hint` on that diagnostic says to check with `--org`. `--org` reads `GET /api/nqe/schema` and checks against that; the result's `schema` block says how many field paths the organization has that the embedded schema lacks (`fields_added`) and the reverse (`fields_removed`: a query using one of those fails on that organization; `removed_paths` lists them). A query that fails on Forward with "Invalid module path" now shows the import line it stopped at, since Forward's message names neither the path nor the reason.

No Forward connection, no login, no snapshot. It reads the query with a parser and type checker written for this tool and prints JSON:

    {
      "valid": false,
      "diagnostics": [
        {"severity": "error", "line": 2, "column": 14, "length": 4, "code": "type",
         "message": "Record does not have field: \"nmae\". Did you mean \"name\"?", "fix": "name"}
      ],
      "schema_hints": [],
      "note": "..."
    }

What it checks, and how it reports it (the wording follows Forward's own messages):

| Finding | Severity | Example |
|---|---|---|
| Syntax error, with 1-based line and column and what was expected | error | an unclosed `{`, a missing `select`, a bad regular expression |
| Unknown variable or function, wrong number of arguments, duplicate declarations, circular declarations | error | `Variable x not in scope.`, `length expects 1 argument, but was given 2 arguments.` |
| A field or enumeration value the data model does not have, with the closest real names (`fix`) | error | `Record does not have field: "nmae".`, `Unknown alternative CISC` |
| Type errors | error | comparing a String with an Integer, a bad argument type, `foreach` over something that is not a list, an `if` whose branches differ, the wrong top-level result type |
| Deprecated construct or field, with Forward's own advice | warning | the type `Number`; `Field 'uptimeSeconds' is deprecated. Use uptime instead.` |
| Bag/List migration warnings | warning | comparing a bag with a list; passing a bag where a function expects a list |
| Literals | error | regular expressions (nested quantifiers, bad ranges), config patterns, pattern forests, text blocks |

Exit status: 0 when there are no errors (warnings do not fail it), 1 on any error, 64 on bad usage.

**Imports.** `import "@fwd/L2/L2 Utilities";` names a query of Forward's built-in library; the checker knows what each library
module exports (names, parameter types, result types), so a misspelled or missing function, a wrong argument count or type, and a
wrong field on the result are reported, and the imported names are offered in completion and hover. Your own modules are read
from files next to the query (`import "helpers";` reads `helpers.nqe` in the same directory); give another directory with
`fwdctl nqe lint --modules DIR query.nqe`. The language server does the same for each open file. Also reported: a duplicate
import, an import cycle, and `Errors found in module 'm'` when an imported module has errors. A module found nowhere is not
guessed at: names that might come from it are not reported.

**Dead code.** Four warnings (exit status stays 0, the query still runs): `unused-import` (an import whose module is found but none of the names it provides is used; needs the module, so `--modules DIR` or an `@fwd/...` library; imports reach one level only, so this is exact; quiet when two imports provide the same name), `unused-param` (a parameter nothing reads), `unused-let` (a `let` nothing
reads) and `unused-definition` (a top-level definition that nothing reachable from the `@query`, the main expression or an `export` refers to; references
are followed to a fixed point, so two definitions that only use each other are both reported). Names `dummy` or starting with `_` are deliberately
unused, a function passed by name (`maxBy(xs, f)`) keeps its parameters, and a query's own parameters are bound by whoever runs it. An exported definition is
never called dead, since another module may import it. The useful target is a bundle: `fwdctl nqe bundle ... | fwdctl nqe lint -` reports what the whole
module tree never uses. An unused `foreach` variable is not reported: `foreach x in fromTo(1, 0) select ...` and counting with `length(foreach ...)` are
intended uses of a loop whose variable is never read.

How far to trust it: the checker is gradual. Where it cannot tell a type (for example the capture types of a pattern),
it says nothing rather than guess, so a clean result is not proof that Forward will accept the query, but an
error it reports is one Forward reports too. Against Forward's own test suite it accepts all 909 queries Forward accepts, and
reproduces 467 of the 551 diagnostics Forward expects, word for word; on the 38 cases that import modules it accepts all and reproduces 31 of 38. `validate-nqe-query` asks Forward itself.

## 1b. In your editor: `fwdctl nqe lsp`

    fwdctl nqe lsp               # a language server on stdin and stdout

A standard language server (LSP) for files named `*.nqe`: diagnostics as you type, completion after a dot (the fields of the record
on its left, or the values of an enumeration) and in scope (variables, the standard library, keywords), hover (type, Forward's
documentation of a field, deprecation advice), quick fixes (the suggested name), go to definition, find references, rename (of a name the query defines), signature help
(the parameters of the function being called, with every overload of a library function), folding, the outline of declarations
(document symbols), workspace symbols, and whole-document formatting. Edits are synced incrementally, and the diagnostics of a
document are refreshed when a module it imports changes. It works on code that is unfinished at the cursor.
Point your editor's LSP client at that command for the file type. The Claude Code plugin in this repository does it for you:
it declares the server in `.lsp.json`, so Claude Code shows the diagnostics after it edits a `.nqe` file. `fwdctl` must be on `PATH`.

Other editors: Neovim `vim.lsp.config('fwd-nqe', { cmd = { 'fwdctl', 'nqe', 'lsp' }, filetypes = { 'nqe' } })` (and `vim.filetype.add({ extension = { nqe = 'nqe' } })`);
Helix `[language-server.fwd-nqe]` with `command = "fwdctl"`, `args = ["nqe", "lsp"]` and a language entry for `nqe`; VS Code through any generic LSP client
extension set to that command. Diagnostics, completion, hover, quick fixes, definition, references, symbols and formatting come from the same server.

Without an editor, completion and hover are commands (1-based line and column):

    fwdctl nqe complete query.nqe 2 14      # what can be written there
    fwdctl nqe hover query.nqe 2 12         # what is there

## 1c. Formatting: `fwdctl nqe fmt`

    fwdctl nqe fmt query.nqe             # print the formatted query
    fwdctl nqe fmt -w a.nqe b.nqe        # rewrite the files in place
    fwdctl nqe fmt --check *.nqe         # list the files that are not formatted, exit 1 if any (for CI)
    cat q.nqe | fwdctl nqe fmt           # stdin to stdout

The standard layout: lines of at most 80 columns, a two-space indent, one clause of a comprehension per line, records and calls broken one
item per line when they do not fit, redundant parentheses dropped, floats written `0.5` and `5.0`. Comments stay where they were written.
It reads the output back as the same query (checked on every query of Forward's library) and formatting twice changes nothing. A query with a
syntax error is not touched (exit 1).

## 2. `fwdctl context` (offline)

    fwdctl context schema "vendor"          # real field names and enum values matching a term
    fwdctl context nqe "devices missing ntp" -k 3   # the worked examples nearest a question
                                                     # (an example that uses a construct Forward now deprecates lists it under deprecations)

Never guess a field or enum value: look it up.

Enum values come back from `toString` with their type prefix: `device.platform.os` reads `OS.IOS_XE` and a vendor `Vendor.CISCO`, not the bare `IOS_XE` and `CISCO` the schema lists, so compare against the prefixed text or strip it. Interface names were seen in lower case on one lab, in the short form the device configuration used (`gi0/0`, `lo0`); do not assume a name is in Forward's long form or in any one case, and compare case-insensitively. (Seen live on a 26.10 tenant by a field session.) A query that finds no rows prints `[]` with `--format json`, so an empty array means "read, nothing there"; a failed run is a non-zero exit, never `[]`.

## 3. `validate-nqe-query` (online, authoritative)

    echo '{"network_id": "<id>", "query": "foreach d in network.devices select d.name"}' | fwdctl run validate-nqe-query

Runs the query on Forward against a snapshot: compile errors with positions, row count, a sample. Zero rows is `unknown`, not
"compliant". When the query fails to compile, the result also carries our own reading of it (`offline_lint`); when it runs, deprecation warnings appear in its `limits`.

## 3b. All the rows, as a table or CSV: `fwdctl nqe run`

    fwdctl nqe run --network <id> --file q.nqe --format table            # every row, paged for you (at most --max, default 50000)
    fwdctl nqe run --network <id> --file q.nqe --offset 200 --limit 100 --meta run.json   # ONE page: rows 200-299, with offset, limit and total in run.json (add --async to page an execution)
    fwdctl nqe run --network <id> --file q.nqe --count-by vrf --format csv   # how many rows per value of a field
    fwdctl nqe run --network <id> --query-id Q_... --async --meta run.json   # execution key, outcome, Forward's timing and any diagnostics in run.json
    fwdctl nqe bundle --query-id Q_... --commit-id C --override /Lib/Mod=local.nqe > inline.nqe   # ONE query: the entry + every library module it imports at C, local files substituted
    fwdctl nqe run --network <id> --file inline.nqe --async --meta run.json
    fwdctl nqe export --query-id Q_... --commit-id C --out tree/ --zip tree.zip   # the SAME modules as a folder tree mirroring the library (Team/Sub/Mod.nqe), imports untouched, plus manifest.json
    fwdctl run inspect-edge --format table < input.json                  # any skill: the largest list of rows in its evidence as a table or CSV

`nqe export` is the hand-off form of `nqe bundle`: it inlines nothing, writes one `<query name>.nqe` per library query under its library path (imports already name library paths, so the tree re-imports as it is), and
`manifest.json` holds each file's library path, query id, commit id, sha256 and imports, the commit (the head is pinned when none is given) and the organization data files the queries read as `network.extensions.<name>`
(direct, or through an alias such as `foreach extensions in [network.extensions]`). Those data files are uploads, not queries, so they are not in the export: the command names them on stderr and the manifest says whether the
organization has each one. The output directory must be empty (or `--force`); an `--override` or `--add-module` that matches nothing is an error and nothing is written. Bundling the exported tree with every file as an `--override`
gives the same text as bundling the library (checked on a 13-query, 12-module library).

**The Forward UI uses a different package.** Its library Export and Import read and write a zip holding ONE file, `queries-export.proto`, a binary protobuf of `(path, source)` pairs (`NqeLibExportPB` in Forward's source). The tree, the manifest and `--zip` above are
fwdctl's own format and the UI refuses them ("Invalid import; missing file queries-export.proto"). `--ui-zip FILE` writes the UI's format from the same export, at any commit and with any `--override`, so a hand-off to someone who will import it in the UI
is `fwdctl nqe export ... --out tree/ --ui-zip for-the-ui.zip`. It holds the queries only, not the data files they read. Checked against a package Forward's own export produced for the same 13 queries: the same paths with identical sources (Forward lists them in an arbitrary
order, so two exports differ only in order), and re-encoding Forward's own bytes reproduces them exactly. Not checked: importing the package through the UI itself (that writes drafts into a workspace). The UI's Import also re-roots a package under a chosen folder and rewrites the
imports to match; `nqe pack` does not, so to load under a new root, change the paths and imports yourself. `nqe pack` reads a UI package too: `fwdctl nqe pack for-the-ui.zip`.

`nqe pack DIR|UI.zip` is the way back: it reads a tree like the one `export` writes (any tree of `<library path>.nqe` files) and prints the `edit-nqe-query` input that commits it as ONE commit (`{"changes": [{path, source}...]}`,
up to 25 queries). It only reads the directory; the write is the skill's own dry run, so `fwdctl nqe pack tree/ --create-directory --typecheck > load.json`, then `fwdctl run edit-nqe-query < load.json`, read the plan, and add `"apply": true` once it is
approved. `--create-directory` makes missing library folders in the same commit, which loading into another library needs. With `manifest.json` present, stderr lists what changed since the export, what is new and what is gone (pack never
deletes), `--changed-only` sends just the edited files, and `--basis-commit-id manifest` refuses the commit if the library head has moved since the export. A symbolic link in the tree is refused, never followed. Data files are not in a tree.

`validate-nqe-query` returns a bounded sample (at most 200 rows) so a result stays small for an agent. `nqe run` is for a person or a script that wants all of them: it reads the query from `--file` or stdin, runs it on the latest processed
snapshot (or `--snapshot`), and prints JSON, JSON lines, a table or CSV. `--format table|csv` on `fwdctl run` prints the biggest list of rows in the result's evidence and puts the status, finding and limits on stderr.

## A good loop

1. `fwdctl context nqe "<the question>"` and `context schema "<a term>"` for real names and shape.
2. Write the query. `fwdctl nqe lint` after each edit until `valid`.
3. `validate-nqe-query` once, for the type check and the rows.
4. Read `fwdctl describe author-nqe-query` for the language rules and cheat sheet.

## Synthetic device queries

A synthetic device's connections can come from a saved NQE query (Forward's "add new query from template"):

    fwdctl nqe template l3vpn > connections.nqe          # internet | intranet | l3vpn | adjacent-network | l2vpn
    fwdctl nqe lint --synthetic l3vpn connections.nqe    # the query's rows must fit the kind's record: missing or mistyped columns, vlan 0

To derive an internet node's connections from the network model instead of writing them, run the `inspect-edge` analysis and print a query:

    fwdctl nqe synthesize internet --network ID [--vrf V] [--device D] [--discovery interfaceAddresses|bgpRoutes|ipRoutes|none] [--subnets CIDR,...] [--include-unlikely] [--snapshot ID] > connections.nqe

It writes one `InetConnection` row per (device, egress) of each likely internet edge (an unowned public next hop with an eBGP session to an unmodelled peer; `--include-unlikely` adds every unowned exit): `uplinkInterface` is the parent port
of a subinterface, `gatewayInterface` the subinterface, `vlan` the number after its dot (omitted, never 0, when there is none). `--discovery` defaults to `interfaceAddresses`; `ipRoutes` writes `advertisesDefaultRoute: false`; `bgpRoutes` takes the
`peerIps` from the unmodelled eBGP peers found and warns that the advertised-prefix counts are unreconciled; `none` is refused unless `--subnets` is given. The comment header names the snapshot and its time, each exit and why, what the discovery choice
means and every synthetic node that already claims the uplink (attaching the rows there too is a double claim, whose behaviour Forward does not document). The query is linted (`nqelint.Lint` and the internet row-type check) before it is printed;
output that is not clean goes to stderr with a non-zero exit. Check it with `fwdctl nqe lint --synthetic internet` and `validate-nqe-query` with `synthetic_kind: internet`.

`fwdctl run author-nqe-query` and `fwdctl describe author-nqe-query reference/synthetic-devices.md` have the row types and the mistakes Forward only reports after the query is attached.
