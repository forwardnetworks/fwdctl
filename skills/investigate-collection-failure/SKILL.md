---
name: investigate-collection-failure
description: "Finds why Forward could not collect or model a device or cloud account: errors, causes, changes, slowest collections, logs. Use when something failed, is missing or slow."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "why not collected, why slow"
  maturity: "3"
  tools: "snapshots, collect"
---

# investigate-collection-failure

## Intent

Say whether the newest collection is healthy and, if it is not, **which kind of failure**
it is (credentials, network path, device session, processing) and how many devices each
affects. The answer is read from Forward's own snapshot metrics and task records.

## Inputs

What each input means, and the fields per object and action: `fwdctl run investigate-collection-failure --help`, or `reference/inputs.md`, `reference/timing.md`, `reference/views.md`. For a cloud (AWS, Azure, GCP) collection that fails or drops, read `reference/cloud.md`.

## Evidence

`collection` items: the failure categories with counts and types, the processing failures,
the task status, and the missing neighbours. Each names the operation and snapshot.

## Output

The envelope in `schema/skill-result.schema.json`.

## Next actions

`check-network-compliance` once collection is healthy.

## Running this skill

Run `fwdctl run investigate-collection-failure --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run investigate-collection-failure < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.
