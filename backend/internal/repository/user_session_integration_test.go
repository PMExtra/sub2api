//go:build integration

package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserSessionRedis(t *testing.T) { testUserSessionAtomicity(t, testRedis(t)) }

func TestUserSessionPostgres(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	u := mustCreateUser(t, client, &service.User{})
	g := mustCreateGroup(t, client, &service.Group{Name: "session-override-group", RateMultiplier: 1})
	groups := NewGroupRepository(client, integrationDB)
	group, err := groups.GetByIDLite(ctx, g.ID)
	require.NoError(t, err)
	require.Zero(t, group.MaxSessions)
	group.MaxSessions = 5
	require.NoError(t, groups.Update(ctx, group))
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: u.ID, GroupID: &g.ID})
	authed, err := NewAPIKeyRepository(client, integrationDB).GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.Equal(t, 5, authed.Group.MaxSessions)
	repo := NewUserGroupRateRepository(integrationDB)
	zero, rpm := 0, 9
	syncSessions := func(value *int) error {
		return repo.SyncGroupSessionOverrides(ctx, g.ID, []service.GroupSessionOverrideInput{{UserID: u.ID, MaxSessionsOverride: value}})
	}
	require.NoError(t, syncSessions(&zero))
	require.NoError(t, repo.SyncGroupRPMOverrides(ctx, g.ID, []service.GroupRPMOverrideInput{{UserID: u.ID, RPMOverride: &rpm}}))
	require.NoError(t, repo.SyncGroupRateMultipliers(ctx, g.ID, []service.GroupRateMultiplierInput{{UserID: u.ID, RateMultiplier: 2}}))
	require.NoError(t, repo.SyncGroupRateMultipliers(ctx, g.ID, nil))
	r, s, err := repo.GetLimitsByUserAndGroup(ctx, u.ID, g.ID)
	require.NoError(t, err)
	require.Equal(t, &rpm, r)
	require.Equal(t, &zero, s)
	require.NoError(t, repo.ClearGroupRPMOverrides(ctx, g.ID))
	require.NoError(t, repo.SyncUserGroupRates(ctx, u.ID, nil))
	entries, err := repo.GetByGroupID(ctx, g.ID)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Nil(t, entries[0].RateMultiplier)
	require.Equal(t, &zero, entries[0].MaxSessionsOverride)
	status, err := repo.ListUserSessionLimits(ctx, u.ID)
	require.NoError(t, err)
	require.Len(t, status, 1)
	require.Equal(t, 5, status[0].MaxSessions)
	require.Equal(t, &zero, status[0].Override)
	require.Error(t, repo.SyncGroupSessionOverrides(ctx, g.ID, []service.GroupSessionOverrideInput{{UserID: 9999999999, MaxSessionsOverride: &rpm}}))
	require.NoError(t, syncSessions(nil))
	entries, err = repo.GetByGroupID(ctx, g.ID)
	require.NoError(t, err)
	require.Empty(t, entries)
	require.NoError(t, repo.SyncGroupRPMOverrides(ctx, g.ID, []service.GroupRPMOverrideInput{{UserID: u.ID, RPMOverride: &rpm}}))
	require.NoError(t, syncSessions(&zero))
	require.NoError(t, repo.SyncGroupSessionOverrides(ctx, g.ID, nil))
	r, s, err = repo.GetLimitsByUserAndGroup(ctx, u.ID, g.ID)
	require.NoError(t, err)
	require.Equal(t, &rpm, r)
	require.Nil(t, s)
}
