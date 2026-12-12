package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/bytedance/gopkg/util/gopool"
)

// A report is detached from Gin, request bodies and mutable per-attempt state.
// Blocked attempts are reported only after the request learns whether another
// channel actually succeeded.
type LiveModelProbeReport struct {
	result   model.ModelProbeResult
	alert    bool
	cooldown time.Duration
}

func CollectLiveModelProbeReport(info *relaycommon.RelayInfo) *LiveModelProbeReport {
	p := info.LiveModelProbe
	if p == nil || p.Action == "" {
		return nil
	}
	action := p.Action
	if action == liveProbeStreamRewritten && !p.CanEnforce() {
		action = liveProbeMediaAlertOnly
	}
	delta := p.Actual - p.Expected
	declared := info.OriginModelName
	if info.ChannelMeta != nil && info.UpstreamModelName != "" {
		declared = info.UpstreamModelName
	}
	// Do not persist arbitrary strings from the response. Only the declared
	// model and a syntactically valid upstream model identifier are metadata.
	actualModel := p.ActualModel
	if len(actualModel) > 191 || strings.IndexFunc(actualModel, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:/@+", r))
	}) >= 0 {
		actualModel = ""
	}
	result := model.ModelProbeResult{
		Source: "live", CreatedAt: time.Now().Unix(), ChannelId: p.ChannelID, ChannelName: probeMetadataLimit(p.ChannelName, 191),
		RequestModel: probeMetadataLimit(info.OriginModelName, 191), DeclaredModel: probeMetadataLimit(declared, 191), ActualModel: actualModel,
		IdStatus: ProbeStatusUnknown, TokenStatus: ProbeStatusMismatch, Conclusion: ProbeConclusionSuspicious,
		ExpectedTokens: common.GetPointer(p.Expected), ActualTokens: common.GetPointer(p.Actual),
		TokenDelta: &delta, TokenTolerance: p.Tolerance, IsStream: info.IsStream,
		ActionTaken: action, RequestId: probeMetadataLimit(info.RequestId, 64),
	}
	if actualModel != "" {
		result.IdStatus = ProbeStatusMismatch
		if NormalizeProbeModelID(actualModel) == NormalizeProbeModelID(declared) {
			result.IdStatus = ProbeStatusMatch
		}
	}
	if action == liveProbeStreamRewritten {
		result.RewrittenTokens = common.GetPointer(p.Expected)
	}
	return &LiveModelProbeReport{result: result, alert: p.AlertEnabled, cooldown: time.Duration(p.CooldownMinutes) * time.Minute}
}

func probeMetadataLimit(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for i := range value {
		if limit == 0 {
			return strings.Clone(value[:i])
		}
		limit--
	}
	return value
}

var liveProbeReportPool = gopool.NewPool("live_model_probe_reports", 2, gopool.NewConfig())

var liveProbeJobs = struct {
	sync.Mutex
	pending int
	drained chan struct{}
}{}

type liveProbeNotifyKey struct {
	channel int
	model   string
	action  string
}

var liveProbeCooldown = struct {
	sync.Mutex
	until      map[liveProbeNotifyKey]time.Time
	nextPrune  time.Time
}{until: make(map[liveProbeNotifyKey]time.Time)}

func (r *LiveModelProbeReport) NeedsReplacement() bool { return r.result.ActionTaken == liveProbeBlocked }

func (r *LiveModelProbeReport) Submit(successfulChannel int) {
	result := r.result
	if r.NeedsReplacement() && successfulChannel > 0 && successfulChannel != result.ChannelId {
		result.ActionTaken = liveProbeRetried
	}
	liveProbeJobs.Lock()
	if liveProbeJobs.pending == 0 {
		liveProbeJobs.drained = make(chan struct{})
	}
	liveProbeJobs.pending++
	liveProbeJobs.Unlock()
	liveProbeReportPool.Go(func() {
		defer func() {
			liveProbeJobs.Lock()
			liveProbeJobs.pending--
			if liveProbeJobs.pending == 0 {
				close(liveProbeJobs.drained)
			}
			liveProbeJobs.Unlock()
		}()
		if r.alert && reserveLiveProbeNotification(result, r.cooldown) {
			result.Notified = notifyLiveModelProbe(result)
		}
		LogModelProbeStoreError(model.CreateModelProbeResult(&result))
	})
}

