package valkey

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	vk "github.com/valkey-io/valkey-go"
)

const pubSubChannelBuffer = 64

// PubSubMessage represents a message delivered over Valkey Pub/Sub.
type PubSubMessage struct {
	Channel string
	Payload string
}

// Store defines the cache, rate-limit, sorted-set, and Pub/Sub operations backed by Valkey.
type Store interface {
	Ping(ctx context.Context) error
	Close()
	Get(ctx context.Context, key string) (string, bool, error)
	MGet(ctx context.Context, keys ...string) (map[string]string, error)
	Set(ctx context.Context, key string, value string, ttl time.Duration) error
	SetNX(ctx context.Context, key string, value string, ttl time.Duration) (bool, error)
	Expire(ctx context.Context, key string, ttl time.Duration) (bool, error)
	Del(ctx context.Context, keys ...string) error
	// IncrWithWindow atomically increments key and sets its TTL to window on creation.
	IncrWithWindow(ctx context.Context, key string, window time.Duration) (int64, error)
	// ZAdd inserts or updates member with score in a sorted set.
	ZAdd(ctx context.Context, key string, member string, score int64) error
	// ZRangeByScore returns members with minScore <= score <= maxScore ordered by score ascending.
	ZRangeByScore(ctx context.Context, key string, minScore, maxScore int64) ([]string, error)
	// ZRevRangeWithLimit returns up to limit members ordered by score descending.
	ZRevRangeWithLimit(ctx context.Context, key string, limit int64) ([]string, error)
	// ZAcquireWithLimit prunes expired members (score <= nowUnix), then either refreshes
	// an existing member's expiry or adds member if the remaining cardinality is < maxMembers.
	ZAcquireWithLimit(ctx context.Context, key string, member string, nowUnix, expireUnix int64, maxMembers int64) (bool, error)
	// ZTouch updates member's expiration score only if it currently exists and has not expired (score > nowUnix).
	// Returns false when the member is missing or already expired.
	ZTouch(ctx context.Context, key string, member string, nowUnix, expireUnix int64) (bool, error)
	// ZRem removes one or more members from a sorted set.
	ZRem(ctx context.Context, key string, members ...string) error
	// Publish broadcasts payload to all subscribers of channel.
	Publish(ctx context.Context, channel string, payload string) error
	// Subscribe listens to one or more Pub/Sub channels. Messages are delivered on the returned
	// channel until unsubscribe is called, ctx is canceled, or the underlying store closes.
	// Calling unsubscribe is idempotent and releases subscription resources synchronously.
	Subscribe(ctx context.Context, channels ...string) (<-chan PubSubMessage, func(), error)
}

var _ Store = (*Client)(nil)

func normalizeChannels(channels []string) ([]string, error) {
	if len(channels) == 0 {
		return nil, fmt.Errorf("at least one channel is required")
	}
	unique := make([]string, 0, len(channels))
	seen := make(map[string]struct{}, len(channels))
	for _, ch := range channels {
		if ch == "" {
			return nil, fmt.Errorf("channel name must not be empty")
		}
		if _, ok := seen[ch]; ok {
			continue
		}
		seen[ch] = struct{}{}
		unique = append(unique, ch)
	}
	return unique, nil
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

func (c *Client) MGet(ctx context.Context, keys ...string) (map[string]string, error) {
	res := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return res, nil
	}
	arr, err := c.client.Do(ctx, c.client.B().Mget().Key(keys...).Build()).ToArray()
	if err != nil {
		return nil, err
	}
	if len(arr) != len(keys) {
		return nil, fmt.Errorf("valkey MGET returned %d items for %d keys", len(arr), len(keys))
	}
	for i, elem := range arr {
		if elem.IsNil() {
			continue
		}
		val, err := elem.ToString()
		if err != nil {
			return nil, err
		}
		res[keys[i]] = val
	}
	return res, nil
}

func (c *Client) Set(ctx context.Context, key string, value string, ttl time.Duration) error {
	if ttl > 0 {
		effTTL := max(ttl, time.Millisecond)
		return c.client.Do(ctx, c.client.B().Set().Key(key).Value(value).Px(effTTL).Build()).Error()
	}
	return c.client.Do(ctx, c.client.B().Set().Key(key).Value(value).Build()).Error()
}

