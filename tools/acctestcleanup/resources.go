package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type resource struct {
	identifier string
	createdAt  *time.Time
}

type resourceType struct {
	name   string
	list   func(ctx context.Context) ([]resource, error)
	delete func(ctx context.Context, identifier string) error
	// newestFirst deletes nested resources before the ones that contain them.
	newestFirst bool
}

// resourceTypes returns every type that the acceptance tests create, in deletion order.
// Blueprints are first because they slow the organization down, and because Port deletes
// their actions, scorecards and pages with them.
func (p *portAPI) resourceTypes(opts options) []resourceType {
	return []resourceType{
		{
			name: "blueprint",
			list: p.lister("/v1/blueprints", "blueprints", "identifier"),
			delete: func(ctx context.Context, identifier string) error {
				err := p.delete(ctx, "/v1/blueprints/"+identifier)
				if hasDependents(err) {
					return p.deleteBlueprintWithEntities(ctx, identifier, opts.pollInterval, opts.entityDeleteTimeout)
				}
				return err
			},
		},
		{
			name:   "integration",
			list:   p.lister("/v1/integration", "integrations", "installationId"),
			delete: p.deleter("/v1/integration/"),
		},
		{
			name:   "action",
			list:   p.lister("/v1/actions", "actions", "identifier"),
			delete: p.deleter("/v1/actions/"),
		},
		{
			// The list of workflows has no creation dates, but their entities do.
			name:   "workflow",
			list:   p.entityLister("_workflow"),
			delete: p.deleter("/v1/workflows/"),
		},
		{
			// The list of scorecard groups leaves out the groups whose blueprints are gone.
			name:   "scorecard group",
			list:   p.entityLister("_scorecard_group"),
			delete: p.deleter("/v1/scorecard-groups/"),
		},
		{
			name:   "webhook",
			list:   p.lister("/v1/webhooks", "integrations", "identifier"),
			delete: p.deleter("/v1/webhooks/"),
		},
		{
			name:   "page",
			list:   p.lister("/v1/pages?compact=true", "pages", "identifier"),
			delete: p.deleter("/v1/pages/"),
		},
		{
			name:        "folder",
			list:        p.folders,
			delete:      p.deleteEmptyFolder,
			newestFirst: true,
		},
		{
			name:   "team",
			list:   p.lister("/v1/teams?fields=name&fields=createdAt", "teams", "name"),
			delete: p.deleter("/v1/teams/"),
		},
		{
			name:   "secret",
			list:   p.lister("/v1/organization/secrets", "secrets", "secretName"),
			delete: p.deleter("/v1/organization/secrets/"),
		},
	}
}

func (p *portAPI) lister(path, key, identifierField string) func(context.Context) ([]resource, error) {
	return func(ctx context.Context) ([]resource, error) {
		var body map[string]json.RawMessage
		if err := p.call(ctx, http.MethodGet, path, &body); err != nil {
			return nil, err
		}
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(body[key], &items); err != nil || items == nil {
			return nil, fmt.Errorf("the response has no valid %s", key)
		}
		resources := make([]resource, len(items))
		for i, item := range items {
			if err := unmarshalField(item, identifierField, &resources[i].identifier); err != nil {
				return nil, err
			}
			if err := unmarshalField(item, "createdAt", &resources[i].createdAt); err != nil {
				return nil, err
			}
		}
		return resources, nil
	}
}

func unmarshalField(item map[string]json.RawMessage, field string, value any) error {
	raw, ok := item[field]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, value); err != nil {
		return fmt.Errorf("the response has an invalid %s", field)
	}
	return nil
}

// entityLister lists the entities of a system blueprint, which Port adds to an organization
// only when it is first needed.
func (p *portAPI) entityLister(blueprint string) func(context.Context) ([]resource, error) {
	list := p.lister("/v1/blueprints/"+blueprint+"/entities?exclude_calculated_properties=true", "entities", "identifier")
	return func(ctx context.Context) ([]resource, error) {
		entities, err := list(ctx)
		if hasStatus(err, http.StatusNotFound) {
			return nil, nil
		}
		return entities, err
	}
}

func (p *portAPI) deleter(path string) func(context.Context, string) error {
	return func(ctx context.Context, identifier string) error {
		return p.delete(ctx, path+identifier)
	}
}

type sidebarItem struct {
	Identifier  string
	SidebarType string
	Parent      string
	CreatedAt   *time.Time
}

func (p *portAPI) sidebarItems(ctx context.Context) ([]sidebarItem, error) {
	var body struct{ Sidebar struct{ Items []sidebarItem } }
	if err := p.call(ctx, http.MethodGet, "/v1/sidebars/catalog", &body); err != nil {
		return nil, err
	}
	if body.Sidebar.Items == nil {
		return nil, fmt.Errorf("the response has no sidebar items")
	}
	return body.Sidebar.Items, nil
}

func (p *portAPI) folders(ctx context.Context) ([]resource, error) {
	items, err := p.sidebarItems(ctx)
	if err != nil {
		return nil, err
	}
	var folders []resource
	for _, item := range items {
		if item.SidebarType == "folder" {
			folders = append(folders, resource{identifier: item.Identifier, createdAt: item.CreatedAt})
		}
	}
	return folders, nil
}

// deleteEmptyFolder reads the sidebar before each deletion, because Port deletes a folder with
// all the pages and folders in it.
func (p *portAPI) deleteEmptyFolder(ctx context.Context, identifier string) error {
	items, err := p.sidebarItems(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Parent == identifier {
			return fmt.Errorf("it still contains %s", oneLine(item.Identifier))
		}
	}
	return p.delete(ctx, "/v1/sidebars/catalog/folders/"+identifier)
}
