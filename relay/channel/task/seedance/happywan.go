package seedance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const HappyWanModel = "happywan"

// HappyWanAdaptor translates only the HappyWan text-to-video wire protocol.
// It does not infer pricing or token usage from the provider's measurements.
type HappyWanAdaptor struct {
	taskcommon.BaseBilling
	apiKey  string
	baseURL string
}

func (a *HappyWanAdaptor) Init(info *relaycommon.RelayInfo) {
	a.apiKey = info.ApiKey
	a.baseURL = info.ChannelBaseUrl
}

func (a *HappyWanAdaptor) GetModelList() []string { return []string{HappyWanModel} }

func (a *HappyWanAdaptor) GetChannelName() string { return "HappyWan" }

func parseHappyWanRequest(body []byte) (relaycommon.TaskSubmitReq, error) {
	var req relaycommon.TaskSubmitReq
	var root, input map[string]json.RawMessage
	if err := common.Unmarshal(body, &root); err != nil || root == nil {
		return req, fmt.Errorf("HappyWan request must be a JSON object")
	}
	if err := common.Unmarshal(root["model"], &req.Model); err != nil || !strings.EqualFold(req.Model, HappyWanModel) {
		return req, fmt.Errorf("model must be happywan")
	}
	delete(root, "model")
	if raw, ok := root["input"]; ok {
		if err := common.Unmarshal(raw, &input); err != nil || input == nil {
			return req, fmt.Errorf("input must be an object")
		}
		delete(root, "input")
	}

	// Allow flat and Seedance-style nested text parameters, but never send a
	// successful text-only request after ignoring a media/mode option.
	for _, source := range []struct {
		prefix string
		fields map[string]json.RawMessage
	}{{"", root}, {"input.", input}} {
		for key, raw := range source.fields {
			field := source.prefix + key
			switch key {
			case "prompt":
				var prompt string
				if err := common.Unmarshal(raw, &prompt); err != nil || strings.TrimSpace(prompt) == "" {
					return req, fmt.Errorf("%s must be a non-empty string", field)
				}
				if req.Prompt != "" && req.Prompt != prompt {
					return req, fmt.Errorf("conflicting prompt fields")
				}
				req.Prompt = prompt
			case "size", "resolution":
				var size string
				if err := common.Unmarshal(raw, &size); err != nil {
					return req, fmt.Errorf("%s must be a string", field)
				}
				size = strings.ToUpper(strings.TrimSpace(size))
				switch size {
				case "480P", "720P", "1080P":
				default:
					return req, fmt.Errorf("%s must be 480P, 720P or 1080P; pixel dimensions are not supported", field)
				}
				if req.Size != "" && req.Size != size {
					return req, fmt.Errorf("conflicting size/resolution fields")
				}
				req.Size = size
			case "seconds", "duration":
				var rawSeconds any
				if err := common.UnmarshalUseNumber(raw, &rawSeconds); err != nil {
					return req, fmt.Errorf("%s must be an integer", field)
				}
				seconds, ok := parseInteger(rawSeconds)
				if !ok || seconds < 1 || seconds > relaycommon.MaxTaskDurationSeconds {
					return req, fmt.Errorf("%s must be an integer between 1 and %d", field, relaycommon.MaxTaskDurationSeconds)
				}
				if req.Duration != 0 && req.Duration != seconds {
					return req, fmt.Errorf("conflicting seconds/duration fields")
				}
				req.Duration, req.Seconds = seconds, strconv.Itoa(seconds)
			default:
				return req, fmt.Errorf("%q is not supported by HappyWan text-to-video", field)
			}
		}
	}
	if req.Prompt == "" || req.Size == "" {
		return req, fmt.Errorf("prompt and size (or resolution) are required")
	}
	return req, nil
}

