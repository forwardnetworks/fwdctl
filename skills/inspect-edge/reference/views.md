# inspect-edge: the public_addresses, trace_sources and internet_advertised views

Reference for `inspect-edge` views `public_addresses`, `trace_sources` and `internet_advertised`: what each reads, how to read the result, and what it cannot tell you. The SKILL.md has the views table and the `exits` view.

## Contents
- View public_addresses
- View trace_sources
- View internet_advertised

## View public_addresses (the retired `find-public-addresses` skill)

### Intent

Answers "where does this network use public addresses on its own equipment, and what kind of interface carries each one" from the model. It is the evidence step before anyone touches the internet node's excluded subnets or explains an internet-exposure result.
`inspect-inventory` kind `ip_owner` answers for one address; this lists them all.

### Inputs

See the table of views above.

### Procedure

1. Read the snapshot; none ready is **unknown**.
2. Read every IPv4 interface address with its device type, interface type, VRF and description (paged, bounded). Keep the public ones (outside Forward's own non-public list).
3. Read the security zones, the devices' management IPs and, for firewall interfaces, the topology links and the device types on the other side, where the model has them (a failed read only weakens the roles, and is said so).
4. Give each address a role and the reason (`role_basis`), in this priority: management IP; a management name on the VRF, interface or description; a loopback interface; for a FIREWALL a security zone, then the interface description, name or VRF saying inside or outside. The context name (`-ext-dmz`, `-int-dmz`, `-lb`: `context_hint`) and the link's other side (`linked_to`) are shown and qualify the basis; they do not assign a role by themselves. Nothing else: the role stays `unknown`. Apply the filters, count by role, device type and VRF, and aggregate each role's addresses to the fewest exact CIDR blocks.
5. Return the summary and one page of rows (by role, then device). No match is **unknown**, never zero exposure.

### Limits worth stating

A role is inferred, not measured. A Cisco ASA has no security zone in Forward's model (its nameif and security level are not NQE fields), and most ASA firewalls are virtual contexts, so on an ASA-only estate customer-facing interfaces are mostly `unknown`: the `firewall_role_unknown` list is for review. management: the device's management IP, or a management name on the VRF, interface or description. loopback: a loopback interface. customer_facing and internet_facing: FIREWALL devices only, and only when a security zone, description or interface
name says so; otherwise unknown (nothing is guessed from the address). The candidate set is for the person to review: it never includes `internet_facing` or `unknown` addresses, the exclude list is prefix-based, it applies from the next processed snapshot, and an
address on a collected interface is located there before the internet node is considered, so excluding it need not change a device's internet-addressable flag (`plan-synthetic-device`, `reference/exposure.md`). IPv4 only; collected devices only.

### Evidence

One `nqe` item: `snapshot_id`, `interface_addresses_read`, `public_addresses`, `matching`, `distinct_addresses`, `devices`, `by_role`, `by_device_type`, `by_vrf`, `candidate_exclude` (per role: `addresses`, `cidr_count`, `cidrs`, `ownership_not_verified`), `prefix_groups` (the /8 and /16 spread of the candidates) and `largest_aggregates`, `firewall_role_unknown` (firewall addresses whose role stayed unknown, aggregated, grouped, labelled needs review: do not exclude blindly; never part of `candidate_exclude`), `unknown_by_group` (all unknown rows by device type, VRF and interface-name pattern with the top descriptions), `verify` (the before and after steps as concrete skill calls), `offset`, `addresses` (the page; rows may carry `context_hint` and `linked_to`) and `model_reads`. The skill does not check who owns a public prefix (no whois or registry lookup): excluding space the customer does not own only hides it.

### Next actions

`investigate-reachability` with `from: "internet"` to one address; `inspect-topology` (kind external) for what the internet node routes; `edit-internet-exclusions` (dry run first) only for public space the network routes internally; `plan-synthetic-device`.

## View trace_sources (the retired `find-trace-source` skill)

### Intent

A trace from a source that is blackholed at its first hop proves nothing about the destination. This skill picks sources that are not: it traces each candidate to a **control address** that must be reachable (the edge device's own interface
address, or a gateway) and reports which candidates arrive. It then hands you a source for `investigate-reachability`. Why and how to judge a synthetic-device change: `plan-synthetic-device`.

### Inputs

See the table of views above.

### Procedure

1. Read the snapshot; none ready is **unknown**.
2. List the devices that have an IPv4 routing table (in the VRF, when named), minus `exclude`, sorted by name. None is **unknown**.
3. Trace each of the first `candidates` from the device to `target_ip` (bounded: a few paths, ten seconds each) and classify the best path.
4. **ok** when at least one candidate is delivered, ranked delivered first and then by hop count (a farther source exercises more of the path); **failed** when none is.

### Limits worth stating

A delivered control means the source reaches the control address, **not** the real destination. The candidates are devices, not hosts: trace from a host with `investigate-reachability` `src_ip` when a host matters. Only the first `candidates` by name are traced.

### Evidence

One `path` item: `target_ip`, `vrf`, `candidates_traced`, `good`, `truncated` and `sources` (each: `device`, `control` classification, `hops`, `last_hop`, `delivered`).

### Next actions

`investigate-reachability` from the best source to the real destination.

## View internet_advertised

### Intent

Answers "is this public address advertised to the internet?" and "what do we advertise to the internet?" in one call. `inspect-bgp-neighbors` with `advertised` answers for one session; this view finds the internet sessions, joins what they send, and says when it cannot know.

### Inputs

See the table of views in SKILL.md. Leave `vrf` and `device` out when asking about addresses: a narrowed call cannot answer `no`.

### Procedure

1. Read the snapshot; none ready is **unknown**.
2. Read every BGP neighbor. iBGP sessions (the model's peer type, or the peer AS equal to the device's own) are counted and left out.
3. Give each external session a `class` with its `class_basis`. The first rule that fits decides:

| Class | When |
|---|---|
| `internet` / `not_internet` | you named the peer AS in `internet_as` / `not_internet_as` |
| `internal` | the peer is a modelled device |
| `undetermined` | the peer AS, or whether the session is iBGP, is not known |
| `cloud` | the peer AS is the one AWS Direct Connect (7224), Azure ExpressRoute (12076), Google Cloud Interconnect (16550) or Oracle FastConnect (31898) uses |
| `private` | a private peer AS; `undetermined` when the VRF or description says internet |
| `undetermined` | a public peer AS, and a name says partner, extranet or MPLS, or the AS is also a modelled device's |
| `internet` | a public peer AS, and the VRF or description says internet or ISP |
| `undetermined` | a public peer AS, and a name says WAN, the peer address is not public, or more than half of the prefixes sent are not public |
| `internet` | any other public peer AS |

4. For the `internet` and `undetermined` sessions, read what each is sent after output policy (Adj-RIB-Out, IPv4 unicast, the session's own VRF).
5. List the prefixes sent to `internet` sessions and answer for each address.

### How to read the result

`rib` on each session says what is known of what it is sent:

| `rib` | Meaning |
|---|---|
| `collected` | the list is complete (it may be empty) |
| `incomplete` | some prefixes may be missing (a read failed or was cut, or the RIB holds routes for the peer elsewhere); those listed are still sent |
| `not_collected` | nothing is known: `rib_reason` says why, with the device's OS |
| `ipv6_only` | the session carries no IPv4 |
| `down` | the session is not up or is disabled, so it sends nothing now |

`advertised_to_internet` on each address:
- `yes`: one prefix sent to an internet session contains it, or several cover all of it (`by` names them and the sessions).
- `partial`: only part of the block is sent. `why`, when present, says what else could be.
- `no`: nothing that could change the answer is unknown.
- `unknown`: something is. `why` names it: a session whose Adj-RIB-Out is not known, an `undetermined` session that sends an overlapping prefix, a read that was cut, or a narrowed call.

**To turn an `unknown` into an answer:** look at the sessions named in `why`. When you know what a peer is, name its AS in `internet_as` or `not_internet_as` and run again. When the Adj-RIB-Out was not collected, `inspect-device-files` shows which commands were, and `edit-source` adds one.

A default route is listed but never counts as covering an address. `public: false` on a listed prefix is private space sent to an internet session: a leak, or a session with the wrong class.

### Limits worth stating

The classes are inferred. Advertised is what the device sends: the provider may filter or aggregate it, and communities such as no-export are not in Forward's model. Only collected devices are seen, so an edge Forward does not collect, or a provider that originates the prefix itself, does not show. IPv4 only. Adj-RIB-Out is reported by Junos, IOS, IOS-XE, NX-OS and IOS-XR only. Advertised does not mean reachable.

### Evidence

One `nqe` item: `snapshot_id`, `internet_sessions`, `undetermined_sessions`, `ibgp_sessions`, `sessions` (the internet and undetermined ones, those not known first, at most 200: `device`, `vrf`, `peer`, `peer_as`, `class`, `class_basis`, `rib`, `rib_reason`, `distinct_prefixes`, `state`, `description`), `other_sessions` (the rest by class and peer AS), `distinct_prefixes`, `offset`, `prefixes` (the page: `prefix`, `sessions`, `public: false` when it is not public) and, with `addresses`, `addresses` (`address`, `advertised_to_internet`, `by`, `why`, `public`).

### Next actions

`inspect-device-files` and `edit-source` when a session's Adj-RIB-Out was not collected; `inspect-bgp-neighbors` when a session is undetermined or its list incomplete; otherwise `investigate-reachability`, because advertised does not mean reachable.
