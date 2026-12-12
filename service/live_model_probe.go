package service

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	liveProbeAlertOnly       = "alert_only"
	liveProbeMediaAlertOnly  = "media_alert_only"
	liveProbeStreamRewritten = "stream_rewritten"
	liveProbeBlocked         = "blocked"
	liveProbeRetried         = "retried"
)

var liveModelProbeChecked atomic.Int64

func LiveModelProbeTotalChecked() int64 { return liveModelProbeChecked.Load() }

// StartLiveModelProbeAttempt uses the selected channel's policy, never a DB
// lookup or the policy of a previous attempt. fullMeta is supplied only if the
// normal relay path already built it (not the fast pricing metadata).
func StartLiveModelProbeAttempt(c *gin.Context, info *relaycommon.RelayInfo, channelID int, channelName string, fullMeta *types.TokenCountMeta) {
	info.LiveModelProbe = nil
	info.LiveProbeStreamEnd = relaycommon.LiveProbeStreamUntracked
	if info.Request == nil || info.IsChannelTest || info.PurityDetectionRequest {
		return
	}
	// /v1/messages is routed by RelayFormat, and legitimately has no
	// Path2RelayMode value. Use the parsed protocol, not just the URL mode.
	switch info.Request.(type) {
	case *dto.ClaudeRequest, *dto.OpenAIResponsesRequest, *dto.OpenAIResponsesCompactionRequest, *dto.GeminiChatRequest:
	case *dto.GeneralOpenAIRequest:
		if info.RelayMode != relayconstant.RelayModeChatCompletions && info.RelayMode != relayconstant.RelayModeCompletions {
			return
		}
	case *dto.EmbeddingRequest:
		if info.RelayMode != relayconstant.RelayModeEmbeddings {
			return
		}
	case *dto.RerankRequest:
		if info.RelayMode != relayconstant.RelayModeRerank {
			return
		}
	default:
		return
	}
	settings, policy, enabled := operation_setting.ResolveLiveModelProbePolicy(channelID)
	if !enabled {
		return
	}
	if info.LiveModelProbeEstimate == nil {
		info.LiveModelProbeEstimate = estimateLiveModelProbeVector(info.Request, info.OriginModelName)
	}
	if info.LiveModelProbeEstimate == nil {
		meta := fullMeta
		if meta == nil {
			meta = info.Request.GetTokenCountMeta()
		}
		if meta == nil {
			return
		}
		// Compact's pricing metadata includes the entire raw input, including
		// inline media. For the probe use the text-only Responses parser.
		if compact, ok := info.Request.(*dto.OpenAIResponsesCompactionRequest); ok {
			meta = (&dto.OpenAIResponsesRequest{Input: compact.Input, Instructions: compact.Instructions, Tools: compact.Tools, Text: compact.Text}).GetTokenCountMeta()
			fullMeta = nil
		}
		extra := liveProbeRequestSupplement(info.Request, len(meta.Files) != 0)
		// Reuse full billing estimates only when they contain text alone. The
		// lightweight path deliberately never fetches or counts media bytes.
		tokens := info.GetEstimatePromptTokens()
		reuse := constant.CountToken && fullMeta != nil && !extra.media && len(meta.Files) == 0 && tokens > 0
		if !reuse {
			tokens = CountTextToken(meta.CombineText, info.OriginModelName)
		}
		tokens += CountTextToken(strings.Join(extra.texts, "\n"), info.OriginModelName) + extra.pretokenized
		if tokens > 0 || meta.MessagesCount+extra.messages > 0 || meta.ToolsCount+extra.tools > 0 {
			if info.RelayMode == relayconstant.RelayModeCompletions && meta.MessagesCount == 0 {
				if reuse && info.RelayFormat == types.RelayFormatOpenAI {
					tokens -= 3 // plain Completions has no chat primer
				}
			} else {
				if !reuse || info.RelayFormat != types.RelayFormatOpenAI {
					tokens += 3 + meta.MessagesCount*3 + meta.NameCount*3 + meta.ToolsCount*8
				}
				tokens += extra.messages*3 + extra.tools*8
			}
		}
		info.LiveModelProbeEstimate = &relaycommon.LiveModelProbeEstimate{
			Tokens: tokens, HasMedia: extra.media, UncertainBoundary: extra.uncertain,
		}
	}
	base := info.LiveModelProbeEstimate
	channelSetting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	info.LiveModelProbe = &relaycommon.LiveModelProbeAttempt{
		ChannelID: channelID, ChannelName: channelName, Expected: base.Tokens,
		AlertEnabled: policy.AlertEnabled, EnforceEnabled: policy.EnforceEnabled,
		ThresholdPercent: settings.ThresholdPercent, MinDelta: settings.MinDeltaTokens,
		CooldownMinutes: settings.NotifyCooldownMinutes, SkipMedia: settings.SkipEnforceOnMedia,
		HasMedia: base.HasMedia, Uncertain: base.UncertainBoundary || channelSetting.PassThroughBodyEnabled ||
			model_setting.GetGlobalSettings().PassThroughRequestEnabled,
	}
}

