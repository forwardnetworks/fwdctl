---
name: inspect-collection
description: "Reads one network's collection state: running, collector connected, devices, endpoints, cloud accounts, data connectors and files, discovery, connectivity tests. Use when checking it."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "collection state, config, discovery"
  maturity: "3"
  tools: "collector tasks, collections, collectors, classic devices, endpoints, jump servers, proxies"
---

# inspect-collection

The read-only side of collection. Why a finished snapshot is missing devices is `investigate-collection-failure`, not here. Inputs: `fwdctl run inspect-collection --help`, or `reference/inputs.md`.

## Pick the view by the question

| Question | `view` |
|---|---|
| Is it running? Did devices fail? | `status` (default) |
| What is Forward asked to collect? | `config` |
| What could be added? | `discovery` (starts nothing) |
| Do the devices answer? Errors from stored connectivity tests | `connectivity` |
| What belongs in a controller-managed setup (ACI, SD-WAN)? | `migration` |

## Procedure

**status**: read the running collection, latest tasks, collector and device statuses. **failed** when the last finished task failed or was cancelled, the collector is not connected, any device failed, or cloud accounts were not all collected. **ok** when something was read and none of that holds. **unknown** when nothing could be read, or the newest snapshot was imported or reprocessed with nothing running or failed. Older tasks can be outside the window; say what the `limits` say.

**config**: **ok** when something is configured; **unknown** when nothing is or nothing could be read. Credentials are never shown.

A failed connectivity test is not a failed collection. Cite the rows you rest on: task, device names and errors, test times, snapshot id. `unknown` is never a pass.

## Read when

Open only what applies (`fwdctl describe inspect-collection reference/<file>`).

- `reference/procedure.md`: what each view reads and reports, and the full status and config rules. Read before answering from a view.
- `reference/evidence.md`: the evidence fields by view, including migration's `migration_plan` and `suggested_migrate`.
- `reference/inputs.md`: inputs, waiting (`wait_seconds`), paging, data files.

## Next actions

`investigate-collection-failure` for why devices are missing, `inspect-snapshots` for what was collected.

## Running this skill

Run `fwdctl run inspect-collection --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-collection < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.

## Examples

```bash
echo '{"network_id": "<id>", "view": "status"}' | fwdctl run inspect-collection
```
