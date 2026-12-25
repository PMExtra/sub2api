package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVideoTokenSettlement(t *testing.T) {
	const model = "doubao-seedance"
	price := 10.0 / 1_000_000
	pricing := &ChannelModelPricing{BillingMode: BillingModeVideoToken, OutputPrice: &price, Models: []string{model}}
	require.NoError(t, checkBillingModeRequirements(*pricing))
	require.Error(t, checkBillingModeRequirements(ChannelModelPricing{BillingMode: BillingModeVideoToken}))
	cache := newEmptyChannelCache()
	cache.channelByGroupID[7] = &Channel{ID: 7, Status: StatusActive}
	cache.groupPlatform[7] = ""
	cache.loadedAt = time.Now()
	cache.pricingByGroupModel[channelModelKey{groupID: 7, model: model}] = pricing
	cs := &ChannelService{}
	cs.cache.Store(cache)
	group := &Group{ID: 7, Platform: PlatformOpenAI, RateMultiplier: 2, VideoRateIndependent: true, VideoRateMultiplier: 0.5}
	key := &APIKey{ID: 1, GroupID: &group.ID, Group: group}
	repo := &openAIRecordUsageLogRepoStub{inserted: true}
	svc := newOpenAIRecordUsageServiceForTest(repo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
	svc.resolver = NewModelPricingResolver(cs, svc.billingService)
	require.Equal(t, BillingModeVideoToken, svc.VideoBillingMode(t.Context(), model, key))
	plaza := &ModelPlazaService{resolver: svc.resolver, billingService: svc.billingService}
	m := &PlazaModel{Name: model, Pricing: pricing}
	plaza.fillDisplayPricing(t.Context(), m, group)
	require.Equal(t, BillingModeVideoToken, m.Pricing.BillingMode)
	require.Equal(t, price, *m.Pricing.OutputPrice)
	result := &OpenAIForwardResult{
		RequestID: "seedance:tokens", Model: model, BillingModel: model, VideoCount: 1,
		VideoResolution: "4k", VideoDurationSeconds: 9, HasVideoInput: true,
		Usage: OpenAIUsage{InputTokens: 999, OutputTokens: 12345},
	}
	input := &OpenAIRecordUsageInput{Result: result, APIKey: key, User: &User{ID: 2}, Account: &Account{ID: 3, Platform: PlatformOpenAI}}
	require.NoError(t, svc.RecordUsage(t.Context(), input))
	require.NotNil(t, repo.lastLog)
	require.Equal(t, "video_token", *repo.lastLog.BillingMode)
	require.InDelta(t, 0.12345, repo.lastLog.TotalCost, 1e-10)
	require.InDelta(t, 0.061725, repo.lastLog.ActualCost, 1e-10)
	require.Equal(t, 0.5, repo.lastLog.RateMultiplier)
	require.Equal(t, 21600.0, estimatedVideoTokensPerSecond("720p"))
	result.Usage.OutputTokens = 0
	require.Error(t, svc.RecordUsage(t.Context(), input))
}

func TestChannelDefaultVideoResolution(t *testing.T) {
	const model = "doubao-seedance"
	key := &APIKey{Group: &Group{ID: 7}}
	cache := newEmptyChannelCache()
	cache.channelByGroupID[7] = &Channel{ID: 7, Status: StatusActive}
	cache.groupPlatform[7] = ""
	cache.loadedAt = time.Now()
	pricing := &ChannelModelPricing{BillingMode: BillingModeVideo, DefaultVideoResolution: "1080p"}
	cache.pricingByGroupModel[channelModelKey{groupID: 7, model: model}] = pricing
	cs := &ChannelService{}
	cs.cache.Store(cache)
	svc := &OpenAIGatewayService{resolver: NewModelPricingResolver(cs, nil)}
	body := []byte(`{"model":"doubao-seedance","content":[{"type":"video_url"}]}`)
	seed, err := ParseSeedanceRequest(body)
	require.NoError(t, err)
	for _, info := range []GrokMediaRequestInfo{seed, ParseGrokMediaRequest("application/json", body)} {
		require.Empty(t, info.Resolution)
		require.Equal(t, "1080p", svc.ResolveVideoBillingResolution(t.Context(), key, model, info.Resolution))
	}
	require.Equal(t, "480p", svc.ResolveVideoBillingResolution(t.Context(), key, model, "480p"))
	require.Equal(t, "720p", svc.ResolveVideoBillingResolution(t.Context(), key, "other", ""))
	pricing.DefaultVideoResolution = ""
	require.Equal(t, "720p", svc.ResolveVideoBillingResolution(t.Context(), key, model, ""))
}

func TestSeedanceVideoTierSettlement(t *testing.T) {
	const model = "doubao-seedance"
	base, video, zero, fallback := 0.2, 0.4, 0.0, 0.1
	group := &Group{ID: 12, Platform: PlatformOpenAI, RateMultiplier: 1, ModelPricing: []ChannelModelPricing{{
		Models: []string{model}, BillingMode: BillingModeVideo, PerRequestPrice: &fallback,
		Intervals: []PricingInterval{
			{TierLabel: "4k:video", PerRequestPrice: &video},
			{TierLabel: "4k", PerRequestPrice: &base},
			{TierLabel: "720p", PerRequestPrice: &zero},
			{TierLabel: "1080p", PerRequestPrice: &base},
		},
	}}}
	key := &APIKey{ID: 1, GroupID: &group.ID, Group: group}
	for _, tc := range []struct {
		res   string
		video bool
		price float64
	}{
		{"480p", true, fallback}, {"720p", false, zero}, {"1080p", true, base}, {"4k", false, base}, {"4k", true, video},
	} {
		content := `{"type":"image_url"}`
		if tc.video {
			content += `,{"type":"video_url"}`
		}
		body := []byte(`{"model":"doubao-seedance","resolution":"` + tc.res + `","duration":5,"content":[` + content + `]}`)
		info, err := ParseSeedanceRequest(body)
		require.NoError(t, err)
		require.Equal(t, tc.video, info.HasVideoInput)
		require.Equal(t, tc.res, info.Resolution)
		repo := &openAIRecordUsageLogRepoStub{inserted: true}
		svc := newOpenAIRecordUsageServiceForTest(repo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		require.Equal(t, BillingModeVideo, svc.VideoBillingMode(t.Context(), model, key))
		deps := inflightEstimateDeps{billing: svc.billingService, resolver: svc.resolver}
		estimate := deps.estimateOne(t.Context(), key, model, InflightEstimateRequest{
			Kind: InflightEstimateVideo, VideoDurationSeconds: info.DurationSeconds,
			VideoResolution: info.Resolution, HasVideoInput: info.HasVideoInput,
		}, 1, 1)
		require.InDelta(t, 5*tc.price, estimate, 1e-10)
		err = svc.RecordUsage(t.Context(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "seedance:task", Model: model, BillingModel: model, VideoCount: 1,
				VideoResolution: info.Resolution, VideoDurationSeconds: info.DurationSeconds,
				HasVideoInput: info.HasVideoInput, Usage: OpenAIUsage{OutputTokens: 12345},
			},
			APIKey: key, User: &User{ID: 2}, Account: &Account{ID: 3, Platform: PlatformOpenAI},
		})
		require.NoError(t, err)
		require.NotNil(t, repo.lastLog)
		require.Equal(t, tc.res, *repo.lastLog.VideoResolution)
		require.Equal(t, "video", *repo.lastLog.BillingMode)
		require.InDelta(t, 5*tc.price, repo.lastLog.ActualCost, 1e-10)
	}
}

func TestVideoModelInputOverride(t *testing.T) {
	prices := NormalizeVideoModelPrices(map[string]map[string]float64{"grok-imagine-video": {"4K": 0.4, "4k:video": 0}})
	cfg := &VideoPriceConfig{ModelPrices: prices, HasVideoInput: true}
	billing := &BillingService{}
	require.Zero(t, billing.CalculateVideoCost("grok-imagine-video", "4k", 1, 5, cfg, 2).ActualCost)
	cfg.HasVideoInput = false
	require.Equal(t, 4.0, billing.CalculateVideoCost("grok-imagine-video", "4k", 1, 5, cfg, 2).ActualCost)
}

func TestCanonicalGrokImagineVideoPriceFamily(t *testing.T) {
	t.Parallel()
	require.Equal(t, VideoPriceFamilyGrokImagineVideo, CanonicalGrokImagineVideoPriceFamily("grok-imagine-video"))
	require.Equal(t, VideoPriceFamilyGrokImagineVideo15, CanonicalGrokImagineVideoPriceFamily("grok-imagine-video-1.5"))
	require.Equal(t, VideoPriceFamilyGrokImagineVideo15, CanonicalGrokImagineVideoPriceFamily("grok-imagine-video-1.5-preview"))
	require.Equal(t, VideoPriceFamilyGrokImagineVideo15, CanonicalGrokImagineVideoPriceFamily("xai/grok-video-1.5"))
	require.Equal(t, "grok-imagine-video-2", CanonicalGrokImagineVideoPriceFamily("grok-imagine-video-2"))
	require.Equal(t, "grok-imagine-video-2", CanonicalGrokImagineVideoPriceFamily("xai/grok-imagine-video-2"))
}

func TestNormalizeAndLookupVideoModelPrices(t *testing.T) {
	t.Parallel()
	raw := map[string]map[string]float64{
		"grok-imagine-video-1.5-preview": {"480p": 0.08, "720p": 0.14},
		"grok-imagine-video":             {"480p": 0.05},
		"grok-imagine-video-2":           {"1080p": 0.4},
	}
	norm := NormalizeVideoModelPrices(raw)
	require.NotNil(t, norm)
	require.Contains(t, norm, VideoPriceFamilyGrokImagineVideo15)
	require.Contains(t, norm, VideoPriceFamilyGrokImagineVideo)
	require.Contains(t, norm, "grok-imagine-video-2")

	p15 := LookupVideoModelPrice(norm, "grok-imagine-video-1.5", "480p")
	require.NotNil(t, p15)
	require.InDelta(t, 0.08, *p15, 1e-9)

	pBase := LookupVideoModelPrice(norm, "grok-imagine-video", "480p")
	require.NotNil(t, pBase)
	require.InDelta(t, 0.05, *pBase, 1e-9)
	// A missing model-specific tier must fall back to the flat tier price,
	// rather than borrowing another model-specific resolution.
	require.Nil(t, LookupVideoModelPrice(norm, "grok-imagine-video", "720p"))

	p2 := LookupVideoModelPrice(norm, "grok-imagine-video-2", "1080p")
	require.NotNil(t, p2)
	require.InDelta(t, 0.4, *p2, 1e-9)

	// Unmatched model → nil (caller falls back to flat columns / defaults).
	require.Nil(t, LookupVideoModelPrice(norm, "unknown-model", "480p"))
}

func TestNormalizeVideoModelPricesDropsUnknownResolutions(t *testing.T) {
	t.Parallel()
	// "8k" and "1080i" are not billable tiers. Collapsing them into 480p would
	// charge a 480p request at the operator's high-resolution price.
	norm := NormalizeVideoModelPrices(map[string]map[string]float64{
		"grok-imagine-video": {"480p": 0.05, "8k": 0.50, "1080i": 0.30},
	})
	require.NotNil(t, norm)
	require.Equal(t, map[string]float64{VideoBillingResolution480P: 0.05}, norm[VideoPriceFamilyGrokImagineVideo])

	// A model whose tiers are all unrecognized contributes no family at all.
	require.Nil(t, NormalizeVideoModelPrices(map[string]map[string]float64{
		"grok-imagine-video": {"8k": 0.50},
	}))
}

func TestNormalizeVideoModelPricesIsDeterministicAcrossAliasConflicts(t *testing.T) {
	t.Parallel()
	// Both keys canonicalize onto grok-imagine-video-1.5 and disagree on 480p.
	// Whichever price wins, it must be the same one on every run — a Go map walk
	// would let two processes bill the same request differently.
	raw := map[string]map[string]float64{
		"grok-imagine-video-1.5":         {"480p": 0.08},
		"grok-imagine-video-1.5-preview": {"480p": 0.11},
		"grok-video-1.5":                 {"480p": 0.09},
	}
	first := NormalizeVideoModelPrices(raw)
	require.NotNil(t, first)
	for i := 0; i < 50; i++ {
		require.Equal(t, first, NormalizeVideoModelPrices(raw), "run %d diverged", i)
	}

	// Aliases within one model key normalize to the same tier deterministically too.
	aliased := map[string]map[string]float64{
		"grok-imagine-video": {"720": 0.12, "720p": 0.13, "hd": 0.14},
	}
	firstAliased := NormalizeVideoModelPrices(aliased)
	require.NotNil(t, firstAliased)
	for i := 0; i < 50; i++ {
		require.Equal(t, firstAliased, NormalizeVideoModelPrices(aliased), "run %d diverged", i)
	}
}

func TestLookupVideoBillingResolutionReportsUnknownTiers(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"480", "480p", "SD", "720", "hd", "1080", "full-hd", " fhd "} {
		normalized, ok := LookupVideoBillingResolution(in)
		require.True(t, ok, "input=%q", in)
		require.NotEmpty(t, normalized)
	}
	for _, in := range []string{"", "8k", "1080i", "2160p", "potato"} {
		normalized, ok := LookupVideoBillingResolution(in)
		require.False(t, ok, "input=%q", in)
		require.Empty(t, normalized)
	}
	// Runtime billing still needs a tier for unrecognized upstream values.
	require.Equal(t, VideoBillingResolution720P, NormalizeVideoBillingResolutionOrDefault("8k"))
	require.Equal(t, VideoBillingResolution1080P, NormalizeVideoBillingResolutionOrDefault("full_hd"))
}

func TestVideoModelPriceMissingTierFallsBackToFlatTierPrice(t *testing.T) {
	t.Parallel()
	flat720P := 0.7
	service := &BillingService{}

	result := service.CalculateVideoCost("grok-imagine-video", "720p", 1, 1, &VideoPriceConfig{
		Price720P: &flat720P,
		ModelPrices: map[string]map[string]float64{
			VideoPriceFamilyGrokImagineVideo: {VideoBillingResolution480P: 0.05},
		},
	}, 1)

	require.InDelta(t, flat720P, result.TotalCost, 1e-9)
}
