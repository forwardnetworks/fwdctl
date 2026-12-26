---
name: edit-snapshot
description: "Changes a snapshot or retention: note, reprocess, invalidate, (un)favorite, delete, retention, export, import. Dry run unless apply. Use when labeling or removing one."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "note, reprocess, delete"
  maturity: "2"
  class: write
  placement: "outside_reach"
  effect: "network"
  secrets: "true"
  reversible: "false"
  tools: "snapshots"
---

# edit-snapshot

## Intent

The one place to change a snapshot, or how a network keeps its snapshots. It replaces the retired `annotate-snapshot`, `edit-snapshot-note` and `edit-snapshot-reprocess` (all still work as names for two releases). It collects nothing and touches no device.

## Inputs

What each input means, and the fields per object and action: `fwdctl run edit-snapshot --help`, or `reference/inputs.md`, `reference/retention.md`, `reference/transfer.md`.

## Dry run

Without `apply: true` nothing changes. The result returns `mode: dry_run`, the change with before and after, the undo (or that there is none), and for `delete` and `retention_policy` the exact `confirm` value needed.

## Procedure

1. Find the snapshot (or read the network's policy). Not found: **unknown**, nothing changed.
2. A snapshot being worked on (UNPACKING, PROCESSING, RESTORING) is refused for `invalidate` and `delete`; `reprocess` has its own check. `favorite` and `unfavorite` are allowed (Forward's call does not look at the state), with a caveat that a reprocess which fails or is cancelled can write the old metadata back and undo it: read the flag again when processing has finished.
3. Dry run returns the plan. With `apply: true`: one call, then read back and say if the read-back differs (**failed**).

## Limits

`delete` and `retention_policy` are destructive and cannot be undone through the API; use `inspect-snapshots` (with `retention: true` for the saved policy and what the next cleanup would delete) before either. Forward keeps the 10 newest processed snapshots, favorites, and predictions with the snapshots they derive from, whatever the policy.

## Evidence

One `state` item: `action`, `mode`, `before`, and `after` once applied.

## Next actions

`inspect-snapshots` to see the state; `investigate-collection-failure` if a reprocess fails again.

## Running this skill

Run `fwdctl run edit-snapshot --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run edit-snapshot < input.json`. It is a dry run unless the input has `"apply": true`; add that only after the dry run was accepted. Read `status` (`ok`, `failed`, `unknown`, `error`), `mode` and the `limits`; `unknown` is never a pass.

## Examples

```bash
echo '{"network_id":"N","snapshot_id":"S","action":"note","note":"before change X"}' | fwdctl run edit-snapshot
```
