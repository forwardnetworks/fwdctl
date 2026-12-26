---
name: inspect-snapshots
description: "Lists a network's snapshots, says which is the newest worth reading, which are predictions or drafts, and how complete one is. Use when choosing a before and after snapshot."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "list, pick the newest"
  maturity: "3"
  tools: "snapshots"
---

# inspect-snapshots

## Intent

Every comparison and every change check needs the right snapshots. This lists them with their state and kind, marks the
newest **processed, collected** one (what the other skills read by default), and can describe one snapshot in detail.

## Inputs

What each input means, and the fields per object and action: `fwdctl run inspect-snapshots --help`, or `reference/inputs.md`.

## Procedure

1. List the network's snapshots, newest first.
2. Without `snapshot_id`: return a page of rows (id, state, kind, time, device count, note, favourite, and for a prediction its
   parent snapshot and change set, and `age_seconds` since `createdAt`) and mark the latest readable one.
3. With `snapshot_id`: return that snapshot's row plus its collection metrics and its exception count and the kinds of exception (type, occurrences, up to 10 devices, the first line of the stack trace; needs DEBUG_SNAPSHOTS).
4. Decide:
   - Rows: **ok**. A prediction is labelled `predicted`: it is a model of a proposed change, not a state the network was in.
   - A network with no snapshots, or an id that is not in it: **unknown**.
   - Exceptions that could not be read (a permission gap) are said in the limits; their absence is not health.

## Limits worth stating

`age_seconds` is measured from `createdAt`, and a reprocess keeps the original `createdAt`, so for a recomputed snapshot it is the age of the snapshot, not of the run. For a snapshot that is not in a final state (for example PROCESSING) the skill reads Forward's processing progress and estimate (`GET /api/snapshots/{id}/progress` and `/processEstimate`, the latter a preview endpoint) and adds `processing: {started_at, elapsed_seconds, stage, stage_state, stages: [{stage, state, started_at, updated_at, objects}], done, estimate_total_seconds, minutes_since_update, likely_stuck}`. `started_at` and `elapsed_seconds` count from the earliest stage that started, not from `createdAt`; `stage` is the stage computing now (null when none is); a stage that has not started has no `started_at`, and `objects` appears once a stage has reported; `done` is Forward's own verdict (every stage but ADVANCED_REACHABILITY finished). `estimate_total_seconds` is the sum of Forward's per-stage durations, an estimate from earlier runs of this network. `likely_stuck` is true when the run has gone on more than 3 times that estimate and the stage computing now (`minutes_since_update`) has not reported for 30 minutes; false when either clearly does not hold (including when the computing stage reported within the last 30 minutes, whatever the estimate); null (unknown, never false) when no stage is computing now, or when the rule cannot be judged for lack of an estimate, a start time or an update time. One read cannot see objects stay flat, so read again before acting; Forward has no API for the worker, its heap or its log. While one snapshot (with `snapshot_id`) is still processing, or its advanced reachability is still computing, `limits` names the CLI command that waits for it with the ids filled in (`fwdctl wait snapshot --network N --snapshot S [--advanced-reachability] --follow --timeout 12h`): a skill call returns at once, so wait with that command rather than by calling this skill in a loop. Progress is read for the first five non-final snapshots of a listing (read one with `snapshot_id` for more). If either call fails or is not served the result says so in `limits`, never silently.
`advanced_reachability` carries the ADVANCED_REACHABILITY stage: `stage_state`, `started_at`, `updated_at` and `objects`; while it is PROCESSING also `elapsed_minutes` and `minutes_since_update` (when the stage reports no start, as 26.12 can, `elapsed_minutes_at_most`: the time since the REACHABILITY stage finished) and `estimate_minutes` when Forward's estimate has the stage, and `limits` compares the elapsed time with the organization property REACHABILITY_TIMEOUT_MINUTES (unknown when the property cannot be read). Forward gives no percentage, ETA or worker for the stage: an `updated_at` or `objects` that moves between two reads means it is progressing.

## Evidence

One `collection` item: the total, the page of snapshots and the id of the latest readable one, or one snapshot's detail.

## Output

The envelope in `schema/skill-result.schema.json`.

## Next actions

`verify-change` and `verify-change` (view `impact`) to compare two snapshots, `investigate-collection-failure` for one that looks
incomplete.

## Running this skill

Run `fwdctl run inspect-snapshots --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-snapshots < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.
