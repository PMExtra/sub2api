package service

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/lmfpd"
)

// These empirical signals are specific to this model and the Codex Responses endpoint.
// Never derive the model from an account's catalog, aliases or routing configuration.
const OpenAIQualityModel = "gpt-6.3-astra"

const OpenAIQualityCheckExtraKey = "openai_quality_check"

var (
	ErrQualityUnsupported = errors.New("quality checks require an OpenAI OAuth or setup-token account")
	ErrQualityBusy        = errors.New("quality check already in progress")
)

type QualityReport struct {
	Source        string    `json:"source"`
	Method        string    `json:"method"`
	Signal        string    `json:"signal,omitempty"`
	ObservedModel string    `json:"observed_model,omitempty"`
	Fingerprint   string    `json:"fingerprint,omitempty"`
	Probability   *float64  `json:"probability,omitempty"`
	Bank          string    `json:"bank,omitempty"`
	Status        string    `json:"status"`
	Model         string    `json:"model"`
	ReturnedModel string    `json:"returned_model,omitempty"`
	TopP          *float64  `json:"top_p,omitempty"`
	Audio         string    `json:"audio,omitempty"`
	Error         string    `json:"error,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
	LatencyMs     int64     `json:"latency_ms"`
	reply         string    // transient fingerprint input, never serialized or persisted
}

func qualityAccount(ctx context.Context, repo AccountRepository, id int64) (*Account, error) {
	a, err := repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.IsOpenAIOAuthLike() || a.IsSyntheticUITest() || a.IsShadow() {
		return nil, ErrQualityUnsupported
	}
	return a, nil
}

// CheckOpenAIQuality starts a manual check. All sources share checkQuality,
// which only records results and never changes account scheduling.
func (s *AccountTestService) CheckOpenAIQuality(ctx context.Context, id int64) (*QualityReport, error) {
	return s.checkQuality(ctx, id, "manual", "", "")
}

func (s *AccountTestService) checkQuality(ctx context.Context, id int64, source, signal, model string) (*QualityReport, error) {
	if _, busy := s.qualityChecks.LoadOrStore(id, struct{}{}); busy {
		return nil, ErrQualityBusy
	}
	defer s.qualityChecks.Delete(id)
	a, err := qualityAccount(ctx, s.accountRepo, id)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	report := QualityReport{Model: OpenAIQualityModel, Status: "inconclusive", Source: source, Signal: signal, ObservedModel: model, Method: "top_p_audio"}
	if s.qualityOps != nil {
		if method := s.qualityOps.OpsAdvancedSettingsSnapshot().QualityMethod; method != "" {
			report.Method = method
		}
	}
	if err := s.runQualityProbes(ctx, a, &report); err != nil {
		report.Status = "failed"
		report.Error = err.Error()
	}
	report.reply = ""
	report.CheckedAt = time.Now().UTC()
	report.LatencyMs = time.Since(started).Milliseconds()
	if s.qualityStore != nil {
		err = s.qualityStore.SaveQualityReport(ctx, id, report)
	} else {
		err = s.accountRepo.UpdateExtra(ctx, id, map[string]any{OpenAIQualityCheckExtraKey: report})
	}
	if err != nil {
		return nil, fmt.Errorf("save quality report: %w", err)
	}
	return &report, nil
}

func (s *AccountTestService) runQualityProbes(ctx context.Context, a *Account, r *QualityReport) error {
	if r.Method == "fingerprint" || r.Method == "fingerprint_3" {
		r.Model = "gpt-6.1-sol"
		count := 1
		if r.Method == "fingerprint_3" {
			count = 3
		}
		detector, err := lmfpd.Load()
		if err != nil {
			return err
		}
		r.Bank = detector.BuiltAt()
		challenges, err := lmfpd.GenerateChallenges(count)
		if err != nil {
			return err
		}
		outputs := make([]lmfpd.Output, 0, count)
		for _, challenge := range challenges {
			if err := s.probeQuality(ctx, a, r, false, challenge.Prompt); err != nil {
				return err
			}
			outputs = append(outputs, lmfpd.Output{Text: r.reply, ExpectedCount: challenge.ExpectedCount})
		}
		analysis, err := detector.Analyze(outputs, false)
		if err != nil {
			return err
		}
		r.classifyFingerprint(analysis, count)
		return nil
	}
	if err := s.probeQuality(ctx, a, r, false, "Reply with only OK."); err != nil {
		return err
	}
	if r.TopP == nil {
		return nil
	}
	switch *r.TopP {
	case 1:
		r.Status = "healthy"
	case 0.98:
		if err := s.probeQuality(ctx, a, r, true, ""); err != nil {
			return err
		}
		switch r.Audio {
		case "unsupported", "none":
			r.Status = "degraded"
		case "accepted", "too_short":
			r.Status = "healthy"
		}
	}
	return nil
}

func (r *QualityReport) classifyFingerprint(analysis *lmfpd.Analysis, count int) {
	r.Fingerprint, r.Probability = analysis.Prediction, analysis.Probability
	// Single samples only rank candidates. Calibrated mode requires all three.
	r.Status = "inconclusive"
	if r.Fingerprint == "" || analysis.UsedOutputs != count || (count == 3 && (r.Probability == nil || *r.Probability < 0.90)) {
		return
	}
	r.Status = "healthy"
	if r.Fingerprint == "gpt-5.6-luna" {
		r.Status = "degraded"
	}
}

// Generate a 10 ms mono PCM WAV locally. No user audio or external assets are used.
func qualityAudioURL() string {
	wav := make([]byte, 44+320)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 16000)
	binary.LittleEndian.PutUint32(wav[28:], 32000)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], 320)
	return "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)
}

func (s *AccountTestService) probeQuality(ctx context.Context, a *Account, r *QualityReport, audio bool, prompt string) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	token := a.GetOpenAIAccessToken()
	if token == "" && !a.IsOpenAIAgentIdentity() {
		return errors.New("missing access token")
	}
	content := []map[string]string{{"type": "input_text", "text": prompt}}
	if audio {
		content = []map[string]string{
			{"type": "input_audio", "audio_url": qualityAudioURL()},
			{"type": "input_text", "text": "Is an audio attachment present, even if silent? Reply only AUDIO if present or NONE if absent."},
		}
	}
	// Build the wire payload here. Do not set top_p or pass through any gateway,
	// model transform, compact route, fallback selection or plugin transport.
	body := map[string]any{
		"model": r.Model, "stream": true, "store": false,
		"instructions": "Follow the requested output format exactly.",
		"input":        []any{map[string]any{"role": "user", "content": content}},
	}
	if !audio {
		body["reasoning"] = map[string]string{"effort": "low"}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := s.newOpenAIProbeRequest(ctx, a, chatgptCodexAPIURL, token, payload)
	if err != nil {
		return err
	}
	proxy := ""
	if a.ProxyID != nil {
		if a.Proxy == nil {
			return errors.New("account proxy unavailable")
		}
		proxy = a.Proxy.URL()
	}
	resp, err := s.httpUpstream.DoWithTLS(req, proxy, a.ID, a.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(a))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("upstream request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	return readQualityResponse(resp, r, audio)
}

type qualityError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e qualityError) audioSignal() string {
	msg := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(e.Message)), ".")
	switch {
	case e.Code == "audio_too_short" || msg == "the audio input is too short":
		return "too_short"
	case e.Code == "audio_input_not_supported" || msg == "audio input is not supported by this model":
		return "unsupported"
	}
	return ""
}

type qualityOutputItem struct {
	Type    string `json:"type"`
	Content []struct {
		Type string
		Text string
	} `json:"content"`
}

func (item qualityOutputItem) appendText(b *strings.Builder) {
	if item.Type != "" && item.Type != "message" {
		return
	}
	for _, part := range item.Content {
		if part.Type == "output_text" {
			_, _ = b.WriteString(part.Text)
		}
	}
}

type qualityResponse struct {
	Status     string              `json:"status"`
	Model      string              `json:"model"`
	TopP       *float64            `json:"top_p"`
	Error      *qualityError       `json:"error"`
	OutputText string              `json:"output_text"`
	Output     []qualityOutputItem `json:"output"`
}

func (r *QualityReport) recordSample(response qualityResponse) {
	if response.TopP != nil {
		r.TopP = response.TopP
	}
	if response.Model != "" && len(response.Model) <= 200 && !strings.ContainsRune(response.Model, 0) {
		r.ReturnedModel = response.Model
	}
}

func (r *QualityReport) finish(response qualityResponse, audio bool, fallback string) error {
	if response.Error != nil || (response.Status != "" && response.Status != "completed") {
		return errors.New("incomplete upstream response")
	}
	if !audio {
		r.recordSample(response)
	}
	reply := response.OutputText
	if strings.TrimSpace(reply) == "" {
		var full strings.Builder
		for _, item := range response.Output {
			item.appendText(&full)
		}
		reply = full.String()
	}
	if strings.TrimSpace(reply) == "" {
		reply = fallback
	}
	if !audio {
		r.reply = reply
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(reply)) {
	case "none":
		r.Audio = "none"
	case "audio":
		r.Audio = "accepted"
	default:
		r.Audio = "unknown"
	}
	return nil
}

func readQualityResponse(resp *http.Response, r *QualityReport, audio bool) error {
	body := io.LimitReader(resp.Body, 1<<20)
	if resp.StatusCode != http.StatusOK {
		if audio && (resp.StatusCode == 400 || resp.StatusCode == 422) {
			var response qualityResponse
			if json.NewDecoder(body).Decode(&response) == nil && response.Error != nil {
				if r.Audio = response.Error.audioSignal(); r.Audio != "" {
					return nil
				}
			}
		}
		return fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	var delta, doneText, doneItems strings.Builder
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		var response qualityResponse
		if json.NewDecoder(body).Decode(&response) != nil || response.Status != "completed" {
			return errors.New("invalid upstream response")
		}
		return r.finish(response, audio, "")
	}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var event struct {
			Type     string
			Response *qualityResponse
			Delta    string
			Text     string
			Item     *qualityOutputItem
			Error    *qualityError
			qualityError
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			return errors.New("invalid upstream event")
		}
		switch event.Type {
		case "response.created", "response.in_progress":
			if !audio && event.Response != nil {
				r.recordSample(*event.Response)
			}
		case "response.output_text.delta":
			_, _ = delta.WriteString(event.Delta)
		case "response.output_text.done":
			_, _ = doneText.WriteString(event.Text)
		case "response.output_item.done":
			if event.Item != nil {
				event.Item.appendText(&doneItems)
			}
		case "response.completed", "response.done":
			if event.Response == nil {
				return errors.New("missing completed response")
			}
			// The same answer can be repeated at each level. Prefer a complete
			// message over text parts and deltas, only after a terminal event.
			reply := doneItems.String()
			if strings.TrimSpace(reply) == "" {
				reply = doneText.String()
			}
			if strings.TrimSpace(reply) == "" {
				reply = delta.String()
			}
			return r.finish(*event.Response, audio, reply)
		case "error", "response.failed", "response.incomplete":
			if audio && event.Type != "response.incomplete" {
				fault := &event.qualityError
				if event.Error != nil {
					fault = event.Error
				}
				if event.Response != nil && event.Response.Error != nil {
					fault = event.Response.Error
				}
				if r.Audio = fault.audioSignal(); r.Audio != "" {
					return nil
				}
			}
			return errors.New("upstream returned " + event.Type)
		}
	}
	return errors.New("upstream stream ended before completion")
}
