package fyned2d

import "sort"

const (
	defaultBitmapIdleFrames = uint64(120)
	defaultMaxCachedBitmaps = 512
)

type bitmapCacheEntry[V any] struct {
	val         V
	lastUsedGen uint64
}

// bitmapCache tracks cached GPU bitmaps by frame generation, evicting idle
// entries after idleFrames and capping total entries at maxEntries.
type bitmapCache[K comparable, V any] struct {
	maxEntries int
	idleFrames uint64
	frameGen   uint64
	onEvict    func(V)
	entries    map[K]*bitmapCacheEntry[V]
}

func newBitmapCache[K comparable, V any](maxEntries int, idleFrames uint64, onEvict func(V)) *bitmapCache[K, V] {
	return &bitmapCache[K, V]{
		maxEntries: maxEntries,
		idleFrames: idleFrames,
		onEvict:    onEvict,
		entries:    make(map[K]*bitmapCacheEntry[V]),
	}
}

func (c *bitmapCache[K, V]) BeginFrame() {
	if c == nil {
		return
	}
	c.frameGen++
}

func (c *bitmapCache[K, V]) Get(key K) (V, bool) {
	if c == nil {
		var zero V
		return zero, false
	}
	e, ok := c.entries[key]
	if !ok {
		var zero V
		return zero, false
	}
	e.lastUsedGen = c.frameGen
	return e.val, true
}

func (c *bitmapCache[K, V]) Put(key K, val V) {
	if c == nil {
		return
	}
	if old, ok := c.entries[key]; ok {
		if c.onEvict != nil {
			c.onEvict(old.val)
		}
		old.val = val
		old.lastUsedGen = c.frameGen
		return
	}
	c.entries[key] = &bitmapCacheEntry[V]{
		val:         val,
		lastUsedGen: c.frameGen,
	}
}

func (c *bitmapCache[K, V]) Delete(key K) {
	if c == nil {
		return
	}
	if e, ok := c.entries[key]; ok {
		delete(c.entries, key)
		if c.onEvict != nil {
			c.onEvict(e.val)
		}
	}
}

func (c *bitmapCache[K, V]) Sweep() {
	if c == nil || len(c.entries) == 0 {
		return
	}
	if c.idleFrames > 0 {
		for k, e := range c.entries {
			if c.frameGen >= e.lastUsedGen && c.frameGen-e.lastUsedGen >= c.idleFrames {
				delete(c.entries, k)
				if c.onEvict != nil {
					c.onEvict(e.val)
				}
			}
		}
	}
	if c.maxEntries > 0 && len(c.entries) > c.maxEntries {
		type candidate struct {
			key K
			gen uint64
		}
		cands := make([]candidate, 0, len(c.entries))
		for k, e := range c.entries {
			cands = append(cands, candidate{key: k, gen: e.lastUsedGen})
		}
		sort.Slice(cands, func(i, j int) bool {
			return cands[i].gen < cands[j].gen
		})
		excess := len(c.entries) - c.maxEntries
		for i := range excess {
			k := cands[i].key
			if e, ok := c.entries[k]; ok {
				delete(c.entries, k)
				if c.onEvict != nil {
					c.onEvict(e.val)
				}
			}
		}
	}
}

func (c *bitmapCache[K, V]) Clear() {
	if c == nil {
		return
	}
	for k, e := range c.entries {
		delete(c.entries, k)
		if c.onEvict != nil {
			c.onEvict(e.val)
		}
	}
}

func (c *bitmapCache[K, V]) Len() int {
	if c == nil {
		return 0
	}
	return len(c.entries)
}
