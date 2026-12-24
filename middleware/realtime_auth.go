package middleware

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const realtimeSessionKey = "realtime_scoped_session"

// These are gateway credentials, NOT provider client secrets. Keep only hashes
// of the two bearer keys. Never write a session (instructions, tools) to disk.
type realtimeGrant struct {
	userID, tokenID int
	parent          [32]byte
	session         string
	expiresAt       int64
}

var realtimeGrants = struct {
	sync.Mutex
	byDigest map[[32]byte]realtimeGrant
}{byDigest: make(map[[32]byte]realtimeGrant)}

// IssueRealtimeSecret stores only a validated, size-limited public session.
// Fail closed at capacity instead of evicting another user's unexpired grant.
func IssueRealtimeSecret(c *gin.Context, session string, expiresAt int64) (string, bool) {
	grant := realtimeGrant{
		userID: c.GetInt("id"), tokenID: c.GetInt("token_id"),
		parent:  sha256.Sum256([]byte(c.GetString("token_key"))),
		session: session, expiresAt: expiresAt,
	}
	secret := "ek_" + rand.Text()
	digest := sha256.Sum256([]byte(secret))
	realtimeGrants.Lock()
	defer realtimeGrants.Unlock()
	if len(realtimeGrants.byDigest) >= 1024 {
		return "", false
	}
	count := 0
	for _, g := range realtimeGrants.byDigest {
		if g.userID == grant.userID {
			count++
		}
	}
	if count >= 32 {
		return "", false
	}
	realtimeGrants.byDigest[digest] = grant
	time.AfterFunc(time.Until(time.Unix(expiresAt, 0)), func() {
		realtimeGrants.Lock()
		delete(realtimeGrants.byDigest, digest)
		realtimeGrants.Unlock()
	})
	return secret, true
}

func RealtimeScopedSession(c *gin.Context) string {
	return c.GetString(realtimeSessionKey)
}

func RealtimeTokenAuth(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	h := c.Request.Header
	scheme, raw, ok := strings.Cut(h.Get("Authorization"), " ")
	key := strings.TrimSpace(raw)
	// This entry point accepts a single Bearer token, not a channel pin,
	// WebSocket subprotocol or any of the legacy alternate key headers.
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(h.Values("Authorization")) != 1 ||
		h.Get("Sec-WebSocket-Protocol") != "" || key == "" || strings.ContainsAny(strings.TrimPrefix(key, "sk-"), "- \t") {
		abortWithOpenAiMessage(c, http.StatusUnauthorized, "A Bearer token is required.")
		return
	}
	h.Set("Authorization", "Bearer "+key)
	if !strings.HasPrefix(key, "ek_") {
		TokenAuth()(c)
		return
	}
	if c.FullPath() != "/v1/realtime/calls" && c.FullPath() != "/v1/live/sessions" {
		abortWithOpenAiMessage(c, http.StatusUnauthorized, "A client secret is only valid for creating WebRTC calls or Live sessions.")
		return
	}
	tokenAuth(func(key string) (*model.Token, error) {
		digest := sha256.Sum256([]byte(key))
		realtimeGrants.Lock()
		grant, found := realtimeGrants.byDigest[digest]
		realtimeGrants.Unlock()
		if !found || grant.expiresAt <= common.GetTimestamp() {
			return nil, model.ErrTokenInvalid
		}
		// Re-read the owner, key and limits rather than trusting an issuance
		// snapshot. A rotated, disabled or deleted token stops all new calls.
		token, err := model.GetTokenByIds(grant.tokenID, grant.userID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrDatabase
		}
		if err != nil || token.Status != common.TokenStatusEnabled ||
			(token.ExpiredTime != -1 && token.ExpiredTime <= common.GetTimestamp()) ||
			(!token.UnlimitedQuota && token.RemainQuota <= 0) || sha256.Sum256([]byte(token.Key)) != grant.parent {
			return nil, model.ErrTokenInvalid
		}
		c.Set(realtimeSessionKey, grant.session)
		return token, nil
	})(c)
}
