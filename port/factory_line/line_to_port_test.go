package factory_line

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/require"
)

func TestExecutorSettingsFactoryAI(t *testing.T) {
	stage := StageModel{
		Executor: types.StringValue("factory_ai_managed_agent"),
		FactoryAI: &FactoryAIExecutorSettingsModel{
			EnvironmentID:   types.StringValue("env-123"),
			Model:           types.StringValue("droid-v2"),
			ReasoningEffort: types.StringValue("medium"),
		},
	}
	raw, err := executorSettingsFromStage(stage)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Equal(t, "env-123", body["environment_id"])
	require.Equal(t, "droid-v2", body["model"])
	require.Equal(t, "medium", body["reasoning_effort"])
}

func TestExecutorSettingsCursor(t *testing.T) {
	stage := StageModel{
		Executor: types.StringValue("cursor_managed_agent"),
		Cursor: &CursorExecutorSettingsModel{
			Repository:        types.StringValue("https://github.com/org/repo"),
			Ref:               types.StringValue("main"),
			Model:             types.StringValue("claude-sonnet"),
			AutoCreatePR:      types.BoolValue(true),
			ExecutionIdentity: types.StringValue(`{"type":"service_account","identifier":"bot@serviceaccounts.getport.io"}`),
			Session:           types.StringValue(`{"branch":"main"}`),
		},
	}
	raw, err := executorSettingsFromStage(stage)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Equal(t, "https://github.com/org/repo", body["repository"])
	require.Equal(t, "main", body["ref"])
	require.Equal(t, "claude-sonnet", body["model"])
	require.Equal(t, true, body["autoCreatePr"])
	require.Equal(t, map[string]any{"type": "service_account", "identifier": "bot@serviceaccounts.getport.io"}, body["execution_identity"])
	require.Equal(t, map[string]any{"branch": "main"}, body["session"])
}

func TestSpendLimitsToAPI(t *testing.T) {
	state := FactoryLineModel{
		LineMonthlySpendLimitUsd: types.Int64Value(50),
		WorkItemSpendLimitUsd:    types.Int64Value(5),
		LimitMode:                types.StringValue("hold_new"),
		Stages: []StageModel{
			{
				Identifier:    types.StringValue("spec"),
				Executor:      types.StringValue("none"),
				MaxTries:      types.Int64Value(3),
				AllowTakeOver: types.BoolValue(true),
				SpendLimitUsd: types.Int64Value(3),
			},
		},
	}
	line, err := modelToCreateLine(context.Background(), &state)
	require.NoError(t, err)
	require.NotNil(t, line.LineMonthlySpendLimitUsd)
	require.Equal(t, 50, *line.LineMonthlySpendLimitUsd)
	require.NotNil(t, line.WorkItemSpendLimitUsd)
	require.Equal(t, 5, *line.WorkItemSpendLimitUsd)
	require.NotNil(t, line.LimitMode)
	require.Equal(t, "hold_new", *line.LimitMode)
	require.Equal(t, json.RawMessage("3"), line.Stages[0].SpendLimitUsd)

	change, err := modelToLineChange(context.Background(), &state)
	require.NoError(t, err)
	require.Equal(t, json.RawMessage("50"), change.LineMonthlySpendLimitUsd)
	require.Equal(t, json.RawMessage("5"), change.WorkItemSpendLimitUsd)
	require.Equal(t, json.RawMessage(`"hold_new"`), change.LimitMode)
}

func TestExecutorSettingsSandboxAgent(t *testing.T) {
	stage := StageModel{
		Executor: types.StringValue("sandbox_agent"),
		SandboxAgent: &SandboxAgentExecutorSettingsModel{
			AgentID:        types.StringValue("port_sandbox_agent:reviewer"),
			Repository:     types.StringValue("https://github.com/acme/api"),
			Ref:            types.StringValue("main"),
			GitAccessToken: types.StringValue("GITHUB_TOKEN"),
		},
	}
	raw, err := executorSettingsFromStage(stage)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Equal(t, "port_sandbox_agent:reviewer", body["agent_id"])
	require.Equal(t, "https://github.com/acme/api", body["repository"])
	require.Equal(t, "main", body["ref"])
	require.Equal(t, "GITHUB_TOKEN", body["git_access_token"])
}

func TestExecutorSettingsGitHubCI(t *testing.T) {
	stage := StageModel{
		Executor: types.StringValue("github_ci_managed_agent"),
		GitHubCI: &GitHubCIExecutorSettingsModel{
			AgentID:           types.StringValue("my-github-ci-agent"),
			Repository:        types.StringValue("https://github.com/acme/api"),
			InstallationID:    types.StringValue("gh-install-1"),
			ExecutionIdentity: types.StringValue(`{"type":"service_account","identifier":"bot@serviceaccounts.getport.io"}`),
		},
	}
	raw, err := executorSettingsFromStage(stage)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Equal(t, "my-github-ci-agent", body["agent_id"])
	require.Equal(t, "https://github.com/acme/api", body["repository"])
	require.Equal(t, "gh-install-1", body["installation_id"])
	require.Equal(t, map[string]any{"type": "service_account", "identifier": "bot@serviceaccounts.getport.io"}, body["execution_identity"])
}

func TestExecutorSettingsCustomWorkflowSubworkflow(t *testing.T) {
	stage := StageModel{
		Executor: types.StringValue("custom_workflow"),
		CustomWorkflow: &CustomWorkflowExecutorSettingsModel{
			Workflow: types.StringValue("my-workflow"),
			Mode:     types.StringValue("subworkflow"),
		},
	}
	raw, err := executorSettingsFromStage(stage)
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Equal(t, "my-workflow", body["workflow"])
	require.Equal(t, "subworkflow", body["mode"])
}
