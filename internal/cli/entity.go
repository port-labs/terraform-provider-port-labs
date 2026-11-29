package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/go-resty/resty/v2"
)

func (c *PortClient) ReadEntity(ctx context.Context, id string, blueprint string) (*Entity, int, error) {
	url := "v1/blueprints/{blueprint}/entities/{identifier}"
	resp, err := c.Client.R().
		SetHeader("Accept", "application/json").
		// we don't want to include those properties as they are calculated by the backend
		// and not part of the state, pulling them would cause a diff
		SetQueryParam("exclude_calculated_properties", "true").
		SetPathParam(("blueprint"), blueprint).
		SetPathParam("identifier", id).
		Get(url)
	if err != nil {
		return nil, resp.StatusCode(), err
	}
	var pb PortBody
	err = json.Unmarshal(resp.Body(), &pb)
	if err != nil {
		return nil, resp.StatusCode(), err
	}
	if !pb.OK {
		return nil, resp.StatusCode(), fmt.Errorf("failed to read entity, got: %s", resp.Body())
	}
	return &pb.Entity, resp.StatusCode(), nil
}

// EntityWriteOptions are query parameters sent when creating or updating an entity.
// RunID ties the change to an action or workflow run; NodeRunIdentifier scopes it to a
// workflow node run when RunID is a workflow run (`wfr_...`).
type EntityWriteOptions struct {
	RunID                        string
	NodeRunIdentifier            string
	CreateMissingRelatedEntities bool
}

func applyEntityWriteOptions(req *resty.Request, opts EntityWriteOptions) {
	if opts.RunID != "" {
		req.SetQueryParam("run_id", opts.RunID)
	}
	if opts.NodeRunIdentifier != "" {
		req.SetQueryParam("node_run_identifier", opts.NodeRunIdentifier)
	}
	if opts.CreateMissingRelatedEntities {
		req.SetQueryParam("create_missing_related_entities", "true")
	}
}

func (c *PortClient) CreateEntity(ctx context.Context, e *Entity, opts EntityWriteOptions) (*Entity, error) {
	url := "v1/blueprints/{blueprint}/entities"
	pb := &PortBody{}
	req := c.Client.R().
		SetBody(e).
		SetPathParam(("blueprint"), e.Blueprint).
		SetQueryParam("upsert", "true").
		SetResult(&pb)

	applyEntityWriteOptions(req, opts)

	resp, err := req.Post(url)

	if err != nil {
		return nil, err
	}

	if !pb.OK {
		return nil, fmt.Errorf("failed to create entity, got: %s", resp.Body())
	}
	return &pb.Entity, nil
}

func (c *PortClient) UpdateEntity(ctx context.Context, id string, blueprint string, e *Entity, opts EntityWriteOptions) (*Entity, error) {
	url := "v1/blueprints/{blueprint}/entities/{identifier}"
	pb := &PortBody{}
	req := c.Client.R().
		SetBody(e).
		SetPathParam(("blueprint"), e.Blueprint).
		SetPathParam("identifier", id).
		SetResult(&pb)

	applyEntityWriteOptions(req, opts)

	resp, err := req.Put(url)
	if err != nil {
		return nil, err
	}

	if !pb.OK {
		return nil, fmt.Errorf("failed to update entity, got: %s", resp.Body())
	}
	return &pb.Entity, nil
}

func (c *PortClient) DeleteEntity(ctx context.Context, id string, blueprint string) error {
	url := "v1/blueprints/{blueprint}/entities/{identifier}"
	pb := &PortBody{}
	resp, err := c.Client.R().
		SetHeader("Accept", "application/json").
		SetPathParam("blueprint", blueprint).
		SetPathParam("identifier", id).
		SetResult(pb).
		Delete(url)

	if err != nil {
		return err
	}

	if !pb.OK {
		return fmt.Errorf("failed to delete entity, got: %s", resp.Body())
	}
	return nil
}
