//go:build unit

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestChannelIsResponseModelExposed(t *testing.T) {
	t.Parallel()

	require.False(t, (*Channel)(nil).IsResponseModelExposed())
	require.False(t, (&Channel{}).IsResponseModelExposed())
	require.False(t, (&Channel{FeaturesConfig: map[string]any{featureKeyExposeResponseModel: false}}).IsResponseModelExposed())
	require.False(t, (&Channel{FeaturesConfig: map[string]any{featureKeyExposeResponseModel: "true"}}).IsResponseModelExposed())
	require.True(t, (&Channel{FeaturesConfig: map[string]any{featureKeyExposeResponseModel: true}}).IsResponseModelExposed())
}

func TestChannelService_ResponseModelExposedChannels(t *testing.T) {
	t.Parallel()

	channels := []Channel{
		{ID: 1, GroupIDs: []int64{11}, Status: StatusActive, FeaturesConfig: map[string]any{featureKeyExposeResponseModel: true}},
		{ID: 2, Status: StatusActive, FeaturesConfig: map[string]any{featureKeyExposeResponseModel: false}},
		{ID: 3, Status: StatusActive},
	}
	svc := &ChannelService{}
	svc.cache.Store(populateChannelCache(channels, map[int64]string{}))

	mapping := svc.ResolveChannelMapping(context.Background(), 11, "unmapped")
	require.False(t, mapping.Mapped)
	require.True(t, mapping.ExposeResponseModel)
	got := svc.ResponseModelExposedChannels(context.Background(), []int64{1, 2, 3, 404})
	require.Equal(t, map[int64]bool{1: true}, got)

	require.Nil(t, svc.ResponseModelExposedChannels(context.Background(), nil))
	require.Nil(t, (*ChannelService)(nil).ResponseModelExposedChannels(context.Background(), []int64{1}))
}

func TestResponseModelExposureConversion(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, messages := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/messages=%t", stream, messages), func(t *testing.T) {
				path := "/v1/chat/completions"
				if messages {
					path = "/v1/messages"
				}
				c, rec := grokAuditContext(path)
				SetResponseModelExposure(c, true)
				account := healthyGrokOAuthGatewayTestAccount(88700, "access-token")
				upstream := &httpUpstreamRecorder{resp: grokAuditHTTPResponse("text/event-stream", grokAuditResponsesSSE("grok-4.7-build", "grok-4.7-build"))}
				svc := grokAuditOAuthService(upstream, account)
				request := []byte(fmt.Sprintf(`{"model":"grok-4.7","max_tokens":256,"prompt_cache_key":"stable-session","messages":[{"role":"user","content":"hi"}],"stream":%t}`, stream))
				var result *OpenAIForwardResult
				var err error
				if messages {
					result, err = svc.ForwardAsAnthropic(context.Background(), c, account, request, "", "")
				} else {
					result, err = svc.ForwardAsChatCompletions(context.Background(), c, account, request, "", "")
				}
				require.NoError(t, err)
				require.Equal(t, "grok-4.7", result.Model)
				require.Equal(t, "grok-4.7", result.UpstreamModel)
				require.Equal(t, "grok-4.7-build", result.UpstreamResponseModel)
				require.Contains(t, rec.Body.String(), `"model":"grok-4.7-build"`)
				require.NotContains(t, rec.Body.String(), `"model":"grok-4.7"`)
			})
		}
	}
}

func TestResponseModelExposureClaude(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, returned := range []string{"sent", "actual", ""} {
			c, rec := grokAuditContext("/v1/messages")
			SetResponseModelExposure(c, true)
			resp, _ := nativeObservationResponse(t, stream, returned, "", false, false, false)
			svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}
			var err error
			if stream {
				_, err = svc.handleStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "public", "sent", false)
			} else {
				_, err = svc.handleNonStreamingResponse(context.Background(), resp, c, &Account{ID: 1}, "public", "sent")
			}
			require.NoError(t, err)
			require.Equal(t, returned, observedUpstreamResponseModel(c))
			require.Contains(t, rec.Body.String(), fmt.Sprintf(`"model":%q`, firstNonEmpty(returned, "sent")))
		}
	}
}

func TestResponseModelExposureGeminiMessageStart(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		c, rec := grokAuditContext("/v1/messages")
		SetResponseModelExposure(c, enabled)
		setSentResponseModel(c, "sent")
		resp := grokAuditHTTPResponse("text/event-stream", "data: "+`{"modelVersion":"actual","candidates":[{"content":{"parts":[{"text":"answer"}]},"finishReason":"STOP"}]}`+"\n\n")
		svc := &GeminiMessagesCompatService{cfg: &config.Config{}}
		_, err := svc.handleStreamingResponse(c, resp, time.Now(), "public")
		require.NoError(t, err)
		expected := "public"
		if enabled {
			expected = "actual"
		}
		require.Contains(t, rec.Body.String(), fmt.Sprintf(`"model":%q`, expected))
		require.Equal(t, "actual", observedUpstreamResponseModel(c))
	}
}
