## 3.0.0 (Unreleased)

See [Upgrading to version 3.0.0](docs/guides/3.0-upgrade.md) for every change by resource, with
the configuration changes to make.

NOTES:

* This is a beta release of 3.0.0. It contains breaking changes compared with 2.x and may change before the final release. Use at your own risk, and pin the exact version (`3.0.0-beta.1`); version ranges such as `~> 3.0` never select a beta.

BREAKING CHANGES:

* resource/port_system_blueprint: Removed. The type stays registered only to fail with an error that names its replacement, `port_blueprint_extension`.
* Many resources no longer have a computed `id` attribute. Reference `identifier` (or the resource's own key) instead.
* resource/port_webhook: `enabled` is now Optional and Computed. When omitted, Port applies its own default, `true` (2.x defaulted it to `false`).
* resource/port_webhook: `security.secret` is replaced by the write-only `security.secret_wo` with `security.secret_wo_version`. The secret is no longer stored in state.
* Several resources now reject invalid values at plan time that 2.x accepted until apply. See the upgrade guide.

FEATURES:

* **New Resource:** `port_ai_skill`
* **New Resource:** `port_blueprint_extension`
* **New Resource:** `port_mcp_server`
* **New Resource:** `port_service_account`
* **New Data Source:** `port_search`
* **New List Resource:** `port_action`, `port_blueprint`, `port_entity`, `port_scorecard`, `port_team` and `port_workflow` (Terraform 1.14 or later)
* Data sources for the resources above, where the resource has an identifier to look up.
* Resource identity import (Terraform 1.12 or later) on resources that support it.
