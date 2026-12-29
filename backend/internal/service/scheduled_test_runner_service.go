package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"
)

const scheduledTestDefaultMaxWorkers = 10

const (
	scheduledTestRunnerLeaderLockKey = "scheduled_test:runner"
	// Bounded above runDuePlans' 5-minute context so a crashed holder expires cleanly.
	scheduledTestRunnerLeaderLockTTL = 6 * time.Minute
)

// ScheduledTestRunnerService periodically scans due test plans and executes them.
type ScheduledTestRunnerService struct {
	planRepo       ScheduledTestPlanRepository
	scheduledSvc   *ScheduledTestService
	accountTestSvc *AccountTestService
	rateLimitSvc   *RateLimitService
	cfg            *config.Config

	lockCache  LeaderLockCache
	db         *sql.DB
	instanceID string

	cron      *cron.Cron
	startOnce sync.Once
	stopOnce  sync.Once
}

// NewScheduledTestRunnerService creates a new runner.
func NewScheduledTestRunnerService(
	planRepo ScheduledTestPlanRepository,
	scheduledSvc *ScheduledTestService,
	accountTestSvc *AccountTestService,
	rateLimitSvc *RateLimitService,
	cfg *config.Config,
) *ScheduledTestRunnerService {
	return &ScheduledTestRunnerService{
		planRepo:       planRepo,
		scheduledSvc:   scheduledSvc,
		accountTestSvc: accountTestSvc,
		rateLimitSvc:   rateLimitSvc,
		cfg:            cfg,
		instanceID:     uuid.NewString(),
	}
}

// SetLeaderLock injects cross-instance mutual exclusion so blue/green workers
// or multi-replica deployments never execute the same due test plan twice.
func (s *ScheduledTestRunnerService) SetLeaderLock(lockCache LeaderLockCache, db *sql.DB) {
	if s == nil {
		return
	}
	s.lockCache = lockCache
	s.db = db
}

// Start begins the cron ticker (every minute).
func (s *ScheduledTestRunnerService) Start() {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		loc := time.Local
		if s.cfg != nil {
			if parsed, err := time.LoadLocation(s.cfg.Timezone); err == nil && parsed != nil {
				loc = parsed
			}
		}

		c := cron.New(cron.WithParser(scheduledTestCronParser), cron.WithLocation(loc))
		_, err := c.AddFunc("* * * * *", func() { s.runScheduled() })
		if err != nil {
			logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] not started (invalid schedule): %v", err)
			return
		}
		s.cron = c
		s.cron.Start()
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] started (tick=every minute)")
	})
}

// Stop gracefully shuts down the cron scheduler.
func (s *ScheduledTestRunnerService) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		if s.cron != nil {
			ctx := s.cron.Stop()
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
				logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] cron stop timed out")
			}
		}
	})
}

func (s *ScheduledTestRunnerService) runScheduled() {
	// Delay 10s so execution lands at ~:10 of each minute instead of :00.
	time.Sleep(10 * time.Second)
	s.runDuePlans()
}

func (s *ScheduledTestRunnerService) runDuePlans() {
	lockCtx, lockCancel := context.WithTimeout(context.Background(), 2*time.Second)
	release, ok := tryAcquireSingletonLeaderLock(lockCtx, s.lockCache, s.db, scheduledTestRunnerLeaderLockKey, s.instanceID, scheduledTestRunnerLeaderLockTTL)
	lockCancel()
	if !ok {
		return
	}
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	now := time.Now()
	plans, err := s.planRepo.ListDue(ctx, now)
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] ListDue error: %v", err)
		return
	}
	if len(plans) == 0 {
		return
	}

	logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] found %d due plans", len(plans))

	sem := make(chan struct{}, scheduledTestDefaultMaxWorkers)
	var wg sync.WaitGroup

	// Share only within this scan, even when the worker limit would otherwise
	// start the same account's next plan after the first probe has finished.
	var groups [][]*ScheduledTestPlan
	qualityGroup := make(map[int64]int)
	for _, plan := range plans {
		if plan.QualityCheck {
			if i, ok := qualityGroup[plan.AccountID]; ok {
				groups[i] = append(groups[i], plan)
				continue
			}
			qualityGroup[plan.AccountID] = len(groups)
		}
		groups = append(groups, []*ScheduledTestPlan{plan})
	}

	for _, group := range groups {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			plan := group[0]
			if plan.QualityCheck {
				results := s.runQualityPlans(ctx, group)
				for i, p := range group {
					s.finishPlan(ctx, p, &results[i])
				}
				return
			}
			result, err := s.accountTestSvc.RunTestBackground(ctx, plan.AccountID, plan.ModelID)
			if err != nil {
				logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d RunTestBackground error: %v", plan.ID, err)
				return
			}
			s.finishPlan(ctx, plan, result)
		}()
	}

	wg.Wait()
}

