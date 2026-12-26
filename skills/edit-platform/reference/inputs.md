# edit-platform: inputs

`area` and `action` (required), `name`, `definition` (the body, one object, never a secret), `secret_file` or `secret_env`, `confirm`, `apply` (default false).

A secret (an S3 secret key, a ServiceNow or Infoblox password, a license key) is never put in the input. Give `secret_file` (a path, mode 600; a group-readable file is refused) or `secret_env` (an environment variable name). It is read only on apply, sent once, and never echoed, logged or returned; the undo says to enter it again. A definition with a secret-looking field is refused. This skill is interactive-only: do not run it unattended.

| `area` | `action` | `name` | `definition` | Undo |
|---|---|---|---|---|
| `banners` | `create` | | `message`, `background_color` (RED, ORANGE, YELLOW, GREEN or PURPLE; not a CSS color), `network_ids`, `enabled` | update with `enabled: false`, or delete |
| `banners` | `update` | the banner id | any of the create fields | update back |
| `banners` | `delete` | the banner id | | **none**; `confirm` = the id |
| `webhooks` | `create` | | `name`, `url`, `description`, `enabled`, `disable_ssl_validation`, `event_params` | delete it |
| `webhooks` | `update` | the webhook | `name`, `description`, `url`, `enabled`, `disable_ssl_validation`, `event_params`, `template`; a new credential: `credential_type`, `credential_username` and the password as the secret | update back, without `url` when it is shown shortened; an old address, template or credential is not shown, so note it first |
| `webhooks` | `delete` | the webhook | | **none**; `confirm` = the name |
| `certificates` | `add` | | `name`, `certificate` (PEM text) | delete it |
| `certificates` | `delete` | the certificate | | add it back |
| `certificates` | `apply` | | | **none**; restarts every collector; `confirm` = `apply` |
| `access_labels` | `create` | | `name`, `device_names`, `device_globs` | delete it |
| `access_labels` | `update` | the label name or id | any of the create fields | update back |
| `access_labels` | `delete` | the label name or id | | **none**; `confirm` = the name |
| `collection_settings` | `set` | `organization` | `disable_commands` [{`device_type` e.g. panos_ssh, `command` (a regex matched against the whole lowercased command), `version_start`, `version_end` (default all versions)}] or `enable_commands` [{`device_type`, `command`}], on their own: turns a collection command off or on org-wide (it can also silently skip a matching command from a network's custom command group, which is not a Forward built-in, in interactive CLI sessions only), one entry at a time | set back |
| `collection_settings` | `set` | `organization` | `max_device_authn_per_second`, `max_scan_connections_per_second`, `device_collection_timeout_minutes`, `command_delay_ms`, `per_device_concurrency_boost`, `per_device_snmp_concurrency` (1-100), `collection_retries`, `collection_retry_delay_ms`, `collection_max_retry_delay_ms`; or `restore_default` [names] to CLEAR a setting so Forward's default applies (not the same as writing the default's number; the dry run shows the before values and each default; also clearable: `max_command_authz_per_second`, `device_discovery_timeout_minutes`, `general_job_timeout_minutes`, `snapshot_collection_timeout_minutes`; see `inspect-platform` view `effective` for what differs) | set back |
| `collection_settings` | `set` | a collector id or name | `concurrency`, `snmp_collection_concurrency` | set back |
| `saml` | `set` | | `custom_name`, `enabled`, `name`, `entity_id`, `sso_redirect_url`, `verification_cert` (PEM), `disable_authn_request_signing` | set back; `confirm` = `saml`; can lock users out |
| `licensing` | `apply` | | | secret = the signed license key; **none**; `confirm` = `license` |
| `licensing` | `activate` | the organization id | `license_id`; `fingerprint` only for an on-prem licence | **none**; `confirm` = the organization id; SaaS only, platform role |
| `organizations` | `create` | | `name`, `type`, `on_prem` | disable it |
| `organizations` | `rename` | the organization | `name` | rename back |
| `organizations` | `enable`, `disable` | the organization | | the opposite; `disable` needs `confirm` = the name |
| `organizations` | `delete` | the organization | | **none**; `confirm` = the name |
| `cve_index` | `upload` | | `path` (a .gz file), `sha256` (optional) | delete it |
| `cve_index` | `delete` | | | **none**; `confirm` = `cve_index` |
| `collectors` | `register`, `delete`, `upgrade` | | `name`, `env_file` (a new path; gets `TOKEN=username:password`, mode 600; the key is in no result) | delete the collector |
| `collectors` | `delete` | the collector name, id or username | | **none**; `confirm` = the name |
| `endpoint_profiles` | `create` | | `name`, `command_sets` (UNIX), `custom_commands` (CLI profiles only; the dry run says which commands the organization has not approved) | delete it |
| `endpoint_profiles` | `update` | the CLI profile id or name | `command_sets`, `custom_commands` (each replaces the current list; CLI profiles only; every endpoint using the profile follows) | update back |
| `endpoint_profiles` | `delete` | the profile id or name | | **none**; `confirm` = the id |
| `performance` | `disable` | | `network_id` | set it back to enabled in Forward's performance settings (needs an SNMP credential) |
| `performance` | `upload` | | `network_id`, `devices` (name, vendor_os, time, cpu, memory, uptime_seconds, interfaces), `claimed`, `newest`; secret: the collector key in `secret_file` or `secret_env` | **none**; `confirm` = `upload`; refused while Forward's own polling is on |
| `api_tokens` | `delete` | the token name (this login's own) | | **none**; `confirm` = the name |
| `integrations` | `set` | `servicenow` | `instance_url`, `username`, `enabled`, `auto_create`, `auto_create_impact`, `auto_create_urgency`, `auto_update`; secret = the password | set back |
| `integrations` | `delete` | `servicenow` | | **none**; `confirm` = `servicenow` |
| `integrations` | `create` | `infoblox` | `name`, `ip_address`, `username`; secret = the password | delete it |
| `integrations` | `update` | `infoblox` | `id` (the instance), `name`, `username`; optional secret = a new password (the address cannot change) | update back |
| `integrations` | `delete` | `infoblox` | `id` | **none**; `confirm` = the id |
| `backups` | `settings` | | `enabled`, `backup_time`, `num_days_to_retain`, `include_snapshots` (internal storage) | update back |
| `backups` | `s3_storage` | | `access_key`, `bucket_name`, `service_endpoint`, `disable_ssl_validation`, `certificate`, `write_only`, `disable_checksum_validation`; secret = the S3 secret key | update back (re-enter the key) |
| `backups` | `trigger` | | `name`, `include_snapshots` | **none**; `confirm` = `backup` |
| `backups` | `cancel` | | | **none**; `confirm` = `cancel` |
| `backups` | `delete` | the numeric backup id | | **none**; `confirm` = the id |

Detail: `reference/areas.md`.

## Read before applying

### Limits

Backups need the system administrator role (Forward answers 403 otherwise) and exist only on Kubernetes deployments (elsewhere the result says the deployment does not serve the route). A trigger does not wait. Restore is not here; Rapid7 sources are in `edit-source` (they belong to a network); an uploaded CVE index is applied in the background and not waited for; licensing, SAML and organizations are for a system or platform administrator; a token cannot be created here because its secret would be returned; a trigger starts the backup and does not wait. Deleting an access label widens the access of every group that used it.

A webhook's credential and template are set by `update`, not by `create` (webhook schemas are unpublished by Forward). A certificate is not trusted by collectors until `apply` pushes it, and a push does not wait for the collectors, so completion is not proven.
