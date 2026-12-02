package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
)

var ErrCodexOnly = errors.New("this group only allows Codex official clients")

type codexGroupVersionError struct {
	result CodexClientRestrictionDetectionResult
}

func (e codexGroupVersionError) Error() string {
	return CodexClientRestrictionMessage(e.result)
}

func (e codexGroupVersionError) Unwrap() error {
	return ErrCodexOnly
}

type openAIGroupRoutingKey struct{}

// Keep the authenticated API key and ctxkey.Group intact: authorization and
// downstream billing belong to the original group, just as with ClaudeCodeOnly.
type openAIGroupRouting struct {
	sourceID int64
	group    *Group
}

func OpenAIRoutingGroupID(ctx context.Context, groupID *int64) *int64 {
	if ctx != nil && groupID != nil {
		if route, ok := ctx.Value(openAIGroupRoutingKey{}).(openAIGroupRouting); ok && route.sourceID == *groupID {
			return &route.group.ID
		}
	}
	return groupID
}

func OpenAIRoutingGroup(ctx context.Context, group *Group) *Group {
	if ctx != nil && group != nil {
		if route, ok := ctx.Value(openAIGroupRoutingKey{}).(openAIGroupRouting); ok && route.sourceID == group.ID {
			return route.group
		}
	}
	return group
}

// openAIResolvedFallbackGroup returns the Codex fallback group already loaded
// for this request when groupID refers to it, so downstream group lookups
// (profit gate, privacy requirement) do not hit the repository again.
func openAIResolvedFallbackGroup(ctx context.Context, groupID int64) *Group {
	if ctx == nil {
		return nil
	}
	if route, ok := ctx.Value(openAIGroupRoutingKey{}).(openAIGroupRouting); ok && route.group != nil && route.group.ID == groupID {
		return route.group
	}
	return nil
}

// WithCodexGroupRouting resolves only group-level policy. Account-level client
// restrictions remain unchanged and are checked by their existing forwarders.
func (s *OpenAIGatewayService) WithCodexGroupRouting(c *gin.Context, group *Group, body []byte) (context.Context, error) {
	return s.withCodexGroupRouting(c, group, body, false)
}

// WithCodexModelsGroupRouting applies group routing to the authenticated Codex catalog request.
func (s *OpenAIGatewayService) WithCodexModelsGroupRouting(c *gin.Context, group *Group) (context.Context, error) {
	return s.withCodexGroupRouting(c, group, nil, true)
}

func (s *OpenAIGatewayService) withCodexGroupRouting(c *gin.Context, group *Group, body []byte, modelCatalog bool) (context.Context, error) {
	ctx := c.Request.Context()
	if group == nil || group.Platform != PlatformOpenAI || !group.CodexOnly {
		return ctx, nil
	}
	// Reuse the same global client policy, without any account-specific exception.
	clientPolicyAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{"codex_cli_only": true}}
	result := s.detectCodexClientRestriction(c, clientPolicyAccount, body)
	if result.Matched {
		return ctx, nil
	}
	// Version failures already identify an official client and must stop routing.
	switch result.Reason {
	case CodexClientRestrictionReasonVersionTooLow, CodexClientRestrictionReasonVersionTooHigh:
		return ctx, codexGroupVersionError{result: result}
	case CodexClientRestrictionReasonVersionUndetectable:
		return ctx, ErrCodexOnly
	}
	// Official catalog refreshes send identity headers without generation session fingerprints.
	// The detector has already applied deny rules and validated the official client version.
	if modelCatalog && result.Reason == CodexClientRestrictionReasonMissingEngineFingerprint &&
		(openai.IsCodexOfficialClientRequestStrict(c.GetHeader("User-Agent")) || openai.IsCodexOfficialClientOriginator(c.GetHeader("originator"))) {
		return ctx, nil
	}
	sourceID := group.ID
	visited := map[int64]bool{sourceID: true}
	for group.CodexOnly {
		if group.FallbackGroupID == nil {
			return ctx, ErrCodexOnly
		}
		id := *group.FallbackGroupID
		if visited[id] {
			return ctx, fmt.Errorf("codex fallback group cycle detected")
		}
		visited[id] = true
		if s.schedulerSnapshot == nil {
			return ctx, fmt.Errorf("resolve codex fallback group: scheduler unavailable")
		}
		var err error
		group, err = s.schedulerSnapshot.GetGroupByIDLite(ctx, id)
		if err != nil {
			return ctx, fmt.Errorf("resolve codex fallback group %d: %w", id, err)
		}
		if group == nil || group.Platform != PlatformOpenAI || group.Status != StatusActive {
			return ctx, fmt.Errorf("codex fallback group %d must be an active OpenAI group", id)
		}
	}
	return context.WithValue(ctx, openAIGroupRoutingKey{}, openAIGroupRouting{sourceID: sourceID, group: group}), nil
}
