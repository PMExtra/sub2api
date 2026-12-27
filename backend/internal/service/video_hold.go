package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/tidwall/gjson"
)

var ErrVideoPendingLimit = errors.New("too many unsettled video tasks")
var ErrVideoPriceUnknown = errors.New("video reservation price unavailable")

type VideoHold struct {
	SubscriptionID                        *int64
	ID, UserID, KeyID, GroupID, AccountID int64
	Amount                                float64
	State, TaskID                         string
	Pending                               GrokVideoPendingBilling
	CreatedAt, NextPollAt                 time.Time
	PollFailures                          int
	LastErrorCode, ReleaseReason          string
	Completion                            *VideoCompletion
}

// VideoCompletion stores billing evidence only, never the response body or signed URL.
type VideoCompletion struct {
	ObservedAt        time.Time   `json:"observed_at"`
	Usage             OpenAIUsage `json:"usage"`
	UpstreamModel     string      `json:"upstream_model,omitempty"`
	VideoCount        int         `json:"video_count"`
	Resolution        string      `json:"resolution,omitempty"`
	DurationSeconds   int         `json:"duration_seconds,omitempty"`
	SeedanceSucceeded bool        `json:"seedance_succeeded,omitempty"`
}

type VideoHoldRepository interface {
	ReserveVideoHold(context.Context, *VideoHold) error
	BindVideoHold(context.Context, *VideoHold) error
	FindVideoHold(context.Context, int64, string) (*VideoHold, error)
	ReleaseVideoHold(context.Context, *VideoHold) error
	ClaimVideoHold(context.Context) (*VideoHold, error)
	ScheduleVideoPoll(context.Context, *VideoHold, string, int, time.Duration) error
	SaveVideoCompletion(context.Context, *VideoHold, VideoCompletion) (*VideoCompletion, error)
}

func (s *OpenAIGatewayService) videoStore() VideoHoldRepository {
	repo := s.usageBillingRepo
	if lane, ok := repo.(*UsageBillingLaneCombiner); ok {
		repo = lane.repo
	}
	r, _ := repo.(VideoHoldRepository)
	return r
}

func videoGroupID(k *APIKey) int64 {
	if k.GroupID != nil {
		return *k.GroupID
	}
	return 0
}

func (s *OpenAIGatewayService) FindVideoHold(ctx context.Context, k *APIKey, task string) (*VideoHold, error) {
	r := s.videoStore()
	if r == nil {
		return nil, nil
	}
	h, err := r.FindVideoHold(ctx, k.ID, task)
	if err != nil {
		return nil, err
	}
	if h != nil && (h.UserID != k.User.ID || h.GroupID != videoGroupID(k)) {
		return nil, errors.New("video owner changed")
	}
	return h, nil
}

func (s *OpenAIGatewayService) invalidateVideoBalance(ctx context.Context, id int64) {
	if s.billingCacheService != nil {
		if err := s.billingCacheService.InvalidateUserBalance(ctx, id); err != nil {
			slog.Warn("video balance invalidation failed", "user", id, "error", err)
		}
	}
}

func (s *OpenAIGatewayService) ReserveVideoHold(ctx context.Context, k *APIKey, req InflightEstimateRequest, seedance bool, subscription *UserSubscription, pending GrokVideoPendingBilling) (*VideoHold, error) {
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return nil, nil
	}
	k = s.apiKeyWithFreshGroupMediaPricing(ctx, k)
	pending.BillingMode = BillingModeVideo
	if seedance {
		pending.BillingMode = BillingModeToken
		if req.SeedanceUnitPrice != nil {
			pending.BillingMode = BillingModeVideoToken
		}
	}
	h := &VideoHold{UserID: k.User.ID, KeyID: k.ID, GroupID: videoGroupID(k), State: "submitting", Pending: pending}
	if subscription != nil && k.Group != nil && k.Group.IsSubscriptionType() {
		h.SubscriptionID = &subscription.ID
	} else {
		if seedance && req.VideoDurationSeconds < 0 {
			req.VideoDurationSeconds = VideoBillingMaxDurationSeconds
		}
		var amount float64
		var ok bool
		if seedance {
			req.Seedance = true
			amount, ok = s.EstimateInflightReservation(ctx, k, req)
		} else {
			// Use the same tariff and multiplier as Grok settlement.
			_, _, base := s.inflightEstimateDeps().rates(ctx, k, inflightPricingAt(ctx))
			cost := s.calculateOpenAIVideoCost(ctx, req.Model, k, &OpenAIForwardResult{
				VideoCount: 1, VideoResolution: req.VideoResolution, VideoDurationSeconds: req.VideoDurationSeconds,
			}, resolveVideoRateMultiplier(k, base))
			if cost != nil {
				amount, ok = cost.ActualCost, true
			}
		}
		if !ok || math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, ErrVideoPriceUnknown
		}
		if amount > 0 {
			h.Amount = math.Max(1e-8, QuantizeUsageBillingAmount(amount))
		}
	}
	r := s.videoStore()
	if r == nil {
		return nil, errors.New("video hold storage unavailable")
	}
	if err := r.ReserveVideoHold(ctx, h); err != nil {
		return nil, err
	}
	if h.Amount > 0 {
		s.invalidateVideoBalance(ctx, h.UserID)
	}
	return h, nil
}

