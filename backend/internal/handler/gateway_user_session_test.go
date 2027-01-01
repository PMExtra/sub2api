//go:build unit

package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerSessionCache struct {
	testutil.StubSessionLimitCache
	deny, mixed        bool
	lease              service.SessionLease
	delivery           service.SessionDelivery
	reserves, finishes int
}

func (s *handlerSessionCache) UpdateUserSession(_ context.Context, l service.SessionLease, op string, d service.SessionDelivery) (service.SessionDecision, error) {
	switch op {
	case "reserve":
		s.reserves++
		s.lease = l
		if s.deny {
			return service.SessionDecision{Count: 2, RetryAfter: 75}, nil
		}
	case "finish":
		s.finishes++
	}
	if !d.At.IsZero() {
		s.delivery = d
	}
	return service.SessionDecision{}, nil
}

func TestUserSessionGateways(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, endpoint := range []string{"messages", "chat/completions", "responses"} {
		t.Run(endpoint, func(t *testing.T) {
			denied := &handlerSessionCache{deny: true}
			run := runClaudeHandler(t, endpoint, "", true, true, denied)
			require.Equal(t, 429, run.rec.Code, run.rec.Body.String())
			require.Equal(t, "75", run.rec.Header().Get("Retry-After"))
			require.Empty(t, run.rec.Header().Get("x-should-retry"))
			require.Contains(t, run.rec.Body.String(), "rate_limit_error")
			require.Zero(t, run.upstream.calls)
			require.Equal(t, 1, denied.reserves)
			require.EqualValues(t, 9303, denied.lease.UserID)
			require.EqualValues(t, 9300, denied.lease.GroupID)
			require.NotEmpty(t, denied.lease.Member)
			require.Empty(t, run.billingRepo.commands)
			for _, stream := range []bool{false, true} {
				cache := &handlerSessionCache{}
				response := compatStreamUsagePartialStream + compatStreamUsageCompletion
				if endpoint == "messages" && !stream {
					response = `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"tool_use","id":"t","name":"lookup","input":{}}],"usage":{"input_tokens":1,"output_tokens":3}}`
				}
				run = runClaudeHandler(t, endpoint, response, true, stream, cache)
				require.Equal(t, 200, run.rec.Code, run.rec.Body.String())
				require.Equal(t, 1, cache.reserves)
				require.Equal(t, 1, cache.finishes)
				require.Equal(t, 3*time.Minute, cache.delivery.Idle, run.rec.Body.String())
			}
			empty := &handlerSessionCache{}
			runClaudeHandler(t, endpoint, strings.Split(compatStreamUsagePartialStream, "event: content_block_delta")[0]+compatStreamUsageCompletion, true, true, empty)
			require.Zero(t, empty.delivery)
			require.Equal(t, 1, empty.finishes)
			partial := &handlerSessionCache{}
			runClaudeHandler(t, endpoint, compatStreamUsagePartialStream, true, true, partial)
			require.NotZero(t, partial.delivery.At)
			mixed := &handlerSessionCache{deny: true, mixed: true}
			run = runClaudeHandler(t, endpoint, compatStreamUsagePartialStream+compatStreamUsageCompletion, true, true, mixed)
			require.Equal(t, 200, run.rec.Code)
			require.Equal(t, 1, run.upstream.calls)
			require.Zero(t, mixed.delivery)
		})
	}
}

func TestUserSessionAfterPing(t *testing.T) {
	h := &GatewayHandler{}
	for path, write := range map[string]func(*gin.Context, int, string, string, bool){"/v1/messages": h.handleStreamingAwareError, "/v1/chat/completions": h.chatCompletionsStreamingAwareError, "/v1/responses": h.responsesStreamingAwareError} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("POST", path, nil)
		_, _ = c.Writer.WriteString(": ping\n\n")
		c.Writer.Flush()
		require.True(t, handleUserSessionLimit(c, &service.SessionLimitError{Limit: 1, Count: 1, RetryAfter: 123}, true, write))
		require.Equal(t, 200, rec.Code)
		require.Empty(t, rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), "123 seconds")
		if path == "/v1/responses" {
			require.Contains(t, rec.Body.String(), "event: response.failed")
		}
	}
}
