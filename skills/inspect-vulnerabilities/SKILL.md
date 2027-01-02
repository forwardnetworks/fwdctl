---
name: inspect-vulnerabilities
description: "Finds which CVEs expose the network, which devices a CVE affects, or which CVEs affect a device, from Forward's detection. Use when asked about vulnerabilities, a named CVE or patching."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "security"
  summary: "CVEs and affected devices"
  maturity: "3"
  tools: "snapshots, vulnerabilities, query"
---

# inspect-vulnerabilities

Say whether the network is exposed, and to what, from Forward's CVE analysis. Forward, not a model, decides whether a device is vulnerable; report its verdict and how firm it is. Inputs: `fwdctl run inspect-vulnerabilities --help`, or `reference/inputs.md`.

## Detection results, and what they let you say

| Forward's result | Meaning | Counts as |
|---|---|---|
| VULNERABLE | confirmed from the device configuration | **exposed** |
| OS_VULNERABLE | the OS version is affected and the CVE does not depend on configuration | **exposed** |
| UNCONFIRMED | affected OS version, depends on configuration Forward could not confirm | **not settled** |
| UNIMPLEMENTED | affected OS version, no configuration analysis for this CVE yet | **not settled** |
| NOT_VULNERABLE | the configuration rules it out | not exposed |

## Procedure

1. Resolve the snapshot; it must be processed. Otherwise `unknown`.
2. Read the CVEs for the chosen view. Severity is the NVD rating (no score is NONE); the `device` view uses the vendor's advisory, so `min_severity` there can hide a CVE another vendor rates higher.
3. Decide, after the filters: any **exposed** result is **failed** (name the worst CVEs and device count); only **not settled** is **unknown** (say which devices and why); every analysed device NOT_VULNERABLE is **ok**; nothing returned is **unknown** (a clean network or a missing CVE index; for `device`, no findings is unknown too).
4. Order by severity, then known-exploited, then exposed device count; report how many CVEs the filters left.

Cite the rows you rest on: CVE id, severity, devices and their results, and the snapshot. `unknown` is never a pass. Do not state an EPSS score or a KEV deadline: Forward has neither.

## Read when

Open only what applies (`fwdctl describe inspect-vulnerabilities reference/<file>`).

- [reference/confidence.md](reference/confidence.md): before stating a verdict as fact or ordering patches.
- `reference/verdicts.md`: known exploitation (`known_exploit`), `view: detection_logic` (EXPERIMENTAL), an `internet_addressable` filter that answers unknown, `view: scanners`, evidence fields.
- `reference/inputs.md`: what each input and view means.

## Next actions

`check-network-compliance` to gate on a policy, `verify-change` after remediating.

## Running this skill

Run `fwdctl run inspect-vulnerabilities --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-vulnerabilities < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.
