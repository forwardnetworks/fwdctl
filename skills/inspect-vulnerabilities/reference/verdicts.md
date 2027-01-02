# inspect-vulnerabilities: exploit data, detection logic, internet filter and scanners

Read when asked about known exploitation, why a verdict was reached (`view: detection_logic`), when `internet_addressable` comes back unknown, or for Tenable scanners (`view: scanners`).

## Contents

- Known exploit and detection logic
- When `internet_addressable` is unavailable
- Evidence
- Output
- View scanners

## Known exploit and detection logic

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

## View scanners

`view: scanners` reads the organization's Tenable VM scanners: each one's name, collector, schedule, which networks it may serve, and its last collection (last_retrieved, last_attempted and collection_error; NONE means the last collection finished). With `network_id`, it also shows whether that network includes each scanner. It is a read of the lists only: no snapshot is needed, nothing is collected and nothing changes. Without `network_id` the result is account-level. The Tenable side (its key pair and base URL) is not checked from here.
