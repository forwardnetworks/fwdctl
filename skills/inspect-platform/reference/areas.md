# inspect-platform: what each area shows and cannot show

Read the section for the area you are answering from. Every area removes secret values by field name before returning anything.

## Contents
- credentials
- jump_servers and proxies
- endpoint_profiles and collection_settings
- collectors and schedules
- cloud_setups
- controller_setups
- locations and tag_definitions
- access_labels and api_tokens
- webhooks, banners, certificates
- integrations
- licensing, backups, saml
- organizations and cve_index
- org_properties
- dashboards and scorecards

## credentials

CLI, HTTP and SNMP credentials for a network, each with `credential_type`, its id and name, and the ids of any linked privileged-mode password. The password, key, community string and privacy/authentication keys are never returned. Which devices use a credential is in `inspect-collection` view `config`. Use the id, not the name, when another object refers to it.

## jump_servers and proxies

Host, port, user and id. A jump server's password or SSH key, and a proxy's credentials, are not returned.

## endpoint_profiles and collection_settings

Every endpoint profile of any type, used or not (`inspect-collection` view `config` shows only those endpoints use), and the organization's collection settings: the device collection timeout, retries and their delays, authentication and scan rates, per-device concurrency. An unset field means Forward's default.

`view: effective` (collection_settings only) answers "what is non-default or temporary?": one row per setting for the organization and for each collector (`scope`, `setting`, `value`, `default`, `source` set or default, `differs`), and the finding counts the differing ones. An absent timeout means the default timeout, not none. The defaults are Forward's compiled defaults as carried by the SDK; `commandDelayMs` and the on/off switches are shown only when set, because their defaults are not known here. Allowed ranges (`min`/`max` on the rows; from Forward's source as read by a peer session, not checked against a live Forward): collector `concurrency` 1-1024 (default 128), `snmpCollectionConcurrency` 1-1024 (64), `vcenterConcurrency` 1-100 (1); `perDeviceSnmpConcurrency` 1-100 (4); `maxDeviceAuthNPerSecond` and `maxCommandAuthZPerSecond` 1-1000 (1000); `perDeviceConcurrencyBoost` 0 or more (0); the timeouts positive. A collector at 1024 cannot be given more slots: only more collectors add capacity. To put a setting back, `edit-platform` area `collection_settings` sets it with `restore_default` [names], which CLEARS the field so Forward's default applies (see its reference); the organization properties that may also govern timeouts need Forward support authority (area `org_properties`).

## collectors and schedules

Collectors are organization-wide: name, status, connected, version, last connection. Collection schedules belong to a network (times or period, time zone, enabled); Forward does not return the next run. The organization's collection settings are read by `inspect-collection` view `status` and `investigate-collection-failure` view `slow`.

## cloud_setups

Cloud accounts (AWS, Azure, GCP, VMware), controller-managed setups (ACI, SD-WAN, Zscaler) and Mist setups for one network, each tagged with `setup_type`. Keys, private keys and passwords are not returned. A region's last connectivity test is in `inspect-collection` view `config`.

## controller_setups

The controller-managed setups (SD-WAN, ACI, Versa and the like) of **every network and workspace the login can see**, no `network_id` needed: per setup its network (`network_id`, `network`, `workspace`), collector, counts and a `devices` list (up to 100) of the controllers and managed devices with type, host, port, jump server, the stored login ids (CLI, privileged, expert, HTTP, SNMP: ids only, never a value) and the last saved connectivity test with what it carries: the same shape as `inspect-collection` view `config` (`controller_setups`). Give `network_id` to read just one network. Use it to reuse what is already configured before proposing a new setup. Networks are read a few at a time (at most 200); a network that cannot be read is counted in the limits, and an empty list may mean none or that the feature is not served. Which stored login works is not recorded; the test result says whether it did.

## locations and tag_definitions

Locations defined on a network, and the device tags defined on it (`edit-device-tags` applies them to devices).

## access_labels and api_tokens

