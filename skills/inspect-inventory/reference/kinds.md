# inspect-inventory: notes for the cloud kinds, devices compare and ip_owner

Reference for the `inspect-inventory` kinds that need more than the table in the SKILL.md says. Read the section for the kind you are answering from.

## Contents
- cloud_accounts and the cloud kinds
- kind devices with compare_to_snapshot_id
- Snapshots that are not ready
- kind ip_owner
- kind security_rules

## cloud_accounts and the cloud kinds

**cloud_accounts.** Read this before trusting an empty cloud result: a VPC list whose VPCs all hold zero instances is either an account Forward collected that is truly empty, or one it never collected (or that failed). `collected` is the flag in
Forward's cloud model; an account with `collected: false` was not collected in this snapshot. The model carries only that flag, not an error text or the regions or projects: for the reason, use kind `cloud_coverage` (below), the network's cloud setup in the collection sources
(`inspect-collection` view `config`) and `investigate-collection-failure`. `cloud` rows carry the same `collected` flag.

**cloud kinds.** `cloud` lists the VPCs or VNets; the three `cloud_*` kinds read what a cloud connectivity question needs from Forward's cloud model (NQE `network.cloudAccounts`): routes and their next hops, security group rules, and the gateways and peerings that join a VPC to anything else. Network ACLs, cloud firewalls, transit gateways, direct-connect gateways, load balancers and floating (public) IPs are in the same model but have no kind here: read them with `author-nqe-query`. These kinds were run read-only against a live Azure network (rows and counts returned); AWS and GCP rows are unverified. In `cloud_security` an empty prefix, protocol or port list on a rule appears to mean the rule does not constrain that field (any), which is unverified: check it in Forward before concluding a rule allows or blocks everything. Whether the path search (`investigate-reachability`) can trace between two cloud instances is not established here: say so rather than assume it; compare the instance subnets' route table (`cloud_routes`), the security groups on both ends (`cloud_security`) and the gateways (`cloud_gateways`).

## kind devices with compare_to_snapshot_id

`vendor` narrows the whole comparison (the counts, the breakdowns and the name lists) to that vendor. A device missing from the newer snapshot may have been taken out of the sources or may have failed to collect; `investigate-collection-failure` view `changes` names the removed ones (`removed_from_sources`) apart from the failing ones.

 Which devices this snapshot has that another lacks, and the other way: `devices` (baseline, current, added, removed, unchanged), the added and removed names (`limit`/`offset` page them), counts by vendor, device type and name prefix for each (the prefix is the text before the first `-`, `_` or `.`, often the site), and the net change per vendor and type. It reads only each snapshot's device list, so it is quick. A device type that lost and gained about as many devices (at least 50 each, the smaller at least half the larger) is reported as `likely_renamed_or_rescoped` and in the finding: a renamed device shows as one removed and one added. Both snapshots must be processed; one that is UNPROCESSED, still processing or failed is **unknown** and the answer names its state and `edit-snapshot` (action reprocess). It takes no `device` or `name` filter. It says nothing about why a device appeared: Forward records no reason and no creation time on a device. Checked on a network that went from 4,479 to 40,314 devices: 39,163 added (mostly Cisco switches and routers, in a handful of site prefixes) and 3,328 removed, with about 1,800 firewalls both removed and added, so a rename. `likely_renamed_by_parent` groups devices added and removed that share a parent name (the text before `_vsys` or `_sg`, as for a firewall host and its virtual systems): a rename, a split or a merge of one host rather than new or lost hardware; it goes by name only (no device signature or OS version), so confirm a pair before calling it a rename.

## Snapshots that are not ready

Any kind on a snapshot that is not ready says its state instead of a bare "no processed snapshot": UNPROCESSED means Forward has not built its model (never processed, or invalidated), the device count Forward's snapshot list records is given, and the next step is `edit-snapshot` (action reprocess) (dry run first). `kind summary` takes about a second on a warm snapshot; the first query against a large snapshot can take minutes while Forward loads it, and the limits say so when a run takes over 20 seconds. `fwdctl run inspect-inventory --format table` prints the largest list of the summary; `--list by_vendor` prints another, and stderr names the others.

## kind ip_owner

Answers "who owns this address" from the model, which the other kinds cannot be asked by address. Read every modelled IPv4 interface address (paged, bounded); for each address in `ips`: an exact owner (device, interface, subinterface, VRF, prefix length; more than one when several interfaces carry it), else the longest connected subnet that contains it with its interfaces, else no owner. IPv4 only. An owner is an interface of a collected device in this snapshot; no owner may mean the address is outside the network or on an uncollected device. A snapshot that is not ready is **unknown**. Evidence is one `nqe` item: `addresses` (each with `owner`, or `inside_connected_subnet` and `subnet_interfaces`, and a `note`), `owned` and `interface_addresses_read`; next: `investigate-reachability` to trace to or from the address.

## kind security_rules

