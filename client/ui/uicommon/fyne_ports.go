package uicommon

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/lang"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
)

var (
	_ ports.Localizer        = FyneLocalizer{}
	_ ports.PreferencesStore = (*FynePreferencesStore)(nil)
)

// FyneLocalizer adapts Fyne's lang.LocalizeKey to ports.Localizer.
type FyneLocalizer struct{}

func (FyneLocalizer) LocalizeKey(key, fallback string, data ...any) string {
	return lang.LocalizeKey(key, fallback, data...)
}

// FynePreferencesStore adapts fyne.Preferences to ports.PreferencesStore.
type FynePreferencesStore struct {
	prefs fyne.Preferences
}

// NewFynePreferencesStore wraps a fyne.Preferences instance (nil-safe fallback behavior).
func NewFynePreferencesStore(prefs fyne.Preferences) *FynePreferencesStore {
	return &FynePreferencesStore{prefs: prefs}
}

func (s *FynePreferencesStore) BoolWithFallback(key string, fallback bool) bool {
	if s == nil || s.prefs == nil {
		return fallback
	}
	return s.prefs.BoolWithFallback(key, fallback)
}

func (s *FynePreferencesStore) SetBool(key string, value bool) {
	if s == nil || s.prefs == nil {
		return
	}
	s.prefs.SetBool(key, value)
}

func (s *FynePreferencesStore) StringWithFallback(key, fallback string) string {
	if s == nil || s.prefs == nil {
		return fallback
	}
	return s.prefs.StringWithFallback(key, fallback)
}

func (s *FynePreferencesStore) SetString(key string, value string) {
	if s == nil || s.prefs == nil {
		return
	}
	s.prefs.SetString(key, value)
}

func (s *FynePreferencesStore) FloatWithFallback(key string, fallback float64) float64 {
	if s == nil || s.prefs == nil {
		return fallback
	}
	return s.prefs.FloatWithFallback(key, fallback)
}

func (s *FynePreferencesStore) SetFloat(key string, value float64) {
	if s == nil || s.prefs == nil {
		return
	}
	s.prefs.SetFloat(key, value)
}

func (s *FynePreferencesStore) IntWithFallback(key string, fallback int) int {
	if s == nil || s.prefs == nil {
		return fallback
	}
	return s.prefs.IntWithFallback(key, fallback)
}

func (s *FynePreferencesStore) SetInt(key string, value int) {
	if s == nil || s.prefs == nil {
		return
	}
	s.prefs.SetInt(key, value)
}