func (c *Client) SetNX(ctx context.Context, key string, value string, ttl time.Duration) (bool, error) {
	var err error
	if ttl > 0 {
		effTTL := max(ttl, time.Millisecond)
		err = c.client.Do(ctx, c.client.B().Set().Key(key).Value(value).Nx().Px(effTTL).Build()).Error()
	} else {
		err = c.client.Do(ctx, c.client.B().Set().Key(key).Value(value).Nx().Build()).Error()
	}
	if err != nil {
		if vk.IsValkeyNil(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (c *Client) Expire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	ms := max(ttl.Milliseconds(), int64(1))
	return c.client.Do(ctx, c.client.B().Pexpire().Key(key).Milliseconds(ms).Build()).AsBool()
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

func (c *Client) ZAdd(ctx context.Context, key string, member string, score int64) error {
	return c.client.Do(ctx, c.client.B().Zadd().Key(key).ScoreMember().ScoreMember(float64(score), member).Build()).Error()
}

func (c *Client) ZRangeByScore(ctx context.Context, key string, minScore, maxScore int64) ([]string, error) {
	if minScore > maxScore {
		return []string{}, nil
	}
	res, err := c.client.Do(
		ctx,
		c.client.B().Zrangebyscore().Key(key).Min(strconv.FormatInt(minScore, 10)).Max(strconv.FormatInt(maxScore, 10)).Build(),
	).AsStrSlice()
	if err != nil {
		return nil, err
	}
	if res == nil {
		return []string{}, nil
	}
	return res, nil
}

func (c *Client) ZRevRangeWithLimit(ctx context.Context, key string, limit int64) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	res, err := c.client.Do(
		ctx,
		c.client.B().Zrevrange().Key(key).Start(0).Stop(limit-1).Build(),
	).AsStrSlice()
	if err != nil {
		return nil, err
	}
	if res == nil {
		return []string{}, nil
	}
	return res, nil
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

func (c *Client) Publish(ctx context.Context, channel string, payload string) error {
	if c == nil || c.client == nil {
		return fmt.Errorf("valkey client not initialized")
	}
	if channel == "" {
		return fmt.Errorf("channel name must not be empty")
	}
	return c.client.Do(ctx, c.client.B().Publish().Channel(channel).Message(payload).Build()).Error()
}

func (c *Client) Subscribe(ctx context.Context, channels ...string) (<-chan PubSubMessage, func(), error) {
	if c == nil || c.client == nil {
		return nil, nil, fmt.Errorf("valkey client not initialized")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	unique, err := normalizeChannels(channels)
	if err != nil {
		return nil, nil, err
	}

	dedicated, release := c.client.Dedicate()
	ch := make(chan PubSubMessage, pubSubChannelBuffer)
	wait := dedicated.SetPubSubHooks(vk.PubSubHooks{
		OnMessage: func(m vk.PubSubMessage) {
			select {
			case ch <- PubSubMessage{Channel: m.Channel, Payload: m.Message}:
			default:
			}
		},
	})

	if err := dedicated.Do(ctx, dedicated.B().Subscribe().Channel(unique...).Build()).Error(); err != nil {
		unsubCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = dedicated.Do(unsubCtx, dedicated.B().Unsubscribe().Channel(unique...).Build()).Error()
		cancel()
		dedicated.SetPubSubHooks(vk.PubSubHooks{})
		if wait != nil {
			for range wait {
			}
		}
		release()
		close(ch)
		return nil, nil, err
	}

	unsubCh := make(chan struct{})
	done := make(chan struct{})
	var unsubOnce sync.Once
	unsubscribe := func() {
		unsubOnce.Do(func() {
			close(unsubCh)
		})
		<-done
	}

	go func() {
		defer close(done)
		defer close(ch)
		defer release()

		select {
		case <-ctx.Done():
		case <-unsubCh:
		case _, ok := <-wait:
			if ok {
				for range wait {
				}
			}
			return
		}

		unsubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = dedicated.Do(unsubCtx, dedicated.B().Unsubscribe().Channel(unique...).Build()).Error()
		cancel()

		dedicated.SetPubSubHooks(vk.PubSubHooks{})
		if wait != nil {
			for range wait {
			}
		}
	}()

	return ch, unsubscribe, nil
}
