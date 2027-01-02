package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Bind the actual attempt at the response boundary. Local simulations never
// enter these writers. Always check the client context, even during billing drain.
func sessionWriter(c *gin.Context, account *Account) *userSession {
	if c == nil || c.Request == nil {
		return nil
	}
	q := sessionFrom(c.Request.Context())
	if q == nil || q.stop == nil {
		return nil
	}
	if account != nil {
		q.serving = account
	}
	if q.serving == nil || !q.serving.IsAnthropicOAuthOrSetupToken() {
		return nil
	}
	return q
}

func sessionContent(block gjson.Result) bool {
	switch block.Get("type").String() {
	case "text", "output_text":
		return block.Get("text").String() != ""
	case "thinking":
		return block.Get("thinking").String() != ""
	case "tool_use", "server_tool_use", "function_call", "custom_tool_call":
		return block.Get("name").String() != ""
	}
	return false
}

func nativeSessionOutput(data string) bool {
	switch gjson.Get(data, "type").String() {
	case "content_block_start":
		return sessionContent(gjson.Get(data, "content_block"))
	case "content_block_delta":
		d := gjson.Get(data, "delta")
		switch d.Get("type").String() {
		case "text_delta":
			return d.Get("text").String() != ""
		case "thinking_delta":
			return d.Get("thinking").String() != ""
		case "input_json_delta":
			return d.Get("partial_json").String() != ""
		}
	}
	return false
}

func (q *userSession) nativeBlock(c *gin.Context, block string) {
	if q == nil {
		return
	}
	_, data, ok := strings.Cut(block, "data:")
	if ok && nativeSessionOutput(data) {
		q.delivered(c.Request.Context(), q.serving)
	}
}

func chatSessionOutput(chunk apicompat.ChatCompletionsChunk) bool {
	for _, choice := range chunk.Choices {
		d := choice.Delta
		for _, text := range []*string{d.Content, d.Reasoning, d.ReasoningContent, d.Refusal} {
			if text != nil && *text != "" {
				return true
			}
		}
		for _, call := range d.ToolCalls {
			if call.Function.Name != "" || call.Function.Arguments != "" {
				return true
			}
		}
	}
	return false
}

func responsesSessionOutput(event string, data []byte) bool {
	switch event {
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.refusal.delta":
		return gjson.GetBytes(data, "delta").String() != ""
	case "response.output_item.added":
		return sessionContent(gjson.GetBytes(data, "item"))
	}
	return false
}

func bufferedSessionOutput(body []byte) bool {
	if failure := gjson.GetBytes(body, "error"); failure.Type != gjson.Null {
		return false
	}
	for _, block := range gjson.GetBytes(body, "content").Array() {
		if sessionContent(block) {
			return true
		}
	}
	for _, item := range gjson.GetBytes(body, "output").Array() {
		if sessionContent(item) || openAIStreamItemHasVisibleOutput(item) {
			return true
		}
	}
	for _, choice := range gjson.GetBytes(body, "choices").Array() {
		m := choice.Get("message")
		for _, path := range []string{"content", "reasoning_content", "reasoning", "refusal", "tool_calls.0.function.name"} {
			if value := m.Get(path); value.Type == gjson.String && value.Str != "" {
				return true
			}
		}
	}
	return false
}

func writeSessionResponse(c *gin.Context, account *Account, status int, contentType string, body []byte) {
	q := sessionWriter(c, account)
	if q == nil || status < 200 || status >= 300 {
		c.Data(status, contentType, body)
		return
	}
	if c.Writer.Header().Get("Content-Type") == "" {
		c.Header("Content-Type", contentType)
	}
	c.Status(status)
	n, err := c.Writer.Write(body)
	if err != nil {
		_ = c.Error(err)
		c.Abort()
		return
	}
	if n == len(body) && bufferedSessionOutput(body) {
		q.delivered(c.Request.Context(), q.serving)
	}
}