Per device and scope (`device.securityPolicy.scopes`): `Rulebases`, `Rules` (summed over the rulebases), and the counts of address, dynamic address, region, zone, user and group objects. Counts only: not the rules themselves (read those from the device's own config with `inspect-device-files`, searching with no `file`).

Before Forward 26.12 the model is **experimental** and changes between builds, and the result is marked `experimental: true`; so is a result whose release could not be read. From 26.12 the flags NQE_SECURITY_RULES_PANOS and NQE_SECURITY_RULES_FORTIOS are on by default and an organization can turn them off (`inspect-environment` lists them). It covers PAN-OS and FortiOS; other vendors are not covered, and an empty result is **unknown**, never "no rules". The old kind name `security_rules_experimental` answers the same. If the organization's build lacks the newer fields (dynamic address objects, zone objects, user groups), those counts are left out and the limits say so; `fwdctl nqe lint --org` shows which fields the organization's schema has.

## cloud_coverage

How much of a cloud network was collected, without paging `cloud_accounts`. It rolls the snapshot's cloud accounts up by cloud setup (accounts, collected, not collected, and the VPC, subnet and instance totals) and, for every account that was **not** collected, gives its **id** (the subscription or account id: an uncollected account has an empty name in the snapshot, because Forward holds no data for it) and a **reason**: what the owning setup itself records about it. Azure: whether the setup's own subscription selection leaves it out (an empty selection means every discovered subscription), else the subscription's last connectivity test (none, passing, or an error; "none" means never tested with the current configuration, not tested and failed). GCP: whether the project is outside the setup's project list. AWS: the member account's enabled flag and last error, or that it is not in the setup's account list. A setup collected through a C2S Access Portal: whether the account is in the portal list. `reasons` counts every uncollected account by reason; `uncollected` lists the first 25 per setup.

A reason is the setup's record, not a diagnosis. "Connectivity test passes; not collected in this snapshot" means the setup shows no problem and the collection still did not produce the account (it was added or discovered after the last collection, or the collection did not reach it): the data cannot tell which. "No connectivity test result" means the subscription has never been tested: run the setup's test (`edit-source`, object `cloud_account`, action `test`) and read again. The setups are read as they are now and the snapshot as it was, so an account tested or added since shows its newer state.

## endpoints

The snapshot's network endpoints (Linux hosts, SNMP and HTTP devices) rolled up by **profile**: how many there are, how many were collected, how many were not and with which result (`collectionFailed`, `processingFailed`), the first 25 not-collected endpoints, and how many configured endpoints are switched off (`collect` off). One read, so a network with thousands of endpoints needs no paging through `inspect-collection` view `config`. `name` limits it to profiles whose name contains the text (case does not matter). The reason an endpoint failed is in `investigate-collection-failure`; a profile whose commands the organization has not approved is not collected (`edit-platform` area `endpoint_profiles` names the unapproved commands). No endpoint in the snapshot is `unknown`, not zero.

## services

For each device that completed collection (a device that failed collection has none read, which is not the same as none configured; a virtual context whose chassis is also a row is counted under its chassis, not twice, and the result says how many were left out because a context can configure servers of its own), the DNS, syslog, TACACS+ and NTP servers Forward parsed from its configuration (`device.services`). The result counts, per service, the devices with at least one server and the devices with none (by device type, with the first 25 named), and the server sets in use: how many distinct sets, and the five most common with their device counts. A set is the servers written as host (IP or FQDN) with the VRF when it is not the default; order does not matter and case is ignored. It answers "which devices have no logging or no TACACS+" and "do all the devices use the same NTP servers".

- A device with no server is a fact about its configuration, not by itself a defect: read who should have what from the organization's standard. A different server set can be intended (a site-local NTP) or drift. The result is counts and lists and never a pass.
- It needs Forward 26.11 and the organization property `NQE_DEVICE_SERVICES` (`inspect-environment` shows it). Without it the answer is `unknown` and says so. A snapshot processed before the property was on may hold no services.
- If **every** device shows zero servers the answer is `unknown`: it proves nothing about the configuration, and the parser may not read these settings for those platforms or the snapshot was processed before the property was on. If only some **platforms** show none while others have servers, the result names them as possibly unparsed. Check one device with `inspect-device-files` before reading zeros as none configured. A server listed twice counts once. On the demo network used to build this view all 31 devices showed none and the configuration text of the IOS devices agreed (none), so the positive path was tested on fixtures only, not on a network that has servers.

## lifecycle

Each device's OS support dates from Forward's lifecycle data (`platform.osSupport`), rolled up: support **ended**, **ending within 12 months**, **later**, and **no record**, by vendor and OS, with the oldest 25 devices past their last support date. A device with no record is its own count and is not "supported". Dates are as of the day it runs. Hardware (component) support dates are not included.

## devices: management address and virtual contexts

Each device row carries three fields from Forward's data model:

- `Management IPs` (`device.platform.managementIps`): the addresses Forward records as the device's management addresses. It is a set, and a virtual context can show the same addresses as its chassis or HA peer.
- `Collection IP` (`device.snapshotInfo.collectionIp`): the address Forward collected from. A virtual context (a partition of a physical device) carries its PARENT's collection IP, by Forward's own definition, so it is never a per-context address.
- `Physical device` (`device.system.physicalName`): the containing physical device. It differs from the device name only for a virtual context (PAN-OS vsys, FortiGate VDOM, ASA context and the like): each context is its own device row, and `physicalName` names the chassis.

What the model does not have: an interface type for management (`IfaceType` has no management value; `fwdctl context schema IfaceType` lists the real ones), a field marking a context as such other than `physicalName`, or a per-context management address distinct from the chassis. HA pairs are in `device.ha` (`mlagPeer`, `vpc`, `clusterHa.peerDevices`), not in the context fields. So for a context whose only addresses are shared with its chassis or peer, Forward gives no basis to pick an owner: say so rather than choose one.

