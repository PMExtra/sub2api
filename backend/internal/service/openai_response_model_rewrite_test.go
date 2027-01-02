package service

import (
	"context"

	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMappedResponseModelPreservesOtherData(t *testing.T) {
	svc := &OpenAIGatewayService{}
	body := `{"model":"alias","text":"mapped alias","tool":{"model":"mapped","arguments":"{\"model\":\"alias\"}"}}`
	want := `{"model":"public","text":"mapped alias","tool":{"model":"mapped","arguments":"{\"model\":\"alias\"}"}}`
	require.Equal(t, want, string(svc.replaceModelInResponseBody([]byte(body), "mapped", "public")))
	require.Equal(t, "data: "+want, svc.replaceModelInSSELine("data: "+body, "mapped", "public"))
	for _, body := range []string{
		`{"model":"alias",`, `{"model":"alias"} trailing`, `{"model":null}`, `{"model":42}`, `{"model":{}}`, `{"model":[]}`, `{"model":true}`,
		`{"text":"alias","tool":{"model":"alias"}}`,
	} {
		require.Equal(t, body, string(svc.replaceModelInResponseBody([]byte(body), "mapped", "public")))
		require.Equal(t, "data: "+body, svc.replaceModelInSSELine("data: "+body, "mapped", "public"))
	}
	for _, models := range [][2]string{{"same", "same"}, {"", "public"}, {"mapped", ""}} {
		body := `{"model":"alias","response":{"model":"alias"}}`
		require.Equal(t, body, string(svc.replaceModelInResponseBody([]byte(body), models[0], models[1])))
		require.Equal(t, "data: "+body, svc.replaceModelInSSELine("data: "+body, models[0], models[1]))
	}
	require.Equal(t, `data: {"response":{"model":42}}`, svc.replaceModelInSSELine(`data: {"response":{"model":42}}`, "mapped", "public"))
	require.Equal(t, `{"model":"public"}`, string(svc.replaceModelInResponseBody([]byte(`{"model":""}`), "mapped", "public")))
}

// Exercise both streaming processors so substring fast paths cannot bypass the rewrite.
func TestMappedResponseModelForwarding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, expose := range []bool{false, true} {
		testMappedResponseModelForwarding(t, expose)
	}
}

func testMappedResponseModelForwarding(t *testing.T, expose bool) {
	for _, passthrough := range []bool{false, true} {
		for _, returned := range []string{"zhipu/glm-5.3", "glm-5.3-alias"} {
			for _, mapped := range []string{"ZHIPU/GLM-5.3", "public"} {
				for _, kind := range []string{"json", "chat", "responses"} {
					name := kind + "/" + returned + "/" + mapped
					if expose {
						name += "/exposed"
					}
					if passthrough {
						name += "/passthrough"
					}
					t.Run(name, func(t *testing.T) {
						model := returned
						if !expose && mapped != "public" {
							model = "public"
						}
						payload := `{"model":"` + returned + `","choices":[{"delta":{"content":"keep alias","tool_calls":[{"function":{"arguments":"{\"model\":\"alias\"}"}}]}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
						want := strings.Replace(payload, `"model":"`+returned+`"`, `"model":"`+model+`"`, 1)
						contentType := "application/json"
						body := payload
						if kind == "responses" {
							payload = `{"type":"response.completed","response":{"id":"resp_1","created_at":1700000000,"model":"` + returned + `","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}`
							want = strings.Replace(payload, `"model":"`+returned+`"`, `"model":"`+model+`"`, 1)
						}
						if kind != "json" {
							contentType = "text/event-stream"
							body = "data: " + payload + "\n\ndata: [DONE]\n\n"
						}
						rec := httptest.NewRecorder()
						c, _ := gin.CreateTestContext(rec)
						SetResponseModelExposure(c, expose)
						c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
						resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}
						svc := &OpenAIGatewayService{}
						account := &Account{ID: 1}
						var err error
						if kind == "json" {
							if passthrough {
								_, err = svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, account, "public", mapped)
							} else {
								_, err = svc.handleNonStreamingResponse(context.Background(), resp, c, account, "public", mapped)
							}
						} else {
							if passthrough {
								_, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "public", mapped)
							} else {
								_, err = svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "public", mapped)
							}
						}
						require.NoError(t, err)
						require.Contains(t, rec.Body.String(), want)
						require.Equal(t, returned, observedUpstreamResponseModel(c))
					})
				}
			}
		}
	}
}

func TestResponseModelExposureFallbackAndRetry(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	SetResponseModelExposure(c, true)
	observer := beginUpstreamResponseModelObservation(c)
	require.Equal(t, "public", clientResponseModel(c, "public", ""))
	require.Equal(t, "sent", clientResponseModel(c, "public", "sent"))
	require.JSONEq(t, `{"model":"sent","error":null}`, string(fillResponseModel(c, []byte(`{"error":null}`), "sent", "public")))
	observer.Observe("actual", false)
	require.Equal(t, "actual", clientResponseModel(c, "public", "sent"))
	observer.Observe("final", true)
	require.Equal(t, "final", clientResponseModel(c, "public", "sent"))
	SetResponseModelExposure(c, false)
	require.Equal(t, "public", clientResponseModel(c, "public", "sent"))
	require.Equal(t, "final", observer.Model())
	require.True(t, observer.Conflict())
}

func TestResponseModelExposureStreamFallback(t *testing.T) {
	for _, tc := range []struct{ payload, event, want string }{
		{`{"response":{"model":""}}`, "response.created", `{"response":{"model":"sent"}}`},
		{`{"choices":[],"delta":{"model":"private"}}`, "", `{"choices":[],"delta":{"model":"private"},"model":"sent"}`},
		{`{"response":{"model":"actual"}}`, "response.completed", ""},
		{`{"delta":"text"}`, "response.output_text.delta", ""},
		{"[DONE]", "", ""},
	} {
		got, changed := fillOpenAIEventModel([]byte(tc.payload), tc.event, "sent")
		if tc.want == "" {
			require.False(t, changed)
			require.Equal(t, tc.payload, string(got))
		} else {
			require.True(t, changed)
			require.JSONEq(t, tc.want, string(got))
		}
	}
}
