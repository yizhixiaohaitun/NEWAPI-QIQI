package controller

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	maxRTCSession = 64 << 10
	maxRTCSDP     = 128 << 10
	maxRTCRequest = maxRTCSession + 2*maxRTCSDP + 16<<10
)

type rtcSession map[string]json.RawMessage

type rtcSecretRequest struct {
	Session      json.RawMessage `json:"session"`
	ExpiresAfter *struct {
		Anchor  *string `json:"anchor,omitempty"`
		Seconds *int    `json:"seconds,omitempty"`
	} `json:"expires_after,omitempty"`
}

func rtcError(c *gin.Context, status int, code, message string) {
	kind := "invalid_request_error"
	if status >= 500 {
		kind = "server_error"
	} else if status == http.StatusTooManyRequests {
		kind = "rate_limit_error"
	}
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"type": kind, "code": code, "message": message}})
}

func readRTCBody(c *gin.Context) ([]byte, string, map[string]string, bool) {
	if channel.RequestsRealtimeBeta(c.Request.Header) {
		rtcError(c, 400, "unsupported_realtime_beta", "Remove the Realtime Beta header.")
		return nil, "", nil, false
	}
	kind, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || len(c.Request.Header.Values("Content-Type")) != 1 {
		rtcError(c, 415, "invalid_content_type", "A valid Content-Type is required.")
		return nil, "", nil, false
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRTCRequest+1))
	if err != nil || len(body) == 0 {
		rtcError(c, 400, "invalid_body", "A request body is required.")
		return nil, "", nil, false
	}
	if len(body) > maxRTCRequest {
		rtcError(c, 413, "body_too_large", "Realtime request exceeds the size limit.")
		return nil, "", nil, false
	}
	return body, kind, params, true
}

func RealtimeClientSecret(c *gin.Context) {
	body, kind, _, ok := readRTCBody(c)
	if !ok {
		return
	}
	if kind != "application/json" {
		rtcError(c, 415, "invalid_content_type", "Expected application/json.")
		return
	}
	var request rtcSecretRequest
	if common.Unmarshal(body, &request) != nil {
		rtcError(c, 400, "invalid_json", "Invalid client secret request.")
		return
	}
	seconds := 600
	if exp := request.ExpiresAfter; exp != nil {
		if exp.Seconds != nil {
			seconds = *exp.Seconds
		}
		if seconds < 10 || seconds > 7200 || (exp.Anchor != nil && *exp.Anchor != "created_at") {
			rtcError(c, 400, "invalid_expiration", "Use created_at and a lifetime of 10 to 7200 seconds.")
			return
		}
	}
	routeRTC(c, request.Session, "", func(_ *relaycommon.RelayInfo, session rtcSession) {
		encoded, err := common.Marshal(session)
		if err != nil || len(encoded) > maxRTCSession {
			rtcError(c, 400, "invalid_session", "Session exceeds the size limit.")
			return
		}
		expiresAt := common.GetTimestamp() + int64(seconds)
		value, ok := middleware.IssueRealtimeSecret(c, string(encoded), expiresAt)
		if !ok {
			rtcError(c, 429, "client_secret_limit", "Too many active client secrets.")
			return
		}
		object, prefix := `"realtime.session"`, "sess_"
		if rtcSessionType(session) == "live" {
			object, prefix = `"live.session"`, "live_sess_"
		}
		session["object"] = json.RawMessage(object)
		session["id"] = json.RawMessage(`"` + prefix + rand.Text() + `"`)
		c.JSON(http.StatusOK, gin.H{"value": value, "expires_at": expiresAt, "session": session})
	})
}

type rtcLiveRequest struct {
	Session   json.RawMessage `json:"session"`
	Transport struct {
		Type string `json:"type"`
		SDP  string `json:"sdp"`
	} `json:"transport"`
}

