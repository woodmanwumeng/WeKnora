package openaicompletions

import (
	"testing"

	"github.com/Tencent/WeKnora/internal/models/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNonLeadingSystemMessagesDowngradedToUser(t *testing.T) {
	c := newClient(t, nil)
	msgs := []api.Message{
		{Role: "system", Content: "Leading policy"},
		{Role: "user", Content: "First question"},
		{Role: "assistant", Content: "Draft answer"},
		{Role: "system", Content: "[Runtime state: intermediate draft]"},
		{Role: "user", Content: "Follow-up"},
	}
	got := bodyJSON(t, c, msgs, &api.Options{
		RuntimeNotice: `<runtime_event>{"type":"final_synthesis"}</runtime_event>`,
	}, true)

	wireMsgs, ok := got["messages"].([]any)
	require.True(t, ok)
	require.Len(t, wireMsgs, 6)

	assert.Equal(t, "system", wireMsgs[0].(map[string]any)["role"])
	assert.Equal(t, "user", wireMsgs[1].(map[string]any)["role"])
	assert.Equal(t, "assistant", wireMsgs[2].(map[string]any)["role"])
	assert.Equal(t, "user", wireMsgs[3].(map[string]any)["role"])
	assert.Equal(t, "[Runtime state: intermediate draft]", wireMsgs[3].(map[string]any)["content"])
	assert.Equal(t, "user", wireMsgs[4].(map[string]any)["role"])
	assert.Equal(t, "user", wireMsgs[5].(map[string]any)["role"])
	assert.Contains(t, wireMsgs[5].(map[string]any)["content"], "final_synthesis")
}

func TestDeveloperRolePreservedForReasoningEndpoints(t *testing.T) {
	c := newClient(t, func(cfg *Config) {
		cfg.Reasoning = true
		cfg.Settings.SupportsDeveloperRole = true
	})
	msgs := []api.Message{
		{Role: "system", Content: "Leading policy"},
		{Role: "user", Content: "Question"},
		{Role: "system", Content: "Mid instruction"},
	}
	got := bodyJSON(t, c, msgs, &api.Options{
		RuntimeNotice: "Retry notice",
	}, true)

	wireMsgs := got["messages"].([]any)
	require.Len(t, wireMsgs, 4)
	assert.Equal(t, "developer", wireMsgs[0].(map[string]any)["role"])
	assert.Equal(t, "user", wireMsgs[1].(map[string]any)["role"])
	assert.Equal(t, "developer", wireMsgs[2].(map[string]any)["role"])
	assert.Equal(t, "developer", wireMsgs[3].(map[string]any)["role"])
}
