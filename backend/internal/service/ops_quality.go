package service

import (
	"context"
	"errors"
	"time"
)

const (
	QualityNewMetric   = "openai_quality_new_degraded"
	QualityRatioMetric = "openai_quality_degraded_ratio"
)

// QualityRepository keeps the account snapshot and discovery event in the same transaction.
type QualityRepository interface {
	SaveQualityReport(context.Context, int64, QualityReport) error
	ClaimPassiveQuality(context.Context, int64, int) (bool, error)
	QualitySummary(context.Context, *int64) (QualitySummary, error)
	QualityHistory(context.Context, *OpsDashboardFilter, int) ([]QualityBucket, error)
	QualityDiscoveries(context.Context, *int64, time.Time, time.Time) (int64, []int64, error)
}

type QualitySummary struct {
	Total    int64 `json:"total"`
	Healthy  int64 `json:"healthy"`
	Degraded int64 `json:"degraded"`
}

func (s QualitySummary) Ratio() (float64, bool) {
	known := s.Healthy + s.Degraded
	if known == 0 {
		return 0, false
	}
	return 100 * float64(s.Degraded) / float64(known), true
}

type QualityBucket struct {
	Index        int   `json:"index"`
	Healthy      int64 `json:"healthy"`
	Degraded     int64 `json:"degraded"`
	Inconclusive int64 `json:"inconclusive"`
	Failed       int64 `json:"failed"`
	New          int64 `json:"new_degraded"`
	Passive      int64 `json:"passive"`
}

type QualityDashboard struct {
	QualitySummary
	Start   time.Time       `json:"start"`
	End     time.Time       `json:"end"`
	Step    int             `json:"step_seconds"`
	History []QualityBucket `json:"history"`
}

func (s *OpsService) GetQualityDashboard(ctx context.Context, f *OpsDashboardFilter) (*QualityDashboard, error) {
	if err := s.RequireMonitoringEnabled(ctx); err != nil {
		return nil, err
	}
	if f == nil || f.StartTime.IsZero() || f.EndTime.Before(f.StartTime) {
		return nil, errors.New("invalid quality dashboard time range")
	}
	repo, ok := s.opsRepo.(QualityRepository)
	if !ok {
		return nil, errors.New("quality repository unavailable")
	}
	d := &QualityDashboard{Start: f.StartTime, End: f.EndTime, Step: 60, History: []QualityBucket{}}
	if f.Platform != "" && f.Platform != PlatformOpenAI {
		return d, nil
	}
	for _, step := range []int{60, 300, 900, 3600, 10800, 43200} {
		d.Step = step
		if f.EndTime.Sub(f.StartTime) <= time.Duration(72*step)*time.Second {
			break
		}
	}
	var err error
	if d.QualitySummary, err = repo.QualitySummary(ctx, f.GroupID); err != nil {
		return nil, err
	}
	d.History, err = repo.QualityHistory(ctx, f, d.Step)
	return d, err
}

// Limit each notification to discoveries since the last delivered window.
// Events may be pruned before history. The rule keeps the firing time,
// whose minute boundary is the exclusive end of the notified window.
func (s *OpsAlertEvaluatorService) qualityDiscoveries(ctx context.Context, rule *OpsAlertRule, group *int64, start, end time.Time) (float64, []int64, bool) {
	repo, ok := s.opsRepo.(QualityRepository)
	if !ok {
		return 0, nil, false
	}
	if rule.CreatedAt.After(start) {
		start = rule.CreatedAt
	}
	if rule.LastTriggeredAt != nil {
		if through := rule.LastTriggeredAt.Truncate(time.Minute); through.After(start) {
			start = through
		}
	}
	if !start.Before(end) {
		return 0, nil, true
	}
	count, ids, err := repo.QualityDiscoveries(ctx, group, start, end)
	return float64(count), ids, err == nil
}
