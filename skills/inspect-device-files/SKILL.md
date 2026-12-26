---
name: inspect-device-files
description: "Reads the raw configuration and command output collected from one device by listing files, reading a window or regex search. Use when asked what a device's actual config or show output says."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "inventory-topology"
  summary: "raw device config and output"
  maturity: "3"
  tools: "snapshots, devices"
---

# inspect-device-files

## Intent

Return the text the device itself produced, as collected: the running configuration and the output of the
commands Forward ran. Prefer `inspect-inventory` or an NQE query for questions about the modeled network; use this
when the question is about the literal text (a specific line, a vendor command output, a setting the model lacks).

## Inputs

What each input means, and what to read before relying on a result: `fwdctl run inspect-device-files --help`, or `reference/inputs.md`.

**A line that does not match is unknown, never "not configured" (it may be spelled differently in this vendor's syntax, or be in another file); secrets after password, secret, community and key are redacted (best effort; `no_redact` turns it off); a file is read to 4 MiB at most.**

## Procedure

1. Resolve the snapshot; it must be processed. Otherwise `unknown`.
2. `list`, or download the file (first 4 MiB at most) and read or search it in memory.
3. Decide:
   - Lines returned: **ok**, with the window and the file's total line count. If more remain, the limits give the
     `start_line` to continue from.
   - No matching line: **unknown**. The setting may be absent, spelled differently in this vendor's syntax, or in
     another file. It is never "not configured".
   - Unknown device or file, or an empty file: **unknown**, with the reason.
4. Secret values after keywords such as `password`, `secret`, `community`, `key` are replaced with `<redacted>` on a
   best-effort basis; the limits say how many lines changed. `no_redact` turns it off. An SNMPv3 group line (`snmp-server group`)
   holds no secret and is kept whole, so its `access` list shows; user lines keep their passwords hidden.

## Evidence

One `config` item: device, file, total lines, and the lines or hits with their line numbers. Every hit has `line` and `text` (a search across files adds `file`; a search of one file adds `context`).

## Output

The envelope in `schema/skill-result.schema.json`.

## Next actions

`check-network-compliance` to test a finding across the network, `inspect-inventory` for the modeled view.

## Running this skill

Run `fwdctl run inspect-device-files --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-device-files < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.

## Reference

Read the file you need, when you need it (where you cannot read files: `fwdctl describe inspect-device-files reference/<file>`).

- [reference/vendor-reading.md](reference/vendor-reading.md): why a missing line is not an answer (feature gates, groups, dormant objects, partial views), and how to read a rule or policy (order, referenced objects, paired devices, contexts). Read before saying something is not configured or what a rule does.
- [reference/routing-config.md](reference/routing-config.md): the config side of BGP, OSPF, IS-IS, static routes and first-hop redundancy by vendor (where a neighbor lives, what hides config, why a session will not come up). Read when a routing question is answered from device text.
- [reference/footguns.md](reference/footguns.md): settings worth a closer look when a device's text is open (open management, loose rules, disabled logging), by vendor. Read for an exposure question about one device.