func (a *HappyWanAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "application/json" {
		return invalidRequest(fmt.Errorf("HappyWan text-to-video requires application/json"))
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return invalidRequest(err)
	}
	body, err := storage.Bytes()
	if err != nil {
		return invalidRequest(err)
	}
	req, err := parseHappyWanRequest(body)
	if err != nil {
		return invalidRequest(err)
	}
	// The request snapshot used by pricing and the outbound size share the
	// same normalized tier. Neither reads the unvalidated client aliases.
	c.Set("task_request", req)
	info.Action = constant.TaskActionTextGenerate
	info.TaskInput = req.Prompt
	return nil
}

func (a *HappyWanAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, err
	}
	wire := map[string]string{"model": info.UpstreamModelName, "prompt": req.Prompt, "size": req.Size}
	if req.Seconds != "" {
		wire["seconds"] = req.Seconds
	}
	body, err := common.Marshal(wire)
	if err != nil {
		return nil, err
	}
	info.TaskRequestSnapshot = body
	return bytes.NewReader(body), nil
}

func happyWanVideoURL(baseURL, taskID string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "https" && base.Scheme != "http") {
		return "", fmt.Errorf("invalid HappyWan channel base URL")
	}
	const path = "/v1/videos"
	prefix := strings.TrimRight(base.EscapedPath(), "/")
	if strings.HasSuffix(prefix, path) {
		prefix = strings.TrimSuffix(prefix, path)
	} else {
		prefix = strings.TrimSuffix(prefix, "/v1")
	}
	base.RawPath = prefix + path
	if taskID != "" {
		base.RawPath += "/" + url.PathEscape(taskID)
	}
	base.Path, _ = url.PathUnescape(base.RawPath) // Both parts of the path were escaped above.
	base.RawQuery, base.Fragment, base.RawFragment, base.ForceQuery = "", "", "", false
	return base.String(), nil
}

func (a *HappyWanAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return happyWanVideoURL(a.baseURL, "")
}

func (a *HappyWanAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return nil
}

func (a *HappyWanAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	resp, err := channel.DoTaskApiRequest(a, c, info, body)
	if err == nil && (resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted) {
		// The task relay accepts a 200 receipt; a HappyWan 201/202 is the same
		// receipt, still subject to the JSON and task ID checks in DoResponse.
		resp.StatusCode, resp.Status = http.StatusOK, "200 OK"
	}
	return resp, err
}

type happyWanUsage struct {
	SR                  *json.Number `json:"SR,omitempty"`
	OutputVideoDuration *json.Number `json:"output_video_duration,omitempty"`
}

type happyWanTask struct {
	taskWire
	Usage               *happyWanUsage `json:"usage,omitempty"`
	OutputVideoDuration *json.Number   `json:"output_video_duration,omitempty"`
}

type happyWanVideo struct {
	openAIVideoWire
	Usage               *happyWanUsage `json:"usage,omitempty"`
	OutputVideoDuration *json.Number   `json:"output_video_duration,omitempty"`
}

func (t happyWanTask) resultURL() string {
	var outputs []json.RawMessage
	if common.Unmarshal(t.Data, &outputs) != nil || len(outputs) == 0 {
		return ""
	}
	var first struct {
		URL string `json:"url"`
	}
	if common.Unmarshal(outputs[0], &first) != nil {
		return ""
	}
	result := strings.TrimSpace(first.URL)
	u, err := url.ParseRequestURI(result)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return result
}

func (t happyWanTask) publicVideo(publicID, modelName, resultURL string) happyWanVideo {
	wire := taskWire{
		Model: t.Model, Status: t.Status, Progress: t.Progress, Created: t.Created, CreatedAt: t.CreatedAt,
		VideoURL: resultURL, Error: t.Error, FailReason: t.FailReason, Message: t.Message, Msg: t.Msg,
	}
	video := toOpenAIVideo(wire, publicID, modelName)
	duration := t.OutputVideoDuration
	if duration == nil && t.Usage != nil {
		duration = t.Usage.OutputVideoDuration
	}
	return happyWanVideo{openAIVideoWire: video, Usage: t.Usage, OutputVideoDuration: duration}
}

