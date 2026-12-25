package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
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
}

type VideoHoldRepository interface {
	ReserveVideoHold(context.Context, *VideoHold) error
	BindVideoHold(context.Context, *VideoHold) error
	FindVideoHold(context.Context, int64, string) (*VideoHold, error)
	ReleaseVideoHold(context.Context, *VideoHold) error
	ClaimVideoHold(context.Context) (*VideoHold, error)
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
	pricing := s.resolveOpenAIChannelPricing(ctx, req.Model, k)
	pending.BillingMode = BillingModeVideo
	if pricing != nil {
		pending.BillingMode = pricing.Mode
	} else if seedance {
		pending.BillingMode = BillingModeToken
	}
	h := &VideoHold{UserID: k.User.ID, KeyID: k.ID, GroupID: videoGroupID(k), State: "submitting", Pending: pending}
	if subscription != nil && k.Group != nil && k.Group.IsSubscriptionType() {
		h.SubscriptionID = &subscription.ID
	} else {
		if seedance && req.VideoDurationSeconds < 0 {
			req.VideoDurationSeconds = VideoBillingMaxDurationSeconds
		}
		if resolveVideoRateMultiplier(k, 1) == 0 && !(seedance && (pricing == nil || pricing.Mode == BillingModeToken)) {
			return nil, nil
		}
		req.VideoHold = true
		req.Seedance = seedance
		amount, ok := s.EstimateInflightReservation(ctx, k, req)
		if !ok && s.freeVideoTier(k, req, pricing) {
			return nil, nil
		}
		if !ok || math.IsNaN(amount) || math.IsInf(amount, 0) || amount < 0 {
			return nil, ErrVideoPriceUnknown
		}
		if amount == 0 {
			return nil, nil
		}
		h.Amount = math.Max(1e-8, QuantizeUsageBillingAmount(amount))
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

// Zero is a valid explicit tier price. Unknown prices still fail closed.
func (s *OpenAIGatewayService) freeVideoTier(k *APIKey, req InflightEstimateRequest, p *ResolvedPricing) bool {
	if p != nil && p.Mode == BillingModeVideoToken {
		return p.BasePricing != nil && p.BasePricing.OutputPricePerToken == 0
	}
	if req.Seedance && (p == nil || p.Mode != BillingModeVideo) {
		return false
	}
	if p != nil && p.Mode == BillingModeVideo && (p.Source == PricingSourceGroup || !apiKeyHasConfiguredVideoPrice(k, req.Model, req.VideoResolution, req.HasVideoInput)) {
		return videoTierPrice(p, req.VideoResolution, req.HasVideoInput) == 0
	}
	return apiKeyHasConfiguredVideoPrice(k, req.Model, req.VideoResolution, req.HasVideoInput) && s.billingService.getVideoUnitPrice(req.Model, req.VideoResolution, videoPriceConfigFromAPIKey(k, req.HasVideoInput)) == 0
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := s.videoStore().ReleaseVideoHold(ctx, h); err != nil {
		return err
	}
	if h.Amount > 0 {
		s.invalidateVideoBalance(ctx, h.UserID)
	}
	return nil
}

// Reference clip lengths are not provided by URL. Budget 15 input seconds
// and a 20% margin for frame rate and aspect ratio differences.
func videoHoldTokens(req InflightEstimateRequest) float64 {
	seconds := float64(NormalizeVideoBillingDurationSecondsOrDefault(req.VideoDurationSeconds))
	if req.HasVideoInput {
		seconds += 15
	}
	return math.Ceil(seconds * estimatedVideoTokensPerSecond(req.VideoResolution) * 1.2)
}

func videoFailed(body []byte) bool {
	switch strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "status").String())) {
	case "failed", "cancelled", "canceled", "expired":
		return true
	}
	return false
}

func (s *OpenAIGatewayService) FinishVideoHold(ctx context.Context, h *VideoHold, k *APIKey, a *Account, res *OpenAIForwardResult, keys *APIKeyService) error {
	if h.State != "active" || res == nil {
		return nil
	}
	if a == nil || k == nil || a.ID != h.AccountID || k.ID != h.KeyID || k.User == nil || k.User.ID != h.UserID || videoGroupID(k) != h.GroupID {
		return errors.New("video settlement owner mismatch")
	}
	if res.VideoTaskFailed {
		return s.ReleaseVideoHold(ctx, h)
	}
	if !res.SeedanceSucceeded && res.VideoCount <= 0 {
		return nil
	}
	p := h.Pending
	result := *res
	result.Model = p.Model
	result.BillingModel = firstNonEmpty(p.BillingModel, p.Model)
	result.UpstreamModel = firstNonEmpty(p.UpstreamModel, res.UpstreamModel)
	mode := s.VideoBillingMode(ctx, result.BillingModel, k)
	if mode == BillingModeVideoToken || (res.SeedanceSucceeded && mode != BillingModeVideo) {
		if result.Usage.OutputTokens <= 0 {
			return errors.New("completed video missing token usage")
		}
	}
	if mode == BillingModeVideo || mode == BillingModeVideoToken {
		result.VideoCount = 1
	}
	result.VideoResolution = p.VideoResolution
	result.HasVideoInput = p.HasVideoInput
	if result.VideoDurationSeconds <= 0 {
		result.VideoDurationSeconds = p.VideoDurationSeconds
	}
	result.ResponseID = h.TaskID
	result.RequestID = StableGrokVideoBillingRequestID(h.TaskID)
	result.Duration = GrokVideoE2EDuration(p.CreatedAt, time.Now())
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

func (s *OpenAIGatewayService) reconcileVideoHold(ctx context.Context, h *VideoHold, keys *APIKeyService) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if h.State == "submitting" {
		return s.ReleaseVideoHold(ctx, h)
	}
	a, err := s.accountRepo.GetByID(ctx, h.AccountID)
	if err != nil {
		return err
	}
	if a == nil {
		return fmt.Errorf("missing video account %d", h.AccountID)
	}
	ctx = WithResolvedTargetPlatform(ctx, a.Platform)
	var res *OpenAIForwardResult
	if strings.HasPrefix(h.TaskID, "seedance:") {
		res, err = s.ForwardSeedance(ctx, nil, a, SeedanceEndpointStatus, h.TaskID, nil)
	} else {
		res, err = s.ForwardGrokMedia(ctx, nil, a, GrokMediaEndpointVideoStatus, h.TaskID, nil, "")
	}
	if err != nil {
		return err
	}
	if res.VideoTaskFailed {
		return s.ReleaseVideoHold(ctx, h)
	}
	if !res.SeedanceSucceeded && res.VideoCount == 0 {
		return nil
	}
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
	return s.FinishVideoHold(ctx, h, k, a, res, keys)
}
