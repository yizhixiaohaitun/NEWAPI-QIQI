package model

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

const (
	ModelProbeSourceAll    = "all"
	ModelProbeSourceLive   = "live"
	ModelProbeSourceActive = "active"
)

var ErrInvalidModelProbeSource = errors.New("source must be all, live, or active")

// ModelProbeResult persists only probe metadata. Probe request and response
// bodies are deliberately excluded from this schema.
type ModelProbeResult struct {
	Id              int    `json:"id"`
	CreatedAt       int64  `json:"created_at" gorm:"bigint;index"`
	ChannelId       int    `json:"channel_id" gorm:"index"`
	ChannelName     string `json:"channel_name" gorm:"type:varchar(191)"`
	RequestModel    string `json:"request_model" gorm:"type:varchar(191);index"`
	DeclaredModel   string `json:"declared_model" gorm:"type:varchar(191);index"`
	ActualModel     string `json:"actual_model" gorm:"type:varchar(191)"`
	IdStatus        string `json:"id_status" gorm:"type:varchar(24)"`
	ExpectedTokens  *int   `json:"expected_tokens"`
	ActualTokens    *int   `json:"actual_tokens"`
	TokenDelta      *int   `json:"token_delta"`
	TokenTolerance  int    `json:"token_tolerance"`
	TokenStatus     string `json:"token_status" gorm:"type:varchar(24)"`
	Conclusion      string `json:"conclusion" gorm:"type:varchar(24);index"`
	Error           string `json:"error" gorm:"type:varchar(500)"`
	Source          string `json:"source" gorm:"type:varchar(24);index"`
	IsStream        bool   `json:"is_stream"`
	RewrittenTokens *int   `json:"rewritten_tokens"`
	ActionTaken     string `json:"action_taken" gorm:"type:varchar(32)"`
	Notified        bool   `json:"notified"`
	RequestId       string `json:"request_id" gorm:"type:varchar(64);index"`
}

func (ModelProbeResult) TableName() string { return "model_probe_results" }

func CreateModelProbeResult(result *ModelProbeResult) error {
	if result == nil {
		return errors.New("model probe result is nil")
	}
	if DB == nil {
		return errors.New("model probe database is not initialized")
	}
	if result.CreatedAt == 0 {
		result.CreatedAt = time.Now().Unix()
	}
	return DB.Create(result).Error
}

type ModelProbeResultFilter struct {
	Limit      int
	Source     string
	ChannelID  int
	Conclusion string
}

func filterModelProbeSource(query *gorm.DB, source string) (*gorm.DB, error) {
	switch source {
	case ModelProbeSourceAll:
		return query, nil
	case ModelProbeSourceLive:
		return query.Where("source = ?", ModelProbeSourceLive), nil
	case ModelProbeSourceActive:
		// Rows created before the source column was added are manual probes.
		return query.Where("(source = ? OR source IS NULL OR source = ?)", ModelProbeSourceActive, ""), nil
	default:
		return nil, ErrInvalidModelProbeSource
	}
}

func ListModelProbeResults(limit int) ([]ModelProbeResult, error) {
	return ListFilteredModelProbeResults(ModelProbeResultFilter{Limit: limit, Source: ModelProbeSourceAll})
}

func ListFilteredModelProbeResults(filter ModelProbeResultFilter) ([]ModelProbeResult, error) {
	query, err := filterModelProbeSource(DB, filter.Source)
	if err != nil {
		return nil, err
	}
	if filter.ChannelID > 0 {
		query = query.Where("channel_id = ?", filter.ChannelID)
	}
	if filter.Conclusion != "" {
		query = query.Where("conclusion = ?", filter.Conclusion)
	}
	limit := filter.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	results := make([]ModelProbeResult, 0, limit)
	if err := query.Order("CASE WHEN conclusion = 'suspicious' THEN 0 WHEN conclusion = 'failed' THEN 1 ELSE 2 END").
		Order("id DESC").Limit(limit).Find(&results).Error; err != nil {
		return nil, err
	}
	for i := range results {
		if results[i].Source == "" {
			results[i].Source = ModelProbeSourceActive
		}
	}
	return results, nil
}

func DeleteModelProbeResults(source string) (int64, error) {
	query, err := filterModelProbeSource(DB, source)
	if err != nil {
		return 0, err
	}
	if source == ModelProbeSourceAll {
		query = query.Session(&gorm.Session{AllowGlobalUpdate: true})
	}
	result := query.Delete(&ModelProbeResult{})
	return result.RowsAffected, result.Error
}
