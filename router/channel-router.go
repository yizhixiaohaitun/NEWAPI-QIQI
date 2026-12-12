package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

type permissionRoute struct {
	method     string
	path       string
	permission authz.Permission
	handler    gin.HandlerFunc
}

func registerChannelRoutes(apiRouter *gin.RouterGroup) {
	channelRoute := apiRouter.Group("/channel")
	channelRoute.Use(middleware.AdminAuth())

	channelRoute.POST("/:id/key",
		middleware.RootAuth(),
		middleware.CriticalRateLimit(),
		middleware.DisableCache(),
		middleware.SecureVerificationRequired(),
		controller.GetChannelKey,
	)

	for _, route := range channelPermissionRoutes {
		channelRoute.Handle(route.method, route.path,
			middleware.RequirePermission(route.permission),
			route.handler,
		)
	}
}

var channelPermissionRoutes = []permissionRoute{
	{method: http.MethodGet, path: "/", permission: authz.ChannelRead, handler: controller.GetAllChannels},
	{method: http.MethodGet, path: "/search", permission: authz.ChannelRead, handler: controller.SearchChannels},
	{method: http.MethodGet, path: "/models", permission: authz.ChannelRead, handler: controller.ChannelListModels},
	{method: http.MethodGet, path: "/models_enabled", permission: authz.ChannelRead, handler: controller.EnabledListModels},
	{method: http.MethodGet, path: "/ops", permission: authz.ChannelRead, handler: controller.GetChannelOps},
	{method: http.MethodGet, path: "/model_probe", permission: authz.ChannelRead, handler: controller.GetModelProbe},
	{method: http.MethodGet, path: "/model_probe/settings", permission: authz.ChannelRead, handler: controller.GetModelProbeSettings},
	{method: http.MethodPut, path: "/model_probe/settings", permission: authz.ChannelWrite, handler: controller.UpdateModelProbeSettings},
	{method: http.MethodDelete, path: "/model_probe", permission: authz.ChannelOperate, handler: controller.DeleteModelProbe},
	{method: http.MethodPost, path: "/model_officiality_probe/:id", permission: authz.ChannelOperate, handler: controller.ProbeModelOfficiality},
	{method: http.MethodPost, path: "/purity/scans", permission: authz.ChannelOperate, handler: controller.StartChannelPurityScan},
	{method: http.MethodPost, path: "/purity/groups", permission: authz.ChannelWrite, handler: controller.CreateChannelPurityGroup},
	{method: http.MethodGet, path: "/purity/groups", permission: authz.ChannelRead, handler: controller.ListChannelPurityGroups},
	{method: http.MethodGet, path: "/purity/groups/:group_id", permission: authz.ChannelRead, handler: controller.GetChannelPurityGroup},
	{method: http.MethodPut, path: "/purity/groups/:group_id", permission: authz.ChannelWrite, handler: controller.UpdateChannelPurityGroup},
	{method: http.MethodDelete, path: "/purity/groups/:group_id", permission: authz.ChannelSensitiveWrite, handler: controller.DeleteChannelPurityGroup},
	{method: http.MethodPost, path: "/purity/groups/:group_id/run", permission: authz.ChannelOperate, handler: controller.StartChannelPurityGroupDetection},
	{method: http.MethodGet, path: "/purity/groups/:group_id/run/:task_id", permission: authz.ChannelRead, handler: controller.GetChannelPurityGroupDetectionTask},
	{method: http.MethodPost, path: "/purity/quick-probe", permission: authz.ChannelOperate, handler: controller.RunChannelPurityQuickProbe},
	{method: http.MethodPost, path: "/purity/samples", permission: authz.ChannelOperate, handler: controller.CreateChannelPuritySample},
	{method: http.MethodGet, path: "/purity/groups/:group_id/latest", permission: authz.ChannelRead, handler: controller.GetLatestChannelPurityAssessment},
	{method: http.MethodGet, path: "/purity/history", permission: authz.ChannelRead, handler: controller.ListAllChannelPurityHistory},
	{method: http.MethodGet, path: "/purity/groups/:group_id/history", permission: authz.ChannelRead, handler: controller.ListChannelPurityHistory},
	{method: http.MethodGet, path: "/purity/groups/:group_id/history/preview", permission: authz.ChannelRead, handler: controller.GetChannelPurityHistoryPreview},
	{method: http.MethodDelete, path: "/purity/groups/:group_id/history", permission: authz.ChannelSensitiveWrite, handler: controller.ClearChannelPurityHistory},
	{method: http.MethodPost, path: "/purity/groups/:group_id/alerts/:alert_id/actions", permission: authz.ChannelOperate, handler: controller.UpdateChannelPurityIncident},
	{method: http.MethodPost, path: "/purity/inspections", permission: authz.ChannelOperate, handler: controller.StartChannelPurityInspection},
	{method: http.MethodGet, path: "/purity/inspection/status", permission: authz.ChannelRead, handler: controller.GetChannelPurityInspectionStatus},
	{method: http.MethodGet, path: "/purity/inspection/settings", permission: authz.ChannelRead, handler: controller.GetChannelPurityInspectionSettings},
	{method: http.MethodPut, path: "/purity/inspection/settings", permission: authz.ChannelOperate, handler: controller.UpdateChannelPurityInspectionSettings},
	{method: http.MethodGet, path: "/purity/results", permission: authz.ChannelRead, handler: controller.ListChannelPurityResults},
	{method: http.MethodGet, path: "/purity/scans/:scan_id", permission: authz.ChannelRead, handler: controller.GetChannelPurityScan},
	{method: http.MethodGet, path: "/:id/purity/latest", permission: authz.ChannelRead, handler: controller.GetLatestChannelPurityResult},
	{method: http.MethodGet, path: "/:id", permission: authz.ChannelRead, handler: controller.GetChannel},
	{method: http.MethodGet, path: "/test", permission: authz.ChannelOperate, handler: controller.TestAllChannels},
	{method: http.MethodGet, path: "/test/:id", permission: authz.ChannelOperate, handler: controller.TestChannel},
	{method: http.MethodGet, path: "/update_balance", permission: authz.ChannelOperate, handler: controller.UpdateAllChannelsBalance},
	{method: http.MethodGet, path: "/update_balance/:id", permission: authz.ChannelOperate, handler: controller.UpdateChannelBalance},
	{method: http.MethodPost, path: "/", permission: authz.ChannelSensitiveWrite, handler: controller.AddChannel},
	{method: http.MethodPut, path: "/", permission: authz.ChannelWrite, handler: controller.UpdateChannel},
	{method: http.MethodPost, path: "/status/batch", permission: authz.ChannelOperate, handler: controller.BatchUpdateChannelStatus},
	{method: http.MethodPost, path: "/:id/status", permission: authz.ChannelOperate, handler: controller.UpdateChannelStatus},
	{method: http.MethodDelete, path: "/disabled", permission: authz.ChannelSensitiveWrite, handler: controller.DeleteDisabledChannel},
	{method: http.MethodPost, path: "/tag/disabled", permission: authz.ChannelOperate, handler: controller.DisableTagChannels},
	{method: http.MethodPost, path: "/tag/enabled", permission: authz.ChannelOperate, handler: controller.EnableTagChannels},
	{method: http.MethodPut, path: "/tag", permission: authz.ChannelWrite, handler: controller.EditTagChannels},
	{method: http.MethodDelete, path: "/:id", permission: authz.ChannelSensitiveWrite, handler: controller.DeleteChannel},
	{method: http.MethodPost, path: "/batch", permission: authz.ChannelSensitiveWrite, handler: controller.DeleteChannelBatch},
	{method: http.MethodPost, path: "/fix", permission: authz.ChannelOperate, handler: controller.FixChannelsAbilities},
	{method: http.MethodGet, path: "/fetch_models/:id", permission: authz.ChannelOperate, handler: controller.FetchUpstreamModels},
	{method: http.MethodPost, path: "/fetch_models", permission: authz.ChannelSensitiveWrite, handler: controller.FetchModels},
	{method: http.MethodPost, path: "/:id/codex/refresh", permission: authz.ChannelSensitiveWrite, handler: controller.RefreshCodexChannelCredential},
	{method: http.MethodGet, path: "/:id/codex/usage", permission: authz.ChannelRead, handler: controller.GetCodexChannelUsage},
	{method: http.MethodGet, path: "/:id/codex/usage/reset-credits", permission: authz.ChannelRead, handler: controller.GetCodexChannelRateLimitResetCredits},
	{method: http.MethodPost, path: "/:id/codex/usage/reset", permission: authz.ChannelOperate, handler: controller.ResetCodexChannelUsage},
	{method: http.MethodPost, path: "/ollama/pull", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaPullModel},
	{method: http.MethodPost, path: "/ollama/pull/stream", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaPullModelStream},
	{method: http.MethodDelete, path: "/ollama/delete", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaDeleteModel},
	{method: http.MethodGet, path: "/ollama/version/:id", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaVersion},
	{method: http.MethodPost, path: "/batch/tag", permission: authz.ChannelWrite, handler: controller.BatchSetChannelTag},
	{method: http.MethodGet, path: "/tag/models", permission: authz.ChannelRead, handler: controller.GetTagModels},
	{method: http.MethodPost, path: "/copy/:id", permission: authz.ChannelSensitiveWrite, handler: controller.CopyChannel},
	{method: http.MethodPost, path: "/multi_key/manage", permission: authz.ChannelOperate, handler: controller.ManageMultiKeys},
	{method: http.MethodPost, path: "/upstream_updates/apply", permission: authz.ChannelWrite, handler: controller.ApplyChannelUpstreamModelUpdates},
	{method: http.MethodPost, path: "/upstream_updates/apply_all", permission: authz.ChannelWrite, handler: controller.ApplyAllChannelUpstreamModelUpdates},
	{method: http.MethodPost, path: "/upstream_updates/detect", permission: authz.ChannelOperate, handler: controller.DetectChannelUpstreamModelUpdates},
	{method: http.MethodPost, path: "/upstream_updates/detect_all", permission: authz.ChannelOperate, handler: controller.DetectAllChannelUpstreamModelUpdates},
}
