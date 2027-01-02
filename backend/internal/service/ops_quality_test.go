//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type qualityAlertTestRepo struct {
	silencedRuleRepo
	QualityRepository
	cooldown int
	through  *time.Time
	events   []*OpsAlertEvent
	summary  QualitySummary
}

func (r *qualityAlertTestRepo) ListAlertRules(context.Context) ([]*OpsAlertRule, error) {
	return []*OpsAlertRule{
		{ID: 1, CooldownMinutes: r.cooldown, LastTriggeredAt: r.through, Name: "new", Enabled: true, MetricType: QualityNewMetric, Operator: ">", Threshold: 0, WindowMinutes: 5},
		{ID: 2, Name: "ratio", Enabled: true, MetricType: QualityRatioMetric, Operator: ">", Threshold: 15, WindowMinutes: 5},
	}, nil
}
func (r *qualityAlertTestRepo) QualityDiscoveries(_ context.Context, _ *int64, start, end time.Time) (int64, []int64, error) {
	if end.Sub(start) < 5*time.Minute {
		return 0, nil, nil
	}
	return 1, []int64{91}, nil
}
func (r *qualityAlertTestRepo) QualitySummary(context.Context, *int64) (QualitySummary, error) {
	return r.summary, nil
}
func (r *qualityAlertTestRepo) CreateAlertEvent(_ context.Context, e *OpsAlertEvent) (*OpsAlertEvent, error) {
	if e.RuleID == 1 {
		r.through = &e.FiredAt
	}
	r.events = append(r.events, e)
	e.ID = int64(len(r.events))
	return e, nil
}
func (r *qualityAlertTestRepo) GetLatestAlertEvent(_ context.Context, id int64) (*OpsAlertEvent, error) {
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].RuleID == id {
			return r.events[i], nil
		}
	}
	return nil, nil
}
func (r *qualityAlertTestRepo) GetActiveAlertEvent(ctx context.Context, id int64) (*OpsAlertEvent, error) {
	e, _ := r.GetLatestAlertEvent(ctx, id)
	if e != nil && e.Status == OpsAlertStatusFiring {
		return e, nil
	}
	return nil, nil
}
func (r *qualityAlertTestRepo) UpdateAlertEventStatus(_ context.Context, id int64, status string, _ *time.Time) error {
	r.events[id-1].Status = status
	return nil
}

func TestQualityAlertEvents(t *testing.T) {
	repo := &qualityAlertTestRepo{summary: QualitySummary{Total: 20, Healthy: 8, Degraded: 2}}
	ops := NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	evaluate := func() { NewOpsAlertEvaluatorService(ops, repo, nil, nil, nil, nil).evaluateOnce(time.Minute) }
	evaluate()
	require.Len(t, repo.events, 2)
	require.Equal(t, []int64{91}, repo.events[0].Dimensions["account_ids"])
	require.Contains(t, repo.events[0].Description, "91")
	require.Equal(t, 20.0, *repo.events[1].MetricValue)
	require.Equal(t, PlatformOpenAI, repo.events[1].Dimensions["platform"])
	evaluate()
	require.Len(t, repo.events, 2)
	require.Equal(t, OpsAlertStatusResolved, repo.events[0].Status)
	require.Equal(t, OpsAlertStatusFiring, repo.events[1].Status)
	repo.summary = QualitySummary{Total: 20}
	evaluate()
	require.Equal(t, OpsAlertStatusFiring, repo.events[1].Status)
	repo.summary.Healthy = 1
	evaluate()
	require.Equal(t, OpsAlertStatusResolved, repo.events[1].Status)
}

func TestQualityDiscoverySurvivesAlertCleanup(t *testing.T) {
	repo := &qualityAlertTestRepo{}
	ops := NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	NewOpsAlertEvaluatorService(ops, repo, nil, nil, nil, nil).evaluateOnce(time.Minute)
	require.Len(t, repo.events, 1)
	repo.events = nil
	NewOpsAlertEvaluatorService(ops, repo, nil, nil, nil, nil).evaluateOnce(time.Minute)
	require.Empty(t, repo.events)
}

func TestQualityDiscoveryCooldownSurvivesCleanup(t *testing.T) {
	previous := time.Now().UTC().Add(-10 * time.Minute)
	repo := &qualityAlertTestRepo{through: &previous, cooldown: 30}
	ops := NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	NewOpsAlertEvaluatorService(ops, repo, nil, nil, nil, nil).evaluateOnce(time.Minute)
	require.Empty(t, repo.events)
	repo.cooldown = 5
	NewOpsAlertEvaluatorService(ops, repo, nil, nil, nil, nil).evaluateOnce(time.Minute)
	require.Len(t, repo.events, 1)
}

func TestQualityAlertSilenceMatchesImplicitPlatform(t *testing.T) {
	repo := &qualityAlertTestRepo{}
	ops := NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	silence, err := ops.CreateAlertSilence(context.Background(), &OpsAlertSilence{RuleID: 1, Until: time.Now().Add(time.Hour)})
	require.NoError(t, err)
	require.Equal(t, PlatformOpenAI, silence.Platform)
	NewOpsAlertEvaluatorService(ops, repo, nil, nil, nil, nil).evaluateOnce(time.Minute)
	require.Empty(t, repo.events)
}
