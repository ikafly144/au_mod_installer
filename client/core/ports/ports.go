package ports

import (
	"strings"
	"sync"
	"text/template"
)

// Localizer abstracts localized message formatting without coupling callers to Fyne.
type Localizer interface {
	LocalizeKey(key, fallback string, data ...any) string
}

// PreferencesStore abstracts persistent key-value preferences without coupling callers to Fyne.
type PreferencesStore interface {
	BoolWithFallback(key string, fallback bool) bool
	SetBool(key string, value bool)
	StringWithFallback(key, fallback string) string
	SetString(key string, value string)
	FloatWithFallback(key string, fallback float64) float64
	SetFloat(key string, value float64)
	IntWithFallback(key string, fallback int) int
	SetInt(key string, value int)
}

var (
	_ Localizer        = NopLocalizer{}
	_ PreferencesStore = NopPreferencesStore{}
	_ PreferencesStore = (*MemoryPreferencesStore)(nil)
)

// NopLocalizer ignores keys and formats fallback as a Go text/template when data is provided.
type NopLocalizer struct{}

func (NopLocalizer) LocalizeKey(_, fallback string, data ...any) string {
	if len(data) == 0 || data[0] == nil {
		return fallback
	}
	tmpl, err := template.New("localize").Option("missingkey=error").Parse(fallback)
	if err != nil {
		return fallback
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, data[0]); err != nil {
		return fallback
	}
	return b.String()
}

// NopPreferencesStore returns provided fallbacks and ignores writes.
type NopPreferencesStore struct{}

func (NopPreferencesStore) BoolWithFallback(_ string, fallback bool) bool        { return fallback }
func (NopPreferencesStore) SetBool(string, bool)                                 {}
func (NopPreferencesStore) StringWithFallback(_, fallback string) string         { return fallback }
func (NopPreferencesStore) SetString(string, string)                             {}
func (NopPreferencesStore) FloatWithFallback(_ string, fallback float64) float64 { return fallback }
func (NopPreferencesStore) SetFloat(string, float64)                             {}
func (NopPreferencesStore) IntWithFallback(_ string, fallback int) int           { return fallback }
func (NopPreferencesStore) SetInt(string, int)                                   {}

// MemoryPreferencesStore is a thread-safe in-memory PreferencesStore for tests and headless usage.
type MemoryPreferencesStore struct {
	mu      sync.RWMutex
	bools   map[string]bool
	strings map[string]string
	floats  map[string]float64
	ints    map[string]int
}

// NewMemoryPreferencesStore returns an initialized MemoryPreferencesStore.
func NewMemoryPreferencesStore() *MemoryPreferencesStore {
	return &MemoryPreferencesStore{
		bools:   make(map[string]bool),
		strings: make(map[string]string),
		floats:  make(map[string]float64),
		ints:    make(map[string]int),
	}
}

func (m *MemoryPreferencesStore) BoolWithFallback(key string, fallback bool) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if v, ok := m.bools[key]; ok {
		return v
	}
	return fallback
}

func (m *MemoryPreferencesStore) SetBool(key string, value bool) {
	m.mu.Lock()
	m.bools[key] = value
	m.mu.Unlock()
}

func (m *MemoryPreferencesStore) StringWithFallback(key, fallback string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if v, ok := m.strings[key]; ok {
		return v
	}
	return fallback
}

func (m *MemoryPreferencesStore) SetString(key string, value string) {
	m.mu.Lock()
	m.strings[key] = value
	m.mu.Unlock()
}

func (m *MemoryPreferencesStore) FloatWithFallback(key string, fallback float64) float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if v, ok := m.floats[key]; ok {
		return v
	}
	return fallback
}

func (m *MemoryPreferencesStore) SetFloat(key string, value float64) {
	m.mu.Lock()
	m.floats[key] = value
	m.mu.Unlock()
}

func (m *MemoryPreferencesStore) IntWithFallback(key string, fallback int) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if v, ok := m.ints[key]; ok {
		return v
	}
	return fallback
}

func (m *MemoryPreferencesStore) SetInt(key string, value int) {
	m.mu.Lock()
	m.ints[key] = value
	m.mu.Unlock()
}
