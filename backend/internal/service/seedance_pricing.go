package service

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// BytePlus ap-southeast-1 online list prices in USD per million completion
// tokens. No temporary discounts. Zero here means not offered, unlike an
// explicit zero in a channel or group pricing interval.
type seedanceListPrice struct {
	version string
	date    string
	prices  [4][2]float64 // 480p, 720p, 1080p, 4k × without/with video
}

var seedanceCatalog = []seedanceListPrice{
	{"2-6", "261215", [4][2]float64{{}, {11.70, 7}, {12.80, 7.70}, {5.20, 3.20}}},
	{"2-6-flash", "261215", [4][2]float64{{5.20, 3.20}, {4.70, 2.80}, {4.20, 2.50}}},
	{"2-5-flash", "261115", [4][2]float64{{7, 4.30}, {7, 4.30}}},
	{"2-5", "260628", [4][2]float64{{10.70, 6.40}, {10.70, 6.40}, {11.70, 7}, {4.70, 2.90}}},
	{"2-0", "260128", [4][2]float64{{7, 4.30}, {7, 4.30}, {7.70, 4.70}, {4, 2.40}}},
	{"2-0-fast", "260128", [4][2]float64{{5.60, 3.30}, {5.60, 3.30}}},
	{"2-0-mini", "260615", [4][2]float64{{3.50, 2.10}, {3.50, 2.10}}},
	{"1-0-pro", "250528", [4][2]float64{{2.50, 0}, {2.50, 0}}},
	{"1-0-pro-fast", "251015", [4][2]float64{{1, 0}, {1, 0}}},
}
var seedanceOfficialResolutions = [...]string{"480p", "720p", "1080p", "4k"}

func seedanceLabel(res string, video bool) string {
	if video {
		return res + ":video"
	}
	return res
}

