//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type qualityTestRepo struct {
	openAIAccountTestRepo
	pausedUntil time.Time
	pauseCount  int
}

type qualityPlanRepo struct {
	ScheduledTestPlanRepository
	current *ScheduledTestPlan
}

func (r qualityPlanRepo) GetByID(context.Context, int64) (*ScheduledTestPlan, error) {
	return r.current, nil
}

func (repo *qualityTestRepo) SetTempUnschedulable(_ context.Context, _ int64, until time.Time, _ string) error {
	repo.pausedUntil = until
	repo.pauseCount++
	return nil
}

func qualityFixture(responses ...*http.Response) (*AccountTestService, *qualityTestRepo, *queuedHTTPUpstream) {
	a := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{
		"access_token": "test-token", "chatgpt_account_id": "test-account",
		"model_mapping":         map[string]any{OpenAIQualityModel: "gpt-5.6-luna", "gpt-*": "gpt-6-luna"},
		"compact_model_mapping": map[string]any{OpenAIQualityModel: "gpt-6-sol"},
	}}
	repo := &qualityTestRepo{}
	repo.accountsByID = map[int64]*Account{7: a}
	upstream := &queuedHTTPUpstream{responses: responses}
	return &AccountTestService{accountRepo: repo, httpUpstream: upstream}, repo, upstream
}

const qualityHit = `data: {"type":"response.created","response":{"top_p":0.98,"model":"upstream-name"}}

data: {"type":"response.completed","response":{"status":"completed"}}

`
const qualityNone = `data: {"type":"response.output_text.delta","delta":"NO"}
data: {"type":"response.output_text.delta","delta":"NE"}
data: {"type":"response.completed","response":{"status":"completed"}}
`

func TestQualityBypassesModelMappingForBothProbes(t *testing.T) {
	svc, repo, up := qualityFixture(newJSONResponse(200, qualityHit), newJSONResponse(200, qualityNone))
	a := repo.accountsByID[7]
	require.Equal(t, "gpt-5.6-luna", a.GetMappedModel(OpenAIQualityModel))
	r, err := svc.CheckOpenAIQuality(context.Background(), 7)
	require.NoError(t, err)
	require.Equal(t, "degraded", r.Status)
	require.Equal(t, "none", r.Audio)
	require.Equal(t, "upstream-name", r.ReturnedModel)
	require.Equal(t, *r, repo.updatedExtra["openai_quality_check"])
	require.Zero(t, repo.pausedUntil)
	require.Len(t, up.requests, 2)
	for i, req := range up.requests {
		require.Equal(t, chatgptCodexAPIURL, req.URL.String())
		require.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
		require.Equal(t, "test-account", req.Header.Get("chatgpt-account-id"))
		data, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, "gpt-6.3-astra", gjson.GetBytes(data, "model").String())
		require.False(t, gjson.GetBytes(data, "top_p").Exists())
		require.False(t, gjson.GetBytes(data, "store").Bool())
		require.True(t, gjson.GetBytes(data, "stream").Bool())
		if i == 1 {
			require.True(t, strings.HasPrefix(gjson.GetBytes(data, "input.0.content.0.audio_url").String(), "data:audio/wav;base64,UklGR"))
		}
	}
	require.Equal(t, "gpt-5.6-luna", a.GetMappedModel(OpenAIQualityModel))
}

