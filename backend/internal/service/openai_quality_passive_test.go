//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmfpd"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type passiveTestRepo struct {
	QualityRepository
	reports chan QualityReport
}

func (p *passiveTestRepo) ClaimPassiveQuality(context.Context, int64, int) (bool, error) {
	return true, nil
}
func (p *passiveTestRepo) SaveQualityReport(_ context.Context, _ int64, r QualityReport) error {
	p.reports <- r
	return nil
}

func enableQuality(s *AccountTestService, method string) *passiveTestRepo {
	repo := &passiveTestRepo{reports: make(chan QualityReport, 4)}
	s.qualityStore = repo
	s.qualityOps = &OpsService{}
	s.qualityOps.runtimeSettings.Store(&opsRuntimeSettingsSnapshot{monitoringEnabled: true, advanced: OpsAdvancedSettings{PassiveQualityEnabled: true, QualityMethod: method}})
	return repo
}

func TestQualityPassiveRecheck(t *testing.T) {
	svc, repo, up := qualityFixture(newJSONResponse(200, qualityHit), newJSONResponse(200, qualityNone))
	q := newPassiveQualityQueue(svc)
	a := repo.accountsByID[7]
	require.Nil(t, q.sample(a, OpenAIQualityModel, false, false))
	store := enableQuality(svc, "top_p_audio")
	require.Nil(t, q.sample(a, "mapped-alias", false, false))
	require.Nil(t, q.sample(a, "gpt-6.1-sol", false, true))
	for range 2 {
		p := q.fromBody(a, []byte(`{"model":"gpt-6.2-astra"}`), false, false)
		body := &passiveResponseBody{ReadCloser: io.NopCloser(iotest.OneByteReader(strings.NewReader(qualityHit))), sample: p}
		got, err := io.ReadAll(body)
		require.NoError(t, err)
		require.Equal(t, qualityHit, string(got))
		require.True(t, p.finished)
	}
	select {
	case r := <-store.reports:
		require.Equal(t, "passive", r.Source)
		require.Equal(t, "http_top_p", r.Signal)
		require.Equal(t, "gpt-6.2-astra", r.ObservedModel)
		require.Equal(t, "degraded", r.Status)
	case <-time.After(3 * time.Second):
		t.Fatal("no background recheck")
	}
	require.Eventually(t, func() bool { q.mu.Lock(); defer q.mu.Unlock(); return q.running == 0 }, time.Second, time.Millisecond)
	require.Empty(t, store.reports)
	require.Zero(t, repo.pauseCount)
	require.Len(t, up.requests, 2)
	for _, req := range up.requests {
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, OpenAIQualityModel, gjson.GetBytes(body, "model").String())
	}
}

func TestQualityPassiveSignals(t *testing.T) {
	for _, tc := range []struct {
		name, model, header, expected string
		ws, explicit                  bool
		sample                        float64
	}{
		{"ws ignores handshake", OpenAIQualityModel, "enabled", "ws_top_p", true, false, 0.9802},
		{"explicit sample", OpenAIQualityModel, "", "", true, true, 0.98},
		{"header overrides hit", OpenAIQualityModel, "enabled", "", false, false, 0.98},
		{"missing conflict", OpenAIQualityModel, "missing", "", false, false, 1},
		{"missing sol", "gpt-6.2-sol", "missing", "safety_missing", false, false, 0.98},
		{"disabled", "gpt-6.1-sol", "disabled", "safety_disabled", false, false, 1},
		{"untrusted sol", "gpt-6.2-sol", "", "", false, false, 0.98},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &passiveSample{job: passiveJob{model: tc.model}, ws: tc.ws, explicit: tc.explicit, safety: tc.header}
			if !tc.explicit {
				p.top = &tc.sample
			}
			require.Equal(t, tc.expected, p.signal())
		})
	}
	h := make(http.Header)
	h.Set("X-Request-Id", "test")
	require.Equal(t, "missing", safetySignal(h))
	h.Set("X-Codex-Safety-Buffering-Enabled", "false")
	require.Equal(t, "disabled", safetySignal(h))
	for _, body := range []string{
		`data: {"type":"response.created","response":{"top_p":0.98}}`,
		`data: {"type":"response.failed","response":{"top_p":0.98}}`,
		`data: {"type":"response.completed","response":{"top_p":0.98,"status":"incomplete"}}`,
		`data: {"type":"response.completed","response":{"top_p":0.98,"error":{"code":"denied"}}}`,
		`data: {"type":"response.created","response":{"top_p":1}}` + "\n" + `data: {"type":"response.completed","response":{"top_p":0.98}}`,
	} {
		p := &passiveSample{job: passiveJob{model: OpenAIQualityModel}}
		b := &passiveResponseBody{ReadCloser: io.NopCloser(strings.NewReader(body)), sample: p}
		_, err := io.ReadAll(b)
		require.NoError(t, err)
		require.Empty(t, p.job.signal)
	}
}