// Match usage_logs.video_resolution so a saved tier can always be billed.
var seedanceTierPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,9}$`)

func seedanceResolution(res string) bool {
	return seedanceTierPattern.MatchString(res)
}

// SeedanceOfficialPricing returns fresh intervals so overrides never mutate the catalog.
func SeedanceOfficialPricing(model string) *ChannelModelPricing {
	name := strings.ToLower(strings.TrimSpace(model))
	for _, prefix := range []string{"dreamina-seedance-", "doubao-seedance-", "seedance-"} {
		version, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		for _, m := range seedanceCatalog {
			v := strings.TrimSuffix(version, "-"+m.date)
			if v != m.version && v != strings.Replace(m.version, "-", ".", 1) {
				continue
			}
			p := &ChannelModelPricing{BillingMode: BillingModeVideoToken, DefaultVideoResolution: "720p"}
			for i, pair := range m.prices {
				for j, price := range pair {
					if price == 0 {
						continue
					}
					unit := price / 1e6
					p.Intervals = append(p.Intervals, PricingInterval{TierLabel: seedanceLabel(seedanceOfficialResolutions[i], j == 1), OutputPrice: &unit})
				}
			}
			return p
		}
	}
	return nil
}

// Only the winning pricing card overrides list prices. Never merge a group
// card with the channel's card. A zero price is an intentional override.
func seedancePricing(model string, card *ChannelModelPricing) *ChannelModelPricing {
	p := SeedanceOfficialPricing(model)
	if card == nil {
		return p
	}
	if card.BillingMode != BillingModeVideoToken {
		return nil
	}
	if p == nil {
		p = &ChannelModelPricing{BillingMode: BillingModeVideoToken, DefaultVideoResolution: "720p"}
	}
	if card.DefaultVideoResolution != "" {
		p.DefaultVideoResolution = card.DefaultVideoResolution
	}
	for _, iv := range card.Intervals {
		if iv.OutputPrice == nil {
			continue
		}
		if tier := p.GetTierByLabel(iv.TierLabel); tier != nil {
			*tier = iv
		} else {
			p.Intervals = append(p.Intervals, iv)
		}
	}
	if card.DefaultVideoResolution == "" && len(p.Intervals) > 0 && !hasSeedanceResolution(p, p.DefaultVideoResolution) {
		p.DefaultVideoResolution = strings.TrimSuffix(p.Intervals[0].TierLabel, ":video")
	}
	return p
}

func hasSeedanceResolution(p *ChannelModelPricing, res string) bool {
	return p.GetTierByLabel(res) != nil || p.GetTierByLabel(res+":video") != nil
}

func seedanceUnit(p *ChannelModelPricing, res string, video bool) (float64, error) {
	if res == "" {
		res = p.DefaultVideoResolution
	}
	if !seedanceResolution(res) {
		return 0, fmt.Errorf("invalid Seedance resolution %q", res)
	}
	label := seedanceLabel(res, video)
	if iv := p.GetTierByLabel(label); iv != nil && iv.OutputPrice != nil {
		return *iv.OutputPrice, nil
	}
	return 0, fmt.Errorf("missing Seedance price for %q", label)
}

// SeedancePricing preserves explicit plain-token cards and rejects incompatible tariffs.
func (s *OpenAIGatewayService) SeedancePricing(ctx context.Context, key *APIKey, model string) (*ChannelModelPricing, error) {
	if resolved := s.resolveOpenAIChannelPricing(ctx, model, key); resolved != nil {
		switch resolved.Mode {
		case BillingModeToken:
			return nil, nil
		case BillingModeVideoToken:
			return resolved.channelPricing, nil
		default:
			return nil, fmt.Errorf("invalid pricing for Seedance: expected token or video_token")
		}
	}
	return SeedanceOfficialPricing(model), nil
}

// PrepareSeedanceBilling validates the selected tier before accepting a billable task.
func (s *OpenAIGatewayService) PrepareSeedanceBilling(ctx context.Context, key *APIKey, info *GrokMediaRequestInfo) error {
	p, err := s.SeedancePricing(ctx, key, info.Model)
	if err != nil || p == nil {
		return err
	}
	if info.SeedanceDraft {
		return fmt.Errorf("draft tasks require separate Seedance pricing")
	}
	if info.Resolution == "" {
		info.Resolution = p.DefaultVideoResolution
	}
	price, err := seedanceUnit(p, info.Resolution, info.HasVideoInput)
	if err != nil {
		return err
	}
	info.SeedanceUnitPrice = &price
	return nil
}

var seedanceDimensions = regexp.MustCompile(`^([1-9][0-9]{0,4})(p|x[1-9][0-9]{0,4})$`)

func seedancePixels(res string) float64 {
	switch res {
	case "4k":
		return 3840 * 2160
	case "8k":
		return 7680 * 4320
	}
	parts := seedanceDimensions.FindStringSubmatch(res)
	if parts == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(parts[1], 64)
	if parts[2] == "p" {
		return n * n * 16 / 9
	}
	h, _ := strconv.ParseFloat(parts[2][1:], 64)
	return n * h
}

// Estimate only. Use the same 16:9, 24 FPS, equal input/output lengths as the plaza.
func estimateSeedanceTokens(res string, seconds int, video bool) float64 {
	pixels := seedancePixels(res)
	if seconds <= 0 {
		seconds = 5
	}
	tokens := float64(seconds) * pixels * 24 / 1024
	if video {
		return 2 * tokens
	}
	return tokens
}

// Keep the normal stats precedence, but never interpret resolution tiers as
// text context intervals. nil uses the existing total-cost fallback.
func (s *OpenAIGatewayService) seedanceStatsCost(ctx context.Context, groupID, accountID int64, result *OpenAIForwardResult, tokens UsageTokens, total float64) *float64 {
	model := firstNonEmpty(result.UpstreamModel, result.Model)
	if s.channelService != nil {
		if ch, err := s.channelService.GetChannelForGroup(ctx, groupID); err == nil && ch != nil {
			if v := tryCustomRules(ch, accountID, groupID, s.channelService.GetGroupPlatform(ctx, groupID), model, tokens, 1, ""); v != nil {
				return v
			}
			if ch.ApplyPricingToAccountStats {
				return &total
			}
		}
	}
	if p := SeedanceOfficialPricing(model); p != nil {
		if unit, err := seedanceUnit(p, result.VideoResolution, result.HasVideoInput); err == nil {
			cost := unit * float64(tokens.OutputTokens)
			return &cost
		}
	}
	return nil
}

// ApplySeedanceCompletionPricing keeps polling and durable settlement on the same tariff.
func (s *OpenAIGatewayService) ApplySeedanceCompletionPricing(ctx context.Context, key *APIKey, result *OpenAIForwardResult, pending *GrokVideoPendingBilling) error {
	if result.Usage.OutputTokens <= 0 {
		return fmt.Errorf("completed Seedance task missing completion tokens")
	}
	pricing, err := s.SeedancePricing(ctx, key, result.BillingModel)
	if err != nil || pricing == nil {
		return err
	}
	result.SeedancePricing = pricing
	result.VideoCount = 1
	result.VideoResolution = firstNonEmpty(result.VideoResolution, pending.VideoResolution, pricing.DefaultVideoResolution)
	result.HasVideoInput = pending.HasVideoInput
	if result.VideoDurationSeconds <= 0 {
		result.VideoDurationSeconds = pending.VideoDurationSeconds
	}
	return nil
}
