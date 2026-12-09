package factory_line

import (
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
