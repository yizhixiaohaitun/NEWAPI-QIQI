package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesPersistentValidation(t *testing.T) {
	const base = `{"model":"gpt-6.3-astra","input":"plan","tools":[{"type":"clock"}],"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}`
	for _, tc := range []struct{ name, from, to, wantError string }{
		{"nonstandard duration", `"24h"`, `"1h"`, "24h"},
		{"missing duration", `"deadline":"24h"`, ``, "24h"},
		{"function named clock", `"type":"clock"`, `"type":"function","name":"clock"`, "clock"},
		{"hosted multi-agent", `{"type":"clock"}`, `{"type":"clock"},{"type":"multi_agent"}`, "multi-agent"},
		{"ordinary function", `{"type":"clock"}`, `{"type":"clock"},{"type":"function","name":"multi_agent"}`, ""},
		{"explicit effort", `"experimental":`, `"effort":"max","experimental":`, "effort"},
		{"truncation", `"input":`, `"truncation":"auto","input":`, "truncation"},
		{"conversation", `"input":`, `"conversation":"conv_1","input":`, "conversation"},
		{"null effort", `"experimental":`, `"effort":null,"experimental":`, ""},
		{"ordinary effort", `"experimental":{"persistent":{"deadline":"24h"}}`, `"effort":"high"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(base, tc.from, tc.to, 1)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			defer common.CleanupBodyStorage(c)
			_, err := GetAndValidateResponsesRequest(c)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				var clientErr *types.NewAPIError
				require.ErrorAs(t, err, &clientErr)
				assert.Equal(t, http.StatusBadRequest, clientErr.StatusCode)
				assert.True(t, types.IsSkipRetryError(clientErr))
			} else {
				require.NoError(t, err)
			}
		})
	}
}
