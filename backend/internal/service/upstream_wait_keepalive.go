package service

import (
	"io"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
)

// Pings written to a streaming client while the gateway waits for the upstream
// response headers, one per client protocol: Codex treats an unknown event as
// fatal, so Responses clients get an SSE comment; Anthropic clients get the
// ping event the Messages stream already uses.
const (
	openAIResponsesUpstreamWaitPing = ":\n\n"
	anthropicUpstreamWaitPing       = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
)

// The stream handlers keep the client alive only after the upstream response
// headers arrive. An upstream that thinks before answering (a long-context
// Gemini relay, say) otherwise leaves the client connection silent, and a CDN
// such as Cloudflare closes a connection that receives nothing for too long
// with a 524.
//
// The pings are off unless gateway.upstream_wait_ping_delay_seconds is set:
// the first ping goes out once the upstream headers are that late, so a
// request that answers in time keeps its HTTP status and upstream response
// headers. Later pings follow every StreamKeepaliveInterval.
//
// The pings commit the SSE headers and are counted in
// openAIStreamKeepaliveBytesKey, which OpenAICompactKeepaliveAdjustedWrittenSize
// subtracts. Both handlers compare that adjusted size across Forward, so a
// failure before any model output still fails over to another account, and
// once the pings have committed the response every later error is written as
// an SSE event.

// doOpenAIUpstreamWithClientKeepalive sends the upstream request and, for a
// streaming client, pings it while the upstream response headers are late
// (see upstreamWaitPingSchedule).
func (s *OpenAIGatewayService) doOpenAIUpstreamWithClientKeepalive(
	c *gin.Context,
	clientStream bool,
	ping string,
	request *http.Request,
	proxyURL string,
	account *Account,
) (*http.Response, error) {
	stop := func() {}
	if clientStream {
		delay, interval := upstreamWaitPingSchedule(s.cfg)
		stop = startUpstreamWaitKeepalive(c, delay, interval, ping)
	}
	resp, err := s.doOpenAIUpstream(request, proxyURL, account)
	stop()
	return resp, err
}

// doUpstreamWithClientKeepalive sends an Anthropic-gateway upstream request
// and, for a streaming client, pings it with Anthropic ping events while the
// upstream response headers are late (see upstreamWaitPingSchedule).
func (s *GatewayService) doUpstreamWithClientKeepalive(
	c *gin.Context,
	clientStream bool,
	request *http.Request,
	proxyURL string,
	account *Account,
	tlsProfile *tlsfingerprint.Profile,
) (*http.Response, error) {
	stop := func() {}
	if clientStream {
		delay, interval := upstreamWaitPingSchedule(s.cfg)
		stop = startUpstreamWaitKeepalive(c, delay, interval, anthropicUpstreamWaitPing)
	}
	resp, err := s.httpUpstream.DoWithTLS(request, proxyURL, account.ID, account.Concurrency, tlsProfile)
	stop()
	return resp, err
}

// upstreamWaitPingSchedule returns how long to wait for the upstream response
// headers before the first ping, and the interval between later pings. A zero
// delay disables the pings. The interval is StreamKeepaliveInterval, or the
// delay itself when that is disabled.
func upstreamWaitPingSchedule(cfg *config.Config) (delay, interval time.Duration) {
	if cfg == nil || cfg.Gateway.UpstreamWaitPingDelaySeconds <= 0 {
		return 0, 0
	}
	delay = time.Duration(cfg.Gateway.UpstreamWaitPingDelaySeconds) * time.Second
	interval = time.Duration(cfg.Gateway.StreamKeepaliveInterval) * time.Second
	if interval <= 0 {
		interval = delay
	}
	return delay, interval
}

// startUpstreamWaitKeepalive starts the ping goroutine, which pings first after
// delay and then every interval, and returns a stop function that returns only
// after the goroutine has exited, so the caller owns the ResponseWriter again
// once stop returns. The request goroutine is blocked in the upstream call
// meanwhile, so the goroutine is the only writer.
func startUpstreamWaitKeepalive(c *gin.Context, delay, interval time.Duration, ping string) func() {
	if c == nil || c.Writer == nil || delay <= 0 || interval <= 0 {
		return func() {}
	}
	// The compact heartbeat already pings through its own writer wrapper; a
	// write through that wrapper would stop it.
	if _, ok := c.Get(openAICompactSSEKeepaliveKey); ok {
		return func() {}
	}
	writer := c.Writer
	var requestDone <-chan struct{}
	if c.Request != nil {
		requestDone = c.Request.Context().Done()
	}
	stopCh := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		timer := time.NewTimer(delay)
		defer timer.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-requestDone:
				return
			case <-timer.C:
				timer.Reset(interval)
			}
			if !writer.Written() {
				header := writer.Header()
				header.Set("Content-Type", "text/event-stream")
				header.Set("Cache-Control", "no-cache")
				header.Set("Connection", "keep-alive")
				header.Set("X-Accel-Buffering", "no")
				writer.WriteHeader(http.StatusOK)
			}
			n, err := io.WriteString(writer, ping)
			recordOpenAIStreamKeepaliveBytes(c, n)
			if err != nil {
				return
			}
			writer.Flush()
		}
	}()
	return func() {
		close(stopCh)
		<-exited
	}
}
