package valkey

import (
	"context"
	"fmt"
	"strconv"
	"time"

	vk "github.com/valkey-io/valkey-go"
)

// Store defines the cache, rate-limit, and bounded-set operations backed by Valkey.
type Store interface {
	Ping(ctx context.Context) error
	Close()
	Get(ctx context.Context, key string) (string, bool, error)
	Set(ctx context.Context, key string, value string, ttl time.Duration) error
	Del(ctx context.Context, keys ...string) error
	// IncrWithWindow atomically increments key and sets its TTL to window on creation.
	IncrWithWindow(ctx context.Context, key string, window time.Duration) (int64, error)
	// ZAcquireWithLimit prunes expired members (score <= nowUnix), then either refreshes
	// an existing member's expiry or adds member if the remaining cardinality is < maxMembers.
	ZAcquireWithLimit(ctx context.Context, key string, member string, nowUnix, expireUnix int64, maxMembers int64) (bool, error)
	// ZTouch updates member's expiration score only if it currently exists and has not expired (score > nowUnix).
	// Returns false when the member is missing or already expired.
	ZTouch(ctx context.Context, key string, member string, nowUnix, expireUnix int64) (bool, error)
	// ZRem removes one or more members from a sorted set.
	ZRem(ctx context.Context, key string, members ...string) error
}

var (
	incrWithWindowScript = vk.NewLuaScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return current
`)

	zAcquireWithLimitScript = vk.NewLuaScript(`
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", ARGV[2])
local existing = redis.call("ZSCORE", KEYS[1], ARGV[1])
if existing then
	redis.call("ZADD", KEYS[1], ARGV[3], ARGV[1])
	return 1
end
local count = redis.call("ZCARD", KEYS[1])
if count >= tonumber(ARGV[4]) then
	return 0
end
redis.call("ZADD", KEYS[1], ARGV[3], ARGV[1])
return 1
`)

	zTouchIfLiveScript = vk.NewLuaScript(`
local score = redis.call("ZSCORE", KEYS[1], ARGV[1])
if not score or tonumber(score) <= tonumber(ARGV[2]) then
	if score then
		redis.call("ZREM", KEYS[1], ARGV[1])
	end
	return 0
end
redis.call("ZADD", KEYS[1], ARGV[3], ARGV[1])
return 1
`)
)

// Client wraps a real Valkey 9 connection.
type Client struct {
	client vk.Client
}

// Open connects to Valkey using a redis:// or rediss:// URL.
func Open(ctx context.Context, rawURL string) (*Client, error) {
	opt, err := vk.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse VALKEY_URL: %w", err)
	}
	client, err := vk.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("connect to valkey: %w", err)
	}
	c := &Client{client: client}
	if err := c.Ping(ctx); err != nil {
		client.Close()
		return nil, fmt.Errorf("ping valkey: %w", err)
	}
	return c, nil
}

func (c *Client) Ping(ctx context.Context) error {
	if c == nil || c.client == nil {
		return fmt.Errorf("valkey client not initialized")
	}
	return c.client.Do(ctx, c.client.B().Ping().Build()).Error()
}

func (c *Client) Close() {
	if c != nil && c.client != nil {
		c.client.Close()
	}
}

func (c *Client) Get(ctx context.Context, key string) (string, bool, error) {
	val, err := c.client.Do(ctx, c.client.B().Get().Key(key).Build()).ToString()
	if err != nil {
		if vk.IsValkeyNil(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return val, true, nil
}

func (c *Client) Set(ctx context.Context, key string, value string, ttl time.Duration) error {
	if ttl > 0 {
		return c.client.Do(ctx, c.client.B().Set().Key(key).Value(value).Px(ttl).Build()).Error()
	}
	return c.client.Do(ctx, c.client.B().Set().Key(key).Value(value).Build()).Error()
}

func (c *Client) Del(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	return c.client.Do(ctx, c.client.B().Del().Key(keys...).Build()).Error()
}

func (c *Client) IncrWithWindow(ctx context.Context, key string, window time.Duration) (int64, error) {
	ms := max(window.Milliseconds(), int64(1))
	return incrWithWindowScript.Exec(ctx, c.client, []string{key}, []string{strconv.FormatInt(ms, 10)}).AsInt64()
}

func (c *Client) ZAcquireWithLimit(ctx context.Context, key string, member string, nowUnix, expireUnix int64, maxMembers int64) (bool, error) {
	res, err := zAcquireWithLimitScript.Exec(
		ctx,
		c.client,
		[]string{key},
		[]string{
			member,
			strconv.FormatInt(nowUnix, 10),
			strconv.FormatInt(expireUnix, 10),
			strconv.FormatInt(maxMembers, 10),
		},
	).AsInt64()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

func (c *Client) ZTouch(ctx context.Context, key string, member string, nowUnix, expireUnix int64) (bool, error) {
	res, err := zTouchIfLiveScript.Exec(
		ctx,
		c.client,
		[]string{key},
		[]string{
			member,
			strconv.FormatInt(nowUnix, 10),
			strconv.FormatInt(expireUnix, 10),
		},
	).AsInt64()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

func (c *Client) ZRem(ctx context.Context, key string, members ...string) error {
	if len(members) == 0 {
		return nil
	}
	return c.client.Do(ctx, c.client.B().Zrem().Key(key).Member(members...).Build()).Error()
}
