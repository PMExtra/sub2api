package service

import (
	"bytes"
	"context"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type passiveJob struct {
	id            int64
	model, signal string
}

// Only metadata crosses the request boundary. Workers drain and exit when idle.
type passiveQualityQueue struct {
	svc          *AccountTestService
	mu           sync.Mutex
	pending      []passiveJob
	running      int
	next         map[int64]time.Time
	lastOverflow time.Time
}

func newPassiveQualityQueue(s *AccountTestService) *passiveQualityQueue {
	return &passiveQualityQueue{svc: s, next: make(map[int64]time.Time)}
}

func (q *passiveQualityQueue) enabled() bool {
	return q != nil && q.svc.qualityOps != nil && q.svc.qualityOps.OpsAdvancedSettingsSnapshot().PassiveQualityEnabled && q.svc.qualityOps.IsMonitoringEnabled(context.Background())
}

func (q *passiveQualityQueue) submit(j passiveJob) {
	if !q.enabled() {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	if now.Before(q.next[j.id]) {
		return
	}
	if len(q.pending) >= 64 {
		warn := now.Sub(q.lastOverflow) >= time.Minute
		if warn {
			q.lastOverflow = now
			go logger.LegacyPrintf("service.quality", "passive recheck queue full, dropping signals")
		}
		return
	}
	// Bound local suppression memory. PostgreSQL owns the cross-instance cooldown.
	if len(q.next) >= 4096 {
		clear(q.next)
	}
	q.next[j.id] = now.Add(time.Minute)
	q.pending = append(q.pending, j)
	if q.running < 2 {
		q.running++
		go q.drain()
	}
}

func (q *passiveQualityQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
			q.running--
			q.mu.Unlock()
			return
		}
		job := q.pending[0]
		q.pending = q.pending[1:]
		q.mu.Unlock()
		if q.enabled() {
			q.run(job)
		}
	}
}

