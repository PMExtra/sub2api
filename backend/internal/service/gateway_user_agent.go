package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

type forwardedUserAgentKey struct{}

// WithForwardedUserAgent carries the inbound value to forwarding methods that only accept a context.
func WithForwardedUserAgent(ctx context.Context, userAgent string) context.Context {
	return context.WithValue(ctx, forwardedUserAgentKey{}, userAgent)
}

func applyContextUserAgent(ctx context.Context, headers http.Header) {
	if userAgent, ok := ctx.Value(forwardedUserAgentKey{}).(string); ok {
		setForwardedUserAgent(headers, userAgent)
	}
}

func forwardUserAgent(headers http.Header, c *gin.Context) {
	if c != nil && c.Request != nil {
		setForwardedUserAgent(headers, c.Request.UserAgent())
	}
}

func setForwardedUserAgent(headers http.Header, userAgent string) {
	for key := range headers {
		if strings.EqualFold(key, "User-Agent") {
			return
		}
	}
	// An explicit empty value suppresses net/http's default when the client omitted the header.
	headers.Set("User-Agent", userAgent)
}
