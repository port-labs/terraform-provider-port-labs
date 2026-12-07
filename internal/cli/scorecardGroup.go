package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type scorecardGroupErrorResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message"`
	Details struct {
		Blueprints []string `json:"blueprints"`
	} `json:"details"`
}

func scorecardGroupRequestError(operation string, body []byte) error {
	var er scorecardGroupErrorResponse
	if err := json.Unmarshal(body, &er); err == nil && er.Message != "" {
		msg := er.Message
		if er.Error == "missing_permissions" && len(er.Details.Blueprints) > 0 {
			msg += fmt.Sprintf(
				" Grant `create:blueprints` or per-blueprint `update:blueprints` scope for: %s",
				strings.Join(er.Details.Blueprints, ", "),
			)
		}
		return fmt.Errorf("failed to %s scorecard group: %s", operation, msg)
	}
	return fmt.Errorf("failed to %s scorecard group, got: %s", operation, string(body))
}

const FeatureFlagScorecardGroups = "SCORECARD_GROUPS"

func (c *PortClient) ReadScorecardGroup(ctx context.Context, identifier string) (*ScorecardGroup, int, error) {
	pb := &PortBody{}
	url := "v1/scorecard-groups/{scorecard_group_identifier}"
	resp, err := c.Client.R().
		SetContext(ctx).
		SetHeader("Accept", "application/json").
		SetResult(pb).
		SetPathParam("scorecard_group_identifier", identifier).
		Get(url)
	if err != nil {
		return nil, resp.StatusCode(), err
	}
	if !pb.OK {
		return nil, resp.StatusCode(), fmt.Errorf("failed to read scorecard group, got: %s", resp.Body())
	}
	return &pb.ScorecardGroup, resp.StatusCode(), nil
}

func (c *PortClient) CreateScorecardGroup(ctx context.Context, scorecardGroup *ScorecardGroup) (*ScorecardGroup, error) {
	url := "v1/scorecard-groups"
	resp, err := c.Client.R().
		SetBody(scorecardGroup).
		SetContext(ctx).
		Post(url)
	if err != nil {
		return nil, err
	}
	var pb PortBody
	err = json.Unmarshal(resp.Body(), &pb)
	if err != nil {
		return nil, err
	}
	if !pb.OK {
		return nil, scorecardGroupRequestError("create", resp.Body())
	}
	if pb.ScorecardGroup.Identifier == "" {
		created, statusCode, err := c.ReadScorecardGroup(ctx, scorecardGroup.Identifier)
		if err != nil {
			if statusCode == 404 {
				return nil, fmt.Errorf("failed to create scorecard group: API returned success but scorecard group was not found")
			}
			return nil, fmt.Errorf("failed to read scorecard group after create: %w", err)
		}
		return created, nil
	}
	return &pb.ScorecardGroup, nil
}

func (c *PortClient) CreateScorecardGroupFromScorecard(ctx context.Context, scorecardIdentifier string, scorecardGroup *ScorecardGroup) (*ScorecardGroup, error) {
	url := "v1/scorecard-groups/from-scorecard/{scorecard_identifier}"
	resp, err := c.Client.R().
		SetBody(scorecardGroup).
		SetContext(ctx).
		SetPathParam("scorecard_identifier", scorecardIdentifier).
		Post(url)
	if err != nil {
		return nil, err
	}
	var pb PortBody
	err = json.Unmarshal(resp.Body(), &pb)
	if err != nil {
		return nil, err
	}
	if !pb.OK {
		return nil, scorecardGroupRequestError(fmt.Sprintf("create from scorecard %q", scorecardIdentifier), resp.Body())
	}
	if pb.ScorecardGroup.Identifier == "" {
		created, statusCode, err := c.ReadScorecardGroup(ctx, scorecardGroup.Identifier)
		if err != nil {
			if statusCode == 404 {
				return nil, fmt.Errorf("failed to create scorecard group from scorecard %q: API returned success but scorecard group was not found", scorecardIdentifier)
			}
			return nil, fmt.Errorf("failed to read scorecard group after create from scorecard: %w", err)
		}
		return created, nil
	}
	return &pb.ScorecardGroup, nil
}

func (c *PortClient) UpdateScorecardGroup(ctx context.Context, identifier string, scorecardGroup *ScorecardGroup) (*ScorecardGroup, error) {
	url := "v1/scorecard-groups/{scorecard_group_identifier}"
	resp, err := c.Client.R().
		SetBody(scorecardGroup).
		SetContext(ctx).
		SetPathParam("scorecard_group_identifier", identifier).
		Put(url)
	if err != nil {
		return nil, err
	}
	var pb PortBody
	err = json.Unmarshal(resp.Body(), &pb)
	if err != nil {
		return nil, err
	}
	if !pb.OK {
		return nil, scorecardGroupRequestError("update", resp.Body())
	}
	if pb.ScorecardGroup.Identifier == "" {
		return nil, nil
	}
	return &pb.ScorecardGroup, nil
}

func (c *PortClient) EnableScorecardGroups(ctx context.Context) error {
	url := "v1/scorecards/enable-groups"
	resp, err := c.Client.R().
		SetContext(ctx).
		Post(url)
	if err != nil {
		return err
	}
	var pb PortBody
	if err := json.Unmarshal(resp.Body(), &pb); err != nil {
		return err
	}
	if !pb.OK {
		return fmt.Errorf("failed to enable scorecard groups, got: %s", resp.Body())
	}
	c.featureFlags = nil
	return nil
}

func (c *PortClient) DeleteScorecardGroup(ctx context.Context, identifier string) error {
	url := "v1/scorecard-groups/{scorecard_group_identifier}"
	resp, err := c.Client.R().
		SetContext(ctx).
		SetHeader("Accept", "application/json").
		SetPathParam("scorecard_group_identifier", identifier).
		Delete(url)
	if err != nil {
		return err
	}
	if resp.StatusCode() == 404 {
		return nil
	}
	var pb PortBodyDelete
	err = json.Unmarshal(resp.Body(), &pb)
	if err != nil {
		return err
	}
	if !pb.Ok {
		return scorecardGroupRequestError("delete", resp.Body())
	}
	return nil
}
