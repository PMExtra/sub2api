//go:build unit

package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type videoKeyRepoStub struct {
	APIKeyRepository
	k *APIKey
}

func (r videoKeyRepoStub) GetByID(context.Context, int64) (*APIKey, error) { return r.k, nil }

type deletedVideoAccount struct{ AccountRepository }

func (deletedVideoAccount) GetByID(context.Context, int64) (*Account, error) {
	return nil, ErrAccountNotFound
}

func TestVideoHoldDeletedAccount(t *testing.T) {
	r := &videoStoreStub{}
	s := &OpenAIGatewayService{usageBillingRepo: r, accountRepo: deletedVideoAccount{}}
	h := &VideoHold{State: "active", CreatedAt: time.Now().Add(-73 * time.Hour)}
	require.NoError(t, s.reconcileVideoHold(t.Context(), h, nil))
	require.Equal(t, "account_deleted", r.reason)
	h.Completion = &VideoCompletion{VideoCount: 1}
	require.ErrorIs(t, s.reconcileVideoHold(t.Context(), h, nil), ErrAccountNotFound)
	require.Equal(t, 1, r.released)
	require.Equal(t, "account_lookup_failed", r.code)
}

func TestVideoHoldPollPolicy(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		age      time.Duration
		previous string
		failures int
		wait     time.Duration
		reason   string
	}{
		{"first missing", 404, time.Hour, "", 0, time.Minute, ""},
		{"within grace", 404, 5 * time.Minute, "upstream_404", 2, 4 * time.Minute, ""},
		{"confirmed missing", 404, 11 * time.Minute, "upstream_404", 2, 0, "upstream_not_found"},
		{"different preceding failure", 404, time.Hour, "upstream_503", 3, time.Minute, ""},
		{"mixed transient failures", 503, time.Hour, "upstream_502", 2, 4 * time.Minute, ""},
		{"backoff cap", 503, time.Hour, "upstream_503", 8, 15 * time.Minute, ""},
		{"retry after", 429, time.Hour, "", 0, 20 * time.Minute, ""},
		{"reset after recovery", 200, time.Hour, "upstream_404", 2, time.Minute, ""},
		{"long running", 200, 25 * time.Hour, "", 0, time.Hour, ""},
		{"stuck processing", 200, 73 * time.Hour, "", 0, 0, "task_timeout"},
		{"unreachable", 503, 73 * time.Hour, "", 0, 0, "task_timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, seedance := range []bool{false, true} {
				r := &videoStoreStub{}
				resp := grokMediaContentStatusResponse(`{"status":"running"}`)
				resp.StatusCode = tc.status
				if tc.status == http.StatusTooManyRequests {
					resp.Header.Set("Retry-After", "1200")
				}
				h := &VideoHold{State: "active", TaskID: "abc", CreatedAt: time.Now().Add(-tc.age), LastErrorCode: tc.previous, PollFailures: tc.failures}
				a := grokMediaContentTestAccount()
				if seedance {
					a = seedanceTestAccount()
					h.TaskID = "seedance:abc"
				}
				s := &OpenAIGatewayService{cfg: &config.Config{}, usageBillingRepo: r,
					accountRepo:  &openAIRecordUsageAccountRepoStub{account: a},
					httpUpstream: &grokMediaContentUpstreamStub{response: resp}}
				err := s.reconcileVideoHold(t.Context(), h, nil)
				if tc.status >= 400 && tc.reason == "" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tc.reason, r.reason)
				require.Equal(t, tc.wait, r.delay)
				if tc.status == 200 {
					require.Empty(t, r.code)
					require.Zero(t, r.failures)
				}
			}
		})
	}
}

func TestVideoHoldRetryFromEvidence(t *testing.T) {
	r := &videoStoreStub{}
	r.err = errors.New("billing unavailable")
	upstream := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(`{"status":"succeeded","usage":{"completion_tokens":10000}}`)}
	s := newOpenAIRecordUsageServiceForTest(&openAIRecordUsageLogRepoStub{inserted: true}, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	s.cfg = &config.Config{}
	s.accountRepo = &openAIRecordUsageAccountRepoStub{account: seedanceTestAccount()}
	s.usageBillingRepo, s.httpUpstream = r, upstream
	s.resolver = NewModelPricingResolver(nil, s.billingService)
	g := &Group{ID: 3, RateMultiplier: 1, Platform: PlatformOpenAI}
	keys := &APIKeyService{apiKeyRepo: videoKeyRepoStub{k: &APIKey{ID: 1, User: &User{ID: 2}, GroupID: &g.ID, Group: g}}}
	h := &VideoHold{ID: 42, State: "active", UserID: 2, KeyID: 1, GroupID: 3, AccountID: 9, TaskID: "seedance:abc",
		CreatedAt: time.Now().Add(-73 * time.Hour), Pending: GrokVideoPendingBilling{Model: "seedance-2.6"}}
	require.Error(t, s.reconcileVideoHold(t.Context(), h, keys))
	require.Equal(t, "settlement_failed", r.code)
	require.NotNil(t, r.saved)
	require.Zero(t, r.released)
	r.err = nil
	reloaded := *h
	reloaded.Completion = r.saved
	require.NoError(t, s.reconcileVideoHold(t.Context(), &reloaded, keys))
	require.Len(t, upstream.requests, 1)
	require.Equal(t, 2, r.calls)
	require.InDelta(t, 0.117, r.lastCmd.BalanceCost, 1e-8)
}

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
			h.CreatedAt = time.Now()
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
