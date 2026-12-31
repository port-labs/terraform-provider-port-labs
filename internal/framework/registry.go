// SPDX-License-Identifier: MPL-2.0

package framework

import (
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Self-registration. Each resource and data source registers itself from an init()
// in its own file, so adding a surface never edits a shared file.
// Packages stay independent: two services cannot conflict on registration.
var (
	RegisteredResources   = map[string]func() resource.Resource{}
	RegisteredDataSources = map[string]func() datasource.DataSource{}

	// RegisteredListResources holds list resources (Terraform `list` blocks, terraform query).
	RegisteredListResources = map[string]func() list.ListResource{}
)

// RegisterResource registers a resource factory under its Terraform type name (e.g. "port_folder").
func RegisterResource(typeName string, factory func() resource.Resource) {
	if _, dup := RegisteredResources[typeName]; dup {
		panic(fmt.Sprintf("resource %q registered twice", typeName))
	}
	RegisteredResources[typeName] = factory
}

// RegisterDataSource registers a data source factory under its Terraform type name.
func RegisterDataSource(typeName string, factory func() datasource.DataSource) {
	if _, dup := RegisteredDataSources[typeName]; dup {
		panic(fmt.Sprintf("data source %q registered twice", typeName))
	}
	RegisteredDataSources[typeName] = factory
}

// RegisterListResource registers a list resource factory under its Terraform type name (e.g. "port_entity").
// A list resource shares its type name with the managed resource it lists.
func RegisterListResource(typeName string, factory func() list.ListResource) {
	if _, dup := RegisteredListResources[typeName]; dup {
		panic(fmt.Sprintf("list resource %q registered twice", typeName))
	}
	RegisteredListResources[typeName] = factory
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func ResourceFactories() []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(RegisteredResources))
	for _, k := range sortedKeys(RegisteredResources) {
		out = append(out, RegisteredResources[k])
	}
	return out
}

func DataSourceFactories() []func() datasource.DataSource {
	out := make([]func() datasource.DataSource, 0, len(RegisteredDataSources))
	for _, k := range sortedKeys(RegisteredDataSources) {
		out = append(out, RegisteredDataSources[k])
	}
	return out
}

func ListResourceFactories() []func() list.ListResource {
	out := make([]func() list.ListResource, 0, len(RegisteredListResources))
	for _, k := range sortedKeys(RegisteredListResources) {
		out = append(out, RegisteredListResources[k])
	}
	return out
}