Device access labels (organization-wide). API tokens: only the calling login's own, by name and dates; never the secret. Another user's tokens need the organization administrator role.

## webhooks, banners, certificates

Webhooks with their last test result (of an address only the scheme, the host and the port are shown, since the rest can be a secret; credentials, templates and the text of a test's error are not shown), custom banners, and trusted certificates (bodies shortened).

**Webhook payloads** (read from Forward's source by a field session; not confirmed against a live Forward): a webhook fires on `SNAPSHOT_READY`, `INTENT_VERIFICATION_FAILURE` (a check failed) or `NQE_VERIFICATION_FAILURE` (an NQE check failed), when a snapshot is created. The receiver authenticates with HTTP basic auth only. The body is a custom JSON or TEXT template with `$variable` substitutions, set in the webhook's definition (not shown here). Forward does not retry a failed delivery, so a receiver that is down misses the event; poll `inspect-snapshots` and `check-network-compliance` to catch up. `edit-platform` sets a credential or a template with an `update`, not with a `create`.

**Why a configured webhook sends nothing** (same source read, same caveat): (1) it fires only when a snapshot is created, never on a schedule; (2) a `SNAPSHOT_READY` webhook is scoped by its network list (empty means all networks) and the two failure events by the check directories in their event parameters; (3) a disabled webhook is skipped; (4) it is one POST per event with a 10-second timeout and no retry; (5) a deployment-level outbound-connections setting, which an org administrator cannot change, switches off all outbound calls (webhooks, ServiceNow, Infoblox, Splunk, the LLM provider settings) with no event and no log line when off. Its value is not read by any skill here; on a deployment where the last test passes yet nothing arrives, ask whoever runs the deployment (Forward support on SaaS). An empty webhook list from this area can be this login's roles, not an absence: `inspect-access` shows what the login may read.

**banners** reads everything the UI shows as a banner: the org's custom banners (colour is RED, ORANGE, YELLOW, GREEN or PURPLE), the operator's **system announcement** (SaaS only: on-prem has none and says so in the limits), and the org-wide **critical states** row: `active` (in the UI's priority order), the scheduled `maintenance_window` (SaaS), `reported` (the state names this Forward sent) and `unmodelled` (a state this build does not know by name). `UNLICENSED`, `LICENSE_EXPIRED` and `LICENSE_NOT_STARTED_YET` are not sent by Forward: they are derived from the org's license status, as the UI does. The free-trial banner has no route of its own: it shows for an org of type FREE_TRIAL with an ACTIVE license, with the days left from that license's expiry (`inspect-platform` area `licensing`).

## integrations

ServiceNow settings, Infoblox instances and, with `network_id`, Rapid7 sources. Passwords are removed.

## licensing, backups, saml

Licenses for the current organization without the signed key; backup settings for internal and S3 storage and the last scheduled backup, without access or secret keys; SAML status without identity-provider certificates or metadata. These usually need an organization administrator.

`licensing` with `org_id` reads ANOTHER organization's stored licenses (Forward support authority, SaaS only): each with its id, `state` (INVALIDATED, ACTIVATED, AVAILABLE or NOT_ACTIVATED; Forward's own date-based `status` keeps saying ACTIVE for an invalidated license), type, tier, dates, `replaces`, capacity, whether it has been activated, `available` (what the support UI calls Available: not invalidated, not activated, not expired, not a legacy, device, cloud or endpoint license; inferred client logic), and for an Available tier license an `activation_preview`: a stacking license is expected to be refused with "License tier mismatch" when its tier differs from the organization's active tier, and a replacing license skips that check and ends the other active licenses. The rule is from Forward's source as read by field and SDK sessions, never run; it compares tiers as of now, and cloud-credit debt, a pending replacement or a tier-trial period can still refuse an activation. Nothing is activated: the activate-by-id call exists in Forward for support but this skill does not use it, so activating is done in the support UI.

## organizations and cve_index

`organizations` lists the organizations the login can see, but Forward lists several only to a Forward-support login: an organization administrator gets their own organization (id, name; from the current-organization route) and a limit saying so, with no network or snapshot counts (list networks with `inspect-networks`, snapshots with `inspect-snapshots`). cve_index is the vulnerability index's metadata (created, size). `inspect-environment` reports the index's age; `edit-platform` syncs it.

## org_properties

Every property the appserver defines for one organization (`org_id`, else the organization of `network_id`, else the only organization the login sees; Forward support permission is needed). Each row has the `effective` value and its `source`: `org` (set on the organization; `org_value`), `global_override` (a global setting), or `compiled_default`. No Forward route exposes the compiled default separately, so `compiled_default` means "not set on the org and not a global override", and the effective value is then the default. `deployment_default` is the global override if there is one, else the compiled default. A first row, `appserver_build`, gives the build, release and version of the Forward read. Filter with `name` (for example `predict_`). The default in the Forward source is not always the default a deployment runs: a deployment can pin a value in a platform layer, so on one live primary build `PREDICT_MODEL_OSPF`, `PREDICT_MODEL_CONFIG` and `PREDICT_MODEL_CROSS_PROTOCOL` read false by default although the source default is true. Trust the `effective` value and its `source`, not the source code. The NQE feature flags are properties here too (`name` filter `nqe_`, `cis_`, `peer_lldp`): `NQE_SECURITY_RULES_PANOS`, `NQE_SECURITY_RULES_FORTIOS`, `CIS_BENCHMARKS`, `NQE_ADDITIONAL_HOST_INFO`, `PEER_LLDP_CDP_CAPABILITY`, `NQE_LLDP_CHASSIS_ID`, `NQE_DEVICE_SERVICES`, `NQE_TRIM_BUILTIN`, `NQE_PARQUET`, `NQE_DASHBOARD_PANELS`. A flag that is off hides fields from that organization's NQE data model (`device.securityPolicy`, `device.services`, host ports); `fwdctl describe author-nqe-query reference/feature-flags.md` lists what each exposes and its default. A 403 "Forward support authority required" means this login is not enough: an organization administrator cannot read this area. Traps: some builds compile `PREDICT_MODEL_EXT_ADV` as true, so a missing org row reads true; a change to `PREDICT_MODEL_CONFIG` needs the snapshot reprocessed. To compare two organizations or two clusters, run it on each (with each login) and compare the rows by name; one call reads one organization of one Forward.

`name` keeps the properties whose name contains it (case-insensitive). Each row also says `non_default` (the effective value differs from Forward's built-in default) and, when no global override hides it, `built_in_default`; `source` then comes from Forward's own layers (SDK v0.8.11), not from a guess. `view: overrides` with `name` (and no `org_id`) answers "which organizations override this property, and to what": one row per organization that sets it, from one read (`global-config/{property}?view=overrides`); an organization not listed takes the default. A support login sees only the organizations it supports, a Forward administrator all; an older Forward that does not serve the read answers unknown, not none. Read from the SDK's reading of Forward's source, not run live.

## dashboards and scorecards
Both read Forward APIs it has not published, so the shape may change and either can answer 404 on an older build (that is "unknown", not "none"). `dashboards` lists the network's custom dashboards with the widget layout as Forward stores it; the built-in defaults are not listed. `scorecards` returns the scorecard definitions and, when the network has a processed snapshot, each scorecard's score on the latest one (Forward computes them for the organization's license tier). `scorecard_trends` gives each scorecard's score over the last 90 days (at most 60 points): first, latest, min, max and the change, with the snapshot ids of the first and latest points. A point with no score is counted, not averaged. The Excel checks report exists in the SDK but is not read here.

## custom_command_groups

The commands and SNMP OIDs a network adds to a device type's collection (name, type CLI or SNMP, the device types, the devices or globs it applies to, whether it is disabled, and its commands). It is a network area (`network_id`). `command` keeps the groups whose commands contain that text, ignoring case. A custom group is not a Forward built-in: it is removed or disabled with `edit-source` object `custom_command_group`, not with the org-wide `edit-platform` `disable_commands`, which can also skip its commands silently, but only in an interactive CLI session on a device whose software version the collector could read. Its commands go through Forward's allowed and banned patterns when saved, not the approved-CLI-commands list. Built-in commands are not listed. `investigate-collection-failure` and `inspect-collection` view `connectivity` name the group that holds a command an authorization failure rejected.

`view: effective` with area `custom_command_groups` and `name` = a classic device lists the custom groups that apply to that one device: enabled, its type among the group's device types (the configured type, else the one its last test discovered) and an empty devices list or a name or glob that matches. Zero groups is an answer (none apply), not an error. Groups limited by tags are not modelled and are not evaluated.

## license_usage

Used against licensed for the three units a licence sells, plus the tier. Preview routes, read from Forward's source through the SDK.

- **Own organization** (no `org_id`; any login with the right to view licensing): `cch_now` (CCH used, licensed, remaining, debt, grace period end); one `cch_license` row per CCH licence with the granted CCH, whether it replaces others or was replaced, and its running total of CCH used at each instant in the window (`start`, `end`; the series is what Forward's available-CCH chart draws), `last_cumulative_cch_used` and `cch_remaining_at_last_point` (for a replaced licence, what was left when it was replaced); `devices` (standard and lite licensed, unlicensed and cap); `edge_assets`; and, when both `start` and `end` are given, `device_and_edge_use_over_time`.
- **Another organization** (`org_id`, Forward support login, SaaS only): `org_license` (tier, its facets BASE/NETWORK/SECURITY/PREDICT, status, caps summed over active licences), `org_used` (standard and lite devices, edge assets, CCH used), and one `cch_license` row per licence with the CCH used in each stored period. The windowed series is not available by org id: it reads the caller's own organization.
- **Classic devices:** standard and lite are separate figures and are not added; how a contract counts lite devices is not in Forward.
- **Per licence:** only CCH is attributed licence by licence. Devices and edge assets have caps summed over the active licences and one use series. Tiers are B, N, NP, S, NS, NSP, effective tier is the highest among active licences, caps add up.

## sase_setups

The network's Zscaler SASE setups (Preview routes, read from Forward's source through the SDK, not run on a live tenant). Each `setup` row carries the tenant (`baseUrl`, `httpCredId`, the HTTP LOGIN credential, `collectorId` as "C<n>", `collect`), its `appConnectorSetups` (connector id, name, host, SSH or MANUAL collection, each with its own `testResult`), `scimConfigs`, and `testResult`: the LATEST tenant test with its `savedAt` and, after a successful one, `discoveredConnectors` (the App Connectors ZPA reported: "which ZPA connectors did Forward discover"). `newly_discovered` rows are connectors ZPA reported that no setup lists yet, with the setup they were found under. A test only queues a collector task, so a result changes later: `edit-source` object `sase_setup` action `test` starts one, then read this area again and compare `savedAt`. An error is Forward's enum name (for example `AUTHENTICATION_FAILED`). `name` keeps setups whose name contains it.

## decorators

The organization's NQE decorators (Preview routes, read from Forward's source through the SDK, not run live): name, type (DEVICE, INTERFACE, HOST, PATH, PATH_DEVICE, PATH_INTERFACE), the saved query (`queryId`), the join columns for its type, the shown columns (`metadataColNames`, empty = all), `enabled`, and whether it is Forward's own (`systemManaged`, names `fwd-...`). Saving a decorator never checks it: Forward reports a bad one only when it decorates, per entity. So each user decorator's `column_check` reads its saved query (head commit) and checks it offline the way Forward does: a join or shown column missing from the rows, or a join column of the wrong type (DEVICE: device name `String`; INTERFACE: device and interface name `String`; HOST: IP `IpAddress`, and host name `String`, device name `String`, MAC `MacAddress` when set), or a query that takes parameters or does not lint. `ok` means nothing was found, not that it ran (the type check is gradual). Path decorators are not checked (Forward never reports their columns). How to write the query: `fwdctl describe author-nqe-query reference/decorators.md`; to change one: `edit-platform` area `decorators`.