// Bind before exposing the task ID. An interrupted client must not cancel persistence.
func (s *OpenAIGatewayService) bindVideoHold(ctx context.Context, h *VideoHold, a *Account, result *OpenAIForwardResult) error {
	if h == nil {
		return nil
	}
	if result.ResponseID == "" {
		return errors.New("video create response missing task id")
	}
	h.TaskID = result.ResponseID
	h.AccountID = a.ID
	h.Pending.BillingModel = firstNonEmpty(result.BillingModel, h.Pending.Model)
	h.Pending.UpstreamModel = result.UpstreamModel
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var err error
	for i := 0; i < 3; i++ {
		if err = s.videoStore().BindVideoHold(ctx, h); err == nil {
			return nil
		}
		if ctx.Err() != nil || i == 2 {
			break
		}
		time.Sleep(time.Duration(i+1) * 100 * time.Millisecond)
	}
	slog.Error("cannot persist accepted video task", "hold", h.ID, "task", h.TaskID, "account", a.ID, "error", err)
	return err
}

func (s *OpenAIGatewayService) ReleaseVideoHold(ctx context.Context, h *VideoHold) error {
	return s.releaseVideoHold(ctx, h, "submission_failed")
}

func (s *OpenAIGatewayService) releaseVideoHold(ctx context.Context, h *VideoHold, reason string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	release := *h
	release.ReleaseReason = reason
	if err := s.videoStore().ReleaseVideoHold(ctx, &release); err != nil {
		return err
	}
	if h.Amount > 0 {
		s.invalidateVideoBalance(ctx, h.UserID)
	}
	return nil
}

func videoFailed(body []byte) bool {
	switch strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "status").String())) {
	case "failed", "cancelled", "canceled", "expired":
		return true
	}
	return false
}

func (h *VideoHold) matchesOwner(k *APIKey, a *Account) bool {
	return a != nil && a.ID == h.AccountID && k != nil && k.ID == h.KeyID &&
		k.User != nil && k.User.ID == h.UserID && videoGroupID(k) == h.GroupID
}

func (s *OpenAIGatewayService) FinishVideoHold(ctx context.Context, h *VideoHold, k *APIKey, a *Account, res *OpenAIForwardResult, keys *APIKeyService) error {
	bill, err := s.PrepareVideoSettlement(ctx, h, k, a, res, keys)
	if err != nil || bill == nil {
		return err
	}
	return bill(ctx)
}

// PrepareVideoSettlement persists the terminal observation before billing can be queued.
func (s *OpenAIGatewayService) PrepareVideoSettlement(ctx context.Context, h *VideoHold, k *APIKey, a *Account, res *OpenAIForwardResult, keys *APIKeyService) (func(context.Context) error, error) {
	if h.State != "active" || res == nil {
		return nil, nil
	}
	if !h.matchesOwner(k, a) {
		return nil, errors.New("video settlement owner mismatch")
	}
	if res.VideoTaskFailed {
		return nil, s.releaseVideoHold(ctx, h, "task_failed")
	}
	if !res.SeedanceSucceeded && res.VideoCount <= 0 {
		return nil, nil
	}
	if err := s.rememberVideoCompletion(ctx, h, res); err != nil || h.Completion == nil {
		return nil, err
	}
	return func(billingCtx context.Context) error {
		return s.billVideoCompletion(billingCtx, h, k, a, keys)
	}, nil
}

func (s *OpenAIGatewayService) rememberVideoCompletion(ctx context.Context, h *VideoHold, res *OpenAIForwardResult) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	evidence, err := s.videoStore().SaveVideoCompletion(ctx, h, VideoCompletion{
		ObservedAt: time.Now().UTC(), Usage: res.Usage, UpstreamModel: res.UpstreamModel,
		VideoCount: res.VideoCount, Resolution: res.VideoResolution,
		DurationSeconds: res.VideoDurationSeconds, SeedanceSucceeded: res.SeedanceSucceeded,
	})
	if err != nil {
		return err
	}
	h.Completion = evidence
	return nil
}

