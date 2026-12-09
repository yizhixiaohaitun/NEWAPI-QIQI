package seedance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHappyWanBuildRequestUsesExactProviderTiers(t *testing.T) {
	for _, test := range []struct {
		name, input, tier, output string
	}{
		{"480P string seconds", `{"model":"happywan","prompt":" dawn ","size":"480P","seconds":"4"}`, "480P", `{"model":"seedance-2.0","prompt":" dawn ","size":"480P","seconds":"4"}`},
		{"720P without duration hint", `{"model":"happywan","prompt":"dawn","resolution":"720p","input":{"size":"720P"}}`, "720P", `{"model":"seedance-2.0","prompt":"dawn","size":"720P"}`},
		{"1080P equivalent aliases", `{"model":"happywan","size":"1080p","seconds":"4","input":{"prompt":"dawn","duration":4}}`, "1080P", `{"model":"seedance-2.0","prompt":"dawn","size":"1080P","seconds":"4"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, info := newTaskContext(t, test.input)
			a := &HappyWanAdaptor{}
			require.Nil(t, a.ValidateRequestAndSetAction(ctx, info))
			validated, err := relaycommon.GetTaskRequest(ctx)
			require.NoError(t, err)
			assert.Equal(t, test.tier, validated.Size, "pricing must see the same validated tier as the provider")
			wire, err := a.BuildRequestBody(ctx, info)
			require.NoError(t, err)
			body, err := io.ReadAll(wire)
			require.NoError(t, err)
			assert.JSONEq(t, test.output, string(body))
		})
	}
}

func TestHappyWanRejectsUnsupportedOrConflictingFields(t *testing.T) {
	for _, test := range []struct {
		name, input, message string
	}{
		{"pixels", `{"model":"happywan","prompt":"dawn","size":"1280x720"}`, "pixel dimensions are not supported"},
		{"no default tier", `{"model":"happywan","prompt":"dawn"}`, "size (or resolution) are required"},
		{"third party mode", `{"model":"happywan","prompt":"dawn","size":"720P","mode":"image2video"}`, `"mode" is not supported`},
		{"reference image", `{"model":"happywan","prompt":"dawn","size":"720P","input_reference":"https://example.invalid/image.png"}`, `"input_reference" is not supported`},
		{"nested frames", `{"model":"happywan","prompt":"dawn","size":"720P","input":{"start_frames":[]}}`, `"input.start_frames" is not supported`},
		{"nested audio", `{"model":"happywan","prompt":"dawn","size":"720P","input":{"generate_audio":false}}`, `"input.generate_audio" is not supported`},
		{"unknown aspect ratio", `{"model":"happywan","prompt":"dawn","size":"720P","aspect_ratio":"9:16"}`, `"aspect_ratio" is not supported`},
		{"opaque metadata", `{"model":"happywan","prompt":"dawn","size":"720P","metadata":{"duration":8}}`, `"metadata" is not supported`},
		{"different resolutions", `{"model":"happywan","prompt":"dawn","size":"720P","input":{"resolution":"1080p"}}`, "conflicting size/resolution"},
		{"different durations", `{"model":"happywan","prompt":"dawn","size":"720P","seconds":"4","input":{"duration":8}}`, "conflicting seconds/duration"},
		{"different prompts", `{"model":"happywan","prompt":"dawn","size":"720P","input":{"prompt":"night"}}`, "conflicting prompt"},
		{"fractional duration", `{"model":"happywan","prompt":"dawn","size":"720P","input":{"duration":4.5}}`, "input.duration must be an integer"},
		{"null duration", `{"model":"happywan","prompt":"dawn","size":"720P","seconds":null}`, "seconds must be an integer"},
		{"unbounded seconds", `{"model":"happywan","prompt":"dawn","size":"720P","seconds":"9223372036854775808"}`, "seconds must be an integer"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, info := newTaskContext(t, test.input)
			taskErr := (&HappyWanAdaptor{}).ValidateRequestAndSetAction(ctx, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.True(t, taskErr.LocalError)
			assert.Contains(t, taskErr.Message, test.message)
		})
	}
	t.Run("non-JSON", func(t *testing.T) {
		ctx, info := newTaskContext(t, "model=happywan&prompt=dawn&size=720P")
		ctx.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		taskErr := (&HappyWanAdaptor{}).ValidateRequestAndSetAction(ctx, info)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Contains(t, taskErr.Message, "requires application/json")
	})
}

func TestHappyWanAcceptsIDWithoutExposingIt(t *testing.T) {
	_, info := newTaskContext(t, "")
	out := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(out)
	info.OriginModelName = HappyWanModel
	info.PublicTaskID = "task_public"
	payload := `{"id":"provider-receipt","status":"queued","created_at":123}`
	id, data, taskErr := (&HappyWanAdaptor{}).DoResponse(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(payload))}, info)
	require.Nil(t, taskErr)
	assert.Equal(t, "provider-receipt", id)
	assert.Equal(t, payload, string(data))
	assert.Equal(t, http.StatusOK, out.Code)
	assert.JSONEq(t, `{"success":true,"message":"created","data":{"id":"task_public","task_id":"task_public","object":"video","model":"happywan","status":"queued","progress":20,"created_at":123,"metadata":{"upstream_model":""}}}`, out.Body.String())
}

func TestHappyWanRejectsMalformedSubmitReceipts(t *testing.T) {
	for _, body := range []string{
		`{"status":"queued"}`,
		`{"id":"  ","task_id":".."}`,
		`{"id":123}`,
		`<html>not a task receipt</html>`,
	} {
		t.Run(body, func(t *testing.T) {
			_, info := newTaskContext(t, "")
			out := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(out)
			id, data, taskErr := (&HappyWanAdaptor{}).DoResponse(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadGateway, taskErr.StatusCode)
			assert.Empty(t, id)
			assert.Empty(t, data)
			assert.Empty(t, out.Body.String())
		})
	}
}

func TestHappyWanPollCompletionRequiresTheFirstDownloadURL(t *testing.T) {
	a := &HappyWanAdaptor{}
	result, err := a.ParseTaskResult([]byte(`{"data":[{"url":"https://cdn.example/first.mp4"},{"url":false}],"usage":{"SR":42},"output_video_duration":10}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusSuccess, result.Status)
	assert.Equal(t, "https://cdn.example/first.mp4", result.Url)
	assert.Equal(t, "100%", result.Progress)
	assert.Zero(t, result.TotalTokens, "SR is not a token count")

	failed, err := a.ParseTaskResult([]byte(`{"status":"failed","error":{"message":"provider rejected request"},"data":[{"url":"https://cdn.example/stale.mp4"}]}`))
	require.NoError(t, err)
	assert.Equal(t, model.TaskStatusFailure, failed.Status)
	assert.Equal(t, "provider rejected request", failed.Reason)
	assert.Empty(t, failed.Url)

	for _, body := range []string{
		`{"status":"completed","data":[{}, {"url":"https://cdn.example/second.mp4"}]}`,
		`{"status":"completed","data":[{"url":"file:///local-file.mp4"}]}`,
		`{"status":"unrecognized","data":[{"url":"https://cdn.example/first.mp4"}]}`,
		`{"data":[]}`,
	} {
		_, err := a.ParseTaskResult([]byte(body))
		require.Error(t, err, body)
	}
}