// AddLiveModelProbeSystemPrompt accounts for an injection only at the actual
// mutation site. A configured but unused prompt (or passthrough) adds nothing.
func AddLiveModelProbeSystemPrompt(info *relaycommon.RelayInfo, newMessage bool) {
	if probe := info.LiveModelProbe; probe != nil {
		model := info.UpstreamModelName
		if model == "" {
			model = info.OriginModelName
		}
		probe.Expected += CountTextToken(info.ChannelSetting.SystemPrompt, model)
		if newMessage {
			probe.Expected += 4 // system/developer role plus message framing
		} else {
			probe.Expected++ // separator before the original system instruction
		}
	}
}

// ProtectLiveModelProbeInput marks an upstream-dependent context boundary. It
// does not suppress anomaly evidence or alerts, only blocking and rewriting.
func ProtectLiveModelProbeInput(info *relaycommon.RelayInfo) {
	if info != nil && info.LiveModelProbe != nil {
		info.LiveModelProbe.Uncertain = true
	}
}

func LiveModelProbeRewritesInput(info *relaycommon.RelayInfo) bool {
	return info != nil && info.LiveModelProbe.CanEnforce() && info.LiveModelProbe.Action == liveProbeStreamRewritten
}

// LiveModelProbeServerTool is shared by request and upstream response paths.
// Configured server tools are also protected before early stream usage arrives.
func LiveModelProbeServerTool(kind string) bool {
	return strings.HasPrefix(kind, "web_search") || strings.HasPrefix(kind, "file_search") ||
		strings.HasPrefix(kind, "web_fetch") || kind == "mcp" || strings.HasPrefix(kind, "mcp_") ||
		strings.HasPrefix(kind, "code_interpreter") || kind == "clock" || kind == "clock_call" || kind == "clock_call_output"
}

// attachLiveModelProbeAudit leaves the original count visible only to admins.
func attachLiveModelProbeAudit(other map[string]interface{}, info *relaycommon.RelayInfo, audit inputTokenDeductionAudit) int {
	rewritten := audit.OriginalTextInputTokens - audit.AppliedTokens
	adminInfo, ok := other["admin_info"].(map[string]interface{})
	if !ok || adminInfo == nil {
		adminInfo = make(map[string]interface{})
		other["admin_info"] = adminInfo
	}
	adminInfo["live_token_probe_original_input_tokens"] = audit.OriginalTextInputTokens
	adminInfo["live_token_probe_estimated_input_tokens"] = info.LiveModelProbe.Expected
	adminInfo["live_token_probe_rewritten_input_tokens"] = rewritten
	other["input_tokens_total"] = rewritten
	return rewritten
}

func CheckLiveClaudeModelProbe(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.ClaudeUsage, actualModel string) *types.NewAPIError {
	if info == nil || info.LiveModelProbe == nil || usage == nil {
		return nil
	}
	if usage.ServerToolUse != nil && usage.ServerToolUse.WebSearchRequests > 0 {
		ProtectLiveModelProbeInput(info)
	}
	return CheckLiveModelProbe(c, info, &dto.Usage{BillingUsage: dto.NewClaudeMessagesBillingUsage(usage)}, actualModel)
}

