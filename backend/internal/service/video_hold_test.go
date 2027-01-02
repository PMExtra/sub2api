package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type videoStoreStub struct {
	openAIRecordUsageBillingRepoStub
	VideoHoldRepository
	released int
	reason   string
	code     string
	failures int
	delay    time.Duration
	saved    *VideoCompletion
}

func (r *videoStoreStub) ScheduleVideoPoll(_ context.Context, _ *VideoHold, code string, failures int, delay time.Duration) error {
	r.code, r.failures, r.delay = code, failures, delay
	return nil
}

func (r *videoStoreStub) SaveVideoCompletion(_ context.Context, _ *VideoHold, done VideoCompletion) (*VideoCompletion, error) {
	r.saved = &done
	return r.saved, nil
}

func (r *videoStoreStub) ReserveVideoHold(_ context.Context, h *VideoHold) error {
	h.ID = 99
	return nil
}
func (r *videoStoreStub) BindVideoHold(_ context.Context, h *VideoHold) error {
	h.State = "active"
	return nil
}
func (r *videoStoreStub) ReleaseVideoHold(_ context.Context, h *VideoHold) error {
	r.released++
	r.reason = h.ReleaseReason
	return nil
}

func TestVideoHoldLifecycle(t *testing.T) {
	for _, mode := range []BillingMode{BillingModeVideo, BillingModeVideoToken} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := t.Context()
			price, token := 0.4, 0.00001
			model, task := "grok-imagine-video", "test"
			seedance := mode == BillingModeVideoToken
			card := ChannelModelPricing{BillingMode: mode, PerRequestPrice: &price}
			if seedance {
				model, task = "seedance-2.6", "seedance:test"
				card = ChannelModelPricing{BillingMode: mode, Intervals: []PricingInterval{{TierLabel: "1440p:video", OutputPrice: &token}}}
			}
			card.Models = []string{model}
			g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformOpenAI, ModelPricing: []ChannelModelPricing{card}}
			key := &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}
			a := &Account{ID: 4, Platform: PlatformOpenAI}
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			r := &videoStoreStub{}
			s := newOpenAIRecordUsageServiceForTest(logs, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			s.resolver = NewModelPricingResolver(nil, s.billingService)
			s.usageBillingRepo = r
			info := GrokMediaRequestInfo{Model: model, Resolution: "720p", HasVideoInput: seedance}
			if seedance {
				require.NoError(t, s.PrepareSeedanceBilling(ctx, key, &info))
			}
			req := InflightEstimateRequest{Model: model, Kind: InflightEstimateVideo, VideoDurationSeconds: 5, VideoResolution: info.Resolution, HasVideoInput: seedance, SeedanceUnitPrice: info.SeedanceUnitPrice}
			pending := GrokVideoPendingBilling{Model: model, VideoDurationSeconds: 5, VideoResolution: info.Resolution, HasVideoInput: seedance}
			h, err := s.ReserveVideoHold(ctx, key, req, seedance, nil, pending)
			require.NoError(t, err)
			require.NotNil(t, h)
			require.Equal(t, mode, h.Pending.BillingMode)
			if seedance {
				require.InDelta(t, 5*21600*2*7e-6, h.Amount, 1e-8)
			} else {
				require.Equal(t, 2.0, h.Amount)
			}
			require.NoError(t, s.bindVideoHold(ctx, h, a, &OpenAIForwardResult{ResponseID: task}))
			require.NoError(t, s.FinishVideoHold(ctx, h, key, a, &OpenAIForwardResult{}, nil))
			require.Zero(t, r.calls)
			require.Zero(t, r.released)
			done := &OpenAIForwardResult{SeedanceSucceeded: seedance, VideoDurationSeconds: 4}
			if mode == BillingModeVideoToken {
				require.Error(t, s.FinishVideoHold(ctx, h, key, a, done, nil))
				require.Zero(t, r.calls)
				done.Usage.OutputTokens = 12345
				done.VideoResolution = "1440p"
			} else {
				done.VideoCount = 1
			}
			bill, err := s.PrepareVideoSettlement(ctx, h, key, a, done, nil)
			require.NoError(t, err)
			require.NotNil(t, bill)
			require.NotNil(t, r.saved)
			require.Equal(t, done.Usage, r.saved.Usage)
			require.Zero(t, r.calls)
			require.NoError(t, bill(ctx))
			require.NotNil(t, r.lastCmd)
			require.EqualValues(t, 99, r.lastCmd.VideoHoldID)
			require.Equal(t, "grok-video:"+task, r.lastCmd.RequestID)
			if mode == BillingModeVideo {
				require.Equal(t, 1.6, r.lastCmd.BalanceCost)
			} else {
				require.Equal(t, 0.12345, r.lastCmd.BalanceCost)
			}
			require.Zero(t, r.released)
		})
	}
}

