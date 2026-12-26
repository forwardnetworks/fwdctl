# Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `error: FORWARD_URL ... is not set` | Export `FORWARD_URL`, `FORWARD_USERNAME`, `FORWARD_PASSWORD`. |
| `TLS handshake timeout` or a connection error, a `429` "Rate limit exceeded" | Reads are retried up to 4 attempts with a growing wait: a 429 or 503, a failure to obtain a connection (dial error, TLS handshake timeout), and other transport errors and 5xx. 429 and 503 are retried because they usually mean the request was not processed, which is not provable (a proxy can answer 503 after Forward handled a create), so a skill run with `apply` is sent ONCE by default; a library host opts in with `Config.RetryWrites`. Writes that repeat safely (a device patch, a data file replace) are retried regardless. Where the deployment turns on API rate limiting (on-prem only, off by default; more than 2000 requests a minute per user by default), the user is locked out of EVERY session sharing that login for a minute or more: fwdctl waits out a short lockout and reports a longer one with its remaining time instead of sleeping through it. Retries count against the limit, so lower parallelism for a tight bulk loop. |
| `401` or `403` | Wrong credentials, or the login lacks access. An API token's access key and secret work as username and password. |
| certificate error | Forward uses a certificate your machine does not trust. Prefer adding the CA to the system store, or give fwdctl the CA file: `--ca-bundle FILE` or `FORWARD_CA_BUNDLE=FILE` (a PEM file; it replaces the system roots and verification stays on). `FORWARD_INSECURE=true` turns verification off (every result records it); it cannot be combined with a CA bundle. |
| a long query ends at 120 seconds ("context deadline exceeded") | One HTTP call may take 120s by default. Queries now run through Forward's asynchronous execution API by default (wait up to 10 minutes; `FORWARD_NQE_WAIT=20m` changes it). Only with `FORWARD_NQE_MODE=sync` (or `--sync`) is a query one request that the 120s limit can cut off; `syncfirst` is sync with an async fallback. `fwdctl nqe run --timeout 600s` (or `FORWARD_TIMEOUT=600s`) raises the per-call limit instead. |
| a command prints nothing for minutes, or an agent's tool runner moves it to the background | The first query on a very large snapshot (tens of thousands of devices) can take minutes while Forward loads it; later ones take seconds. `fwdctl run` prints `still running after ...` on stderr every 30 seconds so it is visibly alive. Give the command a longer tool timeout or run it in the background and read its output when it ends; `FORWARD_TIMEOUT` and `FORWARD_NQE_WAIT` bound the wait. |
| `unexpected EOF` on `POST /api/nqe` | Forward closed the connection, usually because the query produced or held too much (a big network, whole records selected). Filter to one vendor before iterating nested lists, select scalar fields, and page with `--limit`/`--offset`. See the gotcha "Large networks" in `fwdctl describe author-nqe-query gotchas`. |
| `504 Gateway Timeout: stream timeout` on a query that runs for minutes | The one-request (synchronous) form was cut off by a gateway. Runs are asynchronous by default now, which has no such limit; if you set FORWARD_NQE_MODE=sync or --sync, drop it. |
| `403` with `Missing permission: <name>` | The login lacks that permission; fwdctl names it. The ones that come up: `DEBUG_NQE` (nqe metrics), `DEBUG_COLLECTORS` (collector resource metrics in the slow view), `VIEW_NQE_LIBRARY` (nqe explain, saved queries; `nqe explain --file` also needs WRITE_TO_NQE_LIBRARY to save its draft), `VIEW_DEVICE_CREDENTIALS` (the C2S Access Portal credential read), `EDIT_COLLECTION_SOURCES`, named `MANAGE_COLLECTION_SOURCES` before 26.12 (changing devices and cloud sources), `EDIT_ORG_COLLECTION_SETTINGS` (disabled commands, collection limits). Ask an organization administrator for the role; `inspect-access view explain` says which role holds a permission. |
| `unknown` and the limits say no processed snapshot | Nothing has been collected, or the newest snapshot is still processing. Run `inspect-snapshots`, then `investigate-collection-failure`. |
| `unknown` after an empty result | An empty answer is not evidence. Read `limits`: the filter may match nothing, or the data may be absent. |
| the saved Network Maps (custom diagrams) are wanted, or a list of them is empty | Forward's API serves them: `fwdctl run inspect-topology` with `kind` `maps` lists a network's maps and directories, and with `map_id` shows one map's devices against a snapshot. Reading them needs the VIEW_NETWORK_MAPS permission (Preview routes), and a refused read is an error or `unknown`, never an empty list. An empty list from a successful read means no maps are saved in that network. |
| `invalid input: $.x ...` | The input does not match the skill's schema. `fwdctl run <skill> --help` lists the inputs. |
| a skill name is rejected | `fwdctl list` shows the current names; retired names are aliases and still work. |
| `fwdctl nqe lint` says valid but Forward rejects the query | The checker says nothing where it cannot tell a type (imports, pattern captures). Run `validate-nqe-query`. |
| Claude Code shows no diagnostics for `.nqe` files | `fwdctl` must be on the `PATH` of the shell that started `claude`, and the plugin must be installed. Check `/plugin` for an `Executable not found` error. |

## Exit codes across the tools

An agent that runs fwdctl, kairos and datum together reads three sets of exit codes. This table says what each code means and which result status a wrapper gives it. Only `holds` is `ok`. Anything not judged (`unreadable`, `refused`, `not judged`, `vacuous`, or a verdict that is missing) is `unknown`, never `ok`. Bad input and a run that could not start are `error`. The codes of fwdctl are checked against the command by a test; kairos and datum are as their own sessions report them (read from source, not run against a live system). datum's `refused` is the predict verdict only: a change's stage or status can also read `refused` for other reasons, and is not a failed policy.

| tool | code | outcome | status |
|---|---|---|---|
| fwdctl | 0 | holds | ok |
| fwdctl | 1 | violated | failed |
| fwdctl | 2 | not judged | unknown |
| fwdctl | 3 | could not run | error |
| fwdctl | 64 | bad input | error |
| kairos | 0 | holds | ok |
| kairos | 1 | violated | failed |
| kairos | 2 | bad input | error |
| kairos | 3 | unreadable | unknown |
| datum | predict holds | holds | ok |
| datum | predict refused | violated | failed |
| datum | predict not judged | not judged | unknown |
| datum | predict missing | missing | unknown |
