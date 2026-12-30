package relay

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type flushCountingWriter struct {
	gin.ResponseWriter
	flushes int
}

func (w *flushCountingWriter) Flush() {
	w.flushes++
	w.ResponseWriter.Flush()
}

type failAfterReader struct {
	remaining string
}

func (r *failAfterReader) Read(buffer []byte) (int, error) {
	if r.remaining == "" {
		return 0, errors.New("upstream body read failed")
	}
	n := copy(buffer, r.remaining)
	r.remaining = r.remaining[n:]
	return n, nil
}

func (r *failAfterReader) Close() error {
	return nil
}

func TestBuildSystemOneForwardBodyKeepsCustomFieldsAndMappedModel(t *testing.T) {
	body := []byte(`{"model":"jev-1.14.0","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"escalate?"}},"custom":{"keep":true}}`)

	forwardBody, err := buildSystemOneForwardBody(body, "mapped-model")

	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(forwardBody, &got))
	require.Equal(t, "mapped-model", got["model"])
	require.Equal(t, "ticket", got["state"])
	require.Equal(t, map[string]any{"keep": true}, got["custom"])
}

func TestWriteSystemOneResponsePreservesBodyStatusHeadersAndUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	body := `{"result":{"answer":"kept exactly"},"usage":{"input_tokens":41,"output_tokens":7}}`
	upstream := &http.Response{
		StatusCode: http.StatusAccepted,
		Header: http.Header{
			"Content-Type":      {"application/json; charset=utf-8"},
			"X-Systemone-Trace": {"trace-123"},
		},
		Body: io.NopCloser(strings.NewReader(body)),
	}

	usage, err := writeSystemOneResponse(ctx, upstream, 13)

	require.NoError(t, err)
	require.Equal(t, http.StatusAccepted, writer.Code)
	require.Equal(t, "application/json; charset=utf-8", writer.Header().Get("Content-Type"))
	require.Equal(t, "trace-123", writer.Header().Get("X-Systemone-Trace"))
	require.Equal(t, body, writer.Body.String())
	require.Equal(t, &dto.Usage{PromptTokens: 41, CompletionTokens: 7, TotalTokens: 48}, usage)
}

func TestSystemOneUsageFallsBackToInputEstimateWhenInputIsAbsent(t *testing.T) {
	usage := parseSystemOneResponseUsage([]byte(`{"usage":{"output_tokens":7}}`), 13)

	require.Equal(t, &dto.Usage{PromptTokens: 13, CompletionTokens: 7, TotalTokens: 20}, usage)
}

func TestSystemOneUsageRejectsUnboundedCounts(t *testing.T) {
	usage := parseSystemOneResponseUsage([]byte(`{"usage":{"input_tokens":2147483648,"output_tokens":7}}`), 13)

	require.Nil(t, usage)
}

func TestWriteSystemOneUpstreamErrorResponseIsPassedThrough(t *testing.T) {
	gin.SetMode(gin.TestMode)
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	body := `{"error":{"message":"try later"}}`
	upstream := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, err := writeSystemOneResponse(ctx, upstream, 13)

	require.NoError(t, err)
	require.Nil(t, usage)
	require.Equal(t, http.StatusTooManyRequests, writer.Code)
	require.Equal(t, body, writer.Body.String())
}

func TestWriteSystemOneResponseCopyFailureReturnsError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	upstream := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       &failAfterReader{remaining: `{"usage":`},
	}

	usage, err := writeSystemOneResponse(ctx, upstream, 13)

	require.Error(t, err)
	require.Nil(t, usage)
	require.Equal(t, `{"usage":`, writer.Body.String())
}

func TestWriteSystemOneEventStreamFlushesWithoutChangingBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	flushWriter := &flushCountingWriter{ResponseWriter: ctx.Writer}
	ctx.Writer = flushWriter
	body := "data: one\n\ndata: two\n\n"
	upstream := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, err := writeSystemOneResponse(ctx, upstream, 0)

	require.NoError(t, err)
	require.Nil(t, usage)
	require.Equal(t, body, writer.Body.String())
	require.GreaterOrEqual(t, flushWriter.flushes, 2)
}

func TestBuildSystemOneForwardBodyRejectsNonObject(t *testing.T) {
	_, err := buildSystemOneForwardBody([]byte(`null`), "mapped-model")
	require.Error(t, err)
}
