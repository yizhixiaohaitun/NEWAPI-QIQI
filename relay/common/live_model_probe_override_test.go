package common

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiveModelProbeOverrideNetInputChange(t *testing.T) {
	for _, tt := range []struct {
		name, input, override, want string
		channelType                 int
		uncertain                   bool
	}{
		{
			name:      "Claude system blocks from legacy override",
			input:     `{"messages":[{"role":"user","content":"hello"}],"system":"original system"}`,
			override:  `{"system":[{"type":"text","text":"business instruction"}]}`,
			want:      `{"messages":[{"role":"user","content":"hello"}],"system":[{"type":"text","text":"business instruction"}]}`,
			uncertain: true,
		},
		{
			name:      "Gemini negative index and wildcard",
			input:     `{"contents":[{"parts":[{"text":"first"}]},{"parts":[{"text":" A "},{"text":" B "}]}]}`,
			override:  `{"operations":[{"mode":"trim_space","path":"contents.-1.parts.*.text"}]}`,
			want:      `{"contents":[{"parts":[{"text":"first"}]},{"parts":[{"text":"A"},{"text":"B"}]}]}`,
			uncertain: true,
		},
		{
			name:      "Gemini snake case system instruction",
			input:     `{"contents":[{"parts":[{"text":"hello"}]}]}`,
			override:  `{"system_instruction":{"parts":[{"text":"new instruction"}]}}`,
			want:      `{"contents":[{"parts":[{"text":"hello"}]}],"system_instruction":{"parts":[{"text":"new instruction"}]}}`,
			uncertain: true,
		},
		{
			name:      "Gemini schema within mixed config",
			input:     `{"contents":[{"parts":[{"text":"hello"}]}],"generationConfig":{"temperature":0.1}}`,
			override:  `{"generationConfig":{"temperature":0.2,"responseSchema":{"type":"STRING"}}}`,
			want:      `{"contents":[{"parts":[{"text":"hello"}]}],"generationConfig":{"temperature":0.2,"responseSchema":{"type":"STRING"}}}`,
			uncertain: true,
		},
		{
			name:     "Gemini sampling within mixed config",
			input:    `{"generationConfig":{"temperature":0.1,"responseSchema":{"type":"STRING"}}}`,
			override: `{"generationConfig":{"temperature":0.2,"maxOutputTokens":64,"responseSchema":{"type":"STRING"}}}`,
			want:     `{"generationConfig":{"temperature":0.2,"maxOutputTokens":64,"responseSchema":{"type":"STRING"}}}`,
		},
		{
			name:      "Responses server-side history",
			input:     `{"input":"hello"}`,
			override:  `{"operations":[{"mode":"set","path":"previous_response_id","value":"resp_local"}]}`,
			want:      `{"input":"hello","previous_response_id":"resp_local"}`,
			uncertain: true,
		},
		{
			name:      "search enabled without visible tools",
			input:     `{"messages":[{"content":"hello"}]}`,
			override:  `{"search_parameters":{"mode":"auto"}}`,
			want:      `{"messages":[{"content":"hello"}],"search_parameters":{"mode":"auto"}}`,
			uncertain: true,
		},
		{
			name:     "search disabled explicitly and no tools declared",
			input:    `{"messages":[{"content":"hello"}]}`,
			override: `{"enable_search":false,"search_parameters":{"mode":"off"},"tools":[]}`,
			want:     `{"messages":[{"content":"hello"}],"enable_search":false,"search_parameters":{"mode":"off"},"tools":[]}`,
		},
		{
			name:     "Gemini-compatible thinking settings do not change cached content",
			input:    `{"messages":[{"content":"hello"}],"extra_body":{"google":{"thinking_config":{"thinking_budget":128}}}}`,
			override: `{"extra_body":{"google":{"thinking_config":{"thinking_budget":256}}}}`,
			want:     `{"messages":[{"content":"hello"}],"extra_body":{"google":{"thinking_config":{"thinking_budget":256}}}}`,
		},
		{
			name:      "Gemini-compatible cache changed within mixed extra body",
			input:     `{"messages":[{"content":"hello"}],"extra_body":{"google":{"thinking_config":{"thinking_budget":128}}}}`,
			override:  `{"extra_body":{"google":{"cached_content":"cachedContents/local","thinking_config":{"thinking_budget":128}}}}`,
			want:      `{"messages":[{"content":"hello"}],"extra_body":{"google":{"cached_content":"cachedContents/local","thinking_config":{"thinking_budget":128}}}}`,
			uncertain: true,
		},
		{
			name:        "OpenRouter disabled web plus unrelated plugin",
			channelType: constant.ChannelTypeOpenRouter,
			input:       `{"messages":[{"content":"hello"}]}`,
			override:    `{"plugins":[{"id":"web","enabled":false},{"id":"moderation"}]}`,
			want:        `{"messages":[{"content":"hello"}],"plugins":[{"id":"web","enabled":false},{"id":"moderation"}]}`,
		},
		{
			name:        "OpenRouter model alias enables web search",
			channelType: constant.ChannelTypeOpenRouter,
			input:       `{"model":"local/model","messages":[{"content":"hello"}]}`,
			override:    `{"model":"local/model:online"}`,
			want:        `{"model":"local/model:online","messages":[{"content":"hello"}]}`,
			uncertain:   true,
		},
		{
			name:      "move removes completion prompt",
			input:     `{"prompt":"hello"}`,
			override:  `{"operations":[{"mode":"move","from":"prompt","to":"metadata.prompt"}]}`,
			want:      `{"metadata":{"prompt":"hello"}}`,
			uncertain: true,
		},
		{
			name:     "copy only reads input",
			input:    `{"input":"hello"}`,
			override: `{"operations":[{"mode":"copy","from":"input","to":"metadata.input"}]}`,
			want:     `{"input":"hello","metadata":{"input":"hello"}}`,
		},
		{
			name:     "keep origin skips write to instructions",
			input:    `{"instructions":"keep"}`,
			override: `{"operations":[{"mode":"set","path":"instructions","keep_origin":true,"value":"not used"}]}`,
			want:     `{"instructions":"keep"}`,
		},
		{
			name:     "mixed legacy and operations restore input",
			input:    `{"instructions":"original"}`,
			override: `{"instructions":"transient","operations":[{"mode":"set","path":"instructions","value":"original"}]}`,
			want:     `{"instructions":"original"}`,
		},
		{
			name:     "re-encoding the same messages is not a change",
			input:    `{"messages":[ {"role":"user","content":"\u0068ello"} ]}`,
			override: `{"messages":[{"content":"hello","role":"user"}]}`,
			want:     `{"messages":[{"content":"hello","role":"user"}]}`,
		},
		{
			name:     "legacy literal key does not overwrite a nested message",
			input:    `{"messages":[{"role":"user","content":"hello"}]}`,
			override: `{"messages.0.content":"literal field"}`,
			want:     `{"messages":[{"role":"user","content":"hello"}],"messages.0.content":"literal field"}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var override map[string]any
			require.NoError(t, common.Unmarshal([]byte(tt.override), &override))
			base := &LiveModelProbeEstimate{Tokens: 10}
			probe := &LiveModelProbeAttempt{Expected: base.Tokens, EnforceEnabled: true}
			info := &RelayInfo{
				ChannelMeta:            &ChannelMeta{ChannelType: tt.channelType, ParamOverride: override},
				LiveModelProbeEstimate: base,
				LiveModelProbe:         probe,
			}
			out, err := ApplyParamOverrideWithRelayInfo([]byte(tt.input), info)
			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(out))
			assert.Equal(t, tt.uncertain, probe.Uncertain)
			assert.Equal(t, !tt.uncertain, probe.CanEnforce())
			assert.Equal(t, 10, probe.Expected, "preserve the estimate as alert evidence")
			assert.Equal(t, LiveModelProbeEstimate{Tokens: 10}, *base, "the next attempt must start with the unmodified shared estimate")
		})
	}
}

func TestLiveModelProbeOverrideSyncFieldsFromHeader(t *testing.T) {
	var override map[string]any
	require.NoError(t, common.Unmarshal([]byte(`{"operations":[{"mode":"sync_fields","from":"header:X-Instruction","to":"body:instructions"}]}`), &override))
	info := &RelayInfo{
		ChannelMeta:    &ChannelMeta{ParamOverride: override},
		RequestHeaders: map[string]string{"X-Instruction": "channel instruction"},
		LiveModelProbe: &LiveModelProbeAttempt{Expected: 10, EnforceEnabled: true},
	}
	out, err := ApplyParamOverrideWithRelayInfo([]byte(`{"input":"hello"}`), info)
	require.NoError(t, err)
	assert.JSONEq(t, `{"input":"hello","instructions":"channel instruction"}`, string(out))
	assert.True(t, info.LiveModelProbe.Uncertain)
}
