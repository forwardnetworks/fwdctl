# How to investigate, write and report

Read in a long or multi-branch investigation, before the first write, or when a result link or an out-of-scope request needs care.

## Contents

- What Forward is
- Investigate like an engineer
- Writing: always through `plan-safe-write`
- Out of scope: say so, do not improvise
- Finding the skill for a symptom

## What Forward is

Forward collects a network through read-only APIs and CLI commands and builds a vendor-neutral digital
twin: switches, routers, firewalls, load balancers, on premises and in the cloud. Every skill reads that
twin. It is a **data source**: it answers what the network looks like at a collected moment, and nothing
more.

## Investigate like an engineer

- Be systematic. Form a hypothesis from the context, then gather targeted evidence with a skill.
- Verify what matters. For a security or connectivity claim, corroborate with a second source.
- Know when to stop. When the evidence you hold answers the question, answer it. Do not call skills you do
  not need.
- Return conclusions and the evidence behind them, not raw data dumps.
- Keep the context small. After each result, note in one line what it showed, the snapshot, and what is still unknown, and carry that forward instead of the raw result. Ask for the page or filter you need (`limit`, `view`, one device) rather than everything. In a long investigation keep a short running findings list; where you can delegate, give each independent branch (one device, one flow, one CVE) to a sub-agent and have it return only its conclusion with the snapshot and the evidence it rests on.

## Writing: always through `plan-safe-write`

The `edit-*` skills change Forward's own data, never a device. Read `plan-safe-write` before the first one: read first, run the plan (no `apply`), show the exact change and its undo, wait for the person's approval of that plan, apply once, and check that `status` is `ok`. A tool-calling harness sees each as a `<name>_plan` tool (cannot write) and a `<name>` tool (behind an approval gate).

## Out of scope: say so, do not improvise

Forward is a data source for the last collection. It cannot change a device (the `edit-*` skills change only Forward's own data, dry run first), give a timeline finer than the collected snapshots, manage the platform (users, licensing, credentials), check against an external framework that is not a Forward check or an NQE query, forecast, measure application performance, or monitor live. Answer the part that is in scope and state the limit. "Fix" or "troubleshoot" means find the cause, never apply a change. The route-map or prefix-list on a BGP neighbor and configured static routes are only in configuration text (`inspect-device-files`). The full list, the in-scope list and the meaning of ambiguous words ("verify", "write a query", "utilization"): `reference/scope.md`. Read it when a request touches any of these.

## Finding the skill for a symptom

Do not read the whole symptom table first. Run `fwdctl which "<the question in words>"`: it ranks the playbook table above and the symptom table offline and names the skill or playbook with the row that matched. If the best match is a playbook, `describe` it and follow it. If the guess is weak, or the question spans several areas, read the table: `reference/router.md` (`fwdctl describe plan-investigation reference/router.md`). Every runnable skill is named in it.

