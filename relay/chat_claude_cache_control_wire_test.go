package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatClaudeCacheControlWire(t *testing.T) {
	const model = "claude-cache-wire"
	const chatJSON = `{
		"model":"` + model + `", "max_tokens":128%s,
		"messages":[
			{"role":"system","content":[
				{"type":"text","text":"system prefix"%s},
				{"type":"text","text":"system suffix"}
			]},
			{"role":"user","content":[
				{"type":"text","text":"user prefix"},
				{"type":"text","text":"user question"%s},
				{"type":"text","text":"user suffix"}
			]}
		],
		"tools":[
			{"type":"function","function":{"name":"local_lookup","parameters":{"type":"object","properties":{},"required":[]}}%s},
			{"type":"function","function":{"name":"local_list","parameters":{"type":"object","properties":{},"required":[]}}}
		]
	}`
	const messagesJSON = `{
		"system":[
			{"type":"text","text":"system prefix"%s},
			{"type":"text","text":"system suffix"}
		],
		"messages":[{"role":"user","content":[
			{"type":"text","text":"user prefix"},
			{"type":"text","text":"user question"%s},
			{"type":"text","text":"user suffix"}
		]}],
		"tools":[
			{"name":"local_lookup","input_schema":{"type":"object","properties":{},"required":[]}%s},
			{"name":"local_list","input_schema":{"type":"object","properties":{},"required":[]}}
		]%s
	}`
	const cache5m = `,"cache_control":{"type":"ephemeral","ttl":"5m"}`
	const cache1h = `,"cache_control":{"type":"ephemeral","ttl":"1h"}`

	for _, tc := range []struct {
		name                     string
		root, system, user, tool string
	}{
		{name: "explicit_markers", root: cache5m, system: cache1h, user: cache5m, tool: cache1h},
		{name: "no_markers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(chatJSON, tc.root, tc.system, tc.user, tc.tool)
			wantBody := fmt.Sprintf(messagesJSON, tc.system, tc.user, tc.tool, tc.root)
			wire := captureChatClaudeCacheControlWire(t, model, body)
			var got, want map[string]any
			require.NoError(t, common.Unmarshal(wire, &got))
			require.NoError(t, common.UnmarshalJsonStr(wantBody, &want))

			if tc.root != "" {
				assert.Equal(t, want["cache_control"], got["cache_control"], "outbound root cache_control")
			} else {
				assert.NotContains(t, got, "cache_control", "no automatic marker on an unmarked request")
			}
			// Compare the arrays in order to catch misplaced markers and additions to unmarked neighbors.
			for _, field := range []string{"system", "messages", "tools"} {
				assert.Equal(t, want[field], got[field], "outbound %s", field)
			}
		})
	}
}

func captureChatClaudeCacheControlWire(t *testing.T, model, body string) []byte {
	t.Helper()
	const chatPath = "/v1/chat/completions"
	const messagesPath = "/v1/messages"
	type capture struct {
		method, path string
		body         []byte
		err          error
	}
	requests := make(chan capture, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wire, err := io.ReadAll(r.Body)
		select {
		case requests <- capture{method: r.Method, path: r.URL.Path, body: wire, err: err}:
		default:
			t.Error("unexpected second upstream request")
		}
		// Stop after upstream capture so the handler never enters quota settlement.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"local wire capture only"}}`)
	}))
	t.Cleanup(upstream.Close)

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	client := service.GetHttpClient()
	savedTransport, savedRedirect := client.Transport, client.CheckRedirect
	allowedAddr := upstream.Listener.Addr().String()
	var dialer net.Dialer
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != allowedAddr {
			return nil, fmt.Errorf("wire test only allows its loopback upstream, not %s", addr)
		}
		return dialer.DialContext(ctx, network, addr)
	}}
	client.Transport = transport
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	t.Cleanup(func() {
		client.Transport, client.CheckRedirect = savedTransport, savedRedirect
		transport.CloseIdleConnections()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, chatPath, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAdvancedCustom)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
			IncomingPath: chatPath,
			UpstreamPath: messagesPath,
			Converter:    relayconvert.ConverterOpenAIChatToClaudeMessages,
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeNone},
		}}},
	})
	parsed, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAI)
	require.NoError(t, err)
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, parsed, nil)
	require.NoError(t, err)
	result := TextHelper(c, info)
	require.NotNil(t, result, "expected the capture-only upstream response")
	require.Equal(t, http.StatusUnprocessableEntity, result.StatusCode, "%v", result)

	select {
	case req := <-requests:
		require.NoError(t, req.err)
		require.Equal(t, http.MethodPost, req.method)
		require.Equal(t, messagesPath, req.path)
		return req.body
	default:
		require.FailNow(t, "local upstream did not receive a request")
		return nil
	}
}