func TestQualityScheduledDecisions(t *testing.T) {
	const textDone = `data: {"type":"response.output_text.done","text":"NONE"}` + "\n\n"
	const itemDone = `data: {"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"NONE"}]}}` + "\n\n"
	const completed = `data: {"type":"response.completed","response":{"status":"completed","output":[]}}`
	for _, tc := range []struct {
		name, first    string
		code           int
		second, status string
		optIn, pause   bool
	}{
		{"normal", `data: {"type":"response.completed","response":{"top_p":1}}`, 0, "", "healthy", true, false},
		{"missing", successfulResponsesProbeSSE, 0, "", "inconclusive", true, false},
		{"unknown", `data: {"type":"response.completed","response":{"top_p":0.95}}`, 0, "", "inconclusive", true, false},
		{"interrupted", `data: {"type":"response.created","response":{"top_p":0.98}}`, 0, "", "failed", true, false},
		{"audio available", qualityHit, 200, `data: {"type":"response.completed","response":{"output":[{"content":[{"type":"output_text","text":"AUDIO"}]}]}}`, "inconclusive", true, false},
		{"short", qualityHit, 400, `{"error":{"code":"audio_too_short"}}`, "inconclusive", true, false},
		{"ambiguous", qualityHit, 200, `data: {"type":"response.completed","response":{"output_text":"NONE or AUDIO"}}`, "inconclusive", true, false},
		{"rate limited", qualityHit, 429, `{"error":{"code":"audio_input_not_supported"}}`, "failed", true, false},
		{"generic error", qualityHit, 400, `{"error":{"code":"invalid_value"}}`, "failed", true, false},
		{"partial answer", qualityHit, 200, `data: {"type":"response.output_text.delta","delta":"NONE"}`, "failed", true, false},
		{"text done", qualityHit, 200, textDone + completed, "degraded", true, true},
		{"alternate terminal", qualityHit, 200, textDone + `data: {"type":"response.done","response":{"status":"completed"}}`, "degraded", true, true},
		{"failed terminal", qualityHit, 200, textDone + `data: {"type":"response.done","response":{"status":"failed"}}`, "failed", true, false},
		{"item done", qualityHit, 200, itemDone + completed, "degraded", true, true},
		{"repeated answer", qualityHit, 200, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"NONE\"}\n" + textDone + itemDone + completed, "degraded", true, true},
		{"no terminal event", qualityHit, 200, textDone + itemDone, "failed", true, false},
		{"incomplete after done", qualityHit, 200, textDone + `data: {"type":"response.incomplete"}`, "failed", true, false},
		{"terminal overrides done", qualityHit, 200, textDone + `data: {"type":"response.completed","response":{"output_text":"AUDIO"}}`, "inconclusive", true, false},
		{"explicit rejection", qualityHit, 422, `{"error":{"code":"audio_input_not_supported"}}`, "degraded", true, true},
		{"stream rejection", qualityHit, 200, `data: {"type":"response.failed","response":{"error":{"message":"Audio input is not supported by this model."}}}`, "degraded", true, true},
		{"observe only", qualityHit, 200, qualityNone, "degraded", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, up := qualityFixture(newJSONResponse(200, tc.first), newJSONResponse(tc.code, tc.second))
			plan := &ScheduledTestPlan{AccountID: 7, Enabled: true, QualityCheck: true, ModelID: "mapped", PauseOnDegradation: tc.optIn}
			runner := &ScheduledTestRunnerService{accountTestSvc: svc, planRepo: qualityPlanRepo{current: plan}}
			result := runner.runQualityPlans(context.Background(), []*ScheduledTestPlan{plan})[0]
			require.Equal(t, tc.status, result.Status)
			require.Equal(t, tc.status, gjson.Get(result.ResponseText, "status").String())
			require.Equal(t, tc.pause, !repo.pausedUntil.IsZero())
			if tc.pause {
				require.WithinDuration(t, time.Now().Add(30*time.Minute), repo.pausedUntil, time.Second)
			}
			if tc.code == 0 {
				require.Len(t, up.requests, 1)
			} else {
				require.Len(t, up.requests, 2)
			}
			for _, req := range up.requests {
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Equal(t, OpenAIQualityModel, gjson.GetBytes(body, "model").String())
			}
		})
	}
}

func TestQualityDisabledDuringProbeDoesNotPause(t *testing.T) {
	svc, repo, _ := qualityFixture(newJSONResponse(200, qualityHit), newJSONResponse(200, qualityNone))
	plan := ScheduledTestPlan{AccountID: 7, Enabled: true, QualityCheck: true, PauseOnDegradation: true}
	updated := plan
	updated.PauseOnDegradation = false
	runner := &ScheduledTestRunnerService{accountTestSvc: svc, planRepo: qualityPlanRepo{current: &updated}}
	result := runner.runQualityPlans(context.Background(), []*ScheduledTestPlan{&plan})[0]
	require.Equal(t, "degraded", result.Status)
	require.Zero(t, repo.pausedUntil)
}

func TestQualityEligibilityAndPlanIsolation(t *testing.T) {
	ctx := context.Background()
	svc, repo, up := qualityFixture()
	planSvc := NewScheduledTestService(nil, nil, repo)
	plan := &ScheduledTestPlan{AccountID: 7, Enabled: true, ModelID: "alias", AutoRecover: true, QualityCheck: true}
	require.NoError(t, planSvc.validateQualityPlan(ctx, plan))
	require.Equal(t, OpenAIQualityModel, plan.ModelID)
	require.False(t, plan.AutoRecover)
	svc.qualityChecks.Store(int64(7), struct{}{})
	_, err := svc.CheckOpenAIQuality(ctx, 7)
	require.ErrorIs(t, err, ErrQualityBusy)
	svc.qualityChecks.Delete(int64(7))
	repo.accountsByID[7].Type = AccountTypeAPIKey
	_, err = svc.CheckOpenAIQuality(ctx, 7)
	require.ErrorIs(t, err, ErrQualityUnsupported)
	require.ErrorIs(t, planSvc.validateQualityPlan(ctx, plan), ErrQualityUnsupported)
	require.Empty(t, up.requests)
	require.Nil(t, repo.updatedExtra)
}

