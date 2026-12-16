package service

import (
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestXingaiVerifiedWalletPosting(t *testing.T) {
	truncate(t)
	old := model.RegistrationPolicy
	model.RegistrationPolicy = model.VerifiedRegistrationPolicy
	t.Cleanup(func() { model.RegistrationPolicy = old })
	u := &model.User{Id: 813, Username: "verified-posting", Quota: 30000, AccountReviewTracked: true, AccountQualifiedAt: -10}
	require.NoError(t, model.DB.Create(u).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{UserId: u.Id, IsPlayground: true}
	state := func(mark int64, quota int) {
		var stored model.User
		require.NoError(t, model.DB.Take(&stored, u.Id).Error)
		require.Equal(t, mark, stored.AccountQualifiedAt)
		require.Equal(t, quota, stored.Quota)
	}
	session, e := NewBillingSession(ctx, info, 120)
	require.Nil(t, e)
	info.Billing = session
	state(-11, 29880)
	require.True(t, model.UpdateUserUsedQuotaAndRequestCount(u.Id, 90))
	require.NoError(t, session.Settle(90))
	state(-11, 29910)
	receiptAfterPosting(info, true)
	receiptAfterPosting(info, true)
	state(-10, 29910)
	session, e = NewBillingSession(ctx, info, 10)
	require.Nil(t, e)
	info.Billing = session
	require.NoError(t, session.Settle(10))
	receiptAfterPosting(info, false)
	receiptAfterPosting(info, true)
	state(-11, 29900)
	require.NoError(t, PostConsumeQuota(info, 1, 0, false))
	state(-12, 29899)
}
