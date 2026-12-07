---
page_title: "Migrate a scorecard to a scorecard group"
subcategory: ""
description: |-
  Convert a port_scorecard into a port_scorecard_group without losing its identifier or rule results, and return a disbanded group to a standalone scorecard.
---

# Migrate a scorecard to a scorecard group

This guide shows how to convert a standalone scorecard that you manage with `port_scorecard` into a scorecard group that you manage with `port_scorecard_group`. It also shows what to do when Port disbands a group and the remaining scorecard becomes standalone again.

~> **Note:** `port_scorecard_group` is in beta. Set `PORT_BETA_FEATURES_ENABLED=true` before you run Terraform. Scorecard groups are also protected by the `SCORECARD_GROUPS` organization feature flag.

Your Port credentials need `create:blueprints` or per-blueprint `update:blueprints` for every catalog blueprint in the group. See [Catalog blueprint permissions](../resources/scorecard_group.md#catalog-blueprint-permissions) in the `port_scorecard_group` resource documentation.

## How the conversion works

When `convert_from_scorecard` is set, the provider creates the group with the [create a scorecard group from an existing scorecard](https://docs.port.io/api-reference/create-a-scorecard-group-from-an-existing-scorecard/) API instead of the regular create API. Port then:

- Keeps the identifier and rule results of the source scorecard, and updates it with the rules and filter that you set for its blueprint.
- Creates a scorecard for each other blueprint, with the identifier `{blueprint}_{group identifier}`.

`convert_from_scorecard` is used only on create. If you change or remove it later, Terraform updates the state only and shows a warning.

When you plan the create, the provider looks for the source scorecard on each blueprint of the group. If it does not find the scorecard on any of them, the plan fails. A group uses either `blueprints` and `rules` (shared rules mode) or `scorecards` (per-blueprint mode). Terraform rejects a configuration that sets both.

## Convert a scorecard into a group

1. Write the `port_scorecard_group` resource. Include the blueprint of the source scorecard in `blueprints` (shared rules mode) or as a key of `scorecards` (per-blueprint mode). Set `identifier` to the identifier of the source scorecard, and set `convert_from_scorecard` to the same value.

   ```hcl
   resource "port_scorecard_group" "readiness" {
     identifier             = "production-readiness"
     title                  = "Production Readiness"
     convert_from_scorecard = "production-readiness"
     blueprints = [
       port_blueprint.microservice.identifier,
       port_blueprint.database.identifier,
     ]
     rules = [{
       identifier = "has-author"
       title      = "Has Author"
       level      = "Gold"
       query = {
         combinator = "and"
         conditions = [jsonencode({
           property = "author"
           operator = "isNotEmpty"
         })]
       }
     }]
   }
   ```

2. Replace the old `port_scorecard` block with a `removed` block (Terraform 1.7 or later). Terraform then forgets the scorecard and does not delete it in Port:

   ```hcl
   removed {
     from = port_scorecard.readiness
     lifecycle {
       destroy = false
     }
   }
   ```

   With an earlier Terraform version, remove the `port_scorecard` block and run `terraform state rm port_scorecard.readiness` before the next step.

3. Run `terraform plan` and read the plan before you apply. The plan must show `port_scorecard.readiness will no longer be managed by Terraform, but will not be destroyed` and `port_scorecard_group.readiness will be created`.

   !> **WARNING:** If the plan shows `port_scorecard.readiness will be destroyed`, do not apply. Terraform deletes the scorecard in Port before the group can convert it. The group create then fails with `Scorecard with identifier ... was not found`, and the rule results of the scorecard are lost.

4. Run `terraform apply`.

5. Run `terraform plan`. The plan must show no changes. You can then delete the `removed` block.

Do not create the group without `convert_from_scorecard` when the standalone scorecard already exists. The regular create API does not keep the rule results of the existing scorecard.

If the group will only ever have one blueprint, keep the standalone `port_scorecard`. A scorecard group is useful when the same standard applies to two or more blueprints.

## Groups that shrink to one blueprint

When an update shrinks a group that has two or more blueprints to one blueprint, Port disbands the group (see [change a scorecard group](https://docs.port.io/api-reference/change-a-scorecard-group-and-related-scorecards/)). The remaining scorecard becomes a standalone scorecard and keeps its rules and results. A group that was created with one blueprint is not disbanded.

Port also deletes the group when you remove its last scorecard with the [remove a scorecard from a group](https://docs.port.io/api-reference/remove-a-scorecard-from-a-group/) API.

The provider handles a disband like this:

- `terraform plan` shows the warning "scorecard group will be disbanded" before you apply the change.
- `terraform apply` shows the warning "scorecard group was disbanded", with the import command for the remaining scorecard.
- The next refresh cannot find the group, so Terraform removes `port_scorecard_group` from the state.

## Return a disbanded group to a standalone scorecard

1. Remove the `port_scorecard_group` block from your configuration.

2. If the group is still in the state, remove it. Do not destroy it, because a destroy deletes all scorecards of the group:

   ```shell
   terraform state rm port_scorecard_group.readiness
   ```

3. Add a `port_scorecard` block that matches the remaining scorecard, and import it. The scorecard identifier is in the apply warning. It is the source scorecard identifier for a converted group, or `{blueprint}_{group identifier}` for other members:

   ```shell
   terraform import port_scorecard.readiness examples-sc-migration-svc:production-readiness
   ```

4. Run `terraform plan`. The plan must show no changes.
