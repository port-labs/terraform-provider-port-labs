# port_scorecard_group examples

Set `PORT_BETA_FEATURES_ENABLED=true` before running Terraform.

Creating a `port_scorecard_group` automatically enables scorecard groups for your Port organization when they are not already enabled. You do not need to call `POST /v1/scorecards/enable-groups` first. Your Port credentials need the `create:blueprints` scope.

See `migrate_from_scorecard/` for converting an existing standalone scorecard into a group with `convert_from_scorecard`.