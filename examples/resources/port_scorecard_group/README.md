# port_scorecard_group examples

Set `PORT_BETA_FEATURES_ENABLED=true` before running Terraform.

## Credentials

The Port credentials configured in the provider must be allowed to manage scorecard groups for every catalog blueprint referenced in `blueprints` or `scorecards`:

- `create:blueprints`, or
- per-blueprint `update:blueprints` for each blueprint identifier in the group.

The first scorecard group in an organization also requires `create:blueprints` for one-time scorecard-group provisioning.

See [manage scorecard groups](https://docs.port.io/governance/standards-and-compliance/manage-scorecard-groups) for API behavior and [Catalog blueprint permissions](https://registry.terraform.io/providers/port-labs/port-labs/latest/docs/resources/scorecard_group#catalog-blueprint-permissions) in the resource documentation.