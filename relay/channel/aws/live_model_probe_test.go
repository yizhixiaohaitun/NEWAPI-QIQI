package aws

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBedrockNovaLiveModelProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "amazon.nova-lite-v1:0"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"output":{"message":{"content":[{"text":"nova text"}]}},"usage":{"inputTokens":2000,"outputTokens":50,"totalTokens":2050}}`)
	}))
	defer server.Close()
	adaptor := &Adaptor{
		IsNova: true,
		AwsClient: bedrockruntime.New(bedrockruntime.Options{
			Region: "us-east-1", BaseEndpoint: aws.String(server.URL), HTTPClient: server.Client(),
			Credentials: credentials.NewStaticCredentialsProvider("test-key", "test-secret", ""),
		}),
		AwsReq: &bedrockruntime.InvokeModelInput{ModelId: aws.String(model), ContentType: aws.String("application/json"), Body: []byte(`{}`)},
	}

	for _, tc := range []struct {
		name    string
		enforce bool
	}{
		{name: "blocks before publishing JSON", enforce: true},
		{name: "alert only preserves provider usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			p := &relaycommon.LiveModelProbeAttempt{Expected: 100, ThresholdPercent: 30, MinDelta: 10, EnforceEnabled: tc.enforce, AlertEnabled: true}
			info := &relaycommon.RelayInfo{LiveModelProbe: p, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: model}}
			result, apiErr := adaptor.DoResponse(c, nil, info)
			if tc.enforce {
				require.NotNil(t, apiErr)
				require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
				require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				require.False(t, c.Writer.Written())
				require.Empty(t, w.Body.String())
				require.Equal(t, "blocked", p.Action)
				return
			}
			require.Nil(t, apiErr)
			require.Equal(t, "alert_only", p.Action)
			require.Equal(t, 2000, result.(*dto.Usage).PromptTokens)
			var public dto.OpenAITextResponse
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &public))
			require.Equal(t, 2000, public.Usage.PromptTokens)
			require.Equal(t, 2050, public.Usage.TotalTokens)
			require.Contains(t, w.Body.String(), "nova text")
		})
	}
}

func TestBedrockClaudeUsesSharedLiveModelProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "anthropic.claude-3-haiku-20240307-v1:0"
	const message = `{"id":"msg_test","type":"message","role":"assistant","model":"` + model + `","content":[],"usage":{"input_tokens":50,"cache_read_input_tokens":1950,"output_tokens":0}}`
	payload, err := common.Marshal(struct {
		Bytes []byte `json:"bytes"`
	}{Bytes: []byte(`{"type":"message_start","message":` + message + `}`)})
	require.NoError(t, err)
	var stream bytes.Buffer
	require.NoError(t, eventstream.NewEncoder().Encode(&stream, eventstream.Message{
		Headers: eventstream.Headers{
			{Name: ":message-type", Value: eventstream.StringValue("event")},
			{Name: ":event-type", Value: eventstream.StringValue("chunk")},
			{Name: ":content-type", Value: eventstream.StringValue("application/json")},
		},
		Payload: payload,
	}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/invoke-with-response-stream") {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			w.Header().Set("X-Amzn-Bedrock-Content-Type", "application/json")
			_, _ = w.Write(stream.Bytes())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, message)
	}))
	defer server.Close()
	client := bedrockruntime.New(bedrockruntime.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(server.URL), HTTPClient: server.Client(),
		Credentials: credentials.NewStaticCredentialsProvider("test-key", "test-secret", ""),
	})
	for _, tc := range []struct {
		name   string
		stream bool
		req    any
	}{
		{name: "InvokeModel", req: &bedrockruntime.InvokeModelInput{ModelId: aws.String(model), Body: []byte(`{}`)}},
		{name: "InvokeModelWithResponseStream", stream: true, req: &bedrockruntime.InvokeModelWithResponseStreamInput{ModelId: aws.String(model), Body: []byte(`{}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			p := &relaycommon.LiveModelProbeAttempt{Expected: 100, ThresholdPercent: 30, MinDelta: 10, EnforceEnabled: true}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, RelayFormat: types.RelayFormatClaude, LiveModelProbe: p, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: model}}
			adaptor := &Adaptor{AwsClient: client, AwsReq: tc.req}
			_, apiErr := adaptor.DoResponse(c, nil, info)
			require.NotNil(t, apiErr)
			require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
			require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			require.Equal(t, "blocked", p.Action)
			require.Equal(t, 2000, p.Actual) // Claude sends cache reads outside input_tokens.
			require.False(t, c.Writer.Written())
			require.Empty(t, w.Body.String())
		})
	}
}
