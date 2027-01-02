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

func TestQualityAudioDecisions(t *testing.T) {
	const textDone = `data: {"type":"response.output_text.done","text":"NONE"}` + "\n\n"
	const itemDone = `data: {"type":"response.output_item.done","item":{"type":"message","content":[{"type":"output_text","text":"NONE"}]}}` + "\n\n"
	const completed = `data: {"type":"response.completed","response":{"status":"completed","output":[]}}`
	for _, tc := range []struct {
		name, first    string
		code           int
		second, status string
	}{
		{"normal", `data: {"type":"response.completed","response":{"top_p":1}}`, 0, "", "healthy"},
		{"missing", successfulResponsesProbeSSE, 0, "", "inconclusive"},
		{"unknown", `data: {"type":"response.completed","response":{"top_p":0.95}}`, 0, "", "inconclusive"},
		{"interrupted", `data: {"type":"response.created","response":{"top_p":0.98}}`, 0, "", "failed"},
		{"audio available", qualityHit, 200, `data: {"type":"response.completed","response":{"output":[{"content":[{"type":"output_text","text":"AUDIO"}]}]}}`, "healthy"},
		{"short", qualityHit, 400, `{"error":{"code":"audio_too_short"}}`, "healthy"},
		{"ambiguous", qualityHit, 200, `data: {"type":"response.completed","response":{"output_text":"NONE or AUDIO"}}`, "inconclusive"},
		{"rate limited", qualityHit, 429, `{"error":{"code":"audio_input_not_supported"}}`, "failed"},
		{"generic error", qualityHit, 400, `{"error":{"code":"invalid_value"}}`, "failed"},
		{"partial answer", qualityHit, 200, `data: {"type":"response.output_text.delta","delta":"NONE"}`, "failed"},
		{"text done", qualityHit, 200, textDone + completed, "degraded"},
		{"alternate terminal", qualityHit, 200, textDone + `data: {"type":"response.done","response":{"status":"completed"}}`, "degraded"},
		{"failed terminal", qualityHit, 200, textDone + `data: {"type":"response.done","response":{"status":"failed"}}`, "failed"},
		{"item done", qualityHit, 200, itemDone + completed, "degraded"},
		{"repeated answer", qualityHit, 200, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"NONE\"}\n" + textDone + itemDone + completed, "degraded"},
		{"no terminal event", qualityHit, 200, textDone + itemDone, "failed"},
		{"incomplete after done", qualityHit, 200, textDone + `data: {"type":"response.incomplete"}`, "failed"},
		{"terminal overrides done", qualityHit, 200, textDone + `data: {"type":"response.completed","response":{"output_text":"AUDIO"}}`, "healthy"},
		{"explicit rejection", qualityHit, 422, `{"error":{"code":"audio_input_not_supported"}}`, "degraded"},
		{"stream rejection", qualityHit, 200, `data: {"type":"response.failed","response":{"error":{"message":"Audio input is not supported by this model."}}}`, "degraded"},
		{"observe only", qualityHit, 200, qualityNone, "degraded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, up := qualityFixture(newJSONResponse(200, tc.first), newJSONResponse(tc.code, tc.second))
			result, err := svc.CheckOpenAIQuality(context.Background(), 7)
			require.NoError(t, err)
			require.Equal(t, tc.status, result.Status)
			require.Zero(t, repo.pauseCount)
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

func TestQualityEligibility(t *testing.T) {
	ctx := context.Background()
	svc, repo, up := qualityFixture()
	svc.qualityChecks.Store(int64(7), struct{}{})
	_, err := svc.CheckOpenAIQuality(ctx, 7)
	require.ErrorIs(t, err, ErrQualityBusy)
	svc.qualityChecks.Delete(int64(7))
	repo.accountsByID[7].Type = AccountTypeAPIKey
	_, err = svc.CheckOpenAIQuality(ctx, 7)
	require.ErrorIs(t, err, ErrQualityUnsupported)
	require.Empty(t, up.requests)
	require.Nil(t, repo.updatedExtra)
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
