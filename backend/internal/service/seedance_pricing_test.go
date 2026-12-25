package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSeedanceListPrices(t *testing.T) {
	for _, tc := range []struct {
		model, res string
		video      bool
		price      float64
	}{
		{"dreamina-seedance-2-6-261215", "720p", false, 11.70},
		{"doubao-seedance-2.6", "4k", true, 3.20},
		{"seedance-2.6-flash", "480p", false, 5.20},
		{"dreamina-seedance-2-5-flash-261115", "480p", true, 4.30},
		{"seedance-2-5", "1080p", false, 11.70},
		{"seedance-2-0", "4k", true, 2.40},
		{"seedance-2-0-fast", "720p", false, 5.6},
		{"seedance-2-0-mini", "480p", true, 2.1},
		{"seedance-1-0-pro-250528", "720p", false, 2.50},
		{"seedance-1-0-pro-fast-251015", "480p", false, 1},
	} {
		p := SeedanceOfficialPricing(tc.model)
		require.NotNil(t, p, tc.model)
		v, err := seedanceUnit(p, tc.res, tc.video)
		require.NoError(t, err)
		require.InDelta(t, tc.price, v*1e6, 1e-10)
		require.NoError(t, validatePricingEntries([]ChannelModelPricing{*p}))
	}
	for _, name := range []string{"seedance-2-6-unknown", "seedance-2-6-999999", "grok-imagine-video", "my-seedance-2.6"} {
		require.Nil(t, SeedanceOfficialPricing(name))
	}
	_, err := seedanceUnit(SeedanceOfficialPricing("seedance-2.6"), "480p", false)
	require.Error(t, err)
}
func TestSeedanceTierSettlementAndPlaza(t *testing.T) {
	model := "seedance-2.6"
	zero, custom := 0.0, 10e-6
	card := ChannelModelPricing{Models: []string{model}, BillingMode: BillingModeVideoToken, DefaultVideoResolution: "1080p", Intervals: []PricingInterval{{TierLabel: "720p:video", OutputPrice: &zero}}}
	group := &Group{ID: 2, ModelPricing: []ChannelModelPricing{card}}
	bill := NewBillingService(&config.Config{}, nil)
	resolver := NewModelPricingResolver(nil, bill)
	gateway := OpenAIGatewayService{resolver: resolver, billingService: bill}
	key := &APIKey{Group: group, GroupID: &group.ID}
	info := GrokMediaRequestInfo{Model: model}
	require.NoError(t, gateway.PrepareSeedanceBilling(t.Context(), key, &info))
	require.Equal(t, "1080p", info.Resolution)
	key.User = &User{}
	group.VideoRateIndependent = true
	group.VideoRateMultiplier = 0.8
	deps := inflightEstimateDeps{}
	req := InflightEstimateRequest{Model: model, Kind: InflightEstimateVideo, Seedance: true, SeedanceUnitPrice: info.SeedanceUnitPrice, VideoResolution: info.Resolution, VideoDurationSeconds: 1}
	reserved, ok := deps.estimate(t.Context(), key, req)
	require.True(t, ok)
	require.InDelta(t, 48600*12.8e-6*0.8, reserved, 1e-12)
	req.SeedanceUnitPrice = &zero
	reserved, ok = deps.estimate(t.Context(), key, req)
	require.True(t, ok)
	require.Zero(t, reserved)
	info.SeedanceDraft = true
	require.Error(t, gateway.PrepareSeedanceBilling(t.Context(), key, &info))
	m := PlazaModel{Name: model, Pricing: &ChannelModelPricing{BillingMode: BillingModeVideoToken, Intervals: []PricingInterval{{TierLabel: "720p", OutputPrice: &custom}}}}
	plaza := ModelPlazaService{}
	plaza.fillDisplayPricing(t.Context(), &m, group)
	price, err := seedanceUnit(m.Pricing, "720p", false)
	require.NoError(t, err)
	require.InDelta(t, 11.70e-6, price, 1e-12)
	input := CostInput{Ctx: t.Context(), Model: model, Group: group, GroupID: &group.ID, Resolver: resolver, HasVideoInput: true, Tokens: UsageTokens{InputTokens: 500, OutputTokens: 1000000}, RateMultiplier: 0.8}
	cost, err := bill.CalculateCostUnified(input)
	require.NoError(t, err)
	require.Equal(t, "video_token", cost.BillingMode)
	require.InDelta(t, 7.7, cost.TotalCost, 1e-10)
	require.InDelta(t, 6.16, cost.ActualCost, 1e-10)
	input.SizeTier = "720p"
	cost, err = bill.CalculateCostUnified(input)
	require.NoError(t, err)
	require.Zero(t, cost.ActualCost)
	input.Tokens.OutputTokens = 0
	_, err = bill.CalculateCostUnified(input)
	require.Error(t, err)
	require.Equal(t, 43200., estimateSeedanceTokens("720p", 1, true))
	require.Equal(t, 194400., estimateSeedanceTokens("4k", 1, false))
	group.ModelPricing[0].BillingMode = BillingModeToken
	legacy, err := gateway.SeedancePricing(t.Context(), key, model)
	require.NoError(t, err)
	require.Nil(t, legacy)
	require.Equal(t, "480p", NormalizeVideoBillingResolutionOrDefault("4k"))
}

func TestSeedanceDynamicTiers(t *testing.T) {
	require.True(t, seedanceResolution("15360x8640"))
	require.False(t, seedanceResolution("12345678901"))
	price := 1e-6
	card := ChannelModelPricing{Models: []string{"custom"}, BillingMode: BillingModeVideoToken, Intervals: []PricingInterval{{TierLabel: "1440p", OutputPrice: &price}, {TierLabel: "ultra:video", OutputPrice: &price}}}
	require.NoError(t, checkBillingModeRequirements(card))
	p := seedancePricing("custom", &card)
	require.Equal(t, "1440p", p.DefaultVideoResolution)
	_, err := seedanceUnit(p, "ultra", true)
	require.NoError(t, err)
	_, err = seedanceUnit(p, "ultra:video", false)
	require.Error(t, err)
	card.DefaultVideoResolution = "missing"
	require.Error(t, checkBillingModeRequirements(card))
	require.Equal(t, 86400., estimateSeedanceTokens("1440p", 1, false))
	require.Equal(t, 86400., estimateSeedanceTokens("2560x1440", 1, false))
	require.Equal(t, 777600., estimateSeedanceTokens("8k", 1, false))
	require.Zero(t, estimateSeedanceTokens("ultra", 1, false))
}
