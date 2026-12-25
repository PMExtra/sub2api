package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type videoStoreStub struct {
	openAIRecordUsageBillingRepoStub
	VideoHoldRepository
	released int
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
	return nil
}

func TestVideoHoldLifecycle(t *testing.T) {
	for _, mode := range []BillingMode{BillingModeVideo, BillingModeVideoToken} {
		t.Run(string(mode), func(t *testing.T) {
			ctx := t.Context()
			price, token := 0.4, 0.00001
			g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformOpenAI, ModelPricing: []ChannelModelPricing{{
				Models: []string{"seedance"}, BillingMode: mode, OutputPrice: &token, Intervals: []PricingInterval{{TierLabel: "720p:video", PerRequestPrice: &price}},
			}}}
			key := &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}
			a := &Account{ID: 4, Platform: PlatformOpenAI}
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			r := &videoStoreStub{}
			s := newOpenAIRecordUsageServiceForTest(logs, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			s.resolver = NewModelPricingResolver(nil, s.billingService)
			s.usageBillingRepo = r
			h, err := s.ReserveVideoHold(ctx, key, InflightEstimateRequest{Model: "seedance", Kind: InflightEstimateVideo, VideoDurationSeconds: 5, VideoResolution: "720p", HasVideoInput: true}, true, nil, GrokVideoPendingBilling{})
			require.NoError(t, err)
			require.NotNil(t, h)
			if mode == BillingModeVideo {
				require.Equal(t, 2.0, h.Amount)
			} else {
				require.InDelta(t, 20*21600*1.2*token, h.Amount, 1e-8)
			}
			h.Pending = GrokVideoPendingBilling{Model: "seedance", VideoDurationSeconds: 5, VideoResolution: "720p", HasVideoInput: true}
			require.NoError(t, s.bindVideoHold(ctx, h, a, &OpenAIForwardResult{ResponseID: "seedance:test"}))
			require.NoError(t, s.FinishVideoHold(ctx, h, key, a, &OpenAIForwardResult{}, nil))
			require.Zero(t, r.calls)
			require.Zero(t, r.released)
			done := &OpenAIForwardResult{SeedanceSucceeded: true, VideoDurationSeconds: 4}
			if mode == BillingModeVideoToken {
				require.Error(t, s.FinishVideoHold(ctx, h, key, a, done, nil))
				require.Zero(t, r.calls)
				done.Usage.OutputTokens = 12345
			}
			require.NoError(t, s.FinishVideoHold(ctx, h, key, a, done, nil))
			require.NotNil(t, r.lastCmd)
			require.EqualValues(t, 99, r.lastCmd.VideoHoldID)
			require.Equal(t, "grok-video:seedance:test", r.lastCmd.RequestID)
			if mode == BillingModeVideo {
				require.Equal(t, 1.6, r.lastCmd.BalanceCost)
			} else {
				require.Equal(t, 0.12345, r.lastCmd.BalanceCost)
			}
			require.Zero(t, r.released)
		})
	}
}

func TestVideoHoldSubscription(t *testing.T) {
	price := 0.25
	g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformOpenAI, SubscriptionType: SubscriptionTypeSubscription, ModelPricing: []ChannelModelPricing{{Models: []string{"seedance"}, BillingMode: BillingModeVideo, PerRequestPrice: &price}}}
	key := &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}
	a := &Account{ID: 4, Platform: PlatformOpenAI}
	r := &videoStoreStub{}
	s := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	s.resolver = NewModelPricingResolver(nil, s.billingService)
	s.usageBillingRepo = r
	h, err := s.ReserveVideoHold(t.Context(), key, InflightEstimateRequest{Model: "seedance", Kind: InflightEstimateVideo}, true, &UserSubscription{ID: 7}, GrokVideoPendingBilling{Model: "seedance"})
	require.NoError(t, err)
	require.Zero(t, h.Amount)
	require.NoError(t, s.bindVideoHold(t.Context(), h, a, &OpenAIForwardResult{ResponseID: "seedance:test"}))
	require.NoError(t, s.FinishVideoHold(t.Context(), h, key, a, &OpenAIForwardResult{SeedanceSucceeded: true, VideoDurationSeconds: 4}, nil))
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