func RealtimeLiveSessionCreate(c *gin.Context) {
	body, kind, _, ok := readRTCBody(c)
	if !ok {
		return
	}
	if kind != "application/json" {
		rtcError(c, 415, "invalid_content_type", "Expected application/json.")
		return
	}
	var request rtcLiveRequest
	if common.Unmarshal(body, &request) != nil || request.Transport.Type != "webrtc" || !isRTCSDP([]byte(request.Transport.SDP), false) {
		rtcError(c, 400, "invalid_request", "A Live session and WebRTC SDP offer are required.")
		return
	}
	sessionRaw := request.Session
	if scoped := middleware.RealtimeScopedSession(c); scoped != "" {
		// The scoped credential owns the session config; never let the request body override it.
		sessionRaw = []byte(scoped)
	}
	var session rtcSession
	if common.Unmarshal(sessionRaw, &session) != nil || session == nil {
		rtcError(c, 400, "invalid_session", "A Live session with a routing model is required.")
		return
	}
	if _, exists := session["type"]; !exists {
		session["type"] = json.RawMessage(`"live"`)
	}
	var sessionType string
	if common.Unmarshal(session["type"], &sessionType) != nil || sessionType != "live" {
		rtcError(c, 400, "invalid_session", "A Live session with type live is required.")
		return
	}
	canonicalSession, err := common.Marshal(session)
	if err != nil {
		rtcError(c, 400, "invalid_session", "A Live session with a routing model is required.")
		return
	}
	routeRTC(c, canonicalSession, "live", func(info *relaycommon.RelayInfo, session rtcSession) {
		createRTCCall(c, info, session, []byte(request.Transport.SDP))
	})
}

func RealtimeCall(c *gin.Context) {
	body, kind, params, ok := readRTCBody(c)
	if !ok {
		return
	}
	var sdp, session []byte
	scoped := middleware.RealtimeScopedSession(c)
	switch kind {
	case "application/sdp":
		sdp, session = body, []byte(scoped)
	case "multipart/form-data":
		sdp, session, ok = rtcParts(body, params["boundary"])
		if !ok || (scoped != "" && session != nil) {
			rtcError(c, 400, "invalid_multipart", "Use one sdp and at most one session; a client secret already specifies the session.")
			return
		}
		if scoped != "" {
			session = []byte(scoped)
		}
	default:
		rtcError(c, 415, "invalid_content_type", "Expected application/sdp or multipart/form-data.")
		return
	}
	if !isRTCSDP(sdp, false) {
		rtcError(c, 400, "invalid_sdp", "Expected a WebRTC SDP offer.")
		return
	}
	routeRTC(c, session, "realtime", func(info *relaycommon.RelayInfo, session rtcSession) {
		createRTCCall(c, info, session, sdp)
	})
}

// Browser FormData uses text fields; SDKs may send typed Blob/file parts.
// Never call ParseMultipartForm: ICE credentials must not spill to disk.
func rtcParts(body []byte, boundary string) (sdp, session []byte, ok bool) {
	r := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			return sdp, session, sdp != nil
		}
		if err != nil {
			return nil, nil, false
		}
		switch p.FormName() {
		case "sdp":
			if sdp != nil {
				return nil, nil, false
			}
			sdp, err = io.ReadAll(p)
		case "session":
			if session != nil {
				return nil, nil, false
			}
			session, err = io.ReadAll(p)
			if len(session) == 0 {
				return nil, nil, false
			}
		default:
			return nil, nil, false
		}
		if err != nil {
			return nil, nil, false
		}
	}
}

// Validate the signaling envelope before reserving or posting a charge. ICE
// success and codec negotiation are only known to the actual WebRTC peers.
func isRTCSDP(sdp []byte, answer bool) bool {
	if len(sdp) > maxRTCSDP || !utf8.Valid(sdp) || bytes.ContainsRune(sdp, 0) ||
		(!bytes.HasPrefix(sdp, []byte("v=0\r\n")) && !bytes.HasPrefix(sdp, []byte("v=0\n"))) {
		return false
	}
	var origin, name, timing, media, ice, setup bool
	for line := range bytes.Lines(bytes.TrimRight(sdp, "\r\n")) {
		line = bytes.TrimRight(line, "\r\n")
		if len(line) < 2 || line[1] != '=' {
			return false
		}
		switch line[0] {
		case 'o':
			origin = len(bytes.Fields(line)) == 6
		case 's':
			name = true
		case 't':
			timing = len(bytes.Fields(line)) == 2
		case 'm':
			parts := bytes.Fields(line)
			if len(parts) >= 4 && (string(parts[0]) == "m=audio" || string(parts[0]) == "m=application") && string(parts[1]) != "0" {
				media = true
			}
		case 'a':
			if bytes.HasPrefix(line, []byte("a=ice-ufrag:")) && len(line) > len("a=ice-ufrag:") {
				ice = true
			}
			if string(line) == "a=setup:active" || string(line) == "a=setup:passive" || (!answer && string(line) == "a=setup:actpass") {
				setup = true
			}
		}
	}
	return origin && name && timing && media && ice && setup
}

