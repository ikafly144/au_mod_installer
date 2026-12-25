package core

import (
	"testing"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
)

type fakeLocalizer struct {
	gotKey string
}

func (f *fakeLocalizer) LocalizeKey(key, fallback string, _ ...any) string {
	f.gotKey = key
	return "localized:" + fallback
}

func TestApp_PortsInjectionAndDefaults(t *testing.T) {
	var nilApp *App
	if !nilApp.Preferences().BoolWithFallback("public_party", true) {
		t.Fatal("expected nil App Preferences() to return fallback")
	}
	if got := nilApp.localizeKey("k", "fb"); got != "fb" {
		t.Fatalf("nil App localizeKey = %q, want fb", got)
	}

	prefs := ports.NewMemoryPreferencesStore()
	prefs.SetBool("public_party", false)
	loc := &fakeLocalizer{}
	app := &App{prefs: prefs, localizer: loc}

	if app.Preferences().BoolWithFallback("public_party", true) {
		t.Fatal("expected injected public_party=false")
	}
	if got := app.localizeKey("discord.status.in_lobby", "In Lobby"); got != "localized:In Lobby" {
		t.Fatalf("localizeKey = %q, want localized:In Lobby", got)
	}
	if loc.gotKey != "discord.status.in_lobby" {
		t.Fatalf("gotKey = %q, want discord.status.in_lobby", loc.gotKey)
	}
}
