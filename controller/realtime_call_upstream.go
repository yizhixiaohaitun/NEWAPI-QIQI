package controller

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const rtcCallPath = "/v1/realtime/calls"

func rtcURL(info *relaycommon.RelayInfo) string {
	endpoint := relaycommon.GetFullRequestURL(strings.TrimRight(info.ChannelBaseUrl, "/"), rtcCallPath, info.ChannelType)
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return ""
	}
	return endpoint
}

func rtcRequest(ctx context.Context, info *relaycommon.RelayInfo, session rtcSession, sdp []byte) (*http.Request, error) {
	session["model"], _ = common.Marshal(info.UpstreamModelName)
	config, err := common.Marshal(session)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, part := range []struct {
		name, kind string
		data       []byte
	}{
		{"sdp", "application/sdp", sdp}, {"session", "application/json", config},
	} {
		w, err := form.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {`form-data; name="` + part.name + `"`},
			"Content-Type":        {part.kind},
		})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(part.data); err != nil {
			return nil, err
		}
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rtcURL(info), &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Accept", "application/sdp")
	req.Header.Set("Authorization", "Bearer "+info.ApiKey)
	if info.Organization != "" {
		req.Header.Set("OpenAI-Organization", info.Organization)
	}
	return req, nil
}

var rtcLocationPath = regexp.MustCompile(`^/v1/realtime/calls/[a-zA-Z0-9_-]{1,160}$`)

func createRTCCall(c *gin.Context, info *relaycommon.RelayInfo, session rtcSession, sdp []byte) {
	addUsedChannel(c, info.ChannelId)
	ctx, cancel := newRelayRequestUpstreamContext(c.Request.Context(), info, types.RelayFormatOpenAIRealtime)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	info.UpstreamContext = ctx
	req, err := rtcRequest(ctx, info, session, sdp)
	if err != nil {
		rtcError(c, 503, "webrtc_unavailable", "Cannot prepare the WebRTC request.")
		return
	}
	base, err := service.GetHttpClientWithProxy(info.ChannelSetting.Proxy)
	if err != nil {
		rtcError(c, 503, "webrtc_unavailable", "Cannot prepare the WebRTC transport.")
		return
	}
	if base == nil {
		base = http.DefaultClient
	}
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer model.HoldRegistrationReview(info.UserId)()
	info.ForcePreConsume = true
	if apiErr := service.PreConsumePricedRelay(c, info.PriceData.QuotaToPreConsume, info); apiErr != nil {
		if apiErr.StatusCode >= 500 {
			rtcError(c, 503, "billing_unavailable", "Cannot reserve the call price.")
		} else {
			rtcError(c, 403, "insufficient_quota", "Insufficient quota for this call.")
		}
		return
	}
	// BillingSession.Refund is a no-op once the accepted call is settled.
	defer info.Billing.Refund(c)
	resp, err := client.Do(req)
	if err != nil {
		rtcError(c, 502, "webrtc_upstream_error", "Failed to negotiate a WebRTC call.")
		return
	}
	defer resp.Body.Close()
	info.SetFirstResponseTime()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		status := http.StatusBadGateway
		switch resp.StatusCode {
		case 400, 413, 415, 422, 429:
			status = resp.StatusCode
		}
		rtcError(c, status, "webrtc_upstream_error", "The provider rejected the WebRTC offer or session.")
		return
	}
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || kind != "application/sdp" {
		rtcError(c, 502, "invalid_sdp_answer", "Expected an SDP answer from the provider.")
		return
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxRTCSDP+1))
	if err != nil || bytes.Equal(answer, sdp) || !isRTCSDP(answer, true) {
		rtcError(c, 502, "invalid_sdp_answer", "The provider returned an invalid SDP answer.")
		return
	}
	if err := service.SettleRealtimeCall(c, info); err != nil {
		rtcError(c, 503, "billing_unavailable", "Cannot settle the call price.")
		return
	}
	if u, err := url.Parse(resp.Header.Get("Location")); err == nil && rtcLocationPath.MatchString(u.Path) {
		c.Header("Location", u.Path)
		c.Writer.Header().Add("Access-Control-Expose-Headers", "Location")
	}
	c.Data(resp.StatusCode, "application/sdp", answer)
}