func TestVideoHoldFreeWalletJob(t *testing.T) {
	zero := 0.0
	g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformGrok, VideoPrice720P: &zero}
	key := &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}
	r := &videoStoreStub{}
	s := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	s.resolver = NewModelPricingResolver(nil, s.billingService)
	s.usageBillingRepo = r
	req := InflightEstimateRequest{Kind: InflightEstimateVideo, Model: "grok-imagine-video", VideoResolution: "720p", VideoDurationSeconds: 5}
	h, err := s.ReserveVideoHold(t.Context(), key, req, false, nil, GrokVideoPendingBilling{Model: req.Model, VideoResolution: req.VideoResolution})
	require.NoError(t, err)
	require.NotNil(t, h)
	require.EqualValues(t, 99, h.ID)
	require.Zero(t, h.Amount)
	a := &Account{ID: 4, Platform: PlatformGrok}
	require.NoError(t, s.bindVideoHold(t.Context(), h, a, &OpenAIForwardResult{ResponseID: "free"}))
	require.NoError(t, s.FinishVideoHold(t.Context(), h, key, a, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 5}, nil))
	require.NotNil(t, r.lastCmd)
	require.Zero(t, r.lastCmd.BalanceCost)
	require.Equal(t, h.ID, r.lastCmd.VideoHoldID)
}

func TestVideoHoldSubscription(t *testing.T) {
	price := 0.25
	g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription, ModelPricing: []ChannelModelPricing{{Models: []string{"grok-imagine-video"}, BillingMode: BillingModeVideo, PerRequestPrice: &price}}}
	key := &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}
	a := &Account{ID: 4, Platform: PlatformOpenAI}
	r := &videoStoreStub{}
	s := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	s.resolver = NewModelPricingResolver(nil, s.billingService)
	s.usageBillingRepo = r
	h, err := s.ReserveVideoHold(t.Context(), key, InflightEstimateRequest{Model: "grok-imagine-video", Kind: InflightEstimateVideo}, false, &UserSubscription{ID: 7}, GrokVideoPendingBilling{Model: "grok-imagine-video"})
	require.NoError(t, err)
	require.Zero(t, h.Amount)
	require.NoError(t, s.bindVideoHold(t.Context(), h, a, &OpenAIForwardResult{ResponseID: "test"}))
	require.NoError(t, s.FinishVideoHold(t.Context(), h, key, a, &OpenAIForwardResult{VideoCount: 1, VideoDurationSeconds: 4}, nil))
	require.EqualValues(t, 7, *r.lastCmd.SubscriptionID)
	require.Zero(t, r.lastCmd.BalanceCost)
	require.Equal(t, 1.0, r.lastCmd.SubscriptionCost)
	require.EqualValues(t, h.ID, r.lastCmd.VideoHoldID)
}

func TestVideoHoldFailureRequiresOwner(t *testing.T) {
	r := &videoStoreStub{}
	s := &OpenAIGatewayService{usageBillingRepo: r}
	h := &VideoHold{State: "active", KeyID: 1, UserID: 2, AccountID: 3}
	k := &APIKey{ID: 1, User: &User{ID: 2}}
	result := &OpenAIForwardResult{VideoTaskFailed: true}
	require.Error(t, s.FinishVideoHold(t.Context(), h, k, &Account{ID: 4}, result, nil))
	require.Zero(t, r.released)
	require.NoError(t, s.FinishVideoHold(t.Context(), h, k, &Account{ID: 3}, result, nil))
	require.Equal(t, 1, r.released)
	require.False(t, videoFailed([]byte(`{"status":"running"}`)))
	require.True(t, videoFailed([]byte(`{"status":"cancelled"}`)))
}
