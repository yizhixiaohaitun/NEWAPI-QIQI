package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// No persisted IP ban list. No decision based on a request-supplied first hop.
type guardIngress struct {
	local []netip.Addr
}

// Only attribute direct public TCP peers. The Docker bridge also carries
// traffic other than the reverse proxy: its gateway is not a trust anchor.
// Forwarding headers never participate in enforcement.
func InitGuardIngress() {
	if !model.RegistrationReviewEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	local, err := net.DefaultResolver.LookupNetIP(ctx, "ip", "xingai.ai")
	if err != nil || len(local) == 0 {
		common.SysLog("denial guard: source verification unavailable")
		return
	}
	denials.ingress = guardIngress{local: local}
	common.SysLog("denial guard: direct public peers only; forwarded sources unverified")
}

var nonPublicRanges = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32")}

func (g guardIngress) source(r *http.Request) netip.Addr {
	if len(g.local) == 0 {
		return netip.Addr{}
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip := peer.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return netip.Addr{}
	}
	for _, a := range g.local {
		if ip == a.Unmap() {
			return netip.Addr{}
		}
	}
	for _, p := range nonPublicRanges {
		if p.Contains(ip) {
			return netip.Addr{}
		}
	}
	return ip
}

const guardWindow int64 = 60
const sourceCooldown int64 = 300
const maxGuardEntries = 32768
const burstUsers = 8
const fastDenialKey = "local_empty_wallet_guard"

type signupTrace struct {
	at                         int64
	signup, login, createdFrom netip.Addr
	key                        int
	loggedIn                   bool
}
type denialKey struct{ user, token int }
type sourceBurst struct {
	start, until int64
	users        [burstUsers]int
	count        int
}
type denialGuard struct {
	ingress guardIngress
	mu      sync.Mutex
	traces  map[int]signupTrace
	repeats map[denialKey]int64
	sources map[netip.Addr]sourceBurst
	sweep   int64
}

var denials = newDenialGuard()

func newDenialGuard() *denialGuard {
	return &denialGuard{traces: make(map[int]signupTrace), repeats: make(map[denialKey]int64), sources: make(map[netip.Addr]sourceBurst)}
}
func (g *denialGuard) expire(now int64) {
	if now < g.sweep {
		return
	}
	g.sweep = now + guardWindow
	for id, t := range g.traces {
		if now >= t.at+72*3600 {
			delete(g.traces, id)
		}
	}
	for k, end := range g.repeats {
		if now >= end {
			delete(g.repeats, k)
		}
	}
	for src, b := range g.sources {
		if now >= b.start+guardWindow && now >= b.until {
			delete(g.sources, src)
		}
	}
}
func ObserveRegistration(c *gin.Context, u *model.User) {
	if !model.RegistrationReviewEnabled() || u.CreatedByAdmin || u.Role != common.RoleCommonUser || u.Id <= 0 {
		return
	}
	g := denials
	src := g.ingress.source(c.Request)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expire(common.GetTimestamp())
	if len(g.traces) < maxGuardEntries {
		g.traces[u.Id] = signupTrace{at: u.CreatedAt, signup: src}
	}
}
func ObserveLogin(c *gin.Context, id int) {
	if !model.RegistrationReviewEnabled() {
		return
	}
	g := denials
	src := g.ingress.source(c.Request)
	now := common.GetTimestamp()
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.traces[id]
	if ok && !t.loggedIn && t.at <= now && now <= t.at+30 {
		t.login = src
		t.loggedIn = true
		g.traces[id] = t
	}
}
func ObserveManualKey(c *gin.Context, token *model.Token) {
	if !model.RegistrationReviewEnabled() {
		return
	}
	g := denials
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.traces[token.UserId]
	if t.loggedIn && t.at <= token.CreatedTime && token.CreatedTime <= t.at+30 && t.key == 0 {
		t.key = token.Id
		t.createdFrom = g.ingress.source(c.Request)
		g.traces[token.UserId] = t
	}
}
func (g *denialGuard) linked(k denialKey, src netip.Addr, now int64) bool {
	t := g.traces[k.user]
	return src.IsValid() && src == t.signup && src == t.login && src == t.createdFrom && t.loggedIn && t.key == k.token && t.key > 0 && t.at <= now && now < t.at+72*3600
}
func (g *denialGuard) candidate(k denialKey, src netip.Addr, now int64) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expire(now)
	if b := g.sources[src]; src.IsValid() && b.until > now && g.linked(k, src, now) {
		return b.until
	}
	if g.repeats[k] > now {
		return g.repeats[k]
	}
	return 0
}