// Use a single canonical model for permissions, billing and the upstream body.
// RawMessage preserves GA settings such as turn_detection:null and zero values.
func parseRTCSession(raw []byte, query string) (rtcSession, string, bool) {
	q, err := url.ParseQuery(query)
	if err != nil || len(q) > 1 || (len(q) == 1 && (len(q["model"]) != 1 || q.Get("model") == "")) || len(raw) > maxRTCSession {
		return nil, "", false
	}
	session := rtcSession{"type": json.RawMessage(`"realtime"`)}
	if len(raw) != 0 && (common.Unmarshal(raw, &session) != nil || session == nil) {
		return nil, "", false
	}
	var kind, name string
	for k := range session {
		if (strings.EqualFold(k, "model") && k != "model") || (strings.EqualFold(k, "type") && k != "type") {
			return nil, "", false
		}
	}
	if common.Unmarshal(session["type"], &kind) != nil || (kind != "realtime" && kind != "live") || session["client_secret"] != nil || session["id"] != nil || session["object"] != nil {
		return nil, "", false
	}
	if m, exists := session["model"]; exists {
		if common.Unmarshal(m, &name) != nil || (q.Has("model") && q.Get("model") != name) {
			return nil, "", false
		}
	} else {
		name = q.Get("model")
		session["model"], _ = common.Marshal(name)
	}
	if name == "" || len(name) > 255 || strings.TrimSpace(name) != name || strings.ContainsAny(name, "\r\n\x00") {
		return nil, "", false
	}
	if kind == "realtime" {
		if limit := session["max_output_tokens"]; limit != nil && !helper.ValidRealtimeMaxTokens(string(limit)) {
			return nil, "", false
		}
	}
	return session, name, true
}

func rtcSessionType(session rtcSession) string {
	var kind string
	_ = common.Unmarshal(session["type"], &kind)
	return kind
}

func routeRTC(c *gin.Context, raw []byte, expectedType string, serve func(*relaycommon.RelayInfo, rtcSession)) {
	session, name, ok := parseRTCSession(raw, c.Request.URL.RawQuery)
	if !ok || (expectedType != "" && rtcSessionType(session) != expectedType) {
		rtcError(c, 400, "invalid_session", "Use the expected realtime session type and a routing model in session.model or ?model=.")
		return
	}
	middleware.DistributeRealtime(c, name, func(c *gin.Context) {
		info := relaycommon.GenRelayInfoWs(c, nil)
		info.InitRequestConversionChain()
		info.InitChannelMeta(c)
		info.IsStream = false
		if info.ChannelBaseUrl == "" && info.ChannelType == constant.ChannelTypeOpenAI {
			info.ChannelBaseUrl = constant.ChannelBaseURLs[constant.ChannelTypeOpenAI]
		}
		upstreamPath := rtcCallPath
		if rtcSessionType(session) == "live" {
			upstreamPath = rtcLiveSessionPath
		}
		if info.ChannelType != constant.ChannelTypeOpenAI || info.ApiKey == "" ||
			len(info.ParamOverride) != 0 || len(info.HeadersOverride) != 0 || info.ChannelSetting.SystemPrompt != "" ||
			helper.ModelMappedHelper(c, info, nil) != nil || rtcURLForPath(info, upstreamPath) == "" {
			rtcError(c, 503, "webrtc_unavailable", "WebRTC is not available for this channel configuration.")
			return
		}
		if name == types.LiveTranscribeModel || info.UpstreamModelName == types.LiveTranscribeModel {
			rtcError(c, 400, "invalid_session", "Use the transcription WebSocket for Live transcription.")
			return
		}
		if name == types.LiveVoiceModel || info.UpstreamModelName == types.LiveVoiceModel {
			if rtcSessionType(session) != "live" || !restrictMeteredLiveSession(session) {
				rtcError(c, 400, "invalid_session", "Use a Live audio session without paid delegation, triggers or unsupported data channel events.")
				return
			}
			if price, err := helper.VoicePrice(c, info); err != nil || price.FreeModel {
				rtcError(c, 503, "billing_unavailable", "Live WebRTC requires valid positive duration pricing.")
				return
			}
			serve(info, session)
			return
		}
		// Media travels peer-to-peer. Client-reported usage is not a receipt.
		if billing_setting.GetBillingMode(name) == billing_setting.BillingModeTieredExpr {
			rtcError(c, 503, "webrtc_requires_call_price", "WebRTC requires a positive per-call price.")
			return
		}
		price, err := helper.ModelPriceHelper(c, info, 0, &types.TokenCountMeta{})
		if err != nil || !price.UsePrice || price.FreeModel || price.ModelPrice <= 0 || price.QuotaToPreConsume <= 0 {
			rtcError(c, 503, "webrtc_requires_call_price", "WebRTC requires a positive per-call price.")
			return
		}
		serve(info, session)
	})
}
