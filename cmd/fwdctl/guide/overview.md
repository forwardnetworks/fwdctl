# fwdctl

`fwdctl` runs Forward Skills: questions about a Forward network, answered with evidence. One binary, no runtime, no model. It
reads Forward's digital twin through Forward's API and prints one JSON result per question.

## Set up

Give it a Forward login in the environment:

    export FORWARD_URL=https://fwd.app
    export FORWARD_USERNAME=<an API token's access key, or a login name>
    export FORWARD_PASSWORD=<its secret, or a password>

TLS is verified against the system trust store. For a Forward with a private or self-signed certificate, give fwdctl the CA file with `--ca-bundle FILE` or `FORWARD_CA_BUNDLE=FILE` (PEM; only that bundle is trusted, verification stays on). The last resort is `FORWARD_INSECURE=true`: it turns verification off,
prints a warning and every result records it.

## Getting started: five examples

Each one is a command you can run now. **Read `--help` first:** `fwdctl --help`, then `fwdctl run` (every name and what it answers), then `fwdctl run NAME --help` (its inputs, what each view, kind or object answers, and an example), so you rarely need more than this page.

    fwdctl whoami                                           # who you are connected as: URL, login, organization, Forward version
    echo '{}' | fwdctl run inspect-networks                 # 1. which networks can I see, and their ids
    fwdctl which "is CVE-2024-3400 relevant to us"          # 2. which name answers a question in words (offline)
    echo '{"network_id": "<id>"}' | fwdctl run inspect-vulnerabilities
    echo '{"network_id": "<id>", "kind": "summary"}' | fwdctl run inspect-inventory
    fwdctl nqe lint query.nqe                               # 3. check an NQE query offline, then run it:
    fwdctl nqe run --network <id> --file query.nqe --limit 5 --format table
    fwdctl run edit-alias --help                            # 4. a name that starts edit- changes Forward; read its help first
    fwdctl describe plan-investigation                      # 5. which skill answers which question
    fwdctl source apply lab.json --network <id>             # 6. onboard devices, credentials and endpoints from one file (dry run)
    fwdctl collector download --out ~/collector             # 7. get the collector installer for a new host

What to expect from any of them:

- One JSON result: `status` (`ok`, `failed`, `unknown`, `error`), `finding`, `evidence`, `limits` and `next_actions`. `limits` says what was **not** measured. Read it before you rely on an answer.
- `links` holds Forward UI links to what the result names (with `FORWARD_UI_URL`, else `FORWARD_URL`, as the address; a `--url`, profile or token file that moves the login to another Forward drops `FORWARD_UI_URL`). An error result carries no links. A link with `basis: "source"` was read from Forward's UI source and has not been opened on a live Forward, so if it opens the wrong page, find the object in the UI; a link with no basis was opened on a live Forward. `limits` says which named kinds have no confirmed route, when a route lacks an id and what gives it (an input, or for a saved query a validate-nqe-query run), and when a link is not given for a predicted snapshot.
- `failed` is a finding (for example, CVEs expose devices), not a crash. `unknown` means it could not decide and is never a pass. The exit status tells a script which (below).
- A name that needs more input says so and what to add: `invalid input: $: missing required "kind"`. `fwdctl run NAME --help` lists the allowed values.
- The first query on a large snapshot can take minutes while Forward loads it. Later ones take seconds. The result says when it did.
- A name that starts `edit-` is a dry run until the input has `"apply": true`. The dry run returns `before`, `after` and `mode: dry_run`, and changes nothing.

With an agent (Claude Code, Codex or Gemini) you ask in plain words and it picks the names: "Which CVEs expose devices here, worst first?", "Why can't 10.1.1.5 reach 10.2.2.9 on TCP 443?", "Run our compliance checks and tell me what's worst." `fwdctl docs install` covers the plugin.

## Commands

| Command | What it does |
|---|---|
| `fwdctl run <skill>` | Run a skill. Inputs are one JSON object on stdin (or `--input FILE`). Prints the result JSON. |
| `fwdctl list` | Every skill: name, description, input schema. |
| `fwdctl describe <skill>` | A skill's procedure. `describe <skill> <file>` prints one of its reference files. |
| `fwdctl which "<question>"` | Which name answers a question in words (offline first guess). |
| `fwdctl whoami` | Who you are connected as: URL, login, organization, Forward version. Proves the credentials work. |
| `fwdctl login` | Remember a login (a token file) so every run and agent session uses it. |
| `fwdctl source apply FILE` | Set up a network's collection sources (profiles, credentials, devices, endpoints) from one JSON inventory. A dry run until `--apply`. See `fwdctl describe edit-source inventory`. |
| `fwdctl collector download` | Download the collector installer from the connected Forward (`--type linux`, `windows`, `osx`, or the headless archives). Registering and attaching a collector: `fwdctl describe edit-platform collectors`. |
| `fwdctl edge-assets check` | Read a snapshot package (.zip) or an `edge-assets.txt` and list its edge assets; flags fields written by name only, shared MACs, nameless or unmappable assets (offline, read-only; what Forward drops is a field report). |
| `fwdctl wait snapshot` / `wait collector` | Block until a snapshot is processed, or a registered collector shows CONNECTED. |
| `fwdctl device-file download` | Write one collected device file, whole and with no line cap, to a new local file (redacted by default; `--no-redact` writes it raw and unredacted). |
| `fwdctl device-file export` | Write every collected file of every device (or the ones you name, or the files whose name matches `--files`) to a new folder, one folder per device, with a `manifest.json` listing each file's size, hash and what failed; `--dry-run` shows the plan and total size first. Redacted by default (secrets after a keyword on a line; NOT a secret inside an XML or JSON element, so review before sharing), a file over `--max-mib` is listed and not written. |
| `fwdctl update` | Update fwdctl to the newest release (checksum verified). |
| `fwdctl nqe lint [FILE]` | Check an NQE query offline: no Forward connection. See `fwdctl docs nqe`. |
| `fwdctl context nqe <question>` | NQE worked examples nearest a question. |
| `fwdctl context schema <term>` | Real NQE field names and enum values matching a term. |
| `fwdctl install claude` / `agent-skills` / `agents` | Put the skills where an agent loads them: Claude Code's folder, the Agent Skills standard's `~/.agents/skills`, or an AGENTS.md section. See `fwdctl docs install`. |
| `fwdctl docs [topic]` | This guide. |
| `fwdctl version` | Release, commit and build date. |
| `fwdctl commands` | Every command and skill as JSON with its class (local, read, write, local-write, runner), whether it writes local files and whether its output can hold secrets: for a host that exposes fwdctl. Offline. |

## Exit status

| Code | Meaning |
|---|---|
| 0 | `ok`: the question was answered and nothing is wrong |
| 1 | `failed`: a finding (something is wrong), or for `nqe lint` a syntax error |
| 2 | `unknown`: it could not decide. **Never read this as a pass.** Read the `limits`. |
| 3 | `error`: the skill itself could not run |
| 64 | bad usage or input |

A script can branch on the code without parsing JSON.