// This signal comes only from the local empty-wallet check, never from a
// provider 429, a token limit or a precharge larger than a positive balance.
func (g *denialGuard) rejected(k denialKey, src netip.Addr, now int64) {
	if k.user <= 0 || k.token <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.expire(now)
	if len(g.repeats) < maxGuardEntries && g.repeats[k] <= now {
		g.repeats[k] = now + guardWindow
	}
	if !g.linked(k, src, now) {
		// The signup cadence is still useful when ingress is unknown. Group it
		// for observation only, never as evidence of a shared address.
		trace := g.traces[k.user]
		if !trace.loggedIn || trace.key != k.token || now < trace.at || now >= trace.at+72*3600 {
			return
		}
		src = netip.Addr{}
	}
	b, exists := g.sources[src]
	if !exists && len(g.sources) >= maxGuardEntries {
		return
	}
	if b.until > now {
		return
	}
	if !exists || now >= b.start+guardWindow {
		b = sourceBurst{start: now}
	}
	for _, id := range b.users[:b.count] {
		if id == k.user {
			return
		}
	}
	if b.count == burstUsers {
		return
	}
	b.users[b.count] = k.user
	b.count++
	if b.count == burstUsers && !src.IsValid() {
		common.SysLog("denial guard: rapid signup/login/key cluster; no verified shared peer; observation only")
	}
	if b.count == burstUsers && src.IsValid() {
		b.until = now + sourceCooldown
		common.SysLog("denial guard: rapid signup/login/key cluster on a verified public peer; limited for five minutes")
	}
	g.sources[src] = b
}

// A recovered account is immediately removed from both signals. Traffic
// from other users of the same egress address keeps its own eligibility.
func (g *denialGuard) recovered(k denialKey) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.repeats, k)
	delete(g.traces, k.user)
}

func FastDenial(c *gin.Context) bool { return c.GetBool(fastDenialKey) }

type walletAtPricing struct{ user, balance int }

func walletQuotaForBilling(c *gin.Context, user int) (int, error) {
	if model.VerifiedRegistrationReview() {
		return model.GetUserQuota(user, true)
	}
	if c != nil && model.RegistrationReviewEnabled() {
		if v, ok := c.Get("guard_wallet"); ok {
			if w, ok := v.(walletAtPricing); ok && w.user == user {
				return w.balance, nil
			}
		}
	}
	return model.GetUserQuota(user, false)
}

// This hook only runs on the non-free branch. Read fresh eligibility AFTER
// authentication, parsing and pricing and never cache a denial decision.
func PreConsumePricedRelay(c *gin.Context, quota int, info *relaycommon.RelayInfo) *types.NewAPIError {
	if !model.RegistrationReviewEnabled() || info == nil || c == nil || c.Request == nil || info.QuotaClamp != nil || quota < 0 || info.PriceData.FreeModel || common.NormalizeBillingPreference(info.UserSetting.BillingPreference) == "subscription_only" {
		return PreConsumeBilling(c, quota, info)
	}
	k := denialKey{info.UserId, c.GetInt("token_id")}
	src := denials.ingress.source(c.Request)
	now := common.GetTimestamp()
	until := denials.candidate(k, src, now)
	if until > now {
		wallet, err := model.ReadGuardWallet(c.Request.Context(), k.user)
		if err != nil {
			return PreConsumeBilling(c, quota, info)
		}
		if wallet.Status != common.UserStatusEnabled {
			return types.NewErrorWithStatusCode(fmt.Errorf("account disabled"), types.ErrorCodeInvalidRequest, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		if wallet.Empty {
			c.Set(fastDenialKey, true)
			c.Header("Retry-After", strconv.FormatInt(until-now, 10))
			return newLocalQuotaExhaustedError(fmt.Errorf("用户额度不足, 剩余额度: %s", logger.FormatQuota(0)), types.ErrorCodeInsufficientUserQuota)
		}
		denials.recovered(k)
		c.Set("guard_wallet", walletAtPricing{k.user, wallet.Quota})
		return PreConsumeBilling(c, quota, info)
	}
	err := PreConsumeBilling(c, quota, info)
	if err != nil && err.GetErrorCode() == types.ErrorCodeInsufficientUserQuota && c.GetBool("guard_empty_wallet") {
		denials.rejected(k, src, now)
	}
	return err
}
