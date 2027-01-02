---
name: plan-investigation
description: "Maps a network question to the right skill and states what Forward cannot answer. Use at the start of any network question."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "environment"
  summary: "router: question to skill"
  maturity: "3"
  tools: "investigate-reachability, verify-change, investigate-collection-failure, check-network-compliance, validate-nqe-query, plan-change-review, plan-what-changed, plan-snapshot-recovery, plan-link-overrides, plan-device-audit, plan-safe-write, plan-troubleshoot-connectivity, plan-incident-triage, plan-security-posture, plan-vulnerability-response, plan-compliance-audit, author-nqe-query, plan-synthetic-device, inspect-device-files"
---

# plan-investigation

Forward answers what a network looked like at a collected moment, from its digital twin. Every skill reads that twin.

Gather only the evidence the question needs and stop. Corroborate security or connectivity claims. Answer with conclusions and cite the rows and snapshot they rest on, not raw dumps. Note one line per result (what it showed, snapshot, what is unknown); ask only for the page or filter you need.

## Playbooks: when the question is a task, not a single fact

A playbook (it does not run) names the skills, their order and when to stop. Read it with `describe` and follow it.

| Area | The question looks like | Read |
|---|---|---|
| Change | "Is it safe to make this change", "will it break anything" | `plan-change-review` |
| Change | A maintenance window, a cutover, a migration: "prove the change worked" | `plan-change-review` (its maintenance window section) |
| Change | **Any** request to change something in Forward (an `edit-*` skill) | `plan-safe-write`, before the first call |
| Troubleshooting | "Why can't A reach B", a dropped flow, an unreachable site, "is there a path" | `plan-troubleshoot-connectivity` |
| Troubleshooting | "Something is down", "users are complaining", an incident with an unknown cause | `plan-incident-triage` |
| Troubleshooting | A path dead-ends at the edge: model the internet, a provider or MPLS core, a partner network or a circuit as a synthetic device | `plan-synthetic-device` |
| Troubleshooting | Link overrides (manually added or suppressed links) are missing, drifted between snapshots, or did not appear; how to apply or keep them | `plan-link-overrides` |
| Troubleshooting | A snapshot failed, devices are missing, answers look stale, "collect again" | `plan-snapshot-recovery` |
| Troubleshooting | "What changed", "since when", "did that change cause this" | `plan-what-changed` |
| Security | "Is the network secure or exposed", a security review, "what can an attacker reach" | `plan-security-posture` |
| Security | A CVE or advisory, "is device X vulnerable", "what do we patch first" | `plan-vulnerability-response` |
| Security | "Are zones isolated", "does this rule set enforce segmentation" | `plan-security-posture` (its zone segmentation section) |
| Audit | "Do we comply with policy or standard X", evidence for an audit, "add a standing rule" | `plan-compliance-audit` |
| Audit | "Tell me about this device", everything you know about a device, "audit this site or tag group" | `plan-device-audit` |
| Health | "Is the network healthy", a morning check, "is anything wrong" | `plan-incident-triage` |
| Authoring | "Write or fix an NQE query", a custom question, "save this query" | `author-nqe-query` |

## How much freedom a playbook gives

Each playbook's `## Freedom` section gives every step one level:

- **Fixed:** exactly this, in order, with this gate. Every write (`edit-*`) is Fixed: dry run, show, wait for approval, apply once.
- **Guided:** follow the order, choose the inputs from what the person asked.
- **Open:** choose the skill and approach; say what was measured, on which snapshot, and what was not.

## Which skill, by symptom

Run `fwdctl which "<the question in words>"` and `describe` the playbook it names. If the guess is weak or spans areas, read `reference/router.md` (every runnable skill is in it).

## Writing: always through `plan-safe-write`

`edit-*` skills change Forward's own data, never a device. Read `plan-safe-write` before the first one: plan (no `apply`), show the change and its undo, get approval, apply once, check `status` is `ok`.

## Trust what a result says about itself

Every skill answers `ok`, `failed`, `unknown` or `error`. `unknown` (empty result, unprocessed or predicted snapshot, incomplete comparison) is never a pass. Read `limits` first and say what was not measured.

To point a person at the Forward UI, use the result's `links`; never build a URL. A link with `basis: "source"` was read from Forward's UI source and has not been opened on a live Forward: if it opens the wrong page, say where the object is in the UI. `limits` says which kinds have no confirmed route, when a route lacks an id (it says what gives it: an input, or for a saved query a validate-nqe-query run) and when a predicted snapshot withholds one; say where the object is in the UI instead.

## Out of scope: say so, do not improvise

Forward cannot change a device, monitor live, forecast, manage the platform or give history finer than its snapshots. "Fix" means find the cause, never apply. Read `reference/scope.md` when a request may be out of scope, and `reference/conduct.md` for a long investigation, writes, or config-only facts.
