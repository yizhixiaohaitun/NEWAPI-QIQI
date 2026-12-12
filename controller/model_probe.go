package controller

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

func GetModelProbe(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	channelID := 0
	if raw := c.Query("channel_id"); raw != "" {
		var err error
		channelID, err = strconv.Atoi(raw)
		if err != nil || channelID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "channel_id must be a positive integer"})
			return
		}
	}
	conclusion := c.Query("conclusion")
	switch conclusion {
	case "", service.ProbeConclusionPassed, service.ProbeConclusionSuspicious, service.ProbeConclusionFailed, service.ProbeConclusionUnknown:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid conclusion"})
		return
	}
	results, err := model.ListFilteredModelProbeResults(model.ModelProbeResultFilter{
		Limit: limit, Source: c.DefaultQuery("source", model.ModelProbeSourceAll), ChannelID: channelID, Conclusion: conclusion,
	})
	if errors.Is(err, model.ErrInvalidModelProbeSource) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"results": results,
			// The process-wide comparison counter is independent of history and filters.
			"summary": gin.H{"total_checked": service.LiveModelProbeTotalChecked()},
		},
	})
}

func DeleteModelProbe(c *gin.Context) {
	// Treat an explicitly malformed or ambiguous source as invalid, never as
	// an omitted source that requests deletion of all history.
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || (len(query) != 0 && (len(query) != 1 || len(query["source"]) != 1)) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": model.ErrInvalidModelProbeSource.Error()})
		return
	}
	source := model.ModelProbeSourceAll
	if query.Has("source") {
		source = query.Get("source")
	}
	deleted, err := model.DeleteModelProbeResults(source)
	if errors.Is(err, model.ErrInvalidModelProbeSource) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"deleted": deleted}})
}

func GetModelProbeSettings(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": operation_setting.GetLiveModelProbeSettings()})
}

func UpdateModelProbeSettings(c *gin.Context) {
	body, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid settings body"})
		return
	}
	settings, err := operation_setting.ParseLiveModelProbeSettings(string(body))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	value, err := common.Marshal(settings)
	if err == nil {
		err = model.UpdateOption(operation_setting.LiveModelProbeSettingOption, string(value))
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": settings})
}
