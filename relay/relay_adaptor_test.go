package relay

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	taskdoubao "github.com/QuantumNous/new-api/relay/channel/task/doubao"
	taskseedance "github.com/QuantumNous/new-api/relay/channel/task/seedance"
	tasksora "github.com/QuantumNous/new-api/relay/channel/task/sora"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestGetTaskAdaptorPrefersExplicitRoutePlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(nil)
	context.Set("platform", string(constant.TaskPlatformSeedance))
	context.Set("channel_type", constant.ChannelTypeDoubaoVideo)

	platform := GetTaskPlatform(context)
	assert.Equal(t, constant.TaskPlatform(constant.TaskPlatformSeedance), platform)
	assert.IsType(t, &taskseedance.TaskAdaptor{}, GetTaskAdaptor(platform))
}

func TestGetTaskAdaptorKeepsChannelTypeDispatchWithoutRoutePlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(nil)
	context.Set("channel_type", constant.ChannelTypeDoubaoVideo)

	platform := GetTaskPlatform(context)
	assert.Equal(t, constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeDoubaoVideo)), platform)
	assert.IsType(t, &taskdoubao.TaskAdaptor{}, GetTaskAdaptor(platform))
}

func TestExplicitVideoProtocolOverridesChannelTypeWithoutModelInference(t *testing.T) {
	tests := []struct {
		name     string
		setting  dto.VideoUpstreamProtocol
		platform constant.TaskPlatform
	}{
		{"openai", dto.VideoUpstreamProtocolOpenAI, constant.TaskPlatformOpenAIVideo},
		{"megaby video", dto.VideoUpstreamProtocolMegabyVideo, constant.TaskPlatformOpenAIVideo},
		{"xinshuju content", dto.VideoUpstreamProtocolXinshujuContent, constant.TaskPlatformOpenAIVideo},
		{"official", dto.VideoUpstreamProtocolSeedanceAsync, constant.TaskPlatformSeedance},
		{"discount", dto.VideoUpstreamProtocolSeedanceDiscount, constant.TaskPlatformSeedanceDiscount},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			context, _ := gin.CreateTestContext(nil)
			context.Request = httptest.NewRequest("POST", "/v1/videos", nil)
			context.Set("channel_type", constant.ChannelTypeDoubaoVideo)
			context.Set("original_model", "not-a-seedance-model")
			common.SetContextKey(context, constant.ContextKeyChannelSetting, dto.ChannelSettings{VideoUpstreamProtocol: test.setting})
			assert.Equal(t, test.platform, GetTaskPlatform(context))
		})
	}
}

func TestExplicitOpenAIVideoProtocolOverridesInferredSeedancePlatformOnBothPublicRoutes(t *testing.T) {
	for _, path := range []string{"/v1/videos", "/v1/video", "/v1/video/generations"} {
		t.Run(path, func(t *testing.T) {
			context, _ := gin.CreateTestContext(nil)
			context.Request = httptest.NewRequest("POST", path, nil)
			context.Set("platform", string(constant.TaskPlatformSeedance))
			context.Set("channel_type", constant.ChannelTypeDoubaoVideo)
			common.SetContextKey(context, constant.ContextKeyChannelSetting, dto.ChannelSettings{
				VideoUpstreamProtocol: dto.VideoUpstreamProtocolOpenAI,
			})

			platform := GetTaskPlatform(context)
			assert.Equal(t, constant.TaskPlatform(constant.TaskPlatformOpenAIVideo), platform)
			assert.IsType(t, &tasksora.TaskAdaptor{}, GetTaskAdaptor(platform))
		})
	}
}

func TestChannelDefaultPreservesOpenAIVideoDispatchEvenForSeedanceModelName(t *testing.T) {
	for _, channelType := range []int{constant.ChannelTypeSora, constant.ChannelTypeOpenAI} {
		context, _ := gin.CreateTestContext(nil)
		context.Request = httptest.NewRequest("POST", "/v1/videos", nil)
		context.Set("channel_type", channelType)
		context.Set("original_model", "seedance-2.0")
		common.SetContextKey(context, constant.ContextKeyChannelSetting, dto.ChannelSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolDefault})

		platform := GetTaskPlatform(context)
		assert.Equal(t, constant.TaskPlatform(strconv.Itoa(channelType)), platform)
		assert.IsType(t, &tasksora.TaskAdaptor{}, GetTaskAdaptor(platform))
	}
}

func TestHappyWanAsyncProtocolIsScopedToThePublicModelAndRoute(t *testing.T) {
	for _, test := range []struct {
		name, path, model string
		setting           dto.VideoUpstreamProtocol
		platform          constant.TaskPlatform
	}{
		{"HappyWan unset protocol", "/async/tasks", "happywan", "", constant.TaskPlatformHappyWan},
		{"HappyWan channel default", "/async/tasks", "happywan", dto.VideoUpstreamProtocolDefault, constant.TaskPlatformHappyWan},
		{"HappyWan OpenAI video channel", "/async/tasks", "happywan", dto.VideoUpstreamProtocolOpenAI, constant.TaskPlatformHappyWan},
		{"HappyWan with explicit official wire", "/async/tasks", "happywan", dto.VideoUpstreamProtocolSeedanceAsync, constant.TaskPlatformSeedance},
		{"HappyWan with explicit discount wire", "/async/tasks", "happywan", dto.VideoUpstreamProtocolSeedanceDiscount, constant.TaskPlatformSeedanceDiscount},
		{"Megaby does not become HappyWan wire", "/async/tasks", "happywan", dto.VideoUpstreamProtocolMegabyVideo, constant.TaskPlatformSeedance},
		{"Xinshuju does not become HappyWan wire", "/async/tasks", "happywan", dto.VideoUpstreamProtocolXinshujuContent, constant.TaskPlatformSeedance},
		{"Megaby keeps legacy OpenAI dispatch", "/v1/videos", "happywan", dto.VideoUpstreamProtocolMegabyVideo, constant.TaskPlatformOpenAIVideo},
		{"Xinshuju keeps legacy OpenAI dispatch", "/v1/video/generations", "happywan", dto.VideoUpstreamProtocolXinshujuContent, constant.TaskPlatformOpenAIVideo},
		{"native Seedance async", "/async/tasks", "seedance-2.0", dto.VideoUpstreamProtocolOpenAI, constant.TaskPlatformSeedance},
		{"HappyWan legacy submit", "/v1/videos", "happywan", dto.VideoUpstreamProtocolOpenAI, constant.TaskPlatformOpenAIVideo},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(nil)
			ctx.Request = httptest.NewRequest(http.MethodPost, test.path, nil)
			ctx.Set("original_model", test.model)
			if test.path == "/async/tasks" {
				ctx.Set("platform", string(constant.TaskPlatformSeedance))
			}
			common.SetContextKey(ctx, constant.ContextKeyChannelSetting, dto.ChannelSettings{VideoUpstreamProtocol: test.setting})
			assert.Equal(t, test.platform, GetTaskPlatform(ctx))
		})
	}
}
