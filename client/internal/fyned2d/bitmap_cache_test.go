package fyned2d

import "testing"

func TestBitmapCache_IdleEvictionAndActiveRetention(t *testing.T) {
	evicted := make(map[string]int)
	c := newBitmapCache[string, string](10, 3, func(v string) {
		evicted[v]++
	})

	c.BeginFrame() // gen 1
	c.Put("active", "bmp_active")
	c.Put("stale", "bmp_stale")
	c.Sweep()
	if c.Len() != 2 {
		t.Fatalf("len = %d, want 2", c.Len())
	}

	for range 3 {
		c.BeginFrame()
		if _, ok := c.Get("active"); !ok {
			t.Fatal("expected active entry to remain cached")
		}
		c.Sweep()
	}

	if c.Len() != 1 {
		t.Fatalf("len after idle frames = %d, want 1", c.Len())
	}
	if evicted["bmp_stale"] != 1 {
		t.Fatalf("evicted[bmp_stale] = %d, want 1", evicted["bmp_stale"])
	}
	if evicted["bmp_active"] != 0 {
		t.Fatalf("evicted[bmp_active] = %d, want 0", evicted["bmp_active"])
	}
}

func TestBitmapCache_RepeatedGridReplacementBounded(t *testing.T) {
	evictCount := 0
	c := newBitmapCache[int, int](8, 120, func(int) {
		evictCount++
	})

	for frame := range 100 {
		c.BeginFrame()
		// Simulate recreating a 4-item grid each refresh.
		for i := range 4 {
			id := frame*4 + i
			c.Put(id, id)
		}
		c.Sweep()
		if c.Len() > 8 {
			t.Fatalf("frame %d: cache len %d exceeded cap 8", frame, c.Len())
		}
	}

	wantEvicted := 400 - c.Len()
	if evictCount != wantEvicted {
		t.Fatalf("evictCount = %d, want %d", evictCount, wantEvicted)
	}
}

func TestBitmapCache_DeleteOverwriteAndClearEvictOnce(t *testing.T) {
	evicted := make(map[string]int)
	c := newBitmapCache[string, string](10, 10, func(v string) {
		evicted[v]++
	})

	c.Put("k1", "v1")
	c.Put("k1", "v2") // overwrites v1
	c.Put("k2", "v3")
	c.Delete("k1") // evicts v2
	c.Clear()      // evicts v3

	for _, want := range []string{"v1", "v2", "v3"} {
		if evicted[want] != 1 {
			t.Errorf("evicted[%s] = %d, want 1", want, evicted[want])
		}
	}
	if c.Len() != 0 {
		t.Fatalf("len after Clear = %d, want 0", c.Len())
	}
}