type dueQualityPlans struct {
	ScheduledTestPlanRepository
	plans    []*ScheduledTestPlan
	advanced []int64
}

func (r *dueQualityPlans) ListDue(context.Context, time.Time) ([]*ScheduledTestPlan, error) {
	return r.plans, nil
}

func (r *dueQualityPlans) GetByID(_ context.Context, id int64) (*ScheduledTestPlan, error) {
	return r.plans[id-1], nil
}

func (r *dueQualityPlans) UpdateAfterRun(_ context.Context, id int64, _, _ time.Time) error {
	r.advanced = append(r.advanced, id)
	return nil
}

type qualityHistory struct {
	ScheduledTestResultRepository
	results []*ScheduledTestResult
	limits  map[int64]int
}

func (r *qualityHistory) Create(_ context.Context, result *ScheduledTestResult) (*ScheduledTestResult, error) {
	r.results = append(r.results, result)
	return result, nil
}

func (r *qualityHistory) PruneOldResults(_ context.Context, id int64, keep int) error {
	r.limits[id] = keep
	return nil
}

func TestQualityPlansShareOneSamplePerScan(t *testing.T) {
	svc, repo, upstream := qualityFixture(newJSONResponse(200, qualityHit), newJSONResponse(200, qualityNone), newJSONResponse(429, ""))
	plans := &dueQualityPlans{}
	history := &qualityHistory{limits: map[int64]int{}}
	for i := 1; i <= 3; i++ {
		plans.plans = append(plans.plans, &ScheduledTestPlan{
			ID: int64(i), AccountID: 7, Enabled: true, QualityCheck: true, PauseOnDegradation: i != 1,
			CronExpression: "0 * * * *", MaxResults: 10 * i,
		})
	}
	runner := NewScheduledTestRunnerService(plans, NewScheduledTestService(plans, history, repo), svc, nil, nil)
	runner.runDuePlans()
	require.Len(t, upstream.requests, 2)
	require.Equal(t, 1, repo.pauseCount)
	require.Equal(t, []int64{1, 2, 3}, plans.advanced)
	require.Equal(t, map[int64]int{1: 10, 2: 20, 3: 30}, history.limits)
	require.Len(t, history.results, 3)
	for i, result := range history.results {
		require.Equal(t, int64(i+1), result.PlanID)
		require.Equal(t, "degraded", result.Status)
		require.Equal(t, history.results[0].ResponseText, result.ResponseText)
	}
	runner.runDuePlans()
	require.Len(t, upstream.requests, 3)
	require.Len(t, history.results, 6)
	for _, result := range history.results[3:] {
		require.Equal(t, "failed", result.Status)
		require.Equal(t, "upstream HTTP 429", gjson.Get(result.ResponseText, "error").String())
	}
	require.Equal(t, 1, repo.pauseCount)
}

func TestQualityReportIsServerManaged(t *testing.T) {
	ctx := context.Background()
	repo := &upstreamBillingProbeAccountRepo{}
	svc := &adminServiceImpl{accountRepo: repo}
	form := func() map[string]any {
		return map[string]any{OpenAIQualityCheckExtraKey: map[string]any{"status": "healthy"}, "custom": "value"}
	}
	account, err := svc.CreateAccount(ctx, &CreateAccountInput{
		Name: "quality", Platform: PlatformOpenAI, Type: AccountTypeSetupToken,
		Credentials: map[string]any{"access_token": "test-token"}, SkipDefaultGroupBind: true, Extra: form(),
	})
	require.NoError(t, err)
	require.NotContains(t, account.Extra, OpenAIQualityCheckExtraKey)
	stored := map[string]any{"status": "degraded"}
	account.Extra[OpenAIQualityCheckExtraKey] = stored
	updated, err := svc.UpdateAccount(ctx, account.ID, &UpdateAccountInput{Extra: form()})
	require.NoError(t, err)
	require.Equal(t, stored, updated.Extra[OpenAIQualityCheckExtraKey])
	require.NoError(t, svc.UpdateAccountExtra(ctx, account.ID, form()))
	require.Equal(t, []map[string]any{{"custom": "value"}}, repo.updates[account.ID])
	_, err = svc.BulkUpdateAccounts(ctx, &BulkUpdateAccountsInput{AccountIDs: []int64{account.ID}, Extra: form()})
	require.NoError(t, err)
	require.Len(t, repo.bulkUpdates, 1)
	require.Equal(t, map[string]any{"custom": "value"}, repo.bulkUpdates[0].Extra)
}
