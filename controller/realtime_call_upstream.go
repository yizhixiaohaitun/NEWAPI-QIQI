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

const (
	rtcCallPath        = "/v1/realtime/calls"
	rtcLiveSessionPath = "/v1/live/sessions"
)

func rtcURL(info *relaycommon.RelayInfo) string {
	return rtcURLForPath(info, rtcCallPath)
}

func rtcURLForPath(info *relaycommon.RelayInfo, path string) string {
	endpoint := relaycommon.GetFullRequestURL(strings.TrimRight(info.ChannelBaseUrl, "/"), path, info.ChannelType)
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
		return ""
	}
	return endpoint
}

func rtcLiveSessionRequest(ctx context.Context, info *relaycommon.RelayInfo, session rtcSession, sdp []byte) (*http.Request, error) {
	// `type: live` identifies the gateway route, but it is not part of OpenAI's
	// Live MediaSessionConfig. Keep it out of the provider request; OpenAI's Live
	// create schema starts with session.model and rejects unknown session fields.
	upstreamSession := make(rtcSession, len(session))
	for key, value := range session {
		if key != "type" {
			upstreamSession[key] = value
		}
	}
	upstreamSession["model"], _ = common.Marshal(info.UpstreamModelName)
	body, err := common.Marshal(struct {
		Session   rtcSession `json:"session"`
		Transport struct {
			Type string `json:"type"`
			SDP  string `json:"sdp"`
		} `json:"transport"`
	}{Session: upstreamSession, Transport: struct {
		Type string `json:"type"`
		SDP  string `json:"sdp"`
	}{Type: "webrtc", SDP: string(sdp)}})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rtcURLForPath(info, rtcLiveSessionPath), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+info.ApiKey)
	if info.Organization != "" {
		req.Header.Set("OpenAI-Organization", info.Organization)
	}
	return req, nil
}

type rtcLiveSessionResponse struct {
	Session struct {
		ID string `json:"id"`
	} `json:"session"`
	Transport struct {
		Type string `json:"type"`
		SDP  string `json:"sdp"`
	} `json:"transport"`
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
	metered := info.PriceData.Voice != nil
	if metered && !liveMediaSupported(sdp) {
		rtcError(c, 400, "unsupported_live_media", "This Live session contains an unsupported media type.")
		return
	}
	addUsedChannel(c, info.ChannelId)
	ctx, cancel := newRelayRequestUpstreamContext(c.Request.Context(), info, types.RelayFormatOpenAIRealtime)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	info.UpstreamContext = ctx
	isLive := rtcSessionType(session) == "live"
	var req *http.Request
	var err error
	if isLive {
		req, err = rtcLiveSessionRequest(ctx, info, session, sdp)
	} else {
		req, err = rtcRequest(ctx, info, session, sdp)
	}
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
	release := model.HoldRegistrationReview(info.UserId)
	handedOff := false
	defer func() {
		if !handedOff {
			if info.Billing != nil {
				info.Billing.Refund(c)
			}
			release()
		}
	}()
	info.ForcePreConsume = true
	if apiErr := service.PreConsumePricedRelay(c, info.PriceData.QuotaToPreConsume, info); apiErr != nil {
		if apiErr.StatusCode >= 500 {
			rtcError(c, 503, "billing_unavailable", "Cannot reserve the call price.")
		} else {
			rtcError(c, 403, "insufficient_quota", "Insufficient quota for this call.")
		}
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		rtcError(c, 502, "webrtc_upstream_error", "Failed to negotiate a WebRTC call.")
		return
	}
	defer resp.Body.Close()
	info.SetFirstResponseTime()
	if (isLive && resp.StatusCode != http.StatusCreated) || (!isLive && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK) {
		status := http.StatusBadGateway
		switch resp.StatusCode {
		case 400, 413, 415, 422, 429:
			status = resp.StatusCode
		}
		rtcError(c, status, "webrtc_upstream_error", "The provider rejected the WebRTC offer or session.")
		return
	}
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	var answer []byte
	var liveSessionID string
	if isLive {
		if err != nil || kind != "application/json" {
			rtcError(c, 502, "invalid_sdp_answer", "Expected a Live session response from the provider.")
			return
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRTCSession+2*maxRTCSDP+(16<<10)+1))
		if readErr != nil || len(body) > maxRTCSession+2*maxRTCSDP+(16<<10) {
			rtcError(c, 502, "invalid_sdp_answer", "The provider returned an invalid Live session response.")
			return
		}
		var result rtcLiveSessionResponse
		if common.Unmarshal(body, &result) != nil || result.Session.ID == "" || len(result.Session.ID) > 256 || result.Transport.Type != "webrtc" {
			rtcError(c, 502, "invalid_sdp_answer", "The provider returned an invalid Live session response.")
			return
		}
		liveSessionID = result.Session.ID
		answer = []byte(result.Transport.SDP)
	} else {
		if err != nil || kind != "application/sdp" {
			rtcError(c, 502, "invalid_sdp_answer", "Expected an SDP answer from the provider.")
			return
		}
		answer, err = io.ReadAll(io.LimitReader(resp.Body, maxRTCSDP+1))
		if err != nil {
			rtcError(c, 502, "invalid_sdp_answer", "The provider returned an invalid SDP answer.")
			return
		}
	}
	if bytes.Equal(answer, sdp) || !isRTCSDP(answer, true) {
		rtcError(c, 502, "invalid_sdp_answer", "The provider returned an invalid SDP answer.")
		return
	}
	if metered {
		// The primary connection goes directly to the provider. Do not expose
		// the answer unless a server-owned receipt channel has been attached.
		if !startLiveMeter(c, info, &client, liveSessionID, answer, release) {
			rtcError(c, 502, "live_meter_unavailable", "Cannot attach the provider usage channel.")
			return
		}
		handedOff = true
	} else if err := service.SettleRealtimeCall(c, info); err != nil {
		rtcError(c, 503, "billing_unavailable", "Cannot settle the call price.")
		return
	}
	if isLive {
		c.JSON(http.StatusCreated, gin.H{
			"session":   gin.H{"id": liveSessionID},
			"transport": gin.H{"type": "webrtc", "sdp": string(answer)},
		})
		return
	}
	if u, err := url.Parse(resp.Header.Get("Location")); err == nil && rtcLocationPath.MatchString(u.Path) {
		c.Header("Location", u.Path)
		c.Writer.Header().Add("Access-Control-Expose-Headers", "Location")
	}
	c.Data(resp.StatusCode, "application/sdp", answer)
}