func (q *passiveQualityQueue) run(j passiveJob) {
	defer func() {
		if recover() != nil {
			logger.LegacyPrintf("service.quality", "passive check panic account=%d", j.id)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	minutes := q.svc.qualityOps.OpsAdvancedSettingsSnapshot().PassiveQualityCooldownMinutes
	if minutes <= 0 {
		minutes = 30
	}
	if _, busy := q.svc.qualityChecks.Load(j.id); busy {
		return
	}
	ok, err := q.svc.qualityStore.ClaimPassiveQuality(ctx, j.id, minutes)
	if err == nil && ok && q.enabled() {
		_, err = q.svc.checkQuality(ctx, j.id, "passive", j.signal, j.model)
	}
	if err != nil && err != ErrQualityBusy {
		logger.LegacyPrintf("service.quality", "passive check failed account=%d: %v", j.id, err)
	}
}

const qualityExplicitKey = "openai_quality_explicit_top_p"

func (s *OpenAIGatewayService) rememberQualitySampling(c *gin.Context, body []byte) {
	if s != nil && s.passiveQuality.enabled() && c != nil && gjson.GetBytes(body, "top_p").Exists() {
		c.Set(qualityExplicitKey, true)
	}
}

type passiveSample struct {
	queue                  *passiveQualityQueue
	job                    passiveJob
	ws, explicit, finished bool
	safety                 string
	top                    *float64
}

func (q *passiveQualityQueue) sample(a *Account, model string, explicit, ws bool) *passiveSample {
	if !q.enabled() || !a.IsOpenAIOAuthLike() || a.IsSyntheticUITest() || a.IsShadow() {
		return nil
	}
	model = strings.ToLower(strings.TrimSpace(model))
	switch model {
	case OpenAIQualityModel, "gpt-6.2-astra":
	case "gpt-6.1-sol", "gpt-6.2-sol":
		if ws {
			return nil
		}
	default:
		return nil
	}
	return &passiveSample{queue: q, job: passiveJob{id: a.ID, model: model}, ws: ws, explicit: explicit}
}

func (q *passiveQualityQueue) fromBody(a *Account, body []byte, explicit, ws bool) *passiveSample {
	if !q.enabled() {
		return nil
	}
	fields := gjson.GetManyBytes(body, "model", "top_p")
	return q.sample(a, fields[0].String(), explicit || fields[1].Exists(), ws)
}

func safetySignal(h http.Header) string {
	switch strings.ToLower(strings.TrimSpace(h.Get("X-Codex-Safety-Buffering-Enabled"))) {
	case "true", "yes", "1":
		return "enabled"
	case "false", "no", "0":
		return "disabled"
	}
	if strings.HasPrefix(strings.ToLower(h.Get("X-Codex-Transport")), "http") {
		return "missing"
	}
	for key := range h {
		k := strings.ToLower(key)
		switch k {
		case "x-codex-safety-buffering-faster-model", "x-request-id", "request-id", "cf-ray", "openai-processing-ms", "openai-organization", "x-oai-request-id", "x-envoy-upstream-service-time", "x-codex-plan-type", "x-codex-turn-state":
			return "missing"
		}
		if strings.HasPrefix(k, "x-codex-primary-") || strings.HasPrefix(k, "x-codex-secondary-") || strings.HasPrefix(k, "x-codex-credits-") {
			return "missing"
		}
	}
	return ""
}

func (p *passiveSample) signal() string {
	if !p.ws {
		switch p.safety {
		case "enabled":
			return ""
		case "disabled":
			return "safety_disabled"
		case "missing":
			if p.top != nil && math.Abs(*p.top-1) < 0.001 {
				return ""
			}
			return "safety_missing"
		}
	}
	if strings.HasSuffix(p.job.model, "-astra") && !p.explicit && p.top != nil && math.Abs(*p.top-0.98) < 0.001 {
		if p.ws {
			return "ws_top_p"
		}
		return "http_top_p"
	}
	return ""
}

func (p *passiveSample) observe(data []byte, kind string) {
	if p == nil || p.finished {
		return
	}
	terminal := false
	switch kind {
	case "response.created", "response.in_progress":
		if p.explicit || p.top != nil {
			return
		}
	case "response.completed", "response.done", "response":
		terminal = true
	case "error", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		p.finished = true
		return
	default:
		return
	}
	if !gjson.ValidBytes(data) {
		return
	}
	response := gjson.GetBytes(data, "response")
	if kind == "response" {
		response = gjson.ParseBytes(data)
	}
	if !response.IsObject() {
		return
	}
	if !p.explicit && p.top == nil {
		if v := response.Get("top_p"); v.Type == gjson.Number {
			n := v.Float()
			if n >= 0 && n <= 1 {
				p.top = &n
			}
		}
	}
	if !terminal {
		return
	}
	p.finished = true
	status := response.Get("status").String()
	if ((status != "" || kind == "response") && status != "completed") || response.Get("error").Type != gjson.Null {
		return
	}
	if p.job.signal = p.signal(); p.job.signal != "" {
		p.queue.submit(p.job)
	}
}

// Tee reads without prefetching, changing byte boundaries, or saving message content.
type passiveResponseBody struct {
	io.ReadCloser
	sample                   *passiveSample
	buf                      []byte
	json, skip               bool
	eventType                string
	compact, quoted, escaped bool
	arrayDepth, quoteStart   int
}

// Large completion events repeat all output. Keep the metadata before and
// after it without allocating another copy of tool results or generated text.
// The observed fields are scalars outside arrays. Only compact the private
// observation buffer, never the caller's bytes.
func (b *passiveResponseBody) collect(part []byte) {
	if b.skip {
		return
	}
	if !b.compact {
		if len(b.buf)+len(part) <= 64<<10 {
			b.buf = append(b.buf, part...)
			return
		}
		b.compact = true
		prefix := b.buf
		b.buf = b.buf[:0]
		b.collect(prefix)
	}
	for _, ch := range part {
		if len(b.buf) >= 1<<20 {
			b.skip = true
			return
		}
		if b.quoted {
			if b.escaped {
				b.escaped = false
			} else if ch == '\\' {
				b.escaped = true
			} else if ch == '"' {
				b.quoted = false
			}
			if b.arrayDepth == 0 && len(b.buf)-b.quoteStart > 1024 {
				if !b.quoted {
					b.buf = append(b.buf[:b.quoteStart], '"', '.', '.', '.', '"')
				}
				continue
			}
		} else {
			switch ch {
			case '"':
				b.quoted, b.quoteStart = true, len(b.buf)
			case '[':
				if b.arrayDepth == 0 {
					b.buf = append(b.buf, '[')
				}
				b.arrayDepth++
				continue
			case ']':
				if b.arrayDepth > 0 {
					b.arrayDepth--
				}
			}
		}
		if b.arrayDepth == 0 {
			b.buf = append(b.buf, ch)
		}
	}
}

func (b *passiveResponseBody) Read(dst []byte) (int, error) {
	n, err := b.ReadCloser.Read(dst)
	if b.sample.finished {
		return n, err
	}
	data := dst[:n]
	for len(data) > 0 && !b.sample.finished {
		part := data
		end := false
		if !b.json {
			if i := bytes.IndexByte(data, '\n'); i >= 0 {
				part = data[:i]
				end = true
			}
		}
		data = data[len(part):]
		b.collect(part)
		if end {
			data = data[1:]
			b.flush()
		}
	}
	if err == io.EOF {
		b.flush()
	}
	return n, err
}

func (b *passiveResponseBody) flush() {
	if b.skip || len(bytes.TrimSpace(b.buf)) == 0 {
		b.eventType = ""
	} else if b.json {
		b.sample.observe(b.buf, "response")
	} else if data, ok := bytes.CutPrefix(b.buf, []byte("data:")); ok {
		b.sample.observe(data, effectiveOpenAISSEEventType(data, b.eventType))
		b.eventType = ""
	} else if bytes.HasPrefix(b.buf, []byte("event:")) {
		b.eventType, _ = extractOpenAISSEEventLine(string(b.buf))
	}
	b.skip, b.compact, b.quoted, b.escaped = false, false, false, false
	b.arrayDepth = 0
	b.buf = b.buf[:0]
}

func (s *OpenAIGatewayService) observeQualityResponse(c *gin.Context, req *http.Request, resp *http.Response, a *Account, body []byte) {
	if resp == nil || resp.StatusCode != http.StatusOK || resp.Body == nil || !s.passiveQuality.enabled() || !strings.HasSuffix(req.URL.Path, "/responses") {
		return
	}
	p := s.passiveQuality.fromBody(a, body, c != nil && c.GetBool(qualityExplicitKey), false)
	if p != nil {
		p.safety = safetySignal(resp.Header)
		if p.safety != "enabled" {
			resp.Body = &passiveResponseBody{ReadCloser: resp.Body, sample: p, json: strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json")}
		}
	}
}
