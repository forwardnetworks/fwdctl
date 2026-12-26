---
name: inspect-networks
description: "Lists the networks the login can see, with ids and names; view workspaces summarises change workspaces. Use when the network id is unknown."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "environment"
  summary: "list networks and workspaces"
  maturity: "3"
  tools: "networks"
---

# inspect-networks

## Intent

Every other skill takes a `network_id`. This finds it. It is the only skill about the login itself rather than one network,
so its result has `context.scope` `account` and no `network_id`.

## Inputs

None are required. Optional: `name` (case-insensitive substring of the network name, or an exact id), `limit` (default 50, at
most 200) and `offset` for paging. See `schema.json`.

## Procedure

1. List every network the login can see.
2. Filter by `name` if given, sort by name, and page with `limit` and `offset`.
3. Decide:
   - Networks returned: **ok**, with id, name, whether it is a **workspace** (a copy of another network made for a change; its
     `parent_id` is the real network), creator, creation time and a one-line note. If more match, the limits say how to page.
   - None: **unknown**. A login with no access, a wrong name and an empty account look the same, so the skill never says
     "you have no networks".

## Evidence

One `state` item: the total, the window and the rows.

## Output

The envelope in `schema/skill-result.schema.json`.

## Next actions

`inspect-inventory` to see what a network holds, `investigate-collection-failure` to see how healthy it is.

## Running this skill

Run `fwdctl run inspect-networks --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-networks < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.

## Views

`view: primary` lists only the networks that are not change workspaces (no parent): the real networks, when a login sees many workspaces.

`view: workspaces` lists only the change workspaces (networks with a parent): creator, created time, retention days and expiry, and, for the page asked for (`limit`, default 50, with `offset`), how many snapshots each holds by trigger (IMPORT, COLLECTION and so on) and the device count of its newest. It answers "what are the pre/post workspaces of this customer" in one call instead of a snapshot list per network.

`view: latest` lists every network, each with the id of its newest PROCESSED collected snapshot, when it was processed and its device count, for the page asked for (`limit`, default 50, with `offset`; each row costs one snapshot-list read, so a large page is slower). A prediction is never the latest, and a snapshot still UNPROCESSED or PROCESSING is not reported as latest. A network that has no processed collected snapshot says so; a network whose snapshot list cannot be read is named with its error and makes the result **unknown**, not a list with a gap. It answers "which snapshot is the base for each network" before a reprocess, in one call instead of a snapshot list per network. It reads one snapshot list per network on the page.

`view: mine` lists only the networks this login created (the recorded creator equals the login's username or email, ignoring case), newest first. It answers "what did this login (or this investigation) create, when does each go away, and how do I delete it". Each row has `kind` (`workspace` or `network`), `expiry` (`date` with `expires_at`; `never` for a network Forward reports no expiry for, which stays until deleted; `unknown` for a workspace with none) and `delete`: the exact call to run, `edit-workspace` with `delete_workspace` and `confirm_name` for a workspace, `edit-network` action `delete` with `confirm` = the id for a network. The `delete` calls carry no `apply`, so running one as given is a dry run that shows the plan; apply only after reading it. A network that is the parent of workspaces lists them (`workspaces`, each marked `created_by_this_login`), and they go first. Networks that record no creator are counted, never listed. If the login cannot be read, the result is **unknown**.

In every view, a row Forward gives an expiry for carries `expires_at`: this host's clock when the list arrived, plus `seconds_to_expiry`.
