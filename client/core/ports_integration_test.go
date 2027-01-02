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

func TestApp_DefaultRoomShareModeMigration(t *testing.T) {
	// Default with no prefs -> public.
	p1 := ports.NewMemoryPreferencesStore()
	app1 := &App{prefs: p1}
	if got := app1.DefaultRoomShareMode(); got != RoomShareModePublic {
		t.Fatalf("default mode = %q, want public", got)
	}

	// Legacy auto_sharing=false -> private.
	p2 := ports.NewMemoryPreferencesStore()
	p2.SetBool("auto_sharing", false)
	app2 := &App{prefs: p2}
	if got := app2.DefaultRoomShareMode(); got != RoomShareModePrivate {
		t.Fatalf("legacy auto_sharing=false -> %q, want private", got)
	}

	// Legacy auto_sharing=true, public_party=false -> invite_only.
	p3 := ports.NewMemoryPreferencesStore()
	p3.SetBool("auto_sharing", true)
	p3.SetBool("public_party", false)
	app3 := &App{prefs: p3}
	if got := app3.DefaultRoomShareMode(); got != RoomShareModeInviteOnly {
		t.Fatalf("legacy public_party=false -> %q, want invite_only", got)
	}

	// Explicit SetDefaultRoomShareMode overrides legacy prefs cleanly.
	app3.SetDefaultRoomShareMode(RoomShareModePrivate)
	if got := app3.DefaultRoomShareMode(); got != RoomShareModePrivate {
		t.Fatalf("after SetDefaultRoomShareMode(private) = %q, want private", got)
	}
	app3.SetDefaultRoomShareMode(RoomShareModePublic)
	if got := app3.DefaultRoomShareMode(); got != RoomShareModePublic {
		t.Fatalf("after SetDefaultRoomShareMode(public) = %q, want public", got)
	}
}
