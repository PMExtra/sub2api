package repository

import (
	"context"
	_ "embed"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

//go:embed user_session.lua
var userSessionLua string
var userSessionScript = redis.NewScript(userSessionLua)

func userSessionKey(user, group int64) string {
	return fmt.Sprintf("session_limit:user_group:{%d:%d}", user, group)
}

func (c *sessionLimitCache) UpdateUserSession(ctx context.Context, lease service.SessionLease, op string, delivery service.SessionDelivery) (service.SessionDecision, error) {
	key := userSessionKey(lease.UserID, lease.GroupID)
	keys := []string{key, key + ":confirmed", key + ":leases:" + lease.Member, key + ":activity:" + lease.Member}
	var age int64
	if !delivery.At.IsZero() {
		age = max(0, time.Since(delivery.At).Microseconds())
	}
	result, err := userSessionScript.Run(ctx, c.rdb, keys, op, lease.Member, lease.Request, lease.Limit, lease.TTL.Milliseconds(), delivery.Idle.Milliseconds(), age).Int64Slice()
	if err != nil {
		return service.SessionDecision{}, err
	}
	return service.SessionDecision{Lost: result[0] < 0, Count: int(result[1]), RetryAfter: int(result[2])}, nil
}

const usageLua = `
local t=redis.call('TIME')
local now=t[1]*1000+math.floor(t[2]/1000)
local n=redis.call('ZCOUNT',KEYS[1],'('..now,'+inf')
local confirmed=redis.call('ZCOUNT',KEYS[2],'('..now,'+inf')
local limit=tonumber(ARGV[1])
local retry=0
if n>=limit then
    local release=redis.call('ZRANGE',KEYS[1],-limit,-limit,'WITHSCORES')[2]
    retry=math.max(1, math.ceil((release-now)/1000))
end
return {confirmed,n-confirmed,retry}`

func (c *sessionLimitCache) UserSessionUsage(ctx context.Context, userID int64, limits map[int64]int) (map[int64]*service.SessionUsage, error) {
	pipe := c.rdb.Pipeline()
	cmds := make(map[int64]*redis.Cmd, len(limits))
	for id, limit := range limits {
		if limit <= 0 {
			continue
		}
		k := userSessionKey(userID, id)
		cmds[id] = pipe.Eval(ctx, usageLua, []string{k, k + ":confirmed"}, limit)
	}
	usage := make(map[int64]*service.SessionUsage, len(cmds))
	if len(cmds) == 0 {
		return usage, nil
	}
	_, err := pipe.Exec(ctx)
	for id, cmd := range cmds {
		v, e := cmd.Int64Slice()
		if e != nil {
			err = e
			continue
		}
		usage[id] = &service.SessionUsage{Confirmed: int(v[0]), Reserved: int(v[1]), RetryAfter: int(v[2])}
	}
	return usage, err
}
