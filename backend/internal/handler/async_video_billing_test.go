//go:build unit

package handler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type asyncVideoBillingRepo struct {
	service.UsageBillingRepository
	applied chan string
	err     error
}

func (r *asyncVideoBillingRepo) Apply(_ context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
	r.applied <- cmd.RequestID
	return &service.UsageBillingApplyResult{}, r.err
}

type asyncVideoBindings struct {
	grokMediaSlotBindings
	released chan error
}

func (b *asyncVideoBindings) ReleaseGrokVideoBilled(ctx context.Context, key string) error {
	err := ctx.Err()
	if _, ok := ctx.Deadline(); !ok {
		err = errors.New("claim cleanup must have a deadline")
	}
	if err == nil {
		delete(b.billed, key)
	}
	b.released <- err
	return err
}

func TestSeedanceVideoBillingAfterClaim(t *testing.T) {
	cfg := &config.Config{}
	billing := service.NewBillingService(cfg, nil)
	bindings := &asyncVideoBindings{released: make(chan error, 1)}
	gateway := service.NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, bindings, cfg, nil, nil,
		billing, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, billing), nil, nil, nil, nil)
	h := &OpenAIGatewayHandler{gatewayService: gateway}
	c, _ := grokMediaSlotContext(t.Context(), false)
	key, _ := middleware.GetAPIKeyFromContext(c)
	key.Group.Platform = service.PlatformOpenAI
	price := 0.3
	key.Group.ModelPricing = []service.ChannelModelPricing{{
		Models: []string{"doubao-seedance"}, BillingMode: service.BillingModeVideo, PerRequestPrice: &price,
	}}
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	id := service.SeedanceTaskKey("by-second")
	pending := service.GrokVideoPendingBilling{Model: "doubao-seedance", VideoDurationSeconds: 6, VideoResolution: "4k", HasVideoInput: true}
	require.NoError(t, gateway.StoreGrokVideoPendingBilling(t.Context(), id, subject.UserID, key.ID, pending))
	result := &service.OpenAIForwardResult{ResponseID: id}
	claim := func() *service.OpenAIForwardResult {
		return prepareSeedanceCompletionBilling(t.Context(), h, key, subject, id, result)
	}
	require.Nil(t, claim())
	result.SeedanceSucceeded = true
	result.VideoDurationSeconds = 5
	bill := claim()
	require.NotNil(t, bill)
	require.Equal(t, 1, bill.VideoCount)
	require.True(t, bill.HasVideoInput)
	require.Equal(t, "4k", bill.VideoResolution)
	require.Equal(t, 5, bill.VideoDurationSeconds)
	require.Nil(t, claim())

	id = service.SeedanceTaskKey("by-token")
	key.Group.ModelPricing[0].BillingMode = service.BillingModeVideoToken
	key.Group.ModelPricing[0].OutputPrice = &price
	require.NoError(t, gateway.StoreGrokVideoPendingBilling(t.Context(), id, subject.UserID, key.ID, pending))
	result.ResponseID = id
	require.Nil(t, claim())
	result.Usage.OutputTokens = 12345
	bill = claim()
	require.NotNil(t, bill)
	require.Equal(t, 1, bill.VideoCount)
	require.Equal(t, 12345, bill.Usage.OutputTokens)
	require.Nil(t, claim())
}

func TestSeedanceBillingAfterClaim(t *testing.T) {
	for _, tc := range []struct {
		name    string
		full    bool
		timeout time.Duration
	}{
		{name: "full queue falls back inline", full: true, timeout: time.Second},
		{name: "failed write releases claim after task deadline", timeout: time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := service.NewUsageRecordWorkerPoolWithOptions(service.UsageRecordWorkerPoolOptions{
				WorkerCount: 1, QueueSize: 1, OverflowPolicy: "drop", TaskTimeout: tc.timeout,
			})
			t.Cleanup(pool.Stop)
			billing := &asyncVideoBillingRepo{applied: make(chan string, 2)}
			if tc.full {
				started, release := make(chan struct{}), make(chan struct{})
				t.Cleanup(func() { close(release) })
				pool.Submit(func(context.Context) { close(started); <-release })
				<-started
				require.False(t, pool.Submit(func(context.Context) {}).Dropped())
			} else {
				billing.err = errors.New("billing write failed")
			}
			bindings := &asyncVideoBindings{released: make(chan error, 1)}
			cfg := &config.Config{}
			logs := &openAIWSUsageHandlerUsageLogRepoStub{created: make(chan *service.UsageLog, 2)}
			gateway := service.NewOpenAIGatewayService(nil, logs, billing, nil, nil, nil, bindings, cfg, nil, nil,
				service.NewBillingService(cfg, nil), nil, nil, nil, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
			h := &OpenAIGatewayHandler{gatewayService: gateway, usageRecordWorkerPool: pool}
			c, _ := grokMediaSlotContext(t.Context(), false)
			key, _ := middleware.GetAPIKeyFromContext(c)
			key.Group.Platform = service.PlatformOpenAI
			key.Group.RateMultiplier = 1
			subject, _ := middleware.GetAuthSubjectFromContext(c)
			account := &service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}
			id := service.SeedanceTaskKey("task-1")
			// Use a known token tariff so this test needs no external price catalog.
			pending := service.GrokVideoPendingBilling{Model: "doubao-seedance", BillingModel: "gpt-5.4"}
			require.NoError(t, gateway.StoreGrokVideoPendingBilling(t.Context(), id, subject.UserID, key.ID, pending))
			result := &service.OpenAIForwardResult{ResponseID: id, Usage: service.OpenAIUsage{OutputTokens: 12345}}
			claim := func() *service.OpenAIForwardResult {
				return prepareSeedanceCompletionBilling(t.Context(), h, key, subject, id, result)
			}
			bill := claim()
			require.NotNil(t, bill)
			require.Zero(t, bill.VideoCount)
			recordGrokMediaUsage(c, h, zap.NewNop(), key, subject, nil, account, bill, bill.Model, nil, id)
			if tc.full {
				require.Len(t, billing.applied, 1, "a claimed token-priced video must not be dropped")
				require.Equal(t, service.StableGrokVideoBillingRequestID(id), <-billing.applied)
				require.Len(t, logs.created, 1)
				require.Equal(t, 12345, (<-logs.created).OutputTokens)
				require.Nil(t, claim(), "subsequent polls must not submit the same bill again")
				return
			}
			select {
			case err := <-bindings.released:
				require.NoError(t, err)
				require.NotNil(t, claim(), "the next status request must be able to retry a failed bill")
			case <-time.After(3 * time.Second):
				t.Fatal("claim not released after failed billing")
			}
		})
	}
}