func (s *ScheduledTestRunnerService) finishPlan(ctx context.Context, plan *ScheduledTestPlan, result *ScheduledTestResult) {
	if err := s.scheduledSvc.SaveResult(ctx, plan.ID, plan.MaxResults, result); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d SaveResult error: %v", plan.ID, err)
	}

	// Auto-recover account if test succeeded and auto_recover is enabled.
	if !plan.QualityCheck && result.Status == "success" && plan.AutoRecover {
		s.tryRecoverAccount(ctx, plan.AccountID, plan.ID)
	}

	nextRun, err := computeNextRun(plan.CronExpression, time.Now())
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d computeNextRun error: %v", plan.ID, err)
		return
	}

	if err := s.planRepo.UpdateAfterRun(ctx, plan.ID, time.Now(), nextRun); err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d UpdateAfterRun error: %v", plan.ID, err)
	}
}

func (s *ScheduledTestRunnerService) runQualityPlans(ctx context.Context, plans []*ScheduledTestPlan) []ScheduledTestResult {
	start := time.Now()
	accountID := plans[0].AccountID
	report, err := s.accountTestSvc.CheckOpenAIQuality(ctx, accountID)
	sample := ScheduledTestResult{StartedAt: start, FinishedAt: time.Now(), LatencyMs: time.Since(start).Milliseconds()}
	if err != nil {
		sample.Status = "failed"
		sample.ErrorMessage = err.Error()
	} else {
		sample.Status = report.Status
		data, _ := json.Marshal(report)
		sample.ResponseText = string(data)
	}

	// SaveResult assigns a plan ID. Each plan needs its own copy and retains
	// its own opt-in, even if the first plan is observation-only.
	results := make([]ScheduledTestResult, len(plans))
	paused := false
	for i, plan := range plans {
		results[i] = sample
		if paused || sample.Status != "degraded" || !plan.PauseOnDegradation {
			continue
		}
		// A plan can be paused, deleted or changed while the two requests run.
		current, err := s.planRepo.GetByID(ctx, plan.ID)
		if err == nil && current.Enabled && current.QualityCheck && current.PauseOnDegradation && current.AccountID == accountID {
			err = s.accountTestSvc.accountRepo.SetTempUnschedulable(ctx, accountID, time.Now().Add(30*time.Minute), "OpenAI quality check: top_p=0.98 and audio="+report.Audio)
			paused = err == nil
		}
		if err != nil {
			results[i].ErrorMessage = "Failed to apply quality cooldown: " + err.Error()
		}
	}
	return results
}

// tryRecoverAccount attempts to recover an account from recoverable runtime state.
func (s *ScheduledTestRunnerService) tryRecoverAccount(ctx context.Context, accountID int64, planID int64) {
	if s.rateLimitSvc == nil {
		return
	}

	recovery, err := s.rateLimitSvc.RecoverAccountAfterSuccessfulTest(ctx, accountID)
	if err != nil {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d auto-recover failed: %v", planID, err)
		return
	}
	if recovery == nil {
		return
	}

	if recovery.ClearedError {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d auto-recover: account=%d recovered from error status", planID, accountID)
	}
	if recovery.ClearedRateLimit {
		logger.LegacyPrintf("service.scheduled_test_runner", "[ScheduledTestRunner] plan=%d auto-recover: account=%d cleared rate-limit/runtime state", planID, accountID)
	}
}