func (a *HappyWanAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway)
	}
	var task happyWanTask
	if err := common.Unmarshal(body, &task); err != nil {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("invalid HappyWan submit response"), "invalid_response", http.StatusBadGateway)
	}
	id := strings.TrimSpace(task.ID)
	if id == "" {
		id = strings.TrimSpace(task.TaskID)
	}
	if id == "" || id == "." || id == ".." {
		return "", nil, service.TaskErrorWrapper(fmt.Errorf("HappyWan submit response has no valid task ID"), "invalid_response", http.StatusBadGateway)
	}
	if strings.TrimSpace(task.Status) == "" {
		task.Status = dto.VideoStatusQueued
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "created", "data": task.publicVideo(info.PublicTaskID, info.OriginModelName, "")})
	return id, body, nil
}

func (a *HappyWanAdaptor) FetchTask(baseURL, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, _ := body["task_id"].(string)
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || taskID == "." || taskID == ".." {
		return nil, fmt.Errorf("invalid HappyWan task ID")
	}
	endpoint, err := happyWanVideoURL(baseURL, taskID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err == nil && resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("HappyWan query returned HTTP %d", resp.StatusCode)
	}
	return resp, err
}

func (a *HappyWanAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	var task happyWanTask
	if err := common.Unmarshal(body, &task); err != nil {
		return nil, fmt.Errorf("invalid HappyWan query response: %w", err)
	}
	// An explicit state takes precedence over any URL. Some completed
	// responses only contain data[0].url, without a separate status field.
	result := &relaycommon.TaskInfo{TaskID: task.ID}
	if result.TaskID == "" {
		result.TaskID = task.TaskID
	}
	status := internalTaskStatus(task.Status)
	if status == model.TaskStatusSuccess || strings.TrimSpace(task.Status) == "" {
		result.Url = task.resultURL()
		if result.Url != "" {
			status = model.TaskStatusSuccess
		}
	}
	switch status {
	case model.TaskStatusSuccess:
		if result.Url == "" {
			// Keep polling; do not persist a completed, undownloadable task.
			return nil, fmt.Errorf("HappyWan completed task is missing a valid data[0].url")
		}
		result.Progress = "100%"
	case model.TaskStatusFailure:
		result.Reason = taskErrorMessage(task.taskWire)
		if result.Reason == "" {
			result.Reason = "task failed"
		}
		result.Progress = "100%"
	case model.TaskStatusQueued, model.TaskStatusInProgress:
		progress := numericProgress(task.Progress, openAIStatus(task.Status))
		result.Progress = fmt.Sprintf("%d%%", max(0, min(progress, 100)))
	default:
		return nil, fmt.Errorf("unrecognized HappyWan task status")
	}
	result.Status = string(status)
	return result, nil
}

func storedHappyWanVideo(task *model.Task) (happyWanVideo, error) {
	var upstream happyWanTask
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &upstream); err != nil {
			return happyWanVideo{}, fmt.Errorf("invalid stored HappyWan task: %w", err)
		}
	}
	status := task.Status.ToVideoStatus()
	if task.Status == model.TaskStatusNotStart {
		status = dto.VideoStatusQueued
	}
	upstream.Status = status
	resultURL := ""
	if task.Status == model.TaskStatusSuccess {
		resultURL = task.PrivateData.ResultURL
	}
	video := upstream.publicVideo(task.TaskID, task.Properties.OriginModelName, resultURL)
	video.CreatedAt = task.CreatedAt
	video.CompletedAt = task.FinishTime
	if progress, err := strconv.Atoi(strings.TrimSuffix(task.Progress, "%")); err == nil {
		video.Progress = progress
	}
	if task.FailReason != "" && video.Error == nil && task.Status == model.TaskStatusFailure {
		video.Error = &dto.OpenAIVideoError{Message: task.FailReason}
	}
	return video, nil
}

func (a *HappyWanAdaptor) ConvertTaskResponse(task *model.Task) ([]byte, error) {
	video, err := storedHappyWanVideo(task)
	if err != nil {
		return nil, err
	}
	return common.Marshal(gin.H{"success": true, "message": "created", "data": video})
}

func (a *HappyWanAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	video, err := storedHappyWanVideo(task)
	if err != nil {
		return nil, err
	}
	return common.Marshal(video)
}
