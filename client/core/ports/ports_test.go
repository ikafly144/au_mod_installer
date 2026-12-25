package ports

import (
	"sync"
	"testing"
)

func TestNopLocalizer(t *testing.T) {
	loc := NopLocalizer{}

	if got := loc.LocalizeKey("k", "Plain text"); got != "Plain text" {
		t.Fatalf("plain = %q, want %q", got, "Plain text")
	}
	if got := loc.LocalizeKey("discord.invite_message", "Join {{.Name}} at {{.Link}}", map[string]any{
		"Name": "Alice",
		"Link": "https://example.com",
	}); got != "Join Alice at https://example.com" {
		t.Fatalf("templated = %q", got)
	}
	if got := loc.LocalizeKey("bad", "{{.Broken"); got != "{{.Broken" {
		t.Fatalf("invalid template = %q, want raw fallback", got)
	}
	if got := loc.LocalizeKey("bad_data", "{{.Missing}}", map[string]any{}); got != "{{.Missing}}" {
		t.Fatalf("missing key = %q, want %q", got, "{{.Missing}}")
	}
}

func TestNopPreferencesStore(t *testing.T) {
	store := NopPreferencesStore{}
	store.SetBool("b", true)
	store.SetString("s", "set")
	store.SetFloat("f", 9.5)
	store.SetInt("i", 42)

	if got := store.BoolWithFallback("b", false); got {
		t.Fatalf("BoolWithFallback = %v, want false", got)
	}
	if got := store.StringWithFallback("s", "fb"); got != "fb" {
		t.Fatalf("StringWithFallback = %q, want %q", got, "fb")
	}
	if got := store.FloatWithFallback("f", 1.5); got != 1.5 {
		t.Fatalf("FloatWithFallback = %v, want 1.5", got)
	}
	if got := store.IntWithFallback("i", 7); got != 7 {
		t.Fatalf("IntWithFallback = %v, want 7", got)
	}
}

func TestMemoryPreferencesStore_RoundTripAndConcurrent(t *testing.T) {
	store := NewMemoryPreferencesStore()

	if !store.BoolWithFallback("missing", true) {
		t.Fatal("expected bool fallback true")
	}
	if got := store.StringWithFallback("missing", "def"); got != "def" {
		t.Fatalf("string fallback = %q, want def", got)
	}
	if got := store.FloatWithFallback("missing", 2.5); got != 2.5 {
		t.Fatalf("float fallback = %v, want 2.5", got)
	}
	if got := store.IntWithFallback("missing", 3); got != 3 {
		t.Fatalf("int fallback = %v, want 3", got)
	}

	store.SetBool("b", false)
	store.SetString("s", "hello")
	store.SetFloat("f", 3.14)
	store.SetInt("i", 99)

	if store.BoolWithFallback("b", true) {
		t.Fatal("expected bool false")
	}
	if got := store.StringWithFallback("s", "def"); got != "hello" {
		t.Fatalf("string = %q, want hello", got)
	}
	if got := store.FloatWithFallback("f", 0); got != 3.14 {
		t.Fatalf("float = %v, want 3.14", got)
	}
	if got := store.IntWithFallback("i", 0); got != 99 {
		t.Fatalf("int = %v, want 99", got)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(v int) {
			defer wg.Done()
			store.SetInt("concurrent", v)
			_ = store.IntWithFallback("concurrent", -1)
		}(i)
	}
	wg.Wait()
}
