---
name: edit-source
description: "Changes what is collected: devices, logins, jump servers, controller setups, command groups, discovery; tests devices. Dry run unless apply: true. Use when onboarding or fixing sources."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "snapshots"
  summary: "sources: devices, logins, discovery"
  maturity: "1"
  class: write
  placement: "credential"
  effect: "network"
  secrets: "true"
  reversible: "false"
  tools: "credentials, jump servers, proxies"
---

# edit-source

## Intent

Set up how Forward reaches devices: the logins it uses (CLI, SNMP, HTTP credentials), the jump servers and proxies in between, the devices to collect, and when collection runs (schedules). It touches no device and never shows a secret. `inspect-platform` lists what exists (names and ids only).

## Secrets

A secret (a password, SNMP community string, SSH key) is never put in the input. Give `secret_file` (a path, mode 600; a group-readable file is refused) or `secret_env` (an environment variable name). The text is the one secret, or for an object that has several (SNMP v3) a JSON object of named secrets. The value is not echoed, logged, kept in the operations log or returned; the undo says to enter it again. A definition that contains a secret-looking field is refused before anything is sent. This skill is interactive-only: do not run it unattended.

## Inputs

What each input means, and the fields per object and action: `fwdctl run edit-source --help`, or `reference/inputs.md`, `reference/inventory.md` (many items from one file: `fwdctl source apply`), `reference/objects.md`, `reference/workspace-to-parent.md` (a workspace cannot be merged into its parent; a manual recipe to move its sources), `reference/sdwan-controller-mode.md` (flipping an SD-WAN network to controller-mode collection: read the migration view, compute edge coverage, controller-only dry run, checks and undo; source-read, untested).

## Dry run

Without `apply: true` nothing changes, and no secret file is read. The result shows the object with `<secret>` where the secret goes, the undo, and the exact `confirm` when needed. With `apply: true` the secret is read, sent once, and the object is read back by name.

## Limits

Editing sources while a collection is running is safe: a field test replaced a controller setup's controller list, deleted 176 classic devices and replaced its managed-device list during a running collection, and no task was cancelled or failed. The devices changed may not be in that run's snapshot: read it.

The SDK has no proxy delete; a jump server changes with `update` (Forward re-handles the devices that go through it); a credential is changed in place with `update` (the fields given change, the rest stay; a secret is optional). A credential is attached to devices by `autoAssociate` or in the device configuration; this skill does not attach it.

## Evidence

One `state` item: `object`, `action`, `mode`, `before`, `after` (secrets as `<secret>`).

## Next actions

`inspect-platform` (areas `credentials`, `jump_servers`, `proxies`) to see the result; `inspect-collection` for the devices that use them.

## Running this skill

Run `fwdctl run edit-source --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run edit-source < input.json`. It is a dry run unless the input has `"apply": true`; add that only after the dry run was accepted. Read `status` (`ok`, `failed`, `unknown`, `error`), `mode` and the `limits`; `unknown` is never a pass.

## Examples

```bash
echo '{"network_id":"N","object":"credential","action":"create","definition":{"type":"CLI","name":"ops","username":"admin"},"secret_file":"/path/to/pw"}' | fwdctl run edit-source
```

## Tenable VM vulnerability scanners (`object: vulnerability_scanner`)

An organization-level scanner, so these actions take no `network_id` (giving one refuses): `create` (definition: name, credential_id of an existing HTTP LOGIN credential, collector_id, interval_days, optional start_at and time_zone, and exactly one of all_networks true or network_ids), `update` (name is the scanner; give only the fields to change, new_name to rename), `test` (the config in the definition, nothing stored), `collect` (asynchronous; Forward answers 409 while one runs), and `delete` (confirm = the scanner's exact name). Every write is a dry run unless apply is true, with the before and after and the undo. The key pair is never in the input: the credential must already exist.

`action: include` is the one network-level action: give `network_id`, the scanner `name`, and definition `{"include": true}` or `false`. It changes whether that network's next snapshot takes the scanner's data; an existing snapshot does not change. Forward refuses an include while another scanner type is included on the network. Read the state first with `inspect-vulnerabilities` `view: scanners`.

## Organization credentials (`object: org_credential`)

A Tenable VM scanner's login lives in the organization's own credential store, not in a network (a network's HTTP credential is refused with 400 "HTTP credential ... does not exist"). `create` takes `definition` `{name, username}` (the Tenable access key is the username; `kind` LOGIN is the default) and the secret key from `secret_file` (mode 600) or `secret_env`, never the definition; there is no `network_id`. The dry run shows the name and username and says the secret is not shown. `delete` takes the credential's id as `name` and the same id as `confirm`; Forward refuses it while a scanner uses the credential. The new credential's id is in the read-back and in `inspect-vulnerabilities` view `scanners`, which lists the organization's credentials by name and id (never a secret). Source-read routes; not yet confirmed live except the refusal of a network credential.