// CheckLiveModelProbe must run on upstream usage, before any write or commit
// of the frame carrying it. It never modifies that usage or charges quota.
func CheckLiveModelProbe(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, actualModel string) *types.NewAPIError {
	return checkLiveModelProbe(c, info, usage, actualModel, false)
}

// CheckLiveModelProbeStreamUsageAfterContent allows correction after audit
// metadata was forwarded. Call it only before forwarding an independent
// usage-only frame with no audit metadata or error, and only after ordinary
// content was successfully forwarded. Committed headers or audit frames alone
// do not prove that ordinary content was delivered.
func CheckLiveModelProbeStreamUsageAfterContent(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, actualModel string) *types.NewAPIError {
	return checkLiveModelProbe(c, info, usage, actualModel, true)
}

func checkLiveModelProbe(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, actualModel string, usageAfterContent bool) *types.NewAPIError {
	if info == nil || info.LiveModelProbe == nil || usage == nil {
		return nil
	}
	p := info.LiveModelProbe
	if usage.BillingUsage != nil {
		if usage.BillingUsage.Estimated {
			return nil
		}
		if native := usage.BillingUsage.ClaudeUsage; native != nil && native.ServerToolUse != nil && native.ServerToolUse.WebSearchRequests > 0 {
			ProtectLiveModelProbeInput(info)
		}
		if native := usage.BillingUsage.GeminiUsageMetadata; native != nil && native.ToolUsePromptTokenCount > 0 {
			ProtectLiveModelProbeInput(info)
		}
	} else if common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens) {
		return nil
	}
	if p.Expected <= 0 {
		return nil
	}
	usage = effectiveBillingUsage(usage)
	buckets := textInputBuckets(info, usage, false)
	if !buckets.separateCaches && usage.PromptTokens <= 0 && usage.InputTokens <= 0 {
		return nil // output-only usage and the local prompt fallback are not evidence
	}
	if buckets.separateCaches && usage.PromptTokens <= 0 && buckets.cacheRead == 0 && buckets.cacheWrite == 0 {
		return nil
	}
	if usage.PromptTokensDetails.AudioTokens > 0 || usage.PromptTokensDetails.ImageTokens > 0 {
		p.HasMedia = true
	}
	if !p.Counted {
		p.Counted = true
		liveModelProbeChecked.Add(1)
	}
	actual := buckets.total
	delta := actual - p.Expected
	// The token floor is inclusive; the percentage threshold must be exceeded.
	if delta <= 0 || delta < p.MinDelta || float64(delta)*100 <= float64(p.Expected)*float64(p.ThresholdPercent) {
		return nil
	}
	p.Actual = actual
	p.ActualModel = actualModel
	p.Tolerance = max(p.MinDelta, common.QuotaFromFloat(math.Ceil(float64(p.Expected)*float64(p.ThresholdPercent)/100)))
	if !p.CanEnforce() {
		p.Action = liveProbeAlertOnly
		if p.Uncertain || p.HasMedia && p.SkipMedia {
			p.Action = liveProbeMediaAlertOnly
		}
		return nil
	}
	written := c.Writer.Written()
	if c.GetBool("upstream_moderation_committed") && !(usageAfterContent && info.IsStream && written) {
		p.Action = liveProbeAlertOnly
		return nil
	}
	// The Xingai hedge writer reports Written as soon as its lane wins;
	// private preambles on other lanes do not count as committed output.
	if written {
		if info.IsStream {
			p.Action = liveProbeStreamRewritten
		} else {
			p.Action = liveProbeAlertOnly // a true late observer must not corrupt a written response
		}
		return nil
	}
	p.Action = liveProbeBlocked
	return types.NewOpenAIError(errors.New("upstream live input token probe mismatch"), types.ErrorCodeChannelLiveTokenProbeMismatch, http.StatusBadGateway)
}
