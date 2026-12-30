package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newSystemOneJSONContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
	return ctx
}

func TestGetAndValidateSystemOneRequest(t *testing.T) {
	body := `{"model":"jev-1.14.0","state":{"ticket":"ticket text"},"questions":{"urgent":{"type":"noul","instructions":{"prompt":"Should this be escalated immediately?"},"criteria":{"required":true}}}}`
	ctx := newSystemOneJSONContext(t, body)

	request, err := GetAndValidateRequest(ctx, types.RelayFormatOpenAI)

	require.NoError(t, err)
	systemOneRequest, ok := request.(*dto.SystemOneRequest)
	require.True(t, ok)
	require.Equal(t, "jev-1.14.0", systemOneRequest.Model)
	meta := systemOneRequest.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, `"ticket":"ticket text"`)
	require.Contains(t, meta.CombineText, "urgent")
	require.Contains(t, meta.CombineText, `"prompt":"Should this be escalated immediately?"`)
	require.Contains(t, meta.CombineText, `"required":true`)

	storage, err := common.GetBodyStorage(ctx)
	require.NoError(t, err)
	bodyAfterParse, err := storage.Bytes()
	require.NoError(t, err)
	require.JSONEq(t, body, string(bodyAfterParse))
}

func TestGetAndValidateSystemOneRequestRequiresModel(t *testing.T) {
	ctx := newSystemOneJSONContext(t, `{"state":"ticket"}`)

	request, err := GetAndValidateRequest(ctx, types.RelayFormatOpenAI)

	require.Nil(t, request)
	require.EqualError(t, err, "model is required")
}
