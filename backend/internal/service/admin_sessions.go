package service

import (
	"context"
	"fmt"
	"math"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type GroupSessionOverrideInput struct {
	UserID              int64 `json:"user_id"`
	MaxSessionsOverride *int  `json:"max_sessions_override"`
}

type UserGroupSessionStatus struct {
	GroupID     int64  `json:"group_id"`
	GroupName   string `json:"group_name"`
	MaxSessions int    `json:"max_sessions"`
	Override    *int   `json:"max_sessions_override"`
	Limit       int    `json:"limit"`
	// nil when disabled or when Redis could not be read.
	Usage *SessionUsage `json:"usage"`
}

type SessionUsage struct {
	Confirmed  int `json:"confirmed"`
	Reserved   int `json:"reserved"`
	RetryAfter int `json:"retry_after"`
}

func effectiveSessionLimit(group int, override *int) int {
	if override != nil {
		return *override
	}
	return group
}

const sessionOperation AdminGroupOperation = "session_override"

func (s *adminServiceImpl) BatchSetGroupSessionOverrides(ctx context.Context, groupID int64, entries []GroupSessionOverrideInput) error {
	if err := s.ValidateSimpleModeGroupOperation(sessionOperation); err != nil {
		return err
	}
	if groupID <= 0 || entries == nil {
		return infraerrors.BadRequest("INVALID_SESSION_OVERRIDES", "Group and entries are required")
	}
	seen := make(map[int64]bool, len(entries))
	for _, e := range entries {
		if e.UserID <= 0 || seen[e.UserID] || (e.MaxSessionsOverride != nil && (*e.MaxSessionsOverride < 0 || *e.MaxSessionsOverride > math.MaxInt32)) {
			return infraerrors.BadRequest("INVALID_SESSION_OVERRIDE", fmt.Sprintf("Invalid or duplicate session override for user %d", e.UserID))
		}
		seen[e.UserID] = true
	}
	if s.userGroupRateRepo == nil {
		return fmt.Errorf("session override repository unavailable")
	}
	if err := s.userGroupRateRepo.SyncGroupSessionOverrides(ctx, groupID, entries); err != nil {
		return err
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByGroupID(ctx, groupID)
	}
	return nil
}

func (s *adminServiceImpl) GetUserSessionStatus(ctx context.Context, userID int64) ([]UserGroupSessionStatus, error) {
	if err := s.ValidateSimpleModeGroupOperation(sessionOperation); err != nil {
		return nil, err
	}
	if _, err := s.userRepo.GetByID(ctx, userID); err != nil {
		return nil, err
	}
	groups, err := s.userGroupRateRepo.ListUserSessionLimits(ctx, userID)
	if err != nil {
		return nil, err
	}
	limits := make(map[int64]int)
	for i := range groups {
		g := &groups[i]
		g.Limit = effectiveSessionLimit(g.MaxSessions, g.Override)
		if g.Limit > 0 {
			limits[g.GroupID] = g.Limit
		}
	}
	if len(limits) > 0 && s.sessionCache != nil {
		usage, err := s.sessionCache.UserSessionUsage(ctx, userID, limits)
		if err != nil {
			sessionWarning("status", err)
		}
		for i := range groups {
			groups[i].Usage = usage[groups[i].GroupID]
		}
	}
	return groups, nil
}
