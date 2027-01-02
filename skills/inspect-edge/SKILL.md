---
name: inspect-edge
description: "Finds where traffic leaves the network (exits), what it advertises to the internet (internet_advertised), its public IPs (public_addresses) and trace_sources. Use when asked about the edge."
compatibility: "Reading the skill needs nothing. To run its analyses against Forward: the fwdctl binary on PATH and FORWARD_URL, FORWARD_USERNAME and FORWARD_PASSWORD in the environment."
license: Proprietary
metadata:
  cluster: "edge-synthetic"
  summary: "exits, advertised, public IPs"
  maturity: "1"
  class: read
  reversible: "n/a"
  tools: "nqe"
---

# inspect-edge

Finds where traffic leaves the network: default routes whose next hops no collected device owns. It feeds `plan-synthetic-device` step 3 and internet node connections.

## Views

`view` picks the question: `exits` (the default; where the network hands traffic off), `public_addresses` (which public IPv4 addresses the network's own equipment carries), `trace_sources` (which devices are good sources to trace from) or `internet_advertised` (which prefixes the network advertises to the internet, and whether given addresses are among them). Every view takes `network_id`, `snapshot_id` and `vrf`; the rest are per view, and **an input that belongs to another view is rejected by name**.

| `view` | Inputs it takes (besides `network_id`, `snapshot_id`, `vrf`) |
|---|---|
| `exits` | `device` (narrow), `include_owned` (also list the handoffs to modelled devices; by default only their count), `limit` (default 40, at most 200) |
| `public_addresses` | `device` (exact name), `role` (`management`, `loopback`, `customer_facing`, `internet_facing`, `unknown`), `limit` (default 50, at most 200), `offset` |
| `trace_sources` | `target_ip` (**required**: the control address a good source must reach), `exclude` (device names to skip, such as the edge itself), `candidates` (how many to trace, default 12, at most 30) |
| `internet_advertised` | `device`, `limit` (prefixes, default 50, at most 200), `offset`, `advertised`: `addresses` (IPv4 addresses or CIDRs to answer for, at most 50), `internet_as` and `not_internet_as` (peer AS numbers you know the class of) |

## Procedure (view `exits`)

1. Read the snapshot; none ready is **unknown**.
2. Read every IPv4 default-route next hop (per device and VRF) and every modelled interface address (paged, bounded). Only default routes are read.
3. A next hop is **owned** when a modelled interface carries it, or a BGP neighbor record proves it (`owner_proof`); the rest are **exit candidates**, grouped by VRF and next hop.
4. Read the synthetic nodes and say per exit which claims its uplink (`claimed_by`; `null` is unclaimed). An unclaimed likely internet edge is a Missing Peer until modelled (`plan-synthetic-device`). Claim data is as configured **now**: for a snapshot that is not the newest, who claimed each exit is **unknown**.
5. **ok** with the exits; **unknown** when no default route with a forwarding next hop exists.

Cite the rows you rest on: the snapshot, each exit's VRF, next hop, devices and egress, and the `limits`. `likely_internet_edge` is a hint, not proof: give its `confidence` and `confidence_reasons`, and read `likely_edge_groups` first. An empty result proves nothing; `unknown` is never a pass.

- `reference/exits.md`: read before reporting claims, double claims, likely internet edges or any evidence field.
- `reference/views.md`: read before answering from `public_addresses`, `trace_sources` or `internet_advertised`.

Both open with `fwdctl describe inspect-edge reference/<file>`.

`fwdctl nqe synthesize internet --network ID [--vrf V] [--device D]` turns the exits into a ready internet-connection query (`plan-synthetic-device` step 4).

## Next actions

`plan-synthetic-device` to model what lies beyond; `inspect-bgp-neighbors` for the upstream's AS and advertisements; `inspect-inventory` with `kind: ip_owner` for an address.

## Running this skill

Run `fwdctl run inspect-edge --help` for the inputs and an example, then give them as one JSON object on stdin: `fwdctl run inspect-edge < input.json`. Read `status` (`ok`, `failed`, `unknown`, `error`) and the `limits`; `unknown` is never a pass.

## Examples

```bash
echo '{"network_id": "<id>", "vrf": "INET"}' | fwdctl run inspect-edge
echo '{"network_id": "<id>", "view": "internet_advertised", "advertised": {"addresses": ["<address or CIDR>"]}}' | fwdctl run inspect-edge
```
