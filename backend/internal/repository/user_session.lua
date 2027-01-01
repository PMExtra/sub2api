-- All four keys share the user/group hash tag. Only live request IDs may
-- publish activity or release a lease, even after a process disappears.
local occupied, confirmed, leases, activity = unpack(KEYS)
local op, member, request = ARGV[1], ARGV[2], ARGV[3]
local limit, ttl = tonumber(ARGV[4]), tonumber(ARGV[5])
local clock = redis.call('TIME')
local micros = clock[1]*1000000 + clock[2]
local now = math.floor(micros/1000)
local function score(key, id)
    return tonumber(redis.call('ZSCORE', key, id)) or 0
end
local function latest(key)
    return tonumber(redis.call('ZRANGE', key, -1, -1, 'WITHSCORES')[2]) or 0
end
local function trim(key)
    -- Remove a bounded number on each successful transition.
    local stale = redis.call('ZRANGEBYSCORE', key, '-inf', now, 'LIMIT', 0, 32)
    if #stale > 0 then redis.call('ZREM', key, unpack(stale)) end
end

if op == 'reserve' then
    if score(occupied,member) <= now then
        local count = redis.call('ZCOUNT',occupied,'('..now,'+inf')
        if count >= limit then
            local release = redis.call('ZRANGE',occupied,-limit,-limit,'WITHSCORES')[2]
            return {0,count,math.max(1,math.ceil((release-now)/1000))}
        end
    end
    if score(leases,request) > now then return {1,0,0} end
elseif score(leases,request) <= now then
    return {-1,0,0}
end

trim(occupied)
trim(confirmed)
trim(leases)
if op == 'finish' then
    redis.call('ZREM',leases,request)
else
    redis.call('ZADD',leases,now+ttl,request)
end

-- Estimate activity using Redis time minus elapsed monotonic time. Keep
-- the watermark even if the new (shorter) deadline has already passed.
local idle = tonumber(ARGV[6])
if idle > 0 then
    local at = micros - tonumber(ARGV[7])
    local last = tonumber(redis.call('GET',activity)) or 0
    if at > last then
        redis.call('SET',activity,string.format('%.0f',at))
        redis.call('ZADD',confirmed,math.floor(at/1000)+idle,member)
    end
end
local leaseEnd = latest(leases)
local untilMs = math.max(leaseEnd,score(confirmed,member))
if untilMs > now then
    redis.call('ZADD',occupied,untilMs,member)
    redis.call('PEXPIREAT',activity,untilMs+5000)
else
    redis.call('ZREM',occupied,member)
    redis.call('ZREM',confirmed,member)
    redis.call('DEL',activity)
end
if leaseEnd > 0 then redis.call('PEXPIREAT',leases,leaseEnd+5000) end
for _, key in ipairs({occupied,confirmed}) do
    local deadline = latest(key)
    if deadline > 0 then redis.call('PEXPIREAT',key,deadline+5000) end
end
return {1,0,0}