func (s *OpenAIGatewayService) billVideoCompletion(ctx context.Context, h *VideoHold, k *APIKey, a *Account, keys *APIKeyService) error {
	done := h.Completion
	p := h.Pending
	result := OpenAIForwardResult{
		Model: p.Model, BillingModel: firstNonEmpty(p.BillingModel, p.Model),
		UpstreamModel: firstNonEmpty(p.UpstreamModel, done.UpstreamModel),
		Usage:         done.Usage, VideoCount: done.VideoCount, VideoResolution: done.Resolution,
		VideoDurationSeconds: done.DurationSeconds, SeedanceSucceeded: done.SeedanceSucceeded,
	}
	if strings.HasPrefix(h.TaskID, "seedance:") {
		if err := s.ApplySeedanceCompletionPricing(ctx, k, &result, &p); err != nil {
			return err
		}
	} else {
		if p.VideoResolution != "" {
			result.VideoResolution = p.VideoResolution
		}
		if result.VideoDurationSeconds <= 0 {
			result.VideoDurationSeconds = p.VideoDurationSeconds
		}
	}
	result.ResponseID = h.TaskID
	result.RequestID = StableGrokVideoBillingRequestID(h.TaskID)
	result.Duration = GrokVideoE2EDuration(p.CreatedAt, done.ObservedAt)
	created, _ := time.Parse(time.RFC3339Nano, p.CreatedAt)
	var sub *UserSubscription
	if h.SubscriptionID != nil {
		if k.Group == nil || !k.Group.IsSubscriptionType() {
			return errors.New("video subscription group changed")
		}
		sub = &UserSubscription{ID: *h.SubscriptionID, UserID: h.UserID, GroupID: h.GroupID}
	}
	return s.RecordUsage(ctx, &OpenAIRecordUsageInput{
		Subscription: sub,
		VideoHoldID:  h.ID, Result: &result, APIKey: k, User: k.User, Account: a, APIKeyService: keys,
		PricingAt: created, QuotaPlatform: p.QuotaPlatform, InboundEndpoint: p.InboundEndpoint,
		RequestPayloadHash: HashUsageRequestPayload([]byte(h.TaskID)),
		ChannelUsageFields: ChannelUsageFields{OriginalModel: p.OriginalModel, ChannelMappedModel: p.Model},
	})
}

func (s *OpenAIGatewayService) StartVideoHoldWorker(keys *APIKeyService) {
	if s == nil || keys == nil || s.videoStore() == nil || s.videoWorkerDone != nil || (s.cfg != nil && s.cfg.RunMode == config.RunModeSimple) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.videoWorkerCancel = cancel
	s.videoWorkerDone = make(chan struct{})
	go func() {
		defer close(s.videoWorkerDone)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				for ctx.Err() == nil {
					h, err := s.videoStore().ClaimVideoHold(ctx)
					if err != nil {
						slog.Warn("video hold claim failed", "error", err)
						break
					}
					if h == nil {
						break
					}
					if err = s.reconcileVideoHold(ctx, h, keys); err != nil {
						slog.Warn("video hold pending retry", "hold", h.ID, "error", err)
					}
				}
			}
		}
	}()
}

func (s *OpenAIGatewayService) StopVideoHoldWorker() {
	if s.videoWorkerCancel != nil {
		s.videoWorkerCancel()
		<-s.videoWorkerDone
	}
}

type videoPollError struct {
	status     int
	retryAfter time.Duration
}

func (e *videoPollError) Error() string {
	return fmt.Sprintf("video upstream status %d", e.status)
}

func newVideoPollError(resp *http.Response) error {
	e := &videoPollError{status: resp.StatusCode}
	if resp.StatusCode == http.StatusTooManyRequests {
		e.retryAfter, _ = parseUpstreamRetryAfterDelay(resp.Header, nil)
	}
	return e
}

const videoHoldTimeout = 72 * time.Hour

func (s *OpenAIGatewayService) scheduleVideoPoll(ctx context.Context, h *VideoHold, code string, retryAfter time.Duration, cause error) error {
	age := time.Since(h.CreatedAt)
	failures := 0
	delay := time.Minute
	if code != "" {
		failures = 1
		// Only 404 needs a separate streak. Alternating transient errors still back off.
		if (h.LastErrorCode == "upstream_404") == (code == "upstream_404") {
			failures += h.PollFailures
		}
		delay = min(time.Minute<<min(failures-1, 4), 15*time.Minute)
	} else if age >= 24*time.Hour {
		delay = time.Hour
	}
	if retryAfter > delay {
		delay = retryAfter
	}
	// A confirmed success must be billed even if pricing or the account is unavailable.
	if h.Completion == nil {
		if code == "upstream_404" && failures >= 3 && age >= 10*time.Minute {
			return s.releaseVideoHold(ctx, h, "upstream_not_found")
		}
		if age >= videoHoldTimeout {
			return s.releaseVideoHold(ctx, h, "task_timeout")
		}
		delay = min(delay, videoHoldTimeout-age)
	}
	// The upstream request itself may have exhausted its deadline.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if delay < time.Second {
		delay = time.Second
	}
	err := s.videoStore().ScheduleVideoPoll(writeCtx, h, code, failures, delay)
	return errors.Join(cause, err)
}

