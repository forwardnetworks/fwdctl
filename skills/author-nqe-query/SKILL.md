---
name: author-nqe-query
description: "Guides an NQE question from words to a saved query: find, write, lint, run, keep. Use when writing, fixing, checking or saving an NQE query, or when one fails to compile."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "nqe"
  summary: "write NQE queries"
  maturity: "3"
  tools: "find-nqe-query, validate-nqe-query, compare-nqe-results, edit-nqe-query"
---

# author-nqe-query

## Procedure

0. Reuse: run `find-nqe-query` first (read a promising one with `path` or `query_id`). A saved query that answers the question is the answer.
1. Examples: `fwdctl context nqe "<question>"` (or the `nqe_examples` tool). Imitate their shape, not their names.
2. Real names: `fwdctl context schema "<term>"` (or `nqe_schema`) searches the data model and enum values. Never guess a field or an enum value.
3. Write with `reference/cheatsheet.md` and `reference/rules.md`; do not invent schema names. Start `foreach d in network.devices`, filter early, select scalar fields; do not filter on `DeviceType.ROUTER` before reading the rules.
4. Check offline: `fwdctl nqe lint query.nqe` (and `fwdctl nqe fmt`). Fix every error and read every warning. A clean result is not proof. An import of your organization's saved query is not checked: run `fwdctl nqe bundle --path <entry>` and lint the bundle.
5. Run `validate-nqe-query` on a processed snapshot. Fix exactly what a compile error names and run again; do not guess a second change.
6. Zero rows is **unknown**, not "compliant" or "none". Decide whether the filter or the network explains it before you report anything.
7. To compare snapshots: `compare-nqe-results`. To save: `edit-nqe-query` (follow `plan-safe-write`; the commit is visible to the whole organization). Never save a query that has not run.

Before you answer: do steps 0, 4 and 5 (stop earlier only when the evidence already answers, and say so). Cite the rows you rest on: the query (and its path if from the library), the snapshot, the row count and what it does not cover.

Lint and run switches (`--features`, `--org`, `--experimental`, `--meta`, `explain`, `metrics`, `offline_check`) and what lint does and does not check: `reference/writing.md`. Read it when a diagnostic surprises you.

## Reference

Open one file only when its line applies: `fwdctl describe author-nqe-query <file>`. The cheat sheet, rules, syntax, std-lib and guides are served by the binary, not files beside this skill.

- `reference/cheatsheet.md`: syntax forms and data model roots. Read before writing.
- `reference/rules.md`: what to query. Read before writing.
- `reference/writing.md`: this procedure in full and what each note holds.
- `reference/performance.md`: before a query over many devices.
- `reference/gotchas.md`: slow, short or erroring query.
- `reference/feature-flags.md`: a field reported missing although the name is right.
- `reference/config-patterns.md`: the answer is only in configuration text.
- `reference/syntax-and-types.md`: sort, limit, time arithmetic, patterns or a type diagnostic.
- `reference/std-lib.md`: a built-in function you have not used.
- `reference/acl-nat-candidates.md`: NAT entries that can apply to a security rule.
- `reference/synthetic-devices.md`: building a synthetic device from a query.
- `reference/decorators.md`: writing a decorator query.

### Language guides

Read one when a diagnostic, type or construct needs more than a line.

Values and types: `reference/guide-booleans.md`, `reference/guide-numbers.md`, `reference/guide-strings.md`, `reference/guide-nqe-types.md`, `reference/guide-records.md`, `reference/guide-sets.md`, `reference/guide-collections.md`, `reference/guide-oneofs-enumerations.md`, `reference/guide-missing-values.md`, `reference/guide-expressions-types.md`, `reference/guide-top-level-expression.md`.

Writing queries: `reference/guide-comprehensions.md` (the full walkthrough: qualifiers, `order by`, `limit`, nested comprehensions), `reference/guide-if-expressions.md`, `reference/guide-comparisons.md`, `reference/guide-parameterized-queries.md`, `reference/guide-user-defined-constant-functions.md`, `reference/guide-imports.md`, `reference/guide-primary-keys.md`.

Data and matching: `reference/guide-block-patterns.md`, `reference/guide-regexes.md`, `reference/guide-json.md`, `reference/guide-csv.md`, `reference/guide-data-extraction.md`.

Network-specific types: `reference/guide-ip-addresses.md`, `reference/guide-ip-subnets.md`, `reference/guide-mac-addresses.md`, `reference/guide-device-groups.md`, `reference/guide-snapshot-data.md`, `reference/guide-time.md`.
