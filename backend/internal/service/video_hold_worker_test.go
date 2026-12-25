//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type videoKeyRepoStub struct {
	APIKeyRepository
	k *APIKey
}

func (r videoKeyRepoStub) GetByID(context.Context, int64) (*APIKey, error) { return r.k, nil }

func TestVideoHoldWorker(t *testing.T) {
	for _, tc := range []struct {
		name, task          string
		a                   *Account
		body                string
		code, release, bill int
	}{
		{"submit crash", "", nil, "", 0, 1, 0},
		{"seedance pending", "seedance:abc", seedanceTestAccount(), `{"status":"running"}`, 200, 0, 0},
		{"seedance failed", "seedance:abc", seedanceTestAccount(), `{"status":"failed"}`, 200, 1, 0},
		{"grok expired", "abc", grokMediaContentTestAccount(), `{"status":"expired"}`, 200, 1, 0},
		{"grok transient", "abc", grokMediaContentTestAccount(), `{"status":"failed"}`, 503, 0, 0},
		{"grok completed", "abc", grokMediaContentTestAccount(), `{"status":"done","video":{"duration":3,"url":"https://example.com/a.mp4"}}`, 200, 0, 1},
		{"seedance completed", "seedance:abc", seedanceTestAccount(), `{"status":"succeeded","duration":3,"usage":{"completion_tokens":10000}}`, 200, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &videoStoreStub{}
			resp := grokMediaContentStatusResponse(tc.body)
			resp.StatusCode = tc.code
			upstream := &grokMediaContentUpstreamStub{response: resp}
			s := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			s.cfg = &config.Config{}
			s.accountRepo = &openAIRecordUsageAccountRepoStub{account: tc.a}
			s.usageBillingRepo = r
			s.httpUpstream = upstream
			s.resolver = NewModelPricingResolver(nil, s.billingService)
			price := 0.3
			g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformOpenAI, ModelPricing: []ChannelModelPricing{{Models: []string{"video"}, BillingMode: BillingModeVideo, PerRequestPrice: &price}}}
			k := &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}
			keys := &APIKeyService{apiKeyRepo: videoKeyRepoStub{k: k}}
			h := &VideoHold{ID: 42, State: "active", UserID: 2, KeyID: 1, GroupID: 3, AccountID: 9, TaskID: tc.task, Pending: GrokVideoPendingBilling{Model: "video", VideoResolution: "720p"}}
			if tc.task == "seedance:abc" {
				h.Pending.Model = "seedance-2.6"
			}
			if tc.task == "" {
				h.State = "submitting"
			}
			err := s.reconcileVideoHold(t.Context(), h, keys)
			if tc.code >= 400 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.release, r.released)
			require.Equal(t, tc.bill, r.calls)
			if tc.task != "" {
				require.Equal(t, http.MethodGet, upstream.request.Method)
			}
			if tc.bill > 0 {
				require.EqualValues(t, 42, r.lastCmd.VideoHoldID)
				if tc.task == "seedance:abc" {
					require.InDelta(t, 0.117, r.lastCmd.BalanceCost, 1e-8)
				} else {
					require.Equal(t, 0.9, r.lastCmd.BalanceCost)
				}
			}
		})
	}
}
