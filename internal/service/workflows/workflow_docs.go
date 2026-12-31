// SPDX-License-Identifier: MPL-2.0

package workflows

const workflowListResourceDescription = "Lists Port workflows. One unpaginated request returns every workflow; set `include_resource` to also read the full configuration of each workflow. " +
	"The display name of a result is the workflow title, or its identifier when it has none. " +
	"With `include_resource`, nodes are ordered by `identifier` and connections by source, target and outlet."
