---
name: edit-workspace
description: "Makes a workspace, an instant subset of a network's latest snapshot; adds endpoints; deletes. Dry run unless apply. Use when a smaller network (faster AR) or a trial change is needed."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "temporary workspace network"
  maturity: "1"
  class: write
  placement: "outside_reach"
  effect: "network"
  secrets: "true"
  reversible: "true"
  tools: "networks, endpoints"
---

# edit-workspace

## Intent

**A workspace is the way to get a smaller network.** Creating one gives it at once an initial snapshot that is the chosen subset of the parent's latest processed snapshot: no export, download, import or collection is needed, so checks, NQE and advanced reachability over that subset can start immediately (advanced reachability that times out on a whole large network can finish on a subset). A workspace is a separate network under a production one; it changes nothing in the parent and expires on its own.

**Do not collect in a workspace and do not schedule one.** To refresh, let the production network's scheduled collection run, then create a new workspace from it. Set anything that must be collected (sources, edge assets, criticality) on the production network. **A new workspace has no edge assets, no criticality and no threat exposure definitions, even when its parent's snapshot has them** (confirmed live 2026-12-11), so threat exposure does not work in a workspace: evaluate it on the production network. A workspace can also be used to try a collection change (a new endpoint profile, an extra OID) on a handful of sources; only then is a collection in it the point.
This skill creates one, adds endpoints to it, and deletes it. It never touches a network that is not a workspace.

**A workspace's sources cannot be merged into its parent, and nothing is synced either way, but a workspace's SNAPSHOT can be merged into the parent's latest snapshot.** Forward has no merge or promote for sources (classic devices, controller setups, tags, schedules): data collected in a workspace does not refresh the parent, and sources are copied parent to workspace (create_workspace), never the other way. The snapshot is different: Forward can merge an exported snapshot ZIP into a network's LATEST snapshot, creating a NEW snapshot (it never overwrites): `POST …/snapshots?action=merge&mergeType=NONE|REPLACE_EXISTING|PRESERVE_EXISTING` (source-read; Forward's own source has it; `edit-snapshot` import with `merge_into_latest` calls it: SDK v0.8.59, not run live). A full workspace snapshot collides with its parent on the synthetic objects the workspace copied (L3 VPN, L2 VPN, intranet nodes, WAN circuits, internet nodes: connection names must be unique) and the merge is refused (400); exporting only the devices the parent lacks drops the synthetic objects (`edit-snapshot` export with `include_devices`; measured: 371 of a workspace snapshot's 468 devices were not in the parent's latest, and the export had no L3VPN, L2VPN, intranet, WAN circuit or internet entry). To keep the SOURCES, recreate them in the parent by hand: `edit-source` `reference/workspace-to-parent.md`.

## Inputs

What each input means, and the fields per object and action: `fwdctl run edit-workspace --help`, or `reference/inputs.md`.

Read before applying (printed by `fwdctl run edit-workspace --help`, from `reference/inputs.md`): Credentials, What it does not do.

**Endpoints are not copied into a workspace, and credentials come across only when the org property `COPY_CREDENTIALS` allows it.**

## Dry run and procedure

Without `apply: true` nothing is changed. The skill reads the networks (and the parent's classic devices or endpoints), refuses what cannot work (a name in use, a device the parent lacks, creating
under a workspace, adding endpoints to a production network, a missing credential id, a wrong confirm name) and returns `mode: dry_run` with the exact payload as the change. On apply it makes the
call and reads the result back (the workspace is listed under its parent with its retention; each endpoint is listed; a deleted workspace is gone); a state that is not the requested one is **failed**.

## Undo

Create: delete the workspace (it also expires after its retention). Add endpoints: they go with the workspace. Delete: **not reversible** (its snapshots, sources and endpoints go with it); confirm the name and creator first.

## Next actions

Work on the workspace's initial snapshot: NQE, checks, `edit-advanced-reachability`. To refresh it, create a new workspace after the production network's next scheduled collection. Only for a trial of a collection change: `edit-collection` on the workspace, then `inspect-collection`.

## Running this skill

Run `fwdctl run edit-workspace --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run edit-workspace < input.json`. It is a dry run unless the input has `"apply": true`; add that only after the dry run was accepted. Read `status` (`ok`, `failed`, `unknown`, `error`), `mode` and the `limits`; `unknown` is never a pass.

## Examples

```bash
echo '{"network_id": "<parent>", "create_workspace": {"name": "zz-test", "note": "temporary", "devices": ["<small device>"], "omissions": ["NQE_CHECKS"]}}' | fwdctl run edit-workspace
```
