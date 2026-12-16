package service

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var verifiedReviewAt, verifiedReviewSince atomic.Int64

func StartAccountClosureTask() {
	if !common.IsMasterNode || model.DB == nil {
		return
	}
	mode := os.Getenv("ACCOUNT_AUTO_CLOSURE_MODE")
	switch mode {
	case "off":
		return
	case "preview", "enforce":
	case "":
		mode = "enforce"
	default:
		common.SysError("invalid ACCOUNT_AUTO_CLOSURE_MODE; account closure is off")
		return
	}
	go func() {
		after := 0
		first := true
		if model.VerifiedRegistrationReview() {
			common.SysLog("registration review: xingai-verified010, age >= 72h, total < 0.10 USD, positive evidence only, mode=" + mode)
		} else if model.RegistrationReviewEnabled() {
			common.SysLog("registration review: total72, verified payments protected, mode=" + mode)
		}
		interval := time.Minute
		if mode == "preview" {
			interval = time.Hour
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			now := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if model.RegistrationReviewEnabled() {
				batch, err := model.ReviewRegistrations(ctx, now, after, 200, mode == "preview")
				after = batch.NextID
				if err == nil && mode == "enforce" && batch.VerifiedSince > 0 {
					verifiedReviewSince.Store(batch.VerifiedSince)
					verifiedReviewAt.Store(now.Unix())
				}
				if mode == "enforce" && !model.VerifiedRegistrationReview() {
					for _, id := range batch.Suspensions {
						common.SysLog(fmt.Sprintf("registration review: disabled account %d after 72 hours; unpaid, total quota (used + remaining) <= 1 USD", id))
					}
				}
				if (err == nil && first && model.VerifiedRegistrationReview()) || len(batch.Suspensions)+batch.Retained+batch.Deferred > 0 {
					first = false
					common.SysLog(fmt.Sprintf("registration review %s: suspend=%d retain=%d defer=%d", mode, len(batch.Suspensions), batch.Retained, batch.Deferred))
				}
				if err != nil {
					common.SysError("registration review held: " + err.Error())
				}
			} else if model.RegistrationPolicy != "legacy" {
				cancel()
				return
			} else if mode == "preview" {
				count, err := model.PreviewAccountClosures(ctx, now)
				if err != nil {
					common.SysError("automatic account closure preview: " + err.Error())
				} else {
					common.SysLog(fmt.Sprintf("automatic account closure preview: %d eligible accounts", count))
				}
			} else {
				ids, err := model.CloseExpiredAccounts(ctx, now, 200)
				for _, id := range ids {
					common.SysLog(fmt.Sprintf("automatically closed account %d: balance threshold was not reached in 72 hours", id))
				}
				if err != nil {
					common.SysError("automatic account closure: " + err.Error())
				}
			}
			cancel()
			<-ticker.C
		}
	}()
}