func reserveLiveProbeNotification(result model.ModelProbeResult, cooldown time.Duration) bool {
	key := liveProbeNotifyKey{channel: result.ChannelId, model: NormalizeProbeModelID(result.DeclaredModel), action: result.ActionTaken}
	now := time.Now()
	liveProbeCooldown.Lock()
	defer liveProbeCooldown.Unlock()
	if !now.Before(liveProbeCooldown.nextPrune) {
		for k, expiry := range liveProbeCooldown.until {
			if !now.Before(expiry) {
				delete(liveProbeCooldown.until, k)
			}
		}
		liveProbeCooldown.nextPrune = now.Add(time.Minute)
	}
	if now.Before(liveProbeCooldown.until[key]) {
		return false
	}
	liveProbeCooldown.until[key] = now.Add(cooldown)
	return true
}

func notifyLiveModelProbe(result model.ModelProbeResult) bool {
	mode := "非流式"
	if result.IsStream {
		mode = "流式"
	}
	var action string
	switch result.ActionTaken {
	case liveProbeRetried:
		action = "已拦截并自动切换其他渠道重试成功"
	case liveProbeBlocked:
		action = "已拦截，本次未从其他渠道取得成功响应"
	case liveProbeStreamRewritten:
		action = fmt.Sprintf("流式已强制改写返回输入为 %d 并同步账单", *result.RewrittenTokens)
	case liveProbeMediaAlertOnly:
		action = "输入边界不确定，仅告警，未拦截或改写"
	default:
		action = "仅告警，未拦截或改写"
	}
	title := "真实请求输入 Token 异常"
	content := fmt.Sprintf("渠道 #%d %s；模型 %s；%s；本地预估输入 %d，渠道实报输入 %d，偏差 +%d（%.2f%%）；%s。",
		result.ChannelId, result.ChannelName, result.DeclaredModel, mode, *result.ExpectedTokens, *result.ActualTokens,
		*result.TokenDelta, float64(*result.TokenDelta)*100/float64(*result.ExpectedTokens), action)
	if override := liveProbeNotificationForTest.Load(); override != nil {
		return (*override)(title, content) == nil
	}
	modelProbeNotifier(dto.NotifyTypeChannelTest, title, content)
	return true // passed to the existing notification chain; not a delivery receipt
}

var liveProbeNotificationForTest atomic.Pointer[func(string, string) error]

// SetModelProbeNotifierForTest lets HTTP loopback tests observe notifications
// without configuring or contacting an external channel. Drain before restoring.
func SetModelProbeNotifierForTest(fn func(title, content string) error) (restore func()) {
	previous := liveProbeNotificationForTest.Swap(&fn)
	liveProbeCooldown.Lock()
	oldCooldown := liveProbeCooldown.until
	liveProbeCooldown.until = make(map[liveProbeNotifyKey]time.Time)
	liveProbeCooldown.Unlock()
	return func() {
		liveProbeNotificationForTest.Store(previous)
		liveProbeCooldown.Lock()
		liveProbeCooldown.until = oldCooldown
		liveProbeCooldown.Unlock()
	}
}

// WaitLiveModelProbeJobsForTest drains reports queued by completed requests.
func WaitLiveModelProbeJobsForTest(ctx context.Context) error {
	liveProbeJobs.Lock()
	pending, drained := liveProbeJobs.pending, liveProbeJobs.drained
	liveProbeJobs.Unlock()
	if pending == 0 {
		return nil
	}
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
