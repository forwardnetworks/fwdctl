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

## Intent

Say whether the network is exposed, and to what, from Forward's CVE analysis: which CVEs, how severe, whether they
are known to be exploited, and which devices are affected on what grounds. Forward, not a model, decides whether a
device is vulnerable; this skill reports its verdict and how firm it is.

## Inputs

What each input means, and the fields per object and action: `fwdctl run inspect-vulnerabilities --help`, or `reference/inputs.md`.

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
2. Read the CVEs for the chosen view. Severity is the NVD rating of the best CVSS score; a CVE with no score is NONE. In the `device` view the severity and description are those of the device vendor's own advisory, or of the worst other advisory when that vendor has none (Forward deprecated the per-CVE fields). `min_severity` there filters on that severity, so it can hide a CVE that another vendor rates higher.
3. Decide:
   - Any device with an **exposed** result (after the filters): **failed**. The finding names the worst CVEs and how many
     devices are exposed.
   - Only **not settled** results: **unknown**. The CVE may or may not apply; the limit says which devices and why.
   - Analysed devices, every result NOT_VULNERABLE: **ok**.
   - Nothing returned at all: **unknown**. An empty list can mean a clean network or a missing CVE index; the skill cannot
     tell them apart. For `device`, a device with no findings at all is unknown too (not found, or no CVE analysis for its
     platform).
4. Order by severity, then known-exploited, then exposed device count, and report how many CVEs the filters left.

**What `known_exploit` means.** Forward sets it when CISA's Known Exploited Vulnerabilities (KEV) catalog lists the CVE, or, if it does not, when a vendor's advisory reports exploitation. The one-CVE view (`cve_id`) adds a `sources` block that says which: `known_exploit_basis` (`cisa_kev`, `vendor_advisory` or `none`), the KEV URL, each vendor advisory (URL, publication date, CVSS v4, v3 and v2 base scores that Forward has, severity, whether the vendor reports exploitation) and the CWE weaknesses. If Forward's flag and the sources disagree, `basis_note` says so. Forward's model carries no EPSS and no KEV date added, due date or ransomware-use field: do not say a CVE has an EPSS or a KEV deadline. A CVE with no vendor advisory in the index shows no `sources`, and a limit says why.

**`view: detection_logic` (with `cve_id`; EXPERIMENTAL).** The one-CVE answer plus the rule Forward evaluates against a device's configuration to decide the CVE, from `GET /api/cves/{id}/detection-logic`: `source_type` (`CONFIG_BLOCK_PATTERN` or `NQE_QUERY`) and `source` (raw text, cut at 6,000 characters with `truncated` and `source_chars`). Use it to explain why a device is vulnerable, not vulnerable or UNCONFIRMED. It needs the organization property `CVE_DETECTION_LOGIC_EXPOSED`, which is off by default and which an on-premises administrator or Forward support turns on (`inspect-environment` shows it); when it is off, or the CVE is unknown, the CVE answer stands and a limit says which. A CVE Forward has but with no configuration-dependent logic shows `has_logic: false`: its verdict rests on the OS version. Read from Forward's source; the logic itself was not seen live (the demo organization has the property off).

## When `internet_addressable` is unavailable

Forward refuses the filter with a reason; the skill answers **unknown** with a distinct reason and next step, never zero and never an error. It reads the organization's effective `DISABLE_FLOW_COMPUTATION` and `ADVANCED_REACHABILITY_ANALYSIS` to tell the cases apart:

| Reason | What it means | Next step |
|---|---|---|
| `INTERNET_NODE_NOT_DEFINED` | the snapshot has no internet node | `plan-synthetic-device` |
| `REACHABILITY_COMPUTATION_DISABLED` | flow computation is disabled: the organization property is true, or (UNKNOWN which, no API returns them) a network-level override or a license without path analysis | `inspect-environment` (features) |
| advanced reachability `UNPROCESSED`, property `DISABLE_FLOW_COMPUTATION` true | **blocked, not never triggered**: Forward does not run the stages after reachability, so starting it gives nothing | `inspect-environment`; an administrator changes the property |
| `UNPROCESSED`, `ON_DEMAND` | never asked for, by design | `edit-advanced-reachability` |
| `UNPROCESSED`, `ASYNC` | Forward should have started it; the cause (a predicted snapshot, a network-level disable, no license) is **UNKNOWN** | `inspect-environment`, then `edit-advanced-reachability` |
| `PROCESSING`, or `FAILED`, `CANCELED`, `TIMED_OUT` | still computing; or a final state, which a reprocess clears | `inspect-snapshots`; `edit-snapshot` (action reprocess) |

`PENDING_ADVANCED_REACHABILITY` is what Forward says whenever the DAG stage has not finished, so by itself it does not rule disabled flow computation out. If the organization properties cannot be read the reason says it is UNKNOWN. See `inspect-environment` reference/features.md.

## Evidence

`state` items: the worst CVEs (id, severity, top score, known exploit, results by count), or one CVE's devices with their
verdicts and whether Forward cites configuration lines, or one device's findings. Each names the operation and snapshot.

## Output

The envelope in `schema/skill-result.schema.json`. `next_actions`: `check-network-compliance` to gate on a policy,
`verify-change` after remediating.

## Next actions

`check-network-compliance`, `verify-change`.

## Running this skill

Run `fwdctl run inspect-vulnerabilities --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-vulnerabilities < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.

## Reference

Read the file you need, when you need it (where you cannot read files: `fwdctl describe inspect-vulnerabilities reference/<file>`).

- [reference/confidence.md](reference/confidence.md): how far to trust a verdict, and triage context. Read before stating a verdict as fact or ordering patches.

## View scanners

`view: scanners` reads the organization's Tenable VM scanners: each one's name, collector, schedule, which networks it may serve, and its last collection (last_retrieved, last_attempted and collection_error; NONE means the last collection finished). With `network_id`, it also shows whether that network includes each scanner. It is a read of the lists only: no snapshot is needed, nothing is collected and nothing changes. Without `network_id` the result is account-level. The Tenable side (its key pair and base URL) is not checked from here.
