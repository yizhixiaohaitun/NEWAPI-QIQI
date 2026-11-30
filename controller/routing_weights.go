package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetRoutingWeightOptions(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	group := c.Query("group")
	if len(group) > 255 || group == "auto" {
		routingWeightError(c, http.StatusBadRequest, "请选择实际分组")
		return
	}
	out, err := model.GetRoutingWeightOptions(group)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, out)
}

func GetRoutingWeights(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	group := c.Query("group")
	if group == "" || len(group) > 255 || group == "auto" {
		routingWeightError(c, http.StatusBadRequest, "请选择实际分组，自动分组不会跨组抽签")
		return
	}
	name := c.Query("model")
	if name == "" || len(name) > 255 {
		routingWeightError(c, http.StatusBadRequest, "请填写有效的原始模型名")
		return
	}
	path := c.Query("path")
	if !strings.HasPrefix(path, "/") || len(path) > 2048 || strings.ContainsAny(path, "?#\r\n") {
		routingWeightError(c, http.StatusBadRequest, "请填写不含查询参数的请求路径")
		return
	}
	retry, err := strconv.Atoi(c.DefaultQuery("retry", "0"))
	if err != nil || retry < 0 {
		routingWeightError(c, http.StatusBadRequest, "重试序号必须是非负整数")
		return
	}
	excluded, err := parseRoutingWeightExclusions(c.Query("excluded"))
	if err != nil {
		routingWeightError(c, http.StatusBadRequest, err.Error())
		return
	}
	experience := c.DefaultQuery("experience", "nonstream")
	if experience != "stream" && experience != "nonstream" {
		routingWeightError(c, http.StatusBadRequest, "请求体验必须是 stream 或 nonstream")
		return
	}
	out, err := model.GetRoutingWeightSnapshotForExperience(group, name, path, retry, excluded, experience == "stream")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, out)
}

func parseRoutingWeightExclusions(value string) (map[int]bool, error) {
	if value == "" {
		return nil, nil
	}
	if len(value) > 2048 || strings.Count(value, ",") >= 100 {
		return nil, errors.New("一次最多可排除一百个渠道")
	}
	excluded := make(map[int]bool)
	for part := range strings.SplitSeq(value, ",") {
		id, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || id <= 0 {
			return nil, errors.New("排除渠道请填写用逗号分隔的正整数编号")
		}
		excluded[id] = true
	}
	return excluded, nil
}

type routingWeightUpdate struct {
	ID               int    `json:"id"`
	Weight           string `json:"weight"`
	Priority         string `json:"priority"`
	ExpectedWeight   string `json:"expected_weight"`
	ExpectedPriority string `json:"expected_priority"`
}

func UpdateRoutingWeights(c *gin.Context) {
	var req routingWeightUpdate
	if err := c.ShouldBindJSON(&req); err != nil || req.ID <= 0 {
		routingWeightError(c, http.StatusBadRequest, "渠道编号或更新格式无效")
		return
	}
	weight, err := strconv.ParseUint(req.Weight, 10, 31)
	if err != nil {
		routingWeightError(c, http.StatusBadRequest, "权重必须是 0 到 2147483647 之间的整数")
		return
	}
	priority, err := strconv.ParseInt(req.Priority, 10, 64)
	if err != nil {
		routingWeightError(c, http.StatusBadRequest, "优先级必须在有符号六十四位整数范围内")
		return
	}
	oldWeight, errW := strconv.ParseUint(req.ExpectedWeight, 10, strconv.IntSize)
	oldPriority, errP := strconv.ParseInt(req.ExpectedPriority, 10, 64)
	if errW != nil || errP != nil {
		routingWeightError(c, http.StatusBadRequest, "请刷新后再修改渠道权重")
		return
	}
	name, fields, err := model.SaveChannelRoutingWeight(req.ID, uint(weight), priority, uint(oldWeight), oldPriority)
	if errors.Is(err, model.ErrRoutingWeightConflict) {
		routingWeightError(c, http.StatusConflict, err.Error())
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		routingWeightError(c, http.StatusNotFound, "渠道已不存在")
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(fields) != 0 {
		recordManageAudit(c, "channel.update", map[string]any{
			"id": req.ID, "name": name, "changed_fields": fields,
		})
	}
	common.ApiSuccess(c, gin.H{"id": req.ID, "weight": strconv.FormatUint(weight, 10), "priority": strconv.FormatInt(priority, 10)})
}

func routingWeightError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "message": message})
}