func TestQualityPassiveCompletionMetadata(t *testing.T) {
	large := strings.Repeat(`x]\"[\\`, 180000)
	for _, tc := range []struct {
		name, data, want string
	}{
		{"event field", "event: response.completed\r\ndata: " + `{"response":{"status":"completed","top_p":0.98}}`, "http_top_p"},
		{"inline type takes priority", "event: response.completed\ndata: " + `{"type":"response.failed","response":{"top_p":0.98}}`, ""},
		{"no stale event", "event: response.completed\n\ndata: " + `{"response":{"top_p":0.98}}`, ""},
		{"large tool output", "event: response.completed\ndata: " + `{"response":{"output":[{"arguments":"` + large + `"}],"top_p":0.98,"status":"completed"}}`, "http_top_p"},
		{"large text", `data: {"response":{"output_text":"` + large + `","top_p":0.98},"type":"response.completed"}`, "http_top_p"},
		{"large failure", `data: {"response":{"output":[{"text":"` + large + `"}],"top_p":0.98,"status":"failed"},"type":"response.completed"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &passiveSample{job: passiveJob{model: OpenAIQualityModel}}
			b := &passiveResponseBody{ReadCloser: io.NopCloser(strings.NewReader(tc.data)), sample: p}
			got, err := io.ReadAll(b)
			require.NoError(t, err)
			require.Equal(t, tc.data, string(got))
			require.Equal(t, tc.want, p.job.signal)
			require.Less(t, cap(b.buf), 128<<10)
		})
	}
}

func TestQualityFingerprintFixedModel(t *testing.T) {
	for _, method := range []string{"fingerprint", "fingerprint_3"} {
		n := 1
		if method == "fingerprint_3" {
			n = 3
		}
		responses := make([]*http.Response, n)
		for i := range responses {
			responses[i] = newJSONResponse(200, `data: {"type":"response.completed","response":{"status":"completed","output_text":"123 456 SAMPLE"}}`)
		}
		svc, repo, up := qualityFixture(responses...)
		enableQuality(svc, method)
		require.NotEqual(t, "gpt-6.1-sol", repo.accountsByID[7].GetMappedModel("gpt-6.1-sol"))
		report, err := svc.CheckOpenAIQuality(context.Background(), 7)
		require.NoError(t, err)
		require.Equal(t, "inconclusive", report.Status)
		require.NotEmpty(t, report.Bank)
		require.Len(t, up.requests, n)
		raw, err := json.Marshal(report)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "SAMPLE")
		for _, req := range up.requests {
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "gpt-6.1-sol", gjson.GetBytes(body, "model").String())
			require.Equal(t, chatgptCodexAPIURL, req.URL.String())
			require.False(t, gjson.GetBytes(body, "top_p").Exists())
		}
	}
}

func TestQualityFingerprintThreshold(t *testing.T) {
	for _, tc := range []struct {
		count, used int
		predicted   string
		prob        *float64
		want        string
	}{
		{1, 1, "gpt-5.6-luna", nil, "degraded"},
		{1, 1, "gpt-6.2-sol", nil, "healthy"},
		{3, 1, "gpt-5.6-luna", nil, "inconclusive"},
		{3, 3, "gpt-5.6-luna", float64Ptr(0.899), "inconclusive"},
		{3, 3, "gpt-5.6-luna", float64Ptr(0.9), "degraded"},
		{3, 3, "gpt-6.2-sol", float64Ptr(0.95), "healthy"},
	} {
		var report QualityReport
		report.classifyFingerprint(&lmfpd.Analysis{Prediction: tc.predicted, Probability: tc.prob, UsedOutputs: tc.used}, tc.count)
		require.Equal(t, tc.want, report.Status)
	}
}