func (s *OpenAIGatewayService) reconcileVideoHold(ctx context.Context, h *VideoHold, keys *APIKeyService) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if h.State == "submitting" {
		// The initial next_poll_at is one hour after reservation.
		return s.releaseVideoHold(ctx, h, "submission_timeout")
	}
	a, err := s.accountRepo.GetByID(ctx, h.AccountID)
	if errors.Is(err, ErrAccountNotFound) && h.Completion == nil {
		return s.releaseVideoHold(ctx, h, "account_deleted")
	}
	if err != nil || a == nil {
		if err == nil {
			err = fmt.Errorf("missing video account %d", h.AccountID)
		}
		return s.scheduleVideoPoll(ctx, h, "account_lookup_failed", 0, err)
	}
	ctx = WithResolvedTargetPlatform(ctx, a.Platform)
	if h.Completion == nil || (h.Completion.SeedanceSucceeded && h.Completion.Usage.OutputTokens == 0) {
		var res *OpenAIForwardResult
		if strings.HasPrefix(h.TaskID, "seedance:") {
			res, err = s.ForwardSeedance(ctx, nil, a, SeedanceEndpointStatus, h.TaskID, nil)
		} else {
			res, err = s.ForwardGrokMedia(ctx, nil, a, GrokMediaEndpointVideoStatus, h.TaskID, nil, "")
		}
		if err != nil {
			var upstream *videoPollError
			if errors.As(err, &upstream) {
				return s.scheduleVideoPoll(ctx, h, fmt.Sprintf("upstream_%d", upstream.status), upstream.retryAfter, err)
			}
			return s.scheduleVideoPoll(ctx, h, "poll_failed", 0, err)
		}
		if res.VideoTaskFailed && h.Completion == nil {
			return s.releaseVideoHold(ctx, h, "task_failed")
		}
		if !res.SeedanceSucceeded && res.VideoCount == 0 {
			if h.Completion != nil {
				return s.scheduleVideoPoll(ctx, h, "missing_usage", 0, errors.New("video success missing usage"))
			}
			return s.scheduleVideoPoll(ctx, h, "", 0, nil)
		}
		// Persist before looking up the billing owner: those lookups can fail too.
		if err := s.rememberVideoCompletion(ctx, h, res); err != nil {
			return fmt.Errorf("persist video completion: %w", err)
		}
		if h.Completion == nil {
			return nil
		}
	}
	if err := s.settleSavedVideo(ctx, h, a, keys); err != nil {
		return s.scheduleVideoPoll(ctx, h, "settlement_failed", 0, err)
	}
	return nil
}

func (s *OpenAIGatewayService) settleSavedVideo(ctx context.Context, h *VideoHold, a *Account, keys *APIKeyService) error {
	// A deleted or regrouped key must not strand the user's balance or
	// change the billing group. Rebuild billing metadata only, never credentials.
	k, err := keys.apiKeyRepo.GetByID(ctx, h.KeyID)
	if errors.Is(err, ErrAPIKeyNotFound) {
		user, userErr := keys.userRepo.GetByID(ctx, h.UserID)
		if userErr != nil {
			return userErr
		}
		k = &APIKey{ID: h.KeyID, UserID: h.UserID, User: user}
	} else if err != nil {
		return err
	}
	if k == nil || k.User == nil || k.User.ID != h.UserID {
		return errors.New("missing video task owner")
	}
	if videoGroupID(k) != h.GroupID || (h.GroupID != 0 && k.Group == nil) {
		copyKey := *k
		copyKey.GroupID, copyKey.Group = nil, nil
		if h.GroupID != 0 {
			group, groupErr := keys.groupRepo.GetByIDLite(ctx, h.GroupID)
			if groupErr != nil {
				return groupErr
			}
			copyKey.GroupID, copyKey.Group = &group.ID, group
		}
		k = &copyKey
	}
	if !h.matchesOwner(k, a) {
		return errors.New("video settlement owner mismatch")
	}
	return s.billVideoCompletion(ctx, h, k, a, keys)
}
