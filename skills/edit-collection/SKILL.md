---
name: edit-collection
description: "Starts a collection, or stops a running one, after checking none runs and the collector is up. Dry run unless apply is true. Use when asked to collect now or cancel a collection."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "start or stop a collection"
  maturity: "3"
  class: write
  placement: "outside_reach"
  effect: "network"
  secrets: "false"
  reversible: "false"
  tools: "collector tasks, collectors"
---

# edit-collection

## Intent

Get a fresh snapshot, or end a collection that should not continue. A collection opens management sessions to every device in scope
(load on the devices, and lockout if credentials are wrong), so nothing starts until `apply` is true, and it never starts on top of a
running one.

## Inputs

`network_id`. Optional: `action` (`start`, the default, or `stop`), `task_id` (required for `stop`), `stop_mode` (`CANCEL`, the default,
or `SKIP`), `apply` (default false). See `schema.json`.

## Dry run

Without `apply: true` the skill changes nothing. It reads whether a collection is running, the attached collector and the last
finished task, and returns `mode: dry_run` with the change it would make. Show that before applying.

## Procedure

1. **start**: if a collection is already running, or the attached collector is not connected, the answer is **unknown** with the
   reason and nothing is started. It is also **unknown** when nothing is configured to collect: the check counts classic devices, endpoints,
   controller-managed setups (a controller or a managed device) and cloud accounts, so a network whose only source is a migrated SD-WAN
   controller setup can start (the start is the network-wide call; `edit-source` has no start action). A start on a controller-only network
   has not been run against a live Forward, so the dry run says so. Otherwise, with `apply`, start it and return the task id at once. It does not wait: use
   `inspect-collection-status` for progress and `inspect-snapshots` for the snapshot.
2. **stop**: read the task. A missing task, another network's task, or one that already finished is **unknown** and untouched.
   `CANCEL` ends it with no snapshot; `SKIP` ends it and makes a snapshot from what was already collected.

## Undo

- A started collection is undone by stopping the task (`action: stop`, `CANCEL`); a snapshot it already made stays. The applied change
  names the exact call.
- A stopped collection cannot be resumed; start a new one. So the skill is not marked reversible overall.

## Evidence

One `collection` item with `state` (running, collector, last finished task) and, once applied, the `task_id`.

## Output

The envelope in `schema/skill-result.schema.json`, with `mode` and `changes`.

## Next actions

`inspect-collection-status`, `inspect-snapshots`.

## Running this skill

Run `fwdctl run edit-collection --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run edit-collection < input.json`. It is a dry run unless the input has `"apply": true`; add that only after the dry run was accepted. Read `status` (`ok`, `failed`, `unknown`, `error`), `mode` and the `limits`; `unknown` is never a pass.

## Reference

Read the file you need, when you need it (where you cannot read files: `fwdctl describe edit-collection reference/<file>`).

- [reference/behaviours.md](reference/behaviours.md): one collection at a time, task id versus snapshot id, old collectors and custom command groups (unverified, labelled). Read before starting a collection.
